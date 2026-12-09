# Revisão de eficiência — Norma SDK

Documento de melhorias de **lógica e funcionamento** para aumentar eficiência
(custo de tokens, latência e uso de CPU) do SDK Norma.

- **Versão de referência:** `v0.4.12` (a versão fixada pelo ArtemisiaV via
  `replace github.com/Autumn-27/norma => github.com/BaaRai/Norma v0.4.12`).
- **HEAD deste clone:** `v0.4.13` (`ab72477`). Em relação a `v0.4.12`, o HEAD
  difere apenas em `harness/query.go`, `harness/streaming.go` e
  `harness/tools.go` (guarda de concorrência no tool context); as referências
  abaixo se mantêm nas demais partes.
- **Método:** revisão estática do código. Não foram executados benchmarks; as
  magnitudes de impacto são estimativas de projeto.

O SDK já é bem desenhado: streaming com execução de tools em pipeline,
compactação não-destrutiva, deferred tools, permission pipeline fail-closed e
rate-limit por provider. As oportunidades estão concentradas em **cache de
prompt**, **trabalho O(histórico) por turno** e **escalonamento do scheduler de
tools**.

## Resumo priorizado

Status: ✅ implementado · ◐ parcial · ⏳ pendente (proposto).

| # | Melhoria | Impacto | Esforço | Risco | Status |
|---|----------|---------|---------|-------|--------|
| P1 | Prompt caching em tools + histórico e tirar reminder volátil da frente | Muito alto | Médio | Baixo | ✅ |
| P2 | Contagem de tokens incremental/cacheada | Alto (sessões longas) | Médio | Baixo | ⏳ |
| P3 | Scheduler de tools O(n) + locks por recurso | Alto (muitas tools) | Alto | Médio | ⏳ |
| P4 | Compactação mais barata (summarizer incremental/modelo menor) | Médio-alto | Médio | Médio | ⏳ |
| P5 | Retry com jitter + `Retry-After` | Médio (sob rate limit) | Baixo | Baixo | ✅ |
| P6 | Menos alocações no streaming SSE | Médio | Baixo | Baixo | ◐ |
| P7 | Cache de leitura de arquivos / dedup de saída | Médio | Médio | Baixo | ⏳ |
| P8 | Mais deferred tools por padrão | Médio | Baixo | Baixo | ⏳ |
| P9 | I/O de tarefas em background (ring/offset) | Baixo-médio | Médio | Baixo | ⏳ |
| P10 | Métricas de eficiência (cache hit, tokens/turno) | Habilita tuning | Baixo | Baixo | ✅ |

## Implementado neste clone

- **P1 — ✅ Prompt caching (tools + histórico) e reminder no fim.**
  - `llm/types.go`: novo `ContentBlock.CacheControl` (metadado; omitido quando
    vazio e ignorado pelo adaptador OpenAI, que remonta as mensagens).
  - `llm/anthropic.go`: `anthropicTool.CacheControl` marcando a **última tool**
    (cacheia o array inteiro) e novo `historyCacheBreakpoint`, que marca o
    último bloco cacheável da última mensagem (breakpoint rolante, sem mutar o
    histórico armazenado). Total ≤ 3 breakpoints com o system.
  - `harness/query.go`: `SystemReminder` passou a ser **anexado ao fim** em vez
    de preposto no índice 0 — mudanças voláteis (RSI/skills) agora invalidam só a
    cauda, não o prefixo inteiro.
- **P5 — ✅ Retry robusto.**
  - `llm/retry.go`: jitter igual (`[d/2, d]`) no backoff exponencial; respeita
    `Retry-After` (segundos ou HTTP-date, capado em 60s) em 429/503. O
    `RetryInterval` fixo definido pelo operador continua exato (sem jitter).
  - Robustez: `Config.httpClient()` evita nil-deref quando `HTTPClient` não foi
    setado (era um panic possível no caminho de teste/embedder).
- **P6 — ◐ Cap do corpo de erro.** `llm/retry.go` limita a leitura do corpo
  non-2xx a 4KB. A reutilização de buffers do scanner SSE ficou pendente (mexe
  na assinatura de `sseScanner.next`; risco maior).
- **P10 — ✅ Métrica de cache.** `llm/types.go`: `Usage.CacheHitRatio()`
  (`cache_read / input`, 0..1), para o host exibir/medir o hit rate por turno.

### Testes

- `go build ./...` e `go vet ./...` ok.
- `go test ./llm/...` ok — inclui `anthropic_cache_test.go` (cache de tools +
  histórico + não-mutação + ratio) e `retry_improvements_test.go`
  (`Retry-After`, cap e bounds do jitter).
- `go test ./...`: tudo passa **exceto** dois testes **pré-existentes** em
  `noa/pacing_test.go` (`TestAdaptiveGrowthTracksTheWindow`,
  `TestSuppressionReleaseFitsInsideTheWindow`), que já falham no HEAD original
  `v0.4.13` sem nenhuma alteração deste patch. Eles descrevem um bug de pacing
  adaptativo do `noa` (defaults com `GrowthFloor == GrowthCap`), não relacionado
  a estas mudanças.

---

## P1 — Usar prompt caching de verdade (maior ganho)

**Problema.** Hoje só o **system prompt** recebe `cache_control`
(`llm/anthropic.go`, `buildAnthropicSystem`). Em um loop de agente o mesmo
`system + tools + histórico` é reenviado a cada turno, mas:

1. `anthropicTool` não tem `cache_control` → **o bloco de schema de tools é pago
   inteiro em todo turno**.
2. O histórico não tem breakpoints → o prefixo de mensagens não é reaproveitado
   explicitamente.
3. O `SystemReminder` é **prepended no índice 0** antes de todo o histórico
   (`harness/query.go`, ~linha 794). Como ele carrega RSI/skills/data, qualquer
   mudança **invalida o prefixo inteiro** para Anthropic (cache é prefix-based) e
   atrapalha o cache automático da OpenAI.

**Recomendação.**

- Adicionar `CacheControl` ao bloco de tools (marcar a última tool). Anthropic
  aceita até 4 breakpoints: system (1) + tools (1) + histórico (1–2).
- Breakpoint **rolante** no último bloco estável do histórico, renovado a cada
  turno (ex.: último conteúdo do turno anterior). Em conversas longas, um
  breakpoint extra a cada N mensagens.
- **Mover lembretes voláteis para o fim** (mensagem de usuário anexada ao turno
  atual) ou para um segmento de system **após** o `DynamicBoundary`. Manter o
  prefixo estático (system estático + tools + histórico antigo) imutável.
- Garantir ordem determinística dos schemas (já é: `tool/registry.go`,
  `Schemas()` preserva a ordem de registro).

Esboço (Anthropic):

```go
type anthropicTool struct {
    Name        string         `json:"name"`
    Description string         `json:"description"`
    InputSchema map[string]any `json:"input_schema"`
    CacheControl map[string]any `json:"cache_control,omitempty"` // último tool
}
```

**Impacto esperado.** Redução grande de tokens de entrada (cache read custa
~0,1× na Anthropic) e menor latência em sessões multi-turno. É o ganho mais
barato e rápido.

**Trade-off.** Em modelos/providers sem cache (ou prompts curtos abaixo do
mínimo cacheável) os breakpoints são ignorados; custo de implementação é baixo.

---

## P2 — Contagem de tokens incremental/cacheada

**Problema.** `compaction.EstimateTokens`/`Pre` (`compaction/compaction.go`)
varrem todas as mensagens em cada iteração; `noa.ProjectedTokenCount`
(`noa/processturn.go`) faz o mesmo quando o `noaadapter` é usado. Em sessões
longas, é um O(histórico) no caminho crítico de todo turno.

**Recomendação.**

- Manter um cache `map[messageIndex]int` de tokens por mensagem e recalcular só
  o **sufixo novo** desde a última contagem.
- Invalidar o cache apenas quando houver mutação de working set
  (MicroCompact/AutoCompact) — o código já passa `lastInputTokens=0` nesses
  casos para forçar reestimativa.
- Continuar preferindo o `input_tokens` reportado pelo provider (já é o
  comportamento em `count`); usar a estimativa só quando não houver.
- Unificar a heurística com `noa.DefaultCountTokens` (CJK-aware) em vez de
  `len/4` puro.

**Impacto.** Reduz CPU por turno e torna o gate preditivo
(`predictiveOver`) barato em históricos grandes.

---

## P3 — Escalonamento do scheduler de tools

**Problema.** `streamExec.processQueue` e `streamExec.drain`
(`harness/streaming.go`) percorrem **todas** as tool calls a cada conclusão ou
ping de progresso → O(n²) por turno com muitas tools. Além disso, a regra FIFO
"tool não-safe bloqueia tudo atrás dela" serializa read-only enfileiradas depois
de um writer.

**Recomendação.**

- Manter um índice de cabeça/fila e escanear só a janela ativa (tools em
  `queued`/`executing`), em vez de varrer `e.tools` inteiro.
- Considerar **locks por recurso** (ex.: RWMutex por caminho para Read/Write/
  Edit) para permitir que read-only concorra com writers em alvos distintos,
  mantendo a exclusividade só quando há sobreposição real.
- O semáforo global (`l.sem`) já limita concorrência; manter.

**Impacto.** Throughput melhor em turnos com muitos tools; menor latência de
ferramentas independentes.

**Trade-off.** A granularidade por recurso adiciona complexidade e risco de
corrida; a versão O(n) da fila é o ganho seguro e pode vir primeiro.

---

## P4 — Compactação mais barata

**Problema.** O summarizer é uma **chamada de modelo inteira** adicional
(`compaction.New(cfg, summarize)`), e o AutoCompact re-resume a cabeça a cada
disparo.

**Recomendação.**

- Usar um modelo menor/mais barato apenas para o resumo.
- Resumir **incrementalmente** a parte que transbordou, sem resumir de novo
  trechos já resumidos.
- Ajustar `KeepRecent` (padrão 8) e a reserva de output (até 20k) à janela real
  do modelo, para o AutoCompact disparar menos.
- Manter o circuit breaker (`maxAutoCompactFails=3`).

**Impacto.** Menos chamadas de resumo, menos latência em contextos grandes.

---

## P5 — Retry/backoff sob rate limit

**Problema.** `llm/retry.go` (`expBackoff`) usa exponencial 0,5→8s **sem
jitter** e **ignora `Retry-After`**.

**Recomendação.**

- Jitter completo (full jitter) no backoff para evitar sincronização de
  retries entre múltiplos agentes/coordenadores.
- Respeitar `Retry-After` em 429/503 (o `tool/webfetch.go` já faz; replicar no
  caminho LLM).
- Opcional: o rate limiter (`llm/ratelimit.go`) não devolve tokens em
  cancelamento (conservador); um refund ou `golang.org/x/time/rate` seria mais
  preciso sob carga.

**Impacto.** Menos retries desperdiçados e melhor throughput agregado.

---

## P6 — Menos alocações no streaming SSE

**Problema.** `sseScanner` (`llm/sse.go`) usa `ReadString('\n')` + `bytes.Buffer`
por evento; o `Accumulator` (`llm/accumulate.go`) acumula deltas. Em alto
throughput isso pressiona o GC. Em `llm/retry.go`, o corpo de erro non-2xx é
lido com `io.ReadAll` sem limite.

**Recomendação.**

- Reutilizar buffer (`ReadSlice`/`ReadBytes` com slice reciclado) no scanner.
- Pré-alocar `strings.Builder`/slices no acumulador quando o tamanho for
  previsível.
- Limitar a leitura do corpo de erro (ex.: ~4KB), como já se faz em outros
  pontos.

**Impacto.** Menor pressão de GC e latência de streaming.

---

## P7 — Cache de leitura de arquivos / dedup de saída

**Problema.** O agente relê os mesmos arquivos com frequência; cada leitura
reenvia conteúdo ao modelo. `tool/helpers.go` já faz spill de saída grande
(bom), mas não há cache de leitura.

**Recomendação.**

- Cachear resultado de `Read` por `(path, mtime, size)` **dentro do turno** e
  devolver um stub "inalterado desde a última leitura".
- Dedup por conteúdo (hash) para saídas idênticas de tools.
- Manter o spill owner-only (`0600`/`0700`, já aplicado) ao persistir.

**Impacto.** Economia de tokens e syscalls em fluxos que relêem código.

---

## P8 — Mais deferred tools por padrão

**Problema.** O bloco de schemas de tools ocupa contexto todo turno.

**Recomendação.**

- Com muitos tools registrados, tornar mais schemas *deferred* por padrão
  (descobertos via `SearchExtraTools`/`ExecuteExtraTool`), reduzindo o bloco de
  tools e estabilizando o cache (P1).
- Manter uma variante compacta de descrição/schema para tools raramente usadas.

**Impacto.** Menos tokens de schema e melhor cacheabilidade.

---

## P9 — I/O de tarefas em background

**Problema.** `maxTaskOutputBytes = 50 MiB` por task; `TaskOutput` pode varrer o
arquivo repetidamente.

**Recomendação.** Ring buffer / leitura por offset incremental para `TaskOutput`,
evitando varreduras completas em tarefas ruidosas.

**Impacto.** Menos I/O e latência ao acompanhar tarefas longas.

---

## P10 — Tornar a eficiência mensurável

**Problema.** Não há uma métrica explícita de eficiência por turno.

**Recomendação.** Expor por turno: **cache hit ratio**
(`cache_read/input`), tokens de entrada/saída, tempo por tool e nº de
compactações. `llm/types.go` já rastreia `CacheReadTokens`/`CacheWriteTokens`;
basta calcular e emitir o hit rate (o host já exibe tokens). Isso guia o tuning
de P1/P4 e detecta regressões.

**Impacto.** Habilita medir e provar os ganhos acima.

---

## Plano sugerido de execução

1. **P1** (cache de tools+histórico, reminder no fim) — maior ROI, baixo risco.
2. **P10** (métricas) em paralelo, para medir o ganho do P1.
3. **P2** e **P6** — CPU/alocações, baixo risco.
4. **P5** e **P8** — baratos.
5. **P3** (fila O(n)) e depois locks por recurso.
6. **P4**, **P7**, **P9** — melhorias incrementais conforme necessidade.

## Como validar

- Benchmark sintético: sessão de N turnos com tools read-only e writers
  intercalados; medir tokens de entrada, cache hit ratio, wall-clock e
  alocações (`go test -bench`).
- Teste de cache: comparar `cache_read_input_tokens` antes/depois do P1 com o
  mesmo prefixo; deve subir de ~0 para próximo do tamanho do prefixo estável.
- Teste de scheduler: turno com K tool calls; medir tempo total e o número de
  varreduras em `streamJobs` (instrumentação temporária).
- Teste de retry: simular 429/503 com `Retry-After` e verificar backoff/jitter.

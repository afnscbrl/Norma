package llm

import (
	"encoding/json"
	"testing"
)

func TestHistoryCacheBreakpoint(t *testing.T) {
	msgs := []Message{
		UserText("first"),
		{Role: RoleAssistant, Content: []ContentBlock{TextBlock("second")}},
		UserText("third"),
	}
	out := historyCacheBreakpoint(msgs)
	if len(out) != len(msgs) {
		t.Fatalf("len=%d, want %d", len(out), len(msgs))
	}
	last := out[len(out)-1]
	if last.Content[len(last.Content)-1].CacheControl == nil {
		t.Fatal("last block was not marked for caching")
	}
	// Input history must not be mutated.
	if msgs[2].Content[0].CacheControl != nil {
		t.Fatal("historyCacheBreakpoint mutated the caller's history")
	}
}

func TestBuildBodyCachesToolsAndHistory(t *testing.T) {
	p := &anthropicProvider{cfg: Config{Model: "m"}}
	req := CompletionRequest{
		System:   []string{"sys", "dyn"},
		Messages: []Message{UserText("hello")},
		Tools: []ToolSchema{
			{Name: "Read", Description: "read", InputSchema: map[string]any{"type": "object"}},
			{Name: "Bash", Description: "run", InputSchema: map[string]any{"type": "object"}},
		},
	}
	raw, err := p.buildBody(req, true)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Tools []struct {
			Name         string         `json:"name"`
			CacheControl map[string]any `json:"cache_control"`
		} `json:"tools"`
		Messages []struct {
			Content []struct {
				CacheControl map[string]any `json:"cache_control"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Tools) != 2 {
		t.Fatalf("tools=%d", len(body.Tools))
	}
	if body.Tools[0].CacheControl != nil {
		t.Fatal("only the last tool should carry the cache breakpoint")
	}
	if body.Tools[1].CacheControl == nil {
		t.Fatal("last tool missing cache_control")
	}
	if len(body.Messages) == 0 || body.Messages[len(body.Messages)-1].Content[0].CacheControl == nil {
		t.Fatal("last message block missing cache_control")
	}
}

func TestCacheHitRatio(t *testing.T) {
	u := Usage{InputTokens: 1000, CacheReadTokens: 800}
	if r := u.CacheHitRatio(); r < 0.79 || r > 0.81 {
		t.Fatalf("ratio=%v, want ~0.8", r)
	}
	if r := (Usage{InputTokens: 0}).CacheHitRatio(); r != 0 {
		t.Fatalf("zero input ratio=%v", r)
	}
	if r := (Usage{InputTokens: 10, CacheReadTokens: 999}).CacheHitRatio(); r != 1 {
		t.Fatalf("clamp ratio=%v, want 1", r)
	}
}

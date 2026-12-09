package llm

import (
	"net/http"
	"testing"
	"time"
)

func TestRetryAfterDelay(t *testing.T) {
	if d, ok := retryAfterDelay(&http.Response{Header: http.Header{"Retry-After": []string{"3"}}}); !ok || d != 3*time.Second {
		t.Fatalf("seconds: d=%v ok=%v", d, ok)
	}
	when := time.Now().Add(4 * time.Second).UTC().Format(http.TimeFormat)
	d, ok := retryAfterDelay(&http.Response{Header: http.Header{"Retry-After": []string{when}}})
	if !ok || d < 3*time.Second || d > 5*time.Second {
		t.Fatalf("http-date: d=%v ok=%v", d, ok)
	}
	if d, ok := retryAfterDelay(&http.Response{Header: http.Header{"Retry-After": []string{"9999"}}}); !ok || d != 60*time.Second {
		t.Fatalf("cap: d=%v ok=%v", d, ok)
	}
	if _, ok := retryAfterDelay(&http.Response{Header: http.Header{}}); ok {
		t.Fatal("missing header should not report a delay")
	}
	if _, ok := retryAfterDelay(nil); ok {
		t.Fatal("nil response should not report a delay")
	}
}

func TestJitterDelayBounds(t *testing.T) {
	const base = 8 * time.Second
	for i := 0; i < 500; i++ {
		d := jitterDelay(base)
		if d < base/2 || d > base {
			t.Fatalf("jitter out of [d/2,d]: %v", d)
		}
	}
	if got := jitterDelay(0); got != 0 {
		t.Fatalf("zero delay jittered to %v", got)
	}
}

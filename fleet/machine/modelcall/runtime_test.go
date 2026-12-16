package modelcall

import (
	"net/http"
	"testing"
	"time"
)

// A call that states no limit gets these, never "no limit": a call that runs
// without end on somebody's laptop is a cost nobody is watching.
func TestTheDefaultLimits(t *testing.T) {
	if DefaultTimeout != 10*time.Minute || DefaultIdleTimeout != 90*time.Second || DefaultKeepalive != 20*time.Second {
		t.Fatalf("limits = %s a call, %s of silence, a sign of life every %s; want 10m, 1m30s and 20s",
			DefaultTimeout, DefaultIdleTimeout, DefaultKeepalive)
	}
}

// The call's own deadline is the only one. A second, shorter one on the HTTP
// client would cut a long answer off at a number nobody chose for it.
func TestAClientMadeWithoutOneHasNoTimeoutOfItsOwn(t *testing.T) {
	for name, c := range map[string]Client{
		"ollama":            NewOllama("http://127.0.0.1:1", nil),
		"openai-compatible": NewOpenAICompatible("http://127.0.0.1:1", "", nil),
	} {
		var used *http.Client
		switch c := c.(type) {
		case *ollamaClient:
			used = c.http
		case *openAIClient:
			used = c.http
		}
		if used == nil || used.Timeout != 0 {
			t.Errorf("%s: http client = %+v, want one with no timeout", name, used)
		}
	}
}

// A base address is given with or without its last slash.
func TestABaseAddressMayEndInASlash(t *testing.T) {
	if got := NewOllama("http://127.0.0.1:11434/", nil).(*ollamaClient).baseURL; got != "http://127.0.0.1:11434" {
		t.Errorf("ollama base = %q", got)
	}
	if got := NewOpenAICompatible("http://127.0.0.1:1234/v1/", "", nil).(*openAIClient).baseURL; got != "http://127.0.0.1:1234/v1" {
		t.Errorf("openai-compatible base = %q", got)
	}
}

package modelcall

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// When the model's thinking is turned off.
//
// A measurement behind the rule: a small model asked to classify two words
// against a schema, left to think, spent 1,482 tokens and 39 seconds thinking
// before an answer of 216 characters. With thinking off it gave the same
// answer in 41 tokens and 1.2 seconds. Thinking is hidden from the caller and
// counts against the length of the answer, so with a schema it also produced
// empty answers once that length ran out.

// thinkSent decodes what the runtime was told about thinking: nil when the
// key was never sent.
func thinkSent(t *testing.T, body []byte) *bool {
	t.Helper()
	var sent struct {
		Think *bool `json:"think"`
	}
	if err := json.Unmarshal(body, &sent); err != nil {
		t.Fatalf("request body: %v (%s)", err, body)
	}
	return sent.Think
}

func TestOllamaChat_AStructuredCallTurnsThinkingOff(t *testing.T) {
	srv, body := serveRaw(t, ollamaDoneFrame)
	c := NewOllama(srv.URL, srv.Client())

	if _, err := c.Chat(context.Background(), ChatRequest{
		Model:  "m",
		Schema: []byte(`{"type":"object"}`),
	}, discardEmit); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got := thinkSent(t, *body); got == nil || *got {
		t.Errorf("think = %v, want false: a structured answer is read from the content, and hidden thinking only spends its length", got)
	}
}

func TestOllamaChat_FreeTextLeavesThinkingToTheModel(t *testing.T) {
	srv, body := serveRaw(t, ollamaDoneFrame)
	c := NewOllama(srv.URL, srv.Client())

	if _, err := c.Chat(context.Background(), ChatRequest{Model: "m"}, discardEmit); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got := thinkSent(t, *body); got != nil {
		t.Errorf("think = %v, want the key absent: the model's own default stands", *got)
	}
}

// A runtime that ignores think:false, or a model that thinks anyway, must
// not hand back an empty structured answer as a clean stop.
func TestOllamaChat_AStructuredAnswerThatIsOnlyThinkingIsAnError(t *testing.T) {
	stream := `{"model":"m","message":{"role":"assistant","content":"","thinking":"Let me consider the goal..."},"done":false}
{"model":"m","message":{"role":"assistant","content":"","thinking":" it is a greeting."},"done":false}
{"model":"m","message":{"role":"assistant","content":""},"done":true,"done_reason":"length","prompt_eval_count":90,"eval_count":2048}
`
	srv, _ := serveRaw(t, stream)
	c := NewOllama(srv.URL, srv.Client())

	res, err := c.Chat(context.Background(), ChatRequest{Model: "m", Schema: []byte(`{"type":"object"}`)}, discardEmit)
	if err == nil {
		t.Fatal("an answer that was only thinking finished as a clean stop")
	}
	for _, want := range []string{"thinking", "no answer"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
	// The runtime did finish, and what it spent is still reported.
	if !res.RuntimeCompleted || res.Usage.OutputTokens != 2048 {
		t.Errorf("result = %+v, want the runtime's completion and its counts kept", res)
	}
}

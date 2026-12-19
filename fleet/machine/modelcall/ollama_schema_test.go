package modelcall

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A call with a schema, on a runner that cannot hold the model to one. Some
// runners answer any request that carries `format` with 501 before they write
// anything; others answer 400 when they cannot turn this schema into a
// grammar. The call is then made once more with the schema in the prompt,
// and only an answer that fits the schema is passed on.

const reviewSchema = `{"type":"object","additionalProperties":false,"required":["reply"],"properties":{"reply":{"type":"string","minLength":1,"maxLength":24000}}}`

// noFormatRunner is a stand-in runtime whose runner refuses `format`, and
// otherwise answers with `answer` as the model's text. It keeps every request
// body it was sent.
type noFormatRunner struct {
	mu       sync.Mutex
	requests []map[string]any
	answer   string
	status   int    // what a request with `format` gets; 501 unless set
	refusal  string // the body that refusal carries; the 501's unless set
}

func (r *noFormatRunner) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("request body: %v", err)
		}
		r.mu.Lock()
		r.requests = append(r.requests, body)
		r.mu.Unlock()
		if _, ok := body["format"]; ok {
			status := r.status
			if status == 0 {
				status = http.StatusNotImplemented
			}
			w.WriteHeader(status)
			refusal := r.refusal
			if refusal == "" {
				refusal = `{"error":"structured output is unavailable"}`
			}
			fmt.Fprint(w, refusal)
			return
		}
		content, _ := json.Marshal(r.answer)
		fmt.Fprintf(w, "{\"model\":\"large-model\",\"message\":{\"role\":\"assistant\",\"content\":%s},\"done\":false}\n", content)
		fmt.Fprint(w, `{"model":"large-model","message":{"role":"assistant","content":""},"done":true,"done_reason":"stop","prompt_eval_count":12,"eval_count":7}`+"\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (r *noFormatRunner) sent() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]any(nil), r.requests...)
}

func structuredCall(t *testing.T, runner *noFormatRunner, req ChatRequest) (string, int, error) {
	t.Helper()
	srv := runner.serve(t)
	c := NewOllama(srv.URL, srv.Client())
	var emitted []string
	_, err := c.Chat(context.Background(), req, func(delta string) error {
		emitted = append(emitted, delta)
		return nil
	})
	return strings.Join(emitted, ""), len(emitted), err
}

func reviewRequest() ChatRequest {
	return ChatRequest{
		Model:    "large-model",
		Messages: []Message{{Role: "system", Content: "You review a draft reply."}, {Role: "user", Content: "Review it."}},
		Schema:   []byte(reviewSchema),
	}
}

func TestStructuredCallOnARunnerWithoutFormatAsksInThePrompt(t *testing.T) {
	runner := &noFormatRunner{answer: `{"reply":"Here is what I can help with."}`}
	got, emits, err := structuredCall(t, runner, reviewRequest())
	if err != nil {
		t.Fatalf("a schema-valid answer must be returned: %v", err)
	}
	if got != `{"reply":"Here is what I can help with."}` || emits != 1 {
		t.Fatalf("the validated JSON must go out once, whole: %q in %d emits", got, emits)
	}
	sent := runner.sent()
	if len(sent) != 2 {
		t.Fatalf("one request with format, then one without: %d requests", len(sent))
	}
	if _, ok := sent[1]["format"]; ok {
		t.Fatal("the second request must not send format again")
	}
	messages, _ := sent[1]["messages"].([]any)
	if len(messages) != 2 {
		t.Fatalf("the schema joins the existing system message rather than adding one: %d messages", len(messages))
	}
	system, _ := messages[0].(map[string]any)
	content, _ := system["content"].(string)
	if system["role"] != "system" || !strings.HasPrefix(content, "You review a draft reply.") ||
		!strings.Contains(content, schemaInstruction) || !strings.Contains(content, reviewSchema) {
		t.Fatalf("the system message must carry the instruction and the schema verbatim: %q", content)
	}
	if sent[1]["think"] != false {
		t.Error("a structured call keeps thinking off, as it did with format")
	}
}

// grammarRefusal is a runtime's 400 for a schema it could not turn into a
// sampling grammar: the inner server's error, wrapped by the runtime.
const grammarRefusal = `{"error":"{\"error\":{\"code\":400,\"message\":\"Failed to initialize samplers: failed to parse grammar\",\"type\":\"invalid_request_error\"}}"}`

func TestStructuredCallTheRuntimeCannotCompileAsksInThePrompt(t *testing.T) {
	runner := &noFormatRunner{answer: `{"reply":"ok"}`, status: http.StatusBadRequest, refusal: grammarRefusal}
	got, emits, err := structuredCall(t, runner, reviewRequest())
	if err != nil {
		t.Fatalf("a schema the runtime cannot compile must be asked for in the prompt: %v", err)
	}
	if got != `{"reply":"ok"}` || emits != 1 {
		t.Fatalf("the validated JSON must go out once, whole: %q in %d emits", got, emits)
	}
	sent := runner.sent()
	if len(sent) != 2 {
		t.Fatalf("one request with format, then one without: %d requests", len(sent))
	}
	if _, ok := sent[1]["format"]; ok {
		t.Fatal("the second request must not send format again")
	}
	messages, _ := sent[1]["messages"].([]any)
	system, _ := messages[0].(map[string]any)
	if content, _ := system["content"].(string); !strings.Contains(content, schemaInstruction) {
		t.Fatalf("the schema must reach the model in the system message: %q", content)
	}
}

// A 400 that is not about the grammar, such as a model that cannot chat at
// all, would fail the same way without format. It is passed on as it was.
func TestStructuredCallKeepsOtherBadRequests(t *testing.T) {
	runner := &noFormatRunner{answer: `{"reply":"ok"}`, status: http.StatusBadRequest, refusal: `{"error":"\"an-embedding-model\" does not support chat"}`}
	if _, _, err := structuredCall(t, runner, reviewRequest()); err == nil || !strings.Contains(err.Error(), "returned 400") {
		t.Fatalf("a 400 that names no grammar must fail as it did: %v", err)
	}
	if len(runner.sent()) != 1 {
		t.Fatal("only a refusal of the schema itself is asked again")
	}
}

func TestStructuredCallFindsTheJSONInAFenceOrAroundProse(t *testing.T) {
	for name, answer := range map[string]string{
		"fenced":      "```json\n{\"reply\":\"ok\"}\n```",
		"after prose": "Here you go: {\"reply\":\"ok\"} -- done.",
	} {
		t.Run(name, func(t *testing.T) {
			got, _, err := structuredCall(t, &noFormatRunner{answer: answer}, reviewRequest())
			if err != nil || got != `{"reply":"ok"}` {
				t.Fatalf("only the JSON value is passed on: %q, %v", got, err)
			}
		})
	}
}

func TestStructuredCallFailsWhenTheAnswerDoesNotMatchTheSchema(t *testing.T) {
	for name, answer := range map[string]string{
		"prose":           "I can help with lots of things.",
		"missing field":   `{"answer":"ok"}`,
		"extra field":     `{"reply":"ok","note":"x"}`,
		"too short":       `{"reply":""}`,
		"two values":      `{"reply":"a"} {"reply":"b"}`,
		"wrong json type": `["ok"]`,
	} {
		t.Run(name, func(t *testing.T) {
			got, emits, err := structuredCall(t, &noFormatRunner{answer: answer}, reviewRequest())
			if err == nil || !strings.Contains(err.Error(), "does not match the requested schema") {
				t.Fatalf("an answer the schema refuses must fail the call: %q, %v", got, err)
			}
			if emits != 0 {
				t.Fatalf("nothing of a refused answer may be passed on: %q", got)
			}
		})
	}
}

// A failure that is not the runner refusing the schema is the runtime's
// answer, and is passed on as before.
func TestStructuredCallKeepsOtherRefusals(t *testing.T) {
	runner := &noFormatRunner{answer: `{"reply":"ok"}`, status: http.StatusInternalServerError}
	if _, _, err := structuredCall(t, runner, reviewRequest()); err == nil || !strings.Contains(err.Error(), "returned 500") {
		t.Fatalf("a 500 must fail as it did: %v", err)
	}
	if len(runner.sent()) != 1 {
		t.Fatal("only a refusal of the schema itself is asked again, never a 500")
	}
}

func TestStructuredCallWithNoSystemMessageGainsOne(t *testing.T) {
	runner := &noFormatRunner{answer: `{"reply":"ok"}`}
	req := reviewRequest()
	req.Messages = []Message{{Role: "user", Content: "Review it."}}
	if _, _, err := structuredCall(t, runner, req); err != nil {
		t.Fatal(err)
	}
	messages, _ := runner.sent()[1]["messages"].([]any)
	first, _ := messages[0].(map[string]any)
	if len(messages) != 2 || first["role"] != "system" || !strings.Contains(first["content"].(string), reviewSchema) {
		t.Fatalf("the schema goes in a system message ahead of the turns: %v", messages)
	}
	if len(req.Messages) != 1 {
		t.Fatal("the caller's messages must not be changed")
	}
}

// An answer asked for in the prompt is held back until it fits the schema, so
// none of it is passed on while it is written. It still counts as the runtime
// working: whoever watches the call for silence would otherwise end a slow
// answer as a stall.
func TestTheHeldBackAnswerCountsAsProgress(t *testing.T) {
	pieces := []string{`{"re`, `ply"`, `:"`, `o`, `k`, `"`, `}`}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, hasFormat := body["format"]; hasFormat {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, grammarRefusal)
			return
		}
		flusher := w.(http.Flusher)
		fmt.Fprintln(w, `{"message":{"thinking":"private thought"}}`)
		flusher.Flush()
		for _, piece := range pieces {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Millisecond):
			}
			content, _ := json.Marshal(piece)
			fmt.Fprintf(w, "{\"message\":{\"content\":%s}}\n", content)
			flusher.Flush()
		}
		fmt.Fprintln(w, `{"message":{"content":""},"done":true,"done_reason":"stop"}`)
	}))
	defer srv.Close()

	var progress atomic.Int64
	ctx := WithRuntimeProgress(context.Background(), func() { progress.Add(1) })
	var passedOn []string
	_, err := NewOllama(srv.URL, srv.Client()).Chat(ctx, ChatRequest{
		Model:  "m",
		Schema: []byte(`{"type":"object","required":["reply"],"properties":{"reply":{"type":"string"}}}`),
	}, func(delta string) error {
		passedOn = append(passedOn, delta)
		return nil
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if len(passedOn) != 1 || passedOn[0] != `{"reply":"ok"}` {
		t.Fatalf("passed on %q, want the whole answer once", passedOn)
	}
	// The thinking frame and each held-back piece are signs of work.
	if got, want := progress.Load(), int64(1+len(pieces)); got < want {
		t.Fatalf("%d signs of work, want at least %d: a held-back answer still being written is not a stall", got, want)
	}
}

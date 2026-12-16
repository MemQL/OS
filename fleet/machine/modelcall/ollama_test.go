package modelcall

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ollamaTextStream is a reply of /api/chat as the runtime writes it: one JSON
// frame a line, the text in pieces, and the outcome and the counts on the
// last frame.
const ollamaTextStream = `{"model":"small-model","created_at":"2026-01-01T00:00:00.1Z","message":{"role":"assistant","content":"Looking "},"done":false}
{"model":"small-model","created_at":"2026-01-01T00:00:00.2Z","message":{"role":"assistant","content":"that up."},"done":false}
{"model":"small-model","created_at":"2026-01-01T00:00:00.3Z","message":{"role":"assistant","content":""},"done":true,"done_reason":"stop","prompt_eval_count":142,"eval_count":37}
`

// ollamaDoneFrame is the shortest reply: nothing written, cleanly finished.
// The tests of what is sent use it.
const ollamaDoneFrame = `{"model":"m","message":{"role":"assistant","content":""},"done":true,"done_reason":"stop"}
`

// serveRaw is a stand-in runtime. It answers every request with one fixed
// body and keeps the body of the request it was sent: what a runtime is told
// can be wrong as silently as what it says, because a runtime drops a field
// it does not know.
func serveRaw(t *testing.T, body string) (*httptest.Server, *[]byte) {
	t.Helper()
	var seen []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func discardEmit(string) error { return nil }

func TestOllamaChat_TextArrivesInOrderWithTheRuntimesCounts(t *testing.T) {
	srv, _ := serveRaw(t, ollamaTextStream)
	c := NewOllama(srv.URL, srv.Client())

	var text strings.Builder
	res, err := c.Chat(context.Background(), ChatRequest{Model: "small-model"}, func(s string) error {
		text.WriteString(s)
		return nil
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got := text.String(); got != "Looking that up." {
		t.Errorf("text = %q", got)
	}
	if !res.RuntimeCompleted || res.FinishReason != FinishStop {
		t.Errorf("result = %+v, want a completed stop", res)
	}
	if !res.Usage.Known || res.Usage.InputTokens != 142 || res.Usage.OutputTokens != 37 || res.Usage.Model != "small-model" {
		t.Errorf("usage = %+v", res.Usage)
	}
}

// A count the runtime did not give stays unknown. A zero would be read as
// measured.
func TestOllamaChat_CountsTheRuntimeDidNotGiveStayUnknown(t *testing.T) {
	srv, _ := serveRaw(t, ollamaDoneFrame)
	res, err := NewOllama(srv.URL, srv.Client()).Chat(context.Background(), ChatRequest{Model: "m"}, discardEmit)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if res.Usage.Known || res.Usage.InputTokens != 0 || res.Usage.OutputTokens != 0 {
		t.Errorf("usage = %+v, want unknown", res.Usage)
	}
}

func TestOllamaChat_AnAnswerCutAtItsLengthSaysSo(t *testing.T) {
	stream := `{"model":"m","message":{"role":"assistant","content":"half an ans"},"done":false}
{"model":"m","message":{"role":"assistant","content":""},"done":true,"done_reason":"length","prompt_eval_count":9,"eval_count":4}
`
	srv, _ := serveRaw(t, stream)
	res, err := NewOllama(srv.URL, srv.Client()).Chat(context.Background(), ChatRequest{Model: "m"}, discardEmit)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if res.FinishReason != FinishLength {
		t.Errorf("finish reason = %q, want %q", res.FinishReason, FinishLength)
	}
}

// The runtime can fail after it has answered 200, and a reply can end early.
// Each is a failure that keeps the runtime's own words, never a short answer.
func TestOllamaStreamFailureKeepsTheRuntimeCause(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		completed        bool
	}{
		{"an error after 200", `{"error":"model runner has unexpectedly stopped"}`, "model runner has unexpectedly stopped", false},
		{"a prompt too long", `{"error":"the input length exceeds the context length"}`, "input length exceeds the context length", false},
		{"a broken frame", "{broken}\n" + ollamaDoneFrame, "invalid stream frame", false},
		{"an early end", `{"message":{"content":"partial"}}`, "stream ended without a completion frame", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := serveRaw(t, tc.body)
			res, err := NewOllama(srv.URL, srv.Client()).Chat(context.Background(), ChatRequest{Model: "m"}, discardEmit)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one holding %q", err, tc.want)
			}
			if res.RuntimeCompleted != tc.completed {
				t.Errorf("RuntimeCompleted = %t, want %t", res.RuntimeCompleted, tc.completed)
			}
		})
	}
}

// The schema is the caller's. It is sent as written: decoding it into a map
// and writing it again would sort its keys and rewrite its numbers, and the
// model would be held to a schema nobody wrote.
func TestOllamaChat_TheSchemaIsSentAsWritten(t *testing.T) {
	srv, body := serveRaw(t, ollamaDoneFrame)
	schema := `{"type":"object","properties":{"zulu":{"type":"string"},"alpha":{"type":"number","multipleOf":0.10}},"required":["zulu","alpha"],"additionalProperties":false}`
	if _, err := NewOllama(srv.URL, srv.Client()).Chat(context.Background(), ChatRequest{
		Model:  "m",
		Schema: []byte(schema),
	}, discardEmit); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	var sent struct {
		Format json.RawMessage `json:"format"`
	}
	if err := json.Unmarshal(*body, &sent); err != nil {
		t.Fatalf("request body: %v (%s)", err, *body)
	}
	if got := string(sent.Format); got != schema {
		t.Errorf("the schema was rewritten on the way out:\n got %s\nwant %s", got, schema)
	}
}

// Only the runtime counts tokens. A prompt it cannot fit is refused by it,
// never cut in silence and answered as if whole.
func TestOllamaChat_APromptTooLongIsRefusedNotCut(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		// The runtime cuts a long prompt unless it is told not to.
		if truncate, present := body["truncate"]; present && truncate == false {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"the input length exceeds the context length"}`)
			return
		}
		_, _ = io.WriteString(w, ollamaDoneFrame)
	}))
	defer srv.Close()

	_, err := NewOllama(srv.URL, srv.Client()).Chat(context.Background(), ChatRequest{
		Model:    "m",
		Messages: []Message{{Role: "user", Content: strings.Repeat("long ", 10000)}},
		Params:   Params{ContextTokens: 32768},
	}, discardEmit)
	if err == nil || !strings.Contains(err.Error(), "input length exceeds the context length") {
		t.Fatalf("a prompt past the context was answered as if whole: %v", err)
	}
	if body["truncate"] != false {
		t.Errorf("truncate = %v, want an explicit false", body["truncate"])
	}
	if body["shift"] != false {
		t.Errorf("shift = %v, want an explicit false", body["shift"])
	}
	if options, _ := body["options"].(map[string]any); options["num_ctx"] != float64(32768) {
		t.Errorf("context = %v, want the caller's 32768", options["num_ctx"])
	}
}

// A runtime can repeat the prompt in the body of a failure, and a prompt is
// a person's data. Only a short piece of the body reaches the error.
func TestOllamaChat_AFailedReplyIsQuotedShort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"`+strings.Repeat("the prompt again ", 600)+`"}`)
	}))
	defer srv.Close()
	_, err := NewOllama(srv.URL, srv.Client()).Chat(context.Background(), ChatRequest{Model: "m"}, discardEmit)
	if err == nil || !strings.Contains(err.Error(), "/api/chat returned 500") {
		t.Fatalf("error = %v, want the path and the status", err)
	}
	if len(err.Error()) > 400 {
		t.Errorf("the error holds %d bytes of the runtime's body", len(err.Error()))
	}
}

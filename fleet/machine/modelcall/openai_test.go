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

// openAITextStream is a reply of /chat/completions as compatible servers
// write it: server-sent events, the text in pieces, the reason it stopped on
// the last frame with text, and the counts on a frame of their own with no
// choices, which is what asking for usage produces.
const openAITextStream = `data: {"id":"c-1","object":"chat.completion.chunk","created":1,"model":"served-model","choices":[{"index":0,"delta":{"role":"assistant","content":"Looking "},"finish_reason":null}]}

data: {"id":"c-1","object":"chat.completion.chunk","created":1,"model":"served-model","choices":[{"index":0,"delta":{"content":"that up."},"finish_reason":null}]}

data: {"id":"c-1","object":"chat.completion.chunk","created":1,"model":"served-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: {"id":"c-1","object":"chat.completion.chunk","created":1,"model":"served-model","choices":[],"usage":{"prompt_tokens":231,"completion_tokens":48,"total_tokens":279}}

data: [DONE]

`

// openAIDoneStream is the shortest reply: one empty piece, a clean stop, the
// last frame. The tests of what is sent use it.
const openAIDoneStream = `data: {"id":"c-2","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":""},"finish_reason":"stop"}]}

data: [DONE]

`

func TestOpenAIChat_TextArrivesInOrderWithTheRuntimesCounts(t *testing.T) {
	srv, _ := serveRaw(t, openAITextStream)
	c := NewOpenAICompatible(srv.URL, "", srv.Client())

	var text strings.Builder
	res, err := c.Chat(context.Background(), ChatRequest{Model: "asked-model"}, func(s string) error {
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
	if !res.Usage.Known || res.Usage.InputTokens != 231 || res.Usage.OutputTokens != 48 {
		t.Errorf("usage = %+v", res.Usage)
	}
	// The model that answered, which is not always the one asked for.
	if res.Usage.Model != "served-model" {
		t.Errorf("usage model = %q", res.Usage.Model)
	}
}

// Without a frame of counts, the counts stay unknown.
func TestOpenAIChat_CountsTheRuntimeDidNotGiveStayUnknown(t *testing.T) {
	srv, _ := serveRaw(t, openAIDoneStream)
	res, err := NewOpenAICompatible(srv.URL, "", srv.Client()).Chat(context.Background(), ChatRequest{Model: "m"}, discardEmit)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if res.Usage.Known {
		t.Errorf("usage = %+v, want unknown", res.Usage)
	}
}

func TestOpenAIChat_AnAnswerCutAtItsLengthSaysSo(t *testing.T) {
	stream := `data: {"model":"m","choices":[{"index":0,"delta":{"content":"half an ans"},"finish_reason":"length"}]}

data: [DONE]

`
	srv, _ := serveRaw(t, stream)
	res, err := NewOpenAICompatible(srv.URL, "", srv.Client()).Chat(context.Background(), ChatRequest{Model: "m"}, discardEmit)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if res.FinishReason != FinishLength {
		t.Errorf("finish reason = %q, want %q", res.FinishReason, FinishLength)
	}
}

// A reply that ends without its last frame was cut. Whatever arrived is not
// an answer: half a JSON value would otherwise be read as the model's.
func TestOpenAIChat_AReplyWithoutItsLastFrameFails(t *testing.T) {
	cut := `data: {"id":"c","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":"{\"a\":"},"finish_reason":null}]}

`
	srv, _ := serveRaw(t, cut)
	res, err := NewOpenAICompatible(srv.URL, "", srv.Client()).Chat(context.Background(), ChatRequest{Model: "m"}, discardEmit)
	if err == nil || !strings.Contains(err.Error(), "stream ended without [DONE]") {
		t.Fatalf("a reply that ended without [DONE] must fail the call: %v", err)
	}
	if res.RuntimeCompleted {
		t.Error("a cut reply is not the runtime's completion")
	}
}

// The schema is sent as written, for the reason the other client's test gives,
// and the runtime is asked to hold the answer to it. Usage is asked for: a
// stream carries no counts otherwise, and a server that does not know the
// option ignores it.
func TestOpenAIChat_TheSchemaIsSentAsWritten(t *testing.T) {
	srv, body := serveRaw(t, openAIDoneStream)
	schema := `{"type":"object","properties":{"zulu":{"type":"string"},"alpha":{"type":"number","multipleOf":0.10}},"required":["zulu","alpha"],"additionalProperties":false}`
	if _, err := NewOpenAICompatible(srv.URL, "", srv.Client()).Chat(context.Background(), ChatRequest{
		Model:    "m",
		Messages: []Message{{Role: "system", Content: "Be brief."}, {Role: "user", Content: "Hello."}},
		Params:   Params{TemperatureSet: true, MaxOutputTokens: 64},
		Schema:   []byte(schema),
	}, discardEmit); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	var sent struct {
		Model    string `json:"model"`
		Stream   bool   `json:"stream"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		Temperature   *float64 `json:"temperature"`
		TopP          *float64 `json:"top_p"`
		MaxTokens     int64    `json:"max_tokens"`
		StreamOptions struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
		ResponseFormat struct {
			Type       string `json:"type"`
			JSONSchema struct {
				Schema json.RawMessage `json:"schema"`
				Strict bool            `json:"strict"`
			} `json:"json_schema"`
		} `json:"response_format"`
	}
	if err := json.Unmarshal(*body, &sent); err != nil {
		t.Fatalf("request body: %v (%s)", err, *body)
	}
	if sent.Model != "m" || !sent.Stream || !sent.StreamOptions.IncludeUsage {
		t.Errorf("request = %s", *body)
	}
	if len(sent.Messages) != 2 || sent.Messages[0].Role != "system" || sent.Messages[1].Content != "Hello." {
		t.Errorf("messages = %+v", sent.Messages)
	}
	if sent.Temperature == nil || *sent.Temperature != 0 || sent.TopP != nil || sent.MaxTokens != 64 {
		t.Errorf("a knob the caller set is sent, zero included, and one it did not set is left out: %s", *body)
	}
	if sent.ResponseFormat.Type != "json_schema" || !sent.ResponseFormat.JSONSchema.Strict {
		t.Errorf("response_format = %+v", sent.ResponseFormat)
	}
	if got := string(sent.ResponseFormat.JSONSchema.Schema); got != schema {
		t.Errorf("the schema was rewritten on the way out:\n got %s\nwant %s", got, schema)
	}
}

func TestOpenAIChat_FreeTextAsksForNoFormat(t *testing.T) {
	srv, body := serveRaw(t, openAIDoneStream)
	if _, err := NewOpenAICompatible(srv.URL, "", srv.Client()).Chat(context.Background(), ChatRequest{Model: "m"}, discardEmit); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(*body, &sent); err != nil {
		t.Fatalf("request body: %v (%s)", err, *body)
	}
	if _, present := sent["response_format"]; present {
		t.Errorf("a call with no schema must not ask for a format: %s", *body)
	}
}

// A server of a person's own may ask for a key. It goes out as a bearer and
// nowhere else; with no key, no header is sent.
func TestOpenAIChat_AKeyGoesOutAsABearer(t *testing.T) {
	for _, key := range []string{"", "a-local-server-key"} {
		var header string
		var path string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header, path = r.Header.Get("Authorization"), r.URL.Path
			_, _ = io.WriteString(w, openAIDoneStream)
		}))
		_, err := NewOpenAICompatible(srv.URL+"/v1", key, srv.Client()).Chat(context.Background(), ChatRequest{Model: "m"}, discardEmit)
		srv.Close()
		if err != nil {
			t.Fatalf("Chat: %v", err)
		}
		want := ""
		if key != "" {
			want = "Bearer " + key
		}
		if header != want || path != "/v1/chat/completions" {
			t.Errorf("key %q: Authorization = %q at %s, want %q at /v1/chat/completions", key, header, path, want)
		}
	}
}

// As for the other client: only a short piece of a failed reply's body
// reaches the error.
func TestOpenAIChat_AFailedReplyIsQuotedShort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"`+strings.Repeat("the prompt again ", 600)+`"}}`)
	}))
	defer srv.Close()
	_, err := NewOpenAICompatible(srv.URL, "", srv.Client()).Chat(context.Background(), ChatRequest{Model: "m"}, discardEmit)
	if err == nil || !strings.Contains(err.Error(), "/chat/completions returned 400") {
		t.Fatalf("error = %v, want the path and the status", err)
	}
	if len(err.Error()) > 400 {
		t.Errorf("the error holds %d bytes of the runtime's body", len(err.Error()))
	}
}

// A model that thinks sends its thinking apart from its answer. It is never
// passed on, and it counts as the runtime working.
func TestOpenAIChat_ThinkingIsNotPassedOnAndCountsAsProgress(t *testing.T) {
	stream := `data: {"model":"m","choices":[{"index":0,"delta":{"reasoning_content":"private thought"},"finish_reason":null}]}

data: {"model":"m","choices":[{"index":0,"delta":{"reasoning":"more of it"},"finish_reason":null}]}

data: {"model":"m","choices":[{"index":0,"delta":{"content":"the answer"},"finish_reason":"stop"}]}

data: [DONE]

`
	srv, _ := serveRaw(t, stream)
	signs := 0
	ctx := WithRuntimeProgress(context.Background(), func() { signs++ })
	var text strings.Builder
	if _, err := NewOpenAICompatible(srv.URL, "", srv.Client()).Chat(ctx, ChatRequest{Model: "m"}, func(s string) error {
		text.WriteString(s)
		return nil
	}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if text.String() != "the answer" {
		t.Errorf("passed on %q, want only the answer", text.String())
	}
	if signs != 2 {
		t.Errorf("%d signs of work, want one for each frame of thinking", signs)
	}
}

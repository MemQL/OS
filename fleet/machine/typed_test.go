package machine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestTypedFailures(t *testing.T) {
	f := standIns(t)
	j := job{Model: testModel, Messages: []message{{Role: "user", Text: "reply"}}, Schema: json.RawMessage(exampleSchema), Typed: true, MaxAnswerBytes: 3}
	if a := f.c.infer(t.Context(), j, &atomic.Int64{}); a.Failure != "truncated" {
		t.Fatal(a)
	}
	j.MaxAnswerBytes = 16384
	j.Schema = json.RawMessage(`{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}`)
	if a := f.c.infer(t.Context(), j, &atomic.Int64{}); a.Failure != "invalid_output" {
		t.Fatal(a)
	}
	f.overflow.Store(true)
	if a := f.c.infer(t.Context(), j, &atomic.Int64{}); a.Failure != "too_large" {
		t.Fatal(a)
	}
}

func TestTypedFailuresWhenSchemaIsInThePrompt(t *testing.T) {
	const good = `{"ready":"yes"}`
	for _, tc := range []struct {
		name, model, content, thinking, reason string
		max                                    int
		want                                   string
	}{
		{"oversize", testModel, good, "", "stop", 3, "truncated"},
		{"length", testModel, "{", "", "length", 100, "truncated"},
		{"malformed", testModel, "{", "", "stop", 100, "invalid_output"},
		{"wrong model", "another", good, "", "stop", 100, "model_failed"},
		{"wrong model and malformed", "another", "{", "", "stop", 100, "model_failed"},
		{"only thought", testModel, "", "thinking", "stop", 100, "model_failed"},
		{"cancelled", testModel, "{", "", "stop", 100, "model_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/ps" {
					fmt.Fprint(w, `{"models":[]}`)
					return
				}
				var request struct{ Format json.RawMessage }
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				if request.Format != nil {
					w.WriteHeader(http.StatusNotImplemented)
					return
				}
				if tc.name == "cancelled" {
					cancel()
				}
				fmt.Fprintf(w, `{"model":%q,"message":{"content":%q,"thinking":%q},"done":true,"done_reason":%q}`, tc.model, tc.content, tc.thinking, tc.reason)
			}))
			defer server.Close()
			c := &Client{runtime: server.URL, local: server.Client(), own: map[string]bool{}}
			j := job{Model: testModel, Messages: []message{{Role: "user", Text: "reply"}}, Schema: json.RawMessage(exampleSchema), Typed: true, MaxAnswerBytes: tc.max}
			if got := c.infer(ctx, j, &atomic.Int64{}); got.Failure != tc.want || got.JSON != nil {
				t.Fatalf("want %s, got %+v", tc.want, got)
			}
		})
	}
}

func TestOnlyTypedWorkerJobsAcceptNullableFields(t *testing.T) {
	f := standIns(t)
	j := job{Model: testModel, Messages: []message{{Role: "user", Text: "reply"}}, MaxAnswerBytes: 16384,
		Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["ready"],"properties":{"ready":{"type":["string","null"]}}}`)}
	if a := f.c.infer(t.Context(), j, &atomic.Int64{}); a.Failure != "model_failed" || a.JSON != nil {
		t.Fatal("legacy job accepted a nullable schema", a)
	}
	j.Typed = true
	if a := f.c.infer(t.Context(), j, &atomic.Int64{}); a.Failure != "" || string(a.JSON) != `{"ready":"yes"}` {
		t.Fatal("typed job failed", a)
	}
}

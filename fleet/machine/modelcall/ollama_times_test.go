package modelcall

import (
	"context"
	"testing"
	"time"
)

// The runtime times its own work: how long it took to load the model, to read
// the prompt and to write the answer. A clock around the call cannot tell
// those apart, and a measurement needs them apart: loading is paid once, and
// the other two with every call.

const ollamaTimedStream = `{"model":"small-model","message":{"role":"assistant","content":"{\"order\":[\"a\"]}"},"done":false}
{"model":"small-model","message":{"role":"assistant","content":""},"done":true,"done_reason":"stop","total_duration":1567000000,"load_duration":3200000,"prompt_eval_count":110,"prompt_eval_cached_count":64,"prompt_eval_duration":692000000,"eval_count":27,"eval_duration":811000000}
`

func TestOllamaChat_TheRuntimesOwnTimesArePassedOn(t *testing.T) {
	srv, _ := serveRaw(t, ollamaTimedStream)
	res, err := NewOllama(srv.URL, srv.Client()).Chat(context.Background(), ChatRequest{Model: "small-model"}, discardEmit)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	want := Times{
		Total:  1567 * time.Millisecond,
		Load:   3200 * time.Microsecond,
		Prompt: 692 * time.Millisecond,
		Output: 811 * time.Millisecond,
	}
	if res.Times != want {
		t.Errorf("times = %+v, want %+v", res.Times, want)
	}
	if res.Usage.CachedInputTokens != 64 {
		t.Errorf("cached input tokens = %d, want the runtime's 64", res.Usage.CachedInputTokens)
	}
}

// A runtime that gives no time is not given one: a time worked out here would
// be the clock's, and would read as the runtime's.
func TestOllamaChat_ATimeTheRuntimeDidNotGiveStaysZero(t *testing.T) {
	srv, _ := serveRaw(t, ollamaTextStream)
	res, err := NewOllama(srv.URL, srv.Client()).Chat(context.Background(), ChatRequest{Model: "small-model"}, discardEmit)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if res.Times != (Times{}) {
		t.Errorf("times = %+v, want none", res.Times)
	}
	if res.Usage.CachedInputTokens != 0 {
		t.Errorf("cached input tokens = %d, want none", res.Usage.CachedInputTokens)
	}
}

// Whoever reads a result can tell which way the schema was kept: by the
// runner while it wrote, or by a check here afterwards. The two cost
// differently, and only the first stops a wrong answer before it is written.
func TestOllamaChat_ACallThatPutTheSchemaInThePromptSaysSo(t *testing.T) {
	runner := &noFormatRunner{answer: `{"reply":"looks right"}`}
	srv := runner.serve(t)
	res, err := NewOllama(srv.URL, srv.Client()).Chat(context.Background(),
		ChatRequest{Model: "large-model", Schema: []byte(reviewSchema)}, discardEmit)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if !res.SchemaInPrompt {
		t.Error("the runner refused the schema and the result does not say the schema went into the prompt")
	}
}

func TestOllamaChat_ACallTheRunnerHeldToItsSchemaDoesNotSaySo(t *testing.T) {
	srv, _ := serveRaw(t, ollamaTimedStream)
	res, err := NewOllama(srv.URL, srv.Client()).Chat(context.Background(),
		ChatRequest{Model: "small-model", Schema: []byte(`{"type":"object"}`)}, discardEmit)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if res.SchemaInPrompt {
		t.Error("the runner took the schema and the result says it went into the prompt")
	}
}

// A call that fails after the schema went into the prompt still says so: the
// failure is then the check's, and whoever counts failures needs to know.
func TestOllamaChat_AFailedAnswerStillSaysTheSchemaWasInThePrompt(t *testing.T) {
	runner := &noFormatRunner{answer: `not json at all`}
	srv := runner.serve(t)
	res, err := NewOllama(srv.URL, srv.Client()).Chat(context.Background(),
		ChatRequest{Model: "large-model", Schema: []byte(reviewSchema)}, discardEmit)
	if err == nil {
		t.Fatal("an answer that does not fit the schema passed")
	}
	if !res.SchemaInPrompt {
		t.Error("the failed result does not say the schema went into the prompt")
	}
}

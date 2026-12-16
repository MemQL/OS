// Package modelcall talks to a model runtime on a person's own machine: the
// runtime's own API, or the chat API that OpenAI-compatible servers share. A
// call is text messages in and text out, with an optional JSON Schema the
// answer must fit.
//
// Three rules hold for both clients. Each fails in silence when it is broken.
//
//   - What the runtime reported is passed on as it was. Token counts are never
//     worked out from the length of the text, and a count the runtime did not
//     give stays unknown. So does the model: the one that answered is reported,
//     which is not always the one asked for.
//
//   - With a schema, the answer fits the schema or the call fails. Prose is
//     never passed on in its place: the caller would fail to read it somewhere
//     else, with nothing pointing back here.
//
//   - A reply that ends without the runtime's last frame is a failure, never a
//     short answer.
//
// The package imports nothing of the engine or of the rest of this
// repository.
package modelcall

import (
	"context"
	"time"
)

// Why an answer ended.
const (
	FinishStop   = "stop"   // the model finished
	FinishLength = "length" // the answer reached the length it was allowed
)

// The limits a call gets when it states none.
const (
	DefaultTimeout     = 10 * time.Minute // the longest a call may take
	DefaultIdleTimeout = 90 * time.Second // the longest a runtime may stay silent once it has begun to answer
	DefaultKeepalive   = 20 * time.Second // how often a running call says it is alive
)

// Message is one turn handed to the model. Role is system, user or assistant.
type Message struct {
	Role    string
	Content string
}

// Params are the settings of one call. Temperature, top-p and seed each have a
// Set beside them, because zero is a value a caller can ask for: temperature 0
// is what a call with a schema wants, and it is not the same as saying nothing.
type Params struct {
	Temperature     float64
	TemperatureSet  bool
	TopP            float64
	TopPSet         bool
	MaxOutputTokens int64
	// ContextTokens is the whole window the call needs, the answer included.
	ContextTokens int64
	Stop          []string
	Seed          int64
	SeedSet       bool
}

// ChatRequest is one call.
type ChatRequest struct {
	Model    string
	Messages []Message
	Params   Params
	// Schema is a JSON Schema the answer must fit. Nil means free text.
	Schema []byte
}

// Usage is what the runtime reported. Known tells "it said zero" from "it said
// nothing".
type Usage struct {
	InputTokens  int64
	OutputTokens int64
	Known        bool
	// CachedInputTokens is how many of the input tokens the runtime says it
	// did not have to read again, because an earlier call began the same way.
	CachedInputTokens int64
	// Model is the model that answered.
	Model string
}

// Times are the runtime's own measures of a call. One it did not give is
// zero: none is ever worked out here from a clock.
type Times struct {
	Total  time.Duration // the whole call, as the runtime saw it
	Load   time.Duration // loading the model, when it was not loaded
	Prompt time.Duration // reading the input
	Output time.Duration // writing the answer
}

// Result is what is known about a call, also when it failed.
type Result struct {
	// RuntimeCompleted means the runtime's last frame was seen. A cancelled
	// call, a reply that ended early and a reason to stop without that frame
	// do not count. The answer can still fail a check afterwards.
	RuntimeCompleted bool
	FinishReason     string
	Usage            Usage
	Times            Times
	// SchemaInPrompt means the runner would not hold the model to the
	// schema, so the schema went into the prompt and the answer was checked
	// here once it was whole.
	SchemaInPrompt bool
}

// Emit receives one piece of the answer. Returning an error stops the call:
// nobody is left to read the rest.
type Emit func(content string) error

// Client is one kind of runtime. A client keeps nothing between calls.
type Client interface {
	Chat(ctx context.Context, req ChatRequest, emit Emit) (Result, error)
}

type runtimeProgressKey struct{}

// WithRuntimeProgress returns a context whose calls tell progress whenever the
// runtime shows work that is not passed on as text: hidden thinking, or an
// answer held back until it is checked. It carries the sign that the runtime
// is alive and never the text itself, so that whoever watches a call for
// silence can tell slow work from a stall.
func WithRuntimeProgress(ctx context.Context, progress func()) context.Context {
	return context.WithValue(ctx, runtimeProgressKey{}, progress)
}

func reportRuntimeProgress(ctx context.Context) {
	if progress, ok := ctx.Value(runtimeProgressKey{}).(func()); ok {
		progress()
	}
}

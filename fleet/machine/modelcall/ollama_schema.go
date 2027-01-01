package modelcall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v5"
)

// A call with a schema, on a runner that cannot hold the model to it.
//
// The schema still decides; only the way it is asked for changes. The call is
// made once more with the schema in the system prompt and without `format`.
// The whole answer is held back, and it is passed on only when one JSON value
// in it fits the schema. Anything else fails the call, as the refusal would
// have.

// ErrSchemaMismatch identifies an answer that failed schema validation.
// Runtime errors and failures delivering a validated answer are separate.
var ErrSchemaMismatch = errors.New("ollama: this runner does not implement structured output, and the model's answer does not match the requested schema")

// ollamaSchemaRefused reports the runtime refusing the schema itself, before
// it writes anything, in either of the two ways it does:
//
//   - 501: the runner does not take `format` at all.
//   - 400 naming the grammar: the runner takes `format` and could not turn
//     this schema into a grammar to sample by.
//
// Both come before the first token, so asking once more cannot repeat any
// work. Any other 400, such as a model that cannot chat, would fail the same
// way without `format`, and is passed on as it was.
func ollamaSchemaRefused(err error) bool {
	var status *ollamaStatusError
	if !errors.As(err, &status) {
		return false
	}
	switch status.status {
	case http.StatusNotImplemented:
		return true
	case http.StatusBadRequest:
		return strings.Contains(strings.ToLower(status.detail), "grammar")
	}
	return false
}

// schemaInstruction is how the schema reaches a model whose runner cannot
// hold it to one.
const schemaInstruction = "Answer with one JSON value that validates against the JSON Schema below. " +
	"Write only the JSON: no prose, no code fences, nothing before or after it.\n\nJSON Schema:\n"

func (c *ollamaClient) chatSchemaInPrompt(ctx context.Context, req ChatRequest, emit Emit) (Result, error) {
	schema, err := compileResponseSchema(req.Schema)
	if err != nil {
		return Result{}, fmt.Errorf("ollama: this runner does not implement structured output, and the response schema cannot be checked here: %w", err)
	}
	resp, err := c.post(ctx, "/api/chat", c.chatBody(withSchemaInstruction(req), false))
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	var answer strings.Builder
	out, err := c.readChat(ctx, req, resp, func(delta string) error {
		answer.WriteString(delta)
		// Held back, and still the runtime working.
		reportRuntimeProgress(ctx)
		return nil
	})
	out.SchemaInPrompt = true
	if err != nil {
		return out, err
	}
	value, ok := schemaAnswer(answer.String(), schema)
	if !ok {
		return out, ErrSchemaMismatch
	}
	if err := emit(value); err != nil {
		return out, err
	}
	return out, nil
}

// withSchemaInstruction puts the schema in the system prompt: at the end of
// the first system message, or in a new one ahead of the turns. A model reads
// its system message from the start of the conversation, so a second one
// later on is not one every model is shown. The caller's messages are not
// changed.
func withSchemaInstruction(req ChatRequest) ChatRequest {
	instruction := schemaInstruction + string(req.Schema)
	messages := make([]Message, 0, len(req.Messages)+1)
	if len(req.Messages) > 0 && req.Messages[0].Role == "system" {
		first := req.Messages[0]
		first.Content = strings.TrimSpace(first.Content) + "\n\n" + instruction
		messages = append(messages, first)
		messages = append(messages, req.Messages[1:]...)
	} else {
		messages = append(messages, Message{Role: "system", Content: instruction})
		messages = append(messages, req.Messages...)
	}
	req.Messages = messages
	return req
}

// compileResponseSchema compiles the call's schema for checking answers.
func compileResponseSchema(raw []byte) (*jsonschema.Schema, error) {
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("response.json", bytes.NewReader(raw)); err != nil {
		return nil, err
	}
	return compiler.Compile("response.json")
}

// schemaAnswer finds the one JSON value a model was asked for in its answer,
// and returns it when it fits the schema: the whole answer, the inside of a
// code fence, or the span from the first opening brace or bracket to the last
// closing one. Nothing else of the answer is ever passed on.
func schemaAnswer(answer string, schema *jsonschema.Schema) (string, bool) {
	for _, candidate := range jsonCandidates(answer) {
		value, ok := oneJSONValue(candidate)
		if !ok {
			continue
		}
		if schema.Validate(value) == nil {
			return candidate, true
		}
	}
	return "", false
}

func jsonCandidates(answer string) []string {
	text := strings.TrimSpace(answer)
	out := []string{text}
	if fenced, ok := insideFence(text); ok {
		out = append(out, fenced)
	}
	for _, pair := range [][2]string{{"{", "}"}, {"[", "]"}} {
		start, end := strings.Index(text, pair[0]), strings.LastIndex(text, pair[1])
		if start >= 0 && end > start {
			out = append(out, text[start:end+1])
		}
	}
	return out
}

// insideFence is the body of a ``` fence, with or without a language after
// the opening marks.
func insideFence(text string) (string, bool) {
	start := strings.Index(text, "```")
	if start < 0 {
		return "", false
	}
	rest := text[start+3:]
	newline := strings.IndexByte(rest, '\n')
	if newline < 0 {
		return "", false
	}
	rest = rest[newline+1:]
	end := strings.Index(rest, "```")
	if end < 0 {
		return "", false
	}
	return strings.TrimSpace(rest[:end]), true
}

// oneJSONValue decodes exactly one JSON value, its numbers kept exact.
func oneJSONValue(text string) (any, bool) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return nil, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return value, true
}

package modelcall

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// The client for the chat API that OpenAI-compatible servers share, the
// runtimes a person may run in place of the first one. A chat reply is
// server-sent events from /chat/completions.

type openAIClient struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

// NewOpenAICompatible returns the client for a server at baseURL, such as
// http://127.0.0.1:1234/v1. apiKey is sent as a bearer when it is not empty.
// A nil httpClient means one with no timeout of its own: the call's context
// is the only deadline.
func NewOpenAICompatible(baseURL, apiKey string, httpClient *http.Client) Client {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &openAIClient{baseURL: strings.TrimRight(baseURL, "/"), apiKey: apiKey, http: httpClient}
}

type openAIChatChunk struct {
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			Reasoning        string `json:"reasoning"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
}

func (c *openAIClient) Chat(ctx context.Context, req ChatRequest, emit Emit) (Result, error) {
	body := map[string]any{
		"model":    req.Model,
		"messages": openAIMessages(req.Messages),
		"stream":   true,
		// A stream carries no counts unless they are asked for. A server
		// that does not know the option ignores it.
		"stream_options": map[string]any{"include_usage": true},
	}
	applyOpenAIParams(body, req.Params)
	if len(req.Schema) > 0 {
		body["response_format"] = map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name": "response",
				// Sent as written, never decoded and written again.
				"schema": json.RawMessage(req.Schema),
				"strict": true,
			},
		}
	}

	resp, err := c.post(ctx, "/chat/completions", body)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()

	out := Result{FinishReason: FinishStop}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	sawTerminator := false
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 || !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		payload := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if string(payload) == "[DONE]" {
			out.RuntimeCompleted = true
			sawTerminator = true
			break
		}
		var chunk openAIChatChunk
		if err := json.Unmarshal(payload, &chunk); err != nil {
			continue
		}
		if chunk.Model != "" {
			out.Usage.Model = chunk.Model
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Reasoning != "" || choice.Delta.ReasoningContent != "" {
				reportRuntimeProgress(ctx)
			}
			if choice.Delta.Content != "" {
				if err := emit(choice.Delta.Content); err != nil {
					return out, err
				}
			}
			if choice.FinishReason != "" {
				out.FinishReason = openAIFinishReason(choice.FinishReason)
			}
		}
		// The counts come on a frame of their own when they were asked for
		// and the server gives them. Absent, they stay absent.
		if chunk.Usage != nil {
			out.Usage.InputTokens = chunk.Usage.PromptTokens
			out.Usage.OutputTokens = chunk.Usage.CompletionTokens
			out.Usage.Known = true
		}
	}
	if err := scanner.Err(); err != nil {
		return out, err
	}
	if !sawTerminator {
		return out, fmt.Errorf("openai-compatible: stream ended without [DONE]")
	}
	return out, nil
}

func (c *openAIClient) post(ctx context.Context, path string, body any) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		detail := readErrorBody(resp)
		resp.Body.Close()
		return nil, fmt.Errorf("openai-compatible: %s returned %d%s", path, resp.StatusCode, detail)
	}
	return resp, nil
}

func openAIMessages(in []Message) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, m := range in {
		out = append(out, map[string]any{"role": m.Role, "content": m.Content})
	}
	return out
}

// applyOpenAIParams names the caller's settings as this API names them. A
// setting the caller did not make is left out.
func applyOpenAIParams(body map[string]any, p Params) {
	if p.TemperatureSet {
		body["temperature"] = p.Temperature
	}
	if p.TopPSet {
		body["top_p"] = p.TopP
	}
	if p.MaxOutputTokens > 0 {
		body["max_tokens"] = p.MaxOutputTokens
	}
	if len(p.Stop) > 0 {
		body["stop"] = p.Stop
	}
	if p.SeedSet {
		body["seed"] = p.Seed
	}
}

// openAIFinishReason maps this API's reason onto the two this package knows.
// A reason it does not know is a stop: the answer did finish.
func openAIFinishReason(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length":
		return FinishLength
	default:
		return FinishStop
	}
}

// readErrorBody returns a short piece of a failed reply's body for the error.
// It is the only place a runtime's body reaches an error or a log, and it is
// cut short: a runtime can repeat the prompt in a failure, and a prompt is a
// person's data.
func readErrorBody(resp *http.Response) string {
	const maxErrorBody = 256
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	return ": " + strings.TrimSpace(string(raw))
}

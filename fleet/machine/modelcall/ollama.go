package modelcall

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"
)

// The client for Ollama's own API. A chat reply is JSON frames, one a line,
// from /api/chat.

type ollamaClient struct {
	baseURL string
	http    *http.Client
}

// NewOllama returns the client for an Ollama runtime at baseURL, such as
// http://127.0.0.1:11434. A nil httpClient means one with no timeout of its
// own: the call's context is the only deadline.
func NewOllama(baseURL string, httpClient *http.Client) Client {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &ollamaClient{baseURL: strings.TrimRight(baseURL, "/"), http: httpClient}
}

// ollamaChatChunk is one frame of /api/chat. The same shape carries a piece of
// the answer and, on the last frame, the outcome and the counts.
type ollamaChatChunk struct {
	Error   string `json:"error"`
	Model   string `json:"model"`
	Message struct {
		Content  string `json:"content"`
		Thinking string `json:"thinking"`
	} `json:"message"`
	Done            bool   `json:"done"`
	DoneReason      string `json:"done_reason"`
	PromptEvalCount int64  `json:"prompt_eval_count"`
	EvalCount       int64  `json:"eval_count"`
	// The runtime's own times, in nanoseconds, and how much of the input it
	// had already read for an earlier call.
	PromptEvalCachedCount int64 `json:"prompt_eval_cached_count"`
	TotalDuration         int64 `json:"total_duration"`
	LoadDuration          int64 `json:"load_duration"`
	PromptEvalDuration    int64 `json:"prompt_eval_duration"`
	EvalDuration          int64 `json:"eval_duration"`
}

func (c *ollamaClient) Chat(ctx context.Context, req ChatRequest, emit Emit) (Result, error) {
	resp, err := c.post(ctx, "/api/chat", c.chatBody(req, true))
	if err != nil {
		// A runner that cannot hold the model to this schema says so before
		// it writes anything. The schema then goes into the prompt, and the
		// answer is checked against it here.
		if len(req.Schema) > 0 && ollamaSchemaRefused(err) {
			return c.chatSchemaInPrompt(ctx, req, emit)
		}
		return Result{}, err
	}
	defer resp.Body.Close()
	return c.readChat(ctx, req, resp, emit)
}

// chatBody is the request to /api/chat. withFormat sends the schema as
// `format`; without it the caller has put the schema in the prompt.
func (c *ollamaClient) chatBody(req ChatRequest, withFormat bool) map[string]any {
	body := map[string]any{
		"model":    req.Model,
		"messages": ollamaMessages(req.Messages),
		"stream":   true,
		// Only the runtime counts tokens. A prompt it cannot fit is refused,
		// never cut at its start or shifted away while the answer is written.
		"truncate": false,
		"shift":    false,
	}
	if opts := ollamaChatOptions(req.Params, c.baseURL, runtime.GOOS); len(opts) > 0 {
		body["options"] = opts
	}
	if len(req.Schema) > 0 && withFormat {
		// The runtime takes the schema itself as `format`. It is sent as
		// written, never decoded and written again: that would sort the
		// keys and rewrite the numbers of a schema the caller wrote.
		body["format"] = json.RawMessage(req.Schema)
	}
	if !ollamaThink(req) {
		body["think"] = false
	}
	return body
}

// readChat reads the frames of a reply and passes on the answer's text.
func (c *ollamaClient) readChat(ctx context.Context, req ChatRequest, resp *http.Response, emit Emit) (Result, error) {
	out := Result{FinishReason: FinishStop}
	answered, thought := false, 0
	scanner := bufio.NewScanner(resp.Body)
	// One piece is small, but a whole answer can arrive on one line. 4 MB is
	// far past any answer and still a bound.
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var chunk ollamaChatChunk
		if err := json.Unmarshal(line, &chunk); err != nil {
			return out, fmt.Errorf("ollama: invalid stream frame: %w", err)
		}
		// Recorded before anything below can fail: the runtime has stopped,
		// whatever becomes of the answer.
		out.RuntimeCompleted = chunk.Done
		if chunk.Error != "" {
			// The runtime can fail after it answered 200. Its own words are
			// kept.
			return out, fmt.Errorf("ollama: %s", chunk.Error)
		}
		if chunk.Message.Thinking != "" {
			reportRuntimeProgress(ctx)
		}
		thought += len(chunk.Message.Thinking)
		if chunk.Message.Content != "" {
			answered = true
			if err := emit(chunk.Message.Content); err != nil {
				return out, err
			}
		}
		if chunk.Done {
			out.FinishReason = ollamaFinishReason(chunk.DoneReason)
			out.Usage = Usage{
				InputTokens:       chunk.PromptEvalCount,
				OutputTokens:      chunk.EvalCount,
				Known:             chunk.PromptEvalCount > 0 || chunk.EvalCount > 0,
				CachedInputTokens: chunk.PromptEvalCachedCount,
				Model:             chunk.Model,
			}
			out.Times = Times{
				Total:  time.Duration(chunk.TotalDuration),
				Load:   time.Duration(chunk.LoadDuration),
				Prompt: time.Duration(chunk.PromptEvalDuration),
				Output: time.Duration(chunk.EvalDuration),
			}
			if len(req.Schema) > 0 && !answered && thought > 0 {
				// The whole length went on thinking. That is a failure of the
				// model, not an empty answer for the caller to fail to read.
				return out, fmt.Errorf("ollama: the model spent its output on thinking (%d characters) and gave no answer", thought)
			}
			return out, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return out, err
	}
	// The reply ended without its last frame: the runtime was stopped while
	// it wrote. Said as it is, so a cut answer is not blamed on the model.
	return out, fmt.Errorf("ollama: stream ended without a completion frame")
}

// ollamaThink reports whether a call leaves the model's thinking as the model
// has it. A call with a schema turns it off: the answer is read from the
// content alone, and thinking is hidden and counts against the answer's
// length. Turning it off is accepted by models that cannot think.
func ollamaThink(req ChatRequest) bool {
	return len(req.Schema) == 0
}

func (c *ollamaClient) post(ctx context.Context, path string, body any) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		detail := readErrorBody(resp)
		resp.Body.Close()
		return nil, &ollamaStatusError{path: path, status: resp.StatusCode, detail: detail}
	}
	return resp, nil
}

// ollamaStatusError is an answer from the runtime that is not a success. It
// keeps the status, so a refusal that has a way round can be told from one
// that has none.
type ollamaStatusError struct {
	path   string
	status int
	detail string
}

func (e *ollamaStatusError) Error() string {
	return fmt.Sprintf("ollama: %s returned %d%s", e.path, e.status, e.detail)
}

func ollamaMessages(in []Message) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, m := range in {
		out = append(out, map[string]any{"role": m.Role, "content": m.Content})
	}
	return out
}

// ollamaChatOptions adds the decoding policy to the caller's settings: a
// runtime on this same Mac decodes without a draft. It changes neither the
// model nor anything the caller set.
func ollamaChatOptions(p Params, baseURL, hostOS string) map[string]any {
	out := ollamaOptions(p)
	if hostOS == "darwin" && localRuntime(baseURL) {
		out["draft_num_predict"] = 0
	}
	return out
}

// ollamaOptions names the caller's settings as the runtime names them. A
// setting the caller did not make is left out.
func ollamaOptions(p Params) map[string]any {
	out := map[string]any{}
	if p.TemperatureSet {
		out["temperature"] = p.Temperature
	}
	if p.TopPSet {
		out["top_p"] = p.TopP
	}
	if p.ContextTokens > 0 {
		out["num_ctx"] = p.ContextTokens
	}
	if p.MaxOutputTokens > 0 {
		out["num_predict"] = p.MaxOutputTokens
	}
	if len(p.Stop) > 0 {
		out["stop"] = p.Stop
	}
	if p.SeedSet {
		out["seed"] = p.Seed
	}
	return out
}

// ollamaFinishReason maps the runtime's reason onto the two this package
// knows. A reason it does not know is a stop: the answer did finish, and a new
// spelling must not fail calls that succeeded.
func ollamaFinishReason(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length":
		return FinishLength
	default:
		return FinishStop
	}
}

// localRuntime reports whether the address is on this machine.
func localRuntime(base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

package assistantdoor

// outgoing.go: what leaves the door. The library writes error answers of its
// own, in its own words, which hold causes, the node's addresses and what was
// sent. So the door takes the library's answer into memory and, where it is an
// error, writes it again in fixed words: one sentence for each HTTP status and
// each JSON-RPC code. The codes stay, because clients act on them.
//
// The library's words go to the log no more than to the caller, and nothing
// read from the wire is written there as text. What the log gets is the HTTP
// status, the JSON-RPC code and a kind of the door's own.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"mime"
	"net"
	"net/http"
	"strconv"

	"github.com/MemQL/OS/interface/response"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// held is an answer kept in memory until the door has read it.
type held struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (h *held) Header() http.Header { return h.header }

func (h *held) WriteHeader(status int) {
	if h.status == 0 {
		h.status = status
	}
}

func (h *held) Write(p []byte) (int, error) {
	h.WriteHeader(http.StatusOK)
	return h.body.Write(p)
}

// statusWords is what an error answer that is not in the protocol says. Any
// other status of the sender's mistake says refusedWords.
var statusWords = map[int]string{
	http.StatusBadRequest:            "The request is not one this door can answer.",
	http.StatusNotFound:              "There is nothing here by that name.",
	http.StatusMethodNotAllowed:      "This method is not allowed here.",
	http.StatusRequestEntityTooLarge: "The request is too large.",
	http.StatusUnsupportedMediaType:  "The content type must be application/json.",
}

const (
	refusedWords    = "The request was refused."
	oneMessageWords = "Send one message in each request."
)

// The kinds of a sender's mistake, for the log.
const (
	kindProtocol = "protocol error"
	kindHTTP     = "refused before the protocol"
	kindStream   = "stream asked for"
	kindTooLarge = "request too large"
	kindImproper = "body broken off or not proper"
	kindMany     = "more than one message"
)

// errLibrary is the cause on the log when the failure is the library's own.
var errLibrary = errors.New("the library failed to answer")

// codeWords is what each JSON-RPC code of the sender's mistakes says. Any
// other code is the node's own trouble.
var codeWords = map[int64]string{
	// The library gives no code to an initialize it cannot read.
	0:                          "The request is not a valid one.",
	jsonrpc.CodeParseError:     "The request is not valid JSON.",
	jsonrpc.CodeInvalidRequest: "The request is not a valid one.",
	jsonrpc.CodeMethodNotFound: "There is no such method here.",
	jsonrpc.CodeInvalidParams:  "Some of the parameters are missing or wrong.",
	mcp.CodeHeaderMismatch:     "The headers and the request do not agree.",
	mcp.CodeMissingRequiredClientCapabilities: "The request needs something the client did not say it can do.",
	mcp.CodeUnsupportedProtocolVersion:        "That protocol version is not supported.",
}

// send writes the answer the library made, in fixed words where it is an
// error. A mistake of the sender's gets one line on the log, without what was
// sent. The node's own trouble gets a reference.
func (d *door) send(ctx context.Context, w http.ResponseWriter, out *held) {
	status := out.status
	if status == 0 {
		status = http.StatusOK
	}
	body := out.body.Bytes()
	media, _, _ := mime.ParseMediaType(out.header.Get("Content-Type"))
	if media == "text/event-stream" {
		// The library streams only to a client that asks to listen for
		// changes, and the door tells of none.
		status, body, media = http.StatusNotFound, noStream(body), "application/json"
		d.note(status, kindStream, "code", jsonrpc.CodeMethodNotFound)
		out.header.Del("Connection")
		out.header.Del("X-Accel-Buffering")
	} else if rewritten, ok := d.rewrite(ctx, status, body); ok {
		body = rewritten
	} else if status >= http.StatusInternalServerError {
		body, _ = d.trouble(ctx, errLibrary, "status", status).MarshalJSON()
		media = "application/json"
	} else if status >= http.StatusBadRequest {
		words, known := statusWords[status]
		if !known {
			words = refusedWords
		}
		maps.Copy(w.Header(), out.header)
		d.turnAway(w, status, kindHTTP, words)
		return
	}
	maps.Copy(w.Header(), out.header)
	write(w, status, media, body)
}

// note writes the one line a sender's mistake gets.
func (d *door) note(status int, kind string, more ...any) {
	d.logger.Info("the door for assistants refused a request", append([]any{"status", status, "kind", kind}, more...)...)
}

// turnAway refuses a request outside the protocol, in plain words.
func (d *door) turnAway(w http.ResponseWriter, status int, kind, words string) {
	d.note(status, kind)
	write(w, status, "text/plain; charset=utf-8", []byte(words+"\n"))
}

// write writes an answer. media is set only on an error: what the library said
// of its own answer stands otherwise.
func write(w http.ResponseWriter, status int, media string, body []byte) {
	if status >= http.StatusBadRequest {
		w.Header().Set("Content-Type", media)
	}
	if len(body) > 0 {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// rewrite gives a protocol answer that is an error in fixed words. ok is false
// when body is no such answer.
func (d *door) rewrite(ctx context.Context, status int, body []byte) (rewritten []byte, ok bool) {
	var message map[string]json.RawMessage
	if json.Unmarshal(body, &message) != nil || message["error"] == nil {
		return nil, false
	}
	var failed jsonrpc.Error
	_ = json.Unmarshal(message["error"], &failed)
	if words, known := codeWords[failed.Code]; known {
		d.note(status, kindProtocol, "code", failed.Code)
		failed.Message, failed.Data = words, onlySupported(failed.Code, failed.Data)
	} else {
		failed.Message, failed.Data = d.referenced(ctx, status, failed.Code)
	}
	message["error"], _ = json.Marshal(failed)
	rewritten, _ = json.Marshal(message)
	return rewritten, true
}

// onlySupported keeps of an error's data the one thing a client needs from it:
// the protocol versions to choose among, when its own was not one.
func onlySupported(code int64, data json.RawMessage) json.RawMessage {
	var versions mcp.UnsupportedProtocolVersionData
	if code != mcp.CodeUnsupportedProtocolVersion || json.Unmarshal(data, &versions) != nil {
		return nil
	}
	kept, _ := json.Marshal(struct {
		Supported []string `json:"supported"`
	}{versions.Supported})
	return kept
}

// trouble is the answer to a failure that is the node's own: the public
// message and a reference, with the cause on the log under it. cause is text
// made here, never read from the wire or taken from the library.
func (d *door) trouble(ctx context.Context, cause error, more ...any) response.Reply {
	return response.Call(ctx, d.logger, func(ctx context.Context) (any, error) {
		response.Logger(ctx).ErrorContext(ctx, "the door for assistants could not answer", append([]any{"cause", cause}, more...)...)
		return nil, cause
	})
}

// referenced is the message and data of a protocol error of the node's own.
func (d *door) referenced(ctx context.Context, status int, code int64) (string, json.RawMessage) {
	var said struct {
		Error struct {
			Message string `json:"message"`
			ID      string `json:"error_id"`
		} `json:"error"`
	}
	text, _ := d.trouble(ctx, errLibrary, "status", status, "code", code).MarshalJSON()
	_ = json.Unmarshal(text, &said)
	data, _ := json.Marshal(map[string]string{"error_id": said.Error.ID})
	return said.Error.Message, data
}

// noStream is the answer to a request the library would have streamed to: the
// method is not there, under the request's own id.
func noStream(events []byte) []byte {
	var id json.RawMessage
	for line := range bytes.Lines(events) {
		data, is := bytes.CutPrefix(line, []byte("data: "))
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if is && json.Unmarshal(data, &message) == nil && message.ID != nil && message.Method == "" {
			id = message.ID
		}
	}
	body, _ := json.Marshal(struct {
		Version string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   jsonrpc.Error   `json:"error"`
	}{"2.0", id, jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: codeWords[jsonrpc.CodeMethodNotFound]}})
	return body
}

// unread answers a request whose body the door could not take in. A timeout
// and a broken connection that show as such are the node's to report, and
// their words are made here. Everything else is one kind, whose words are not
// read: a body the sender wrote badly, whose description quotes it, and a
// connection that broke off in a way that does not show as either, as one over
// HTTP/2 does.
func (d *door) unread(ctx context.Context, w http.ResponseWriter, err error) {
	var large *http.MaxBytesError
	var network net.Error
	var cause error
	switch {
	case errors.As(err, &large):
		d.turnAway(w, http.StatusRequestEntityTooLarge, kindTooLarge, statusWords[http.StatusRequestEntityTooLarge])
		return
	case errors.As(err, &network):
		cause = network
	case errors.Is(err, io.ErrUnexpectedEOF):
		cause = io.ErrUnexpectedEOF
	default:
		d.turnAway(w, http.StatusBadRequest, kindImproper, statusWords[http.StatusBadRequest])
		return
	}
	text, _ := d.trouble(ctx, cause).MarshalJSON()
	write(w, http.StatusBadRequest, "application/json", text)
}

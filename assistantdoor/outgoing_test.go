package assistantdoor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// metaRequest is a request of the protocol that keeps no session, which says
// its version in its parameters. extra is more of them.
func metaRequest(method, version, extra string) string {
	return `{"jsonrpc":"2.0","id":9,"method":"` + method + `","params":{` + extra +
		`"_meta":{"io.modelcontextprotocol/protocolVersion":"` + version + `",` +
		`"io.modelcontextprotocol/clientInfo":{"name":"Helper","version":"1"},` +
		`"io.modelcontextprotocol/clientCapabilities":{}}}}`
}

// logged is what the door wrote on its log.
type logged struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *logged) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *logged) take() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.text.Reset()
	return l.text.String()
}

// secret stands for whatever a caller sends.
const secret = "hush-7f3a"

var reference = regexp.MustCompile(`ERR-[0-9a-f]{32}`)

func TestEveryErrorLeavesInFixedWords(t *testing.T) {
	log := &logged{}
	d := testDoor(&fakeRunner{})
	d.logger = slog.New(slog.NewTextHandler(log, nil))
	srv := serveDoor(t, d)
	old := map[string]string{"Mcp-Protocol-Version": "2025-06-18"}
	current := func(method string) map[string]string {
		return map[string]string{"Mcp-Protocol-Version": "2026-07-28", "Mcp-Method": method}
	}
	rpc := func(id, code int, message string) string {
		return fmt.Sprintf(`{"error":{"code":%d,"message":%q},"id":%d,"jsonrpc":"2.0"}`, code, message, id)
	}
	call := func(params string) string {
		return `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":` + params + `}`
	}
	const (
		notValid   = "The request is not one this door can answer."
		noMethod   = "There is no such method here."
		parameters = "Some of the parameters are missing or wrong."
		headers    = "The headers and the request do not agree."
		// The library's code 0.
		notARequest = "The request is not a valid one."
	)
	for _, tc := range []struct {
		name, method, body string
		headers            map[string]string
		status             int
		want               string
	}{
		{"not JSON", http.MethodPost, "this is " + secret, old, 400, notValid},
		{"no body", http.MethodPost, "", old, 400, notValid},
		{"the wrong content type", http.MethodPost, listTools, map[string]string{"Content-Type": "text/" + secret}, 415, "The content type must be application/json."},
		{"the wrong accept", http.MethodPost, listTools, map[string]string{"Accept": secret}, 400, notValid},
		{"a protocol nobody speaks", http.MethodPost, listTools, map[string]string{"Mcp-Protocol-Version": "1999-01-01"}, 400, notValid},
		// A version that sorts after today's is read as a newer one.
		{"a version that is no version", http.MethodPost, listTools, map[string]string{"Mcp-Protocol-Version": secret}, 400, rpc(2, -32602, parameters)},
		{"a method that is not there", http.MethodPost, `{"jsonrpc":"2.0","id":4,"method":"` + secret + `"}`, old, 400, notValid},
		{"a method that is not there, today", http.MethodPost, metaRequest(secret, "2026-07-28", ""), current(secret), 404, rpc(9, -32601, noMethod)},
		{"parameters of the wrong kind", http.MethodPost, call(`{"name":5,"arguments":"` + strings.Repeat(secret, 100_000) + `"}`), old, 200, rpc(4, -32602, parameters)},
		{"a tool that is not there", http.MethodPost, call(`{"name":"` + secret + `"}`), old, 200, rpc(4, -32602, parameters)},
		{"a batch", http.MethodPost, "[" + call(`{"name":"`+secret+`"}`) + "," + listTools + "]", nil, 400, oneMessage},
		{"an initialize with parameters of the wrong kind", http.MethodPost, strings.Replace(initialize, `"capabilities":{}`, `"capabilities":["`+secret+`"]`, 1), nil, 200, rpc(1, 0, notARequest)},
		{"an initialize with null parameters", http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":null}`, nil, 200, rpc(1, 0, notARequest)},
		{"headers that disagree", http.MethodPost, metaRequest("tools/list", "2026-07-28", ""), current(secret), 400, rpc(9, -32020, headers)},
		{"no version header", http.MethodPost, metaRequest("tools/list", "2026-07-28", ""), nil, 400, rpc(9, -32020, headers)},
		{"a protocol newer than any", http.MethodPost, metaRequest("tools/list", "2099-01-01", ""), map[string]string{"Mcp-Protocol-Version": "2099-01-01", "Mcp-Method": "tools/list"}, 400,
			`{"error":{"code":-32022,"message":"That protocol version is not supported.","data":{"supported":["2026-07-28","2025-11-25","2025-06-18","2025-03-26","2024-11-05"]}},"id":9,"jsonrpc":"2.0"}`},
		{"a stream to listen on", http.MethodPost, metaRequest("subscriptions/listen", "2026-07-28", `"notifications":{"toolsListChanged":true},`), current("subscriptions/listen"), 404, rpc(9, -32601, noMethod)},
		{"a stream asked for badly", http.MethodPost, metaRequest("subscriptions/listen", "2026-07-28", ""), current("subscriptions/listen"), 400, rpc(9, -32602, parameters)},
		{"a get", http.MethodGet, "", old, 405, "This method is not allowed here."},
		{"a body too large", http.MethodPost, strings.Repeat("a", maxRequestBytes+1), old, 413, "The request is too large."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log.take()
			res, body := send(t, srv.URL, tc.method, tc.body, tc.headers)
			if res.StatusCode != tc.status {
				t.Fatalf("status %d, want %d: %s", res.StatusCode, tc.status, body)
			}
			if got := strings.TrimSpace(body); !sameAnswer(got, tc.want) {
				t.Errorf("answered %s\nwant %s", got, tc.want)
			}
			if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
				t.Errorf("a stream: %s", body)
			}
			said := log.take()
			if strings.Count(said, "\n") != 1 || !strings.Contains(said, "refused a request") {
				t.Errorf("want one line on the log, got %q", said)
			}
			if strings.Contains(said, secret) {
				t.Errorf("the log holds what was sent: %s", said)
			}
		})
	}
}

// sameAnswer compares two answers, as JSON where they are JSON.
func sameAnswer(got, want string) bool {
	var a, b any
	if json.Unmarshal([]byte(got), &a) != nil || json.Unmarshal([]byte(want), &b) != nil {
		return got == want
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// A body that stalls past the node's read limit is the node's trouble: the
// answer gives a reference, and the cause, which names addresses, is only on
// the log under it.
func TestABodyThatCannotBeReadIsAnsweredWithAReference(t *testing.T) {
	log := &logged{}
	d := testDoor(&fakeRunner{})
	d.logger = slog.New(slog.NewTextHandler(log, nil))
	srv := httptest.NewUnstartedServer(d.handler())
	srv.Config.ReadTimeout = 200 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST /mcp HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nContent-Length: 100\r\nConnection: close\r\n\r\n{", srv.Listener.Addr())
	answered, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	_, body, _ := strings.Cut(string(answered), "\r\n\r\n")
	id := reference.FindString(body)
	want := `{"error":{"message":"Something went wrong. Contact an administrator with this reference.","error_id":"` + id + `"}}`
	if !strings.HasPrefix(string(answered), "HTTP/1.1 400 ") || id == "" || body != want {
		t.Fatalf("answered %s", answered)
	}
	var cause bool
	for _, line := range strings.Split(log.take(), "\n") {
		cause = cause || strings.Contains(line, id) && strings.Contains(line, "i/o timeout")
	}
	if !cause {
		t.Error("the cause is not on the log under the reference")
	}
}

// What the library did not expect of itself is the node's own trouble. It has
// a reference, and the library's words go neither to the caller nor to the log.
func TestTheLibrarysOwnFailureHasAReference(t *testing.T) {
	for name, tc := range map[string]struct {
		library http.HandlerFunc
		logged  []string
	}{
		"in plain text": {
			func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "failed connection "+secret, http.StatusInternalServerError)
			},
			[]string{"status=500"},
		},
		"in the protocol": {
			func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"jsonrpc":"2.0","id":4,"error":{"code":-32603,"message":"`+secret+`","data":"`+secret+`"}}`)
			},
			[]string{"status=200", "code=-32603"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			log := &logged{}
			d := testDoor(&fakeRunner{})
			d.logger = slog.New(slog.NewTextHandler(log, nil))
			out := &held{header: http.Header{}}
			tc.library(out, nil)
			res := httptest.NewRecorder()
			d.send(t.Context(), res, out)
			body := res.Body.String()
			id := reference.FindString(body)
			said := log.take()
			if id == "" || !strings.Contains(body, "Something went wrong.") {
				t.Fatalf("answered %s", body)
			}
			if strings.Contains(body, secret) || strings.Contains(said, secret) {
				t.Errorf("the library's words went out: %s, log %s", body, said)
			}
			var line string
			for _, one := range strings.Split(said, "\n") {
				if strings.Contains(one, "cause=") {
					line = one
				}
			}
			for _, want := range append(tc.logged, id, `cause="the library failed to answer"`) {
				if !strings.Contains(line, want) {
					t.Errorf("want %s on the line with the cause, got %q", want, line)
				}
			}
		})
	}
}

// What one caller is told is for that caller's client alone to keep.
func TestAnswersAreTheCallersAlone(t *testing.T) {
	srv := serveDoor(t, testDoor(&fakeRunner{}))
	for _, method := range []string{"tools/list", "server/discover"} {
		res, body := send(t, srv.URL, http.MethodPost, metaRequest(method, "2026-07-28", ""),
			map[string]string{"Mcp-Protocol-Version": "2026-07-28", "Mcp-Method": method})
		if res.StatusCode != http.StatusOK || !strings.Contains(body, `"cacheScope":"private"`) {
			t.Errorf("%s: status %d: %s", method, res.StatusCode, body)
		}
	}
}

// raw sends a request byte for byte, closes its own side when hangUp says so,
// and returns everything that came back.
func raw(t *testing.T, srv *httptest.Server, request string, hangUp bool) string {
	t.Helper()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	if hangUp {
		if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
			t.Fatal(err)
		}
	}
	answered, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	return string(answered)
}

const rawHead = "POST /mcp HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\n" +
	"Accept: application/json, text/event-stream\r\nConnection: close\r\n"

// chunked is a request whose body comes in chunks, written out in rest.
func chunked(rest string) string {
	return rawHead + "Transfer-Encoding: chunked\r\n\r\n" + rest
}

func TestABrokenConnectionIsAnsweredWithAReference(t *testing.T) {
	log := &logged{}
	d := testDoor(&fakeRunner{})
	d.logger = slog.New(slog.NewTextHandler(log, nil))
	srv := serveDoor(t, d)
	answered := raw(t, srv, rawHead+"Content-Length: 100\r\n\r\n{", true)
	id := reference.FindString(answered)
	said := log.take()
	if !strings.HasPrefix(answered, "HTTP/1.1 400 ") || id == "" {
		t.Fatalf("answered %s", answered)
	}
	if !strings.Contains(said, id) || !strings.Contains(said, `cause="unexpected EOF"`) {
		t.Errorf("the cause is not on the log under the reference: %s", said)
	}
}

// A body that is not written as HTTP writes one is the sender's mistake, and
// the words that say what is wrong with it quote it.
func TestABodyThatIsNotProperIsTheSendersMistake(t *testing.T) {
	log := &logged{}
	d := testDoor(&fakeRunner{})
	d.logger = slog.New(slog.NewTextHandler(log, nil))
	srv := serveDoor(t, d)
	for name, rest := range map[string]string{
		"a trailer with no colon":     "2\r\n{}\r\n0\r\n" + secret + "\r\n\r\n",
		"a trailer that opens badly":  "2\r\n{}\r\n0\r\n " + secret + ": 1\r\n\r\n",
		"a chunk size that is none":   secret + "\r\n",
		"a chunk longer than it said": "1\r\n" + secret + "\r\n0\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			log.take()
			answered := raw(t, srv, chunked(rest), false)
			said := log.take()
			if !strings.HasPrefix(answered, "HTTP/1.1 400 ") || !strings.Contains(answered, "The request is not one this door can answer.") {
				t.Errorf("answered %s", answered)
			}
			if reference.MatchString(answered) || strings.Contains(answered, secret) {
				t.Errorf("answered %s", answered)
			}
			if strings.Count(said, "\n") != 1 || !strings.Contains(said, `kind="body broken off or not proper"`) || strings.Contains(said, secret) {
				t.Errorf("want one line of that kind, got %q", said)
			}
		})
	}
}

// Nothing a request holds comes back or reaches the log, wherever it is put,
// and no mistake of the sender's reads as the node's own trouble. Add a row
// for a new place. The id is the one thing an answer has to give back.
func TestNothingSentReachesTheAnswerOrTheLog(t *testing.T) {
	log := &logged{}
	d := testDoor(&fakeRunner{})
	d.logger = slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	d.tools = append(d.tools, newTool(mcp.Tool{Name: "read"},
		func(context.Context, *http.Request, app.Assistant, readInputs) (any, error) { return "read", nil }))
	srv := serveDoor(t, d)

	type row struct {
		name, body string
		headers    map[string]string
		// wire is a whole request, for what a client library will not send.
		wire string
	}
	const (
		s      = `"` + secret + `"`
		object = `{"` + secret + `":` + s + `}`
		// wrong has every parameter the library knows, each of the wrong kind.
		wrong = `"cursor":` + object + `,"protocolVersion":[` + s + `],"capabilities":[` + s + `],"clientInfo":` + s +
			`,"name":` + object + `,"uri":` + object + `,"arguments":` + s + `,"level":` + object + `,"ref":` + s +
			`,"argument":` + s + `,"reason":` + object + `,"requestId":` + object + `,"notifications":` + s +
			`,"progressToken":` + object + `,"progress":` + s + `,` + s + `:` + s
	)
	old := map[string]string{"Mcp-Protocol-Version": "2025-06-18"}
	message := func(method, params string) string {
		if params != "" {
			params = `,"params":` + params
		}
		id := `"id":3,`
		if strings.HasPrefix(method, "notifications/") {
			id = ""
		}
		return `{"jsonrpc":"2.0",` + id + `"method":"` + method + `"` + params + `}`
	}
	var rows []row
	for _, method := range []string{
		"initialize", "ping", "server/discover", "tools/list", "tools/call", "prompts/list", "prompts/get",
		"resources/list", "resources/templates/list", "resources/read", "resources/subscribe",
		"resources/unsubscribe", "logging/setLevel", "completion/complete", "subscriptions/listen",
		"notifications/initialized", "notifications/cancelled", "notifications/progress",
		"notifications/roots/list_changed",
	} {
		for kind, params := range map[string]string{
			"parameters of the wrong kind": "{" + wrong + "}",
			"parameters that are text":     s,
			"parameters that are a list":   "[" + s + "]",
			"null parameters":              "null",
			"no parameters":                "",
		} {
			rows = append(rows, row{name: method + ", " + kind, body: message(method, params), headers: old})
		}
		today := map[string]string{"Mcp-Protocol-Version": "2026-07-28", "Mcp-Method": method, "Mcp-Name": secret}
		rows = append(rows,
			row{name: method + ", today, of the wrong kind", body: metaRequest(method, "2026-07-28", wrong+","), headers: today},
			row{name: method + ", today, nothing but the version", body: metaRequest(method, "2026-07-28", ""), headers: today})
	}
	meta := func(inside string) string {
		return `{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{"_meta":{` + inside + `}}}`
	}
	current := map[string]string{"Mcp-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/list"}
	const version = `"io.modelcontextprotocol/protocolVersion":"2026-07-28",`
	call := func(params string) row { return row{body: message("tools/call", params), headers: old} }
	named := func(name string, r row) row { r.name = name; return r }
	rows = append(rows,
		named("a tool that is not there", call(`{"name":`+s+`}`)),
		named("an argument of the wrong kind", call(`{"name":"read","arguments":{"metric":`+object+`}}`)),
		named("an argument it does not have", call(`{"name":"read","arguments":{"metric":"up",`+s+`:`+s+`}}`)),
		named("arguments that are text", call(`{"name":"read","arguments":`+s+`}`)),
		row{name: "a cancelled call's reason", body: message("notifications/cancelled", `{"requestId":3,"reason":`+s+`}`), headers: old},
		row{name: "a cancelled call's reason, no version", body: message("notifications/cancelled", `{"requestId":3,"reason":`+s+`}`)},
		row{name: "a client's version in _meta", body: meta(`"io.modelcontextprotocol/protocolVersion":` + s), headers: current},
		row{name: "a client's name in _meta", body: meta(version + `"io.modelcontextprotocol/clientInfo":` + s), headers: current},
		row{name: "a client's capabilities in _meta", body: meta(version + `"io.modelcontextprotocol/clientCapabilities":` + s), headers: current},
		row{name: "a log level in _meta", body: meta(version + `"io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/logLevel":` + object), headers: current},
		row{name: "an id", body: `{"jsonrpc":"2.0","id":` + s + `,"method":"tools/list"}`, headers: old},
		row{name: "an id that is an object", body: `{"jsonrpc":"2.0","id":` + object + `,"method":"tools/list"}`, headers: old},
		row{name: "a method", body: message(secret, ""), headers: old},
		row{name: "a method that is an object", body: `{"jsonrpc":"2.0","id":3,"method":` + object + `}`, headers: old},
		row{name: "the protocol's own version", body: `{"jsonrpc":` + s + `,"id":3,"method":"ping"}`, headers: old},
		row{name: "a member nobody knows", body: `{"jsonrpc":"2.0","id":3,"method":"ping",` + s + `:` + s + `}`, headers: old},
		row{name: "a result nobody asked for", body: `{"jsonrpc":"2.0","id":3,"result":` + object + `}`, headers: old},
		row{name: "an error nobody asked for", body: `{"jsonrpc":"2.0","id":3,"error":{"code":1,"message":` + s + `}}`, headers: old},
		row{name: "two messages one after another", body: listTools + message(secret, ""), headers: old},
		row{name: "a batch", body: "[" + message(secret, "") + "]"},
		row{name: "a body that is not JSON", body: `{"jsonrpc":"2.0",` + secret, headers: old},
		row{name: "a body that is text", body: secret, headers: old},
		row{name: "a body that is a JSON string", body: s, headers: old},
	)
	for _, header := range []string{
		"Accept", "Content-Type", "Mcp-Protocol-Version", "Mcp-Session-Id", "Mcp-Method", "Mcp-Name",
		"Mcp-Param-Metric", "Last-Event-Id", "Origin", "User-Agent", "X-" + secret,
	} {
		rows = append(rows, row{name: "the header " + header, body: listTools, headers: map[string]string{header: secret}})
	}
	rows = append(rows,
		row{name: "a header beside today's", body: metaRequest("tools/call", "2026-07-28", `"name":"read",`),
			headers: map[string]string{"Mcp-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/call", "Mcp-Name": secret}},
		row{name: "the query", wire: strings.Replace(rawHead, "/mcp", "/mcp?"+secret+"="+secret, 1) + "Content-Length: 2\r\n\r\n{}"},
		row{name: "a trailer", wire: chunked("2\r\n{}\r\n0\r\nX-Trailer: " + secret + "\r\n\r\n")},
		row{name: "a trailer that is not one", wire: chunked("2\r\n{}\r\n0\r\n" + secret + "\r\n\r\n")},
	)

	echoed := regexp.MustCompile(`"id":` + s)
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			log.take()
			var answered string
			if r.wire != "" {
				answered = raw(t, srv, r.wire, false)
			} else {
				var res *http.Response
				res, answered = send(t, srv.URL, http.MethodPost, r.body, r.headers)
				for name, values := range res.Header {
					if said := name + " " + strings.Join(values, " "); strings.Contains(strings.ToLower(said), secret) {
						t.Errorf("answered a header %s", said)
					}
				}
			}
			said := log.take()
			if strings.Contains(echoed.ReplaceAllString(answered, ""), secret) {
				t.Errorf("answered %s", answered)
			}
			if strings.Contains(said, secret) {
				t.Errorf("on the log: %s", said)
			}
			if reference.MatchString(answered) || strings.Contains(said, "level=ERROR") {
				t.Errorf("read as the node's own trouble: %s\n%s", answered, said)
			}
		})
	}
}

package assistantdoor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/work"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var ana = app.Assistant{
	UserID: "ana", SessionID: "session-one", Name: "Ana", Label: "helper",
	Account: "acme", AccountName: "Acme", Door: "https://api.example.test/mcp",
}

type fakeRunner struct{ calls atomic.Int32 }

func (f *fakeRunner) Run(*http.Request, string, map[string]any, string) (app.QueryResult, error) {
	f.calls.Add(1)
	return app.QueryResult{}, nil
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func testDoor(run runner) *door {
	return &door{
		run:    run,
		caller: func(*http.Request) (app.Assistant, bool) { return ana, true },
		logger: quiet(),
		now:    time.Now,
		limits: newLimiter(time.Now),
		// Tools run under the door's own deadline.
		deadline: callDeadline,
	}
}

// serveDoor puts the door on a real server, whose address is a loopback one.
func serveDoor(t *testing.T, d *door) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(d.handler())
	t.Cleanup(srv.Close)
	return srv
}

func connect(t *testing.T, endpoint string, client *http.Client, protocol string) *mcp.ClientSession {
	t.Helper()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "Helper", Version: "1"}, nil).Connect(
		t.Context(),
		&mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: client},
		&mcp.ClientSessionOptions{ProtocolVersion: protocol},
	)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// offer gives the door one tool without inputs, which answers what op returns.
func offer(d *door, name string, op func(*http.Request, app.Assistant) (any, error)) {
	d.tools = append(d.tools, newTool(mcp.Tool{Name: name},
		func(_ context.Context, r *http.Request, who app.Assistant, _ struct{}) (any, error) {
			return op(r, who)
		}))
}

func toolNames(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list the tools: %v", err)
	}
	var names []string
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func callText(t *testing.T, session *mcp.ClientSession, tool string) string {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool})
	if err != nil {
		t.Fatalf("call %s: %v", tool, err)
	}
	if len(result.Content) != 1 || result.StructuredContent != nil {
		t.Fatalf("want one block and no structured content, got %d and %v", len(result.Content), result.StructuredContent)
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("want a text block, got %T", result.Content[0])
	}
	return text.Text
}

// Clients of today's protocol ask server/discover, older ones initialize.
func TestTheDoorAnswersTheHandshake(t *testing.T) {
	srv := serveDoor(t, testDoor(&fakeRunner{}))
	for _, protocol := range []string{"", "2025-11-25", "2025-06-18", "2025-03-26"} {
		t.Run("protocol "+protocol, func(t *testing.T) {
			session := connect(t, srv.URL, nil, protocol)
			result := session.InitializeResult()
			if result.ServerInfo.Name != "memql" {
				t.Errorf("the server's name is %q", result.ServerInfo.Name)
			}
			caps := result.Capabilities
			if caps.Tools == nil || caps.Tools.ListChanged || caps.Logging != nil {
				t.Errorf("the door offers tools alone and tells of no change, got %+v", caps)
			}
			if names := toolNames(t, session); len(names) != 0 {
				t.Errorf("tools: %v", names)
			}
		})
	}
}

const (
	initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"Helper","version":"1"}}}`
	listTools  = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	oneMessage = "Send one message in each request."
)

// send sends a request as an assistant's client does, with headers over it.
func send(t *testing.T, url, method, body string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	answered, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(answered)
}

func TestTheDoorKeepsNoSessionAndStreamsNothing(t *testing.T) {
	srv := serveDoor(t, testDoor(&fakeRunner{}))
	version := map[string]string{"Mcp-Protocol-Version": "2025-06-18"}
	stale := map[string]string{"Mcp-Protocol-Version": "2025-06-18", "Mcp-Session-Id": "of-another-server"}
	for _, tc := range []struct {
		name, method, body string
		headers            map[string]string
		status             int
		holds              string
	}{
		{"initialize", http.MethodPost, initialize, nil, http.StatusOK, `"name":"memql"`},
		{"the notice that follows it", http.MethodPost, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, version, http.StatusAccepted, ""},
		{"tools with no session", http.MethodPost, listTools, version, http.StatusOK, `"tools":[]`},
		{"tools with a session it thinks it has", http.MethodPost, listTools, stale, http.StatusOK, `"tools":[]`},
		{"a protocol nobody speaks", http.MethodPost, listTools, map[string]string{"Mcp-Protocol-Version": "1999-01-01"}, http.StatusBadRequest, ""},
		{"a stream of its own", http.MethodGet, "", version, http.StatusMethodNotAllowed, ""},
		{"the end of a session", http.MethodDelete, "", stale, http.StatusMethodNotAllowed, ""},
		{"a head", http.MethodHead, "", version, http.StatusMethodNotAllowed, ""},
		// One message in each request, whatever version is named.
		{"a batch with no version", http.MethodPost, "[" + listTools + "]", nil, http.StatusBadRequest, oneMessage},
		{"a batch of an old protocol", http.MethodPost, "[" + listTools + "]", map[string]string{"Mcp-Protocol-Version": "2025-03-26"}, http.StatusBadRequest, oneMessage},
		{"a batch of a later protocol", http.MethodPost, "[" + listTools + "]", version, http.StatusBadRequest, oneMessage},
		{"an empty batch after a space", http.MethodPost, " \r\n\t[]", nil, http.StatusBadRequest, oneMessage},
		{"a batch that does not end", http.MethodPost, "[" + listTools, nil, http.StatusBadRequest, oneMessage},
		{"JSON alone accepted", http.MethodPost, listTools, map[string]string{"Accept": "application/json"}, http.StatusBadRequest, ""},
		{"anything accepted", http.MethodPost, listTools, map[string]string{"Accept": "*/*"}, http.StatusOK, `"tools":[]`},
		{"an empty body", http.MethodPost, "", version, http.StatusBadRequest, ""},
		{"a newer protocol than any", http.MethodPost, metaRequest("tools/list", "2099-01-01", ""), map[string]string{"Mcp-Protocol-Version": "2099-01-01", "Mcp-Method": "tools/list"}, http.StatusBadRequest, `"code":-32022`},
		{"an initialize for an unknown protocol", http.MethodPost, strings.Replace(initialize, "2025-06-18", "1999-01-01", 1), nil, http.StatusOK, `"protocolVersion":"2025-11-25"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, body := send(t, srv.URL, tc.method, tc.body, tc.headers)
			if res.StatusCode != tc.status {
				t.Fatalf("status %d, want %d: %s", res.StatusCode, tc.status, body)
			}
			if got := res.Header.Get("Mcp-Session-Id"); got != "" {
				t.Errorf("a session id: %q", got)
			}
			if tc.status == http.StatusOK && res.Header.Get("Content-Type") != "application/json" {
				t.Errorf("Content-Type %q", res.Header.Get("Content-Type"))
			}
			if tc.status == http.StatusMethodNotAllowed && res.Header.Get("Allow") != "POST" {
				t.Errorf("Allow %q", res.Header.Get("Allow"))
			}
			if !strings.Contains(body, tc.holds) {
				t.Errorf("want %s in %s", tc.holds, body)
			}
		})
	}
}

// A node's own proxy may bring a request in over loopback under the door's
// public name. The bearer token is what keeps others out, not the name.
func TestTheDoorAnswersUnderItsPublicName(t *testing.T) {
	srv := serveDoor(t, testDoor(&fakeRunner{}))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, strings.NewReader(initialize))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "api.example.test"
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestTheDoorWithoutACallerAnswersNothing(t *testing.T) {
	run := &fakeRunner{}
	d := testDoor(run)
	d.caller = func(*http.Request) (app.Assistant, bool) { return app.Assistant{}, false }
	offer(d, "read", func(r *http.Request, _ app.Assistant) (any, error) { return d.run.Run(r, "", nil, "") })
	srv := serveDoor(t, d)
	call := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read","arguments":{}}}`
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		res, body := send(t, srv.URL, method, call, nil)
		if res.StatusCode != http.StatusUnauthorized || body != "" {
			t.Errorf("%s: status %d, body %q", method, res.StatusCode, body)
		}
		if res.Header.Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("%s: WWW-Authenticate %q", method, res.Header.Get("WWW-Authenticate"))
		}
	}
	if n := run.calls.Load(); n != 0 {
		t.Errorf("%d calls ran", n)
	}
}

// An array is turned away before anything in it is read, so a tool it calls
// twice has run neither time.
func TestNothingInABatchRuns(t *testing.T) {
	var ran atomic.Int32
	d := testDoor(&fakeRunner{})
	offer(d, "count", func(*http.Request, app.Assistant) (any, error) { return ran.Add(1), nil })
	srv := serveDoor(t, d)
	call := func(id string) string {
		return `{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"count","arguments":{}}}`
	}
	for name, headers := range map[string]map[string]string{
		"no version":       nil,
		"an old protocol":  {"Mcp-Protocol-Version": "2025-03-26"},
		"a later protocol": {"Mcp-Protocol-Version": "2025-06-18"},
	} {
		res, body := send(t, srv.URL, http.MethodPost, "["+call("1")+","+call("2")+"]", headers)
		if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, oneMessage) {
			t.Errorf("%s: status %d: %s", name, res.StatusCode, body)
		}
		if n := ran.Load(); n != 0 {
			t.Errorf("%s: %d calls of the batch ran", name, n)
		}
	}
	// The same call by itself runs, so the count above means something.
	send(t, srv.URL, http.MethodPost, call("3"), nil)
	if n := ran.Load(); n != 1 {
		t.Errorf("one call by itself ran %d times", n)
	}
}

type personHeader struct{ name string }

func (p personHeader) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Test-Person", p.name)
	return http.DefaultTransport.RoundTrip(r)
}

// Each request gets a server of its own, so what one person is offered and
// answered is never in another's answer.
func TestTwoCallersAtOnceSeeOnlyThemselves(t *testing.T) {
	d := testDoor(&fakeRunner{})
	d.caller = func(r *http.Request) (app.Assistant, bool) {
		name := r.Header.Get("X-Test-Person")
		return app.Assistant{Name: name}, name != ""
	}
	offer(d, "who", func(_ *http.Request, who app.Assistant) (any, error) { return who.Name, nil })
	srv := serveDoor(t, d)
	sessions := map[string]*mcp.ClientSession{}
	for _, person := range []string{"Ana", "Ben"} {
		sessions[person] = connect(t, srv.URL, &http.Client{Transport: personHeader{person}}, "")
	}
	var wg sync.WaitGroup
	for person, session := range sessions {
		wg.Go(func() {
			for range 25 {
				result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "who"})
				if err != nil {
					t.Errorf("%s: %v", person, err)
					return
				}
				if got := result.Content[0].(*mcp.TextContent).Text; got != `{"value":"`+person+`"}` {
					t.Errorf("%s was answered %s", person, got)
					return
				}
			}
		})
	}
	wg.Wait()
}

// The node cuts an answer off after its write timeout. The door gives each of
// its own answers longer.
func TestASlowAnswerArrives(t *testing.T) {
	d := testDoor(&fakeRunner{})
	// A test may stop the door's clock. The socket's deadline is not taken
	// from it.
	d.now = func() time.Time { return time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC) }
	offer(d, "slow", func(*http.Request, app.Assistant) (any, error) {
		time.Sleep(600 * time.Millisecond)
		return "late", nil
	})
	srv := httptest.NewUnstartedServer(d.handler())
	srv.Config.WriteTimeout = 200 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)
	if got := callText(t, connect(t, srv.URL, nil, ""), "slow"); got != `{"value":"late"}` {
		t.Errorf("answered %s", got)
	}
}

// The request a tool runs its calls with ends at the call's deadline, long before
// the answer's time does, and so does the context it is given.
func TestACallHasAnEnd(t *testing.T) {
	d := testDoor(&fakeRunner{})
	d.tools = append(d.tools, newTool(mcp.Tool{Name: "left"},
		func(ctx context.Context, r *http.Request, _ app.Assistant, _ struct{}) (any, error) {
			for _, c := range []context.Context{ctx, r.Context()} {
				end, ok := c.Deadline()
				if left := time.Until(end); !ok || left < callDeadline-10*time.Second || left > callDeadline {
					return false, nil
				}
			}
			return true, nil
		}))
	srv := serveDoor(t, d)
	if got := callText(t, connect(t, srv.URL, nil, ""), "left"); got != `{"value":true}` {
		t.Errorf("answered %s", got)
	}
}

func TestTheDoorReadsNoLargeRequest(t *testing.T) {
	srv := serveDoor(t, testDoor(&fakeRunner{}))
	large := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"cursor":"` + strings.Repeat("a", maxRequestBytes) + `"}}`
	res, _ := send(t, srv.URL, http.MethodPost, large, nil)
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d", res.StatusCode)
	}
}

type fakeWiring struct {
	path   string
	on     bool
	broken error
	asked  int
	// named are the operations the door asked to have run, refused is one that
	// is run for no assistant, and calls is what runs the rest.
	named   []string
	refused string
	calls   app.CallerQuery
	routes  []app.Route
	// plugins are the node's, by name. A node has Work, unless they say that it
	// has not.
	plugins map[string]memql.IntegrationProvider
	// approvals are the node's, and noApprovals is why it has none.
	approvals   *app.Approvals
	noApprovals error
	logger      *slog.Logger // quiet when there is none
}

func (w *fakeWiring) Approvals() (*app.Approvals, error) { return w.approvals, w.noApprovals }

func (w *fakeWiring) Logger() *slog.Logger {
	if w.logger != nil {
		return w.logger
	}
	return quiet()
}

func (w *fakeWiring) Plugin(name string) memql.IntegrationProvider {
	plugin, said := w.plugins[name]
	if name == "work" && !said {
		return &work.Recorder{}
	}
	return plugin
}

func (w *fakeWiring) DoorPath() (string, bool) { return w.path, w.on }
func (w *fakeWiring) CallerQuery(operations ...string) (*app.CallerQuery, error) {
	w.asked++
	w.named = operations
	if slices.Contains(operations, w.refused) {
		return nil, fmt.Errorf("CallerQuery: %q is disabled", w.refused)
	}
	if w.broken != nil {
		return nil, w.broken
	}
	return &w.calls, nil
}
func (w *fakeWiring) Handle(route app.Route) error {
	w.routes = append(w.routes, route)
	return nil
}

func TestTheDoorMountsOnlyWhenTheInstanceHasOne(t *testing.T) {
	off := &fakeWiring{}
	if err := mount(off); err != nil || off.asked != 0 || len(off.routes) != 0 {
		t.Errorf("with no door: error %v, %d calls asked for, routes %v", err, off.asked, off.routes)
	}
	on := &fakeWiring{path: "/mcp", on: true}
	if err := mount(on); err != nil {
		t.Fatal(err)
	}
	// No method in the pattern: every method reaches the door behind the
	// Engine's check.
	if len(on.routes) != 1 || on.routes[0].Pattern != "/mcp" || on.routes[0].Surface != app.AssistantDoor || on.routes[0].Handler == nil {
		t.Errorf("routes %+v", on.routes)
	}
	mounted := on.routes[0].Handler
	for name, tc := range map[string]struct {
		claims *verifier.VerifiedClaims
		status int
	}{
		"nobody":       {nil, http.StatusUnauthorized},
		"a person":     {&verifier.VerifiedClaims{UserId: "ana"}, http.StatusUnauthorized},
		"an assistant": {&verifier.VerifiedClaims{UserId: "ana", Class: verifier.ClassAssistant}, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(initialize))
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		if tc.claims != nil {
			req = req.WithContext(verifier.AttachToContext(req.Context(), tc.claims))
		}
		res := httptest.NewRecorder()
		mounted.ServeHTTP(res, req)
		if res.Code != tc.status {
			t.Errorf("%s at the mounted door: status %d, want %d", name, res.Code, tc.status)
		}
	}
	broken := &fakeWiring{path: "/mcp", on: true, broken: errors.New("no calls here")}
	if err := mount(broken); !errors.Is(err, broken.broken) || len(broken.routes) != 0 {
		t.Errorf("with no calls to run: error %v, routes %v", err, broken.routes)
	}
}

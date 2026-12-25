// Package assistantdoor answers at the instance's door for assistants: the one
// address where an outside assistant's program speaks the Model Context
// Protocol for a person who approved it. The Engine checks the token and says
// who is calling; this package answers. README.md describes it.
package assistantdoor

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// answerTime is the longest the door takes to answer a request. The work
	// inside it is a call of a tool, which ends well before (callDeadline), so
	// that one that runs out of time can still be answered.
	answerTime = 240 * time.Second
	// maxRequestBytes is the largest request the door reads. What an assistant
	// sends is a tool's name and its inputs.
	maxRequestBytes = 1 << 20
)

func init() {
	app.RegisterWiring("assistant-door", func(w *app.Wiring) error { return mount(w) })
}

// wiring is what mounting the door needs of an app.Wiring.
type wiring interface {
	DoorPath() (string, bool)
	CallerQuery(operations ...string) (*app.CallerQuery, error)
	Handle(app.Route) error
	Logger() *slog.Logger
	Plugin(name string) memql.IntegrationProvider
	Approvals() (*app.Approvals, error)
}

// mount serves the door on a node that has one, and adds nothing to any other.
func mount(w wiring) error {
	path, on := w.DoorPath()
	if !on {
		return nil
	}
	d, err := newDoor(w)
	if err != nil {
		return err
	}
	return w.Handle(app.Route{Pattern: path, Surface: app.AssistantDoor, Handler: d.handler()})
}

// newDoor is the door a node mounts, with what the apps marked and the node's
// Branding and Work. Every app has registered by the time a node is wired.
func newDoor(w wiring) (*door, error) {
	marks := discovery.Marks()
	// The error names an operation that is run for no assistant, and stops the
	// node: a task nobody can call is not put in front of anybody.
	calls, err := w.CallerQuery(operations(marks)...)
	if err != nil {
		return nil, err
	}
	brand, err := brandingOf(w)
	if err != nil {
		return nil, err
	}
	record, err := recorderOf(w)
	if err != nil {
		return nil, err
	}
	d := &door{
		run:   calls,
		brand: brand,
		caller: func(r *http.Request) (app.Assistant, bool) {
			return app.AssistantFrom(r.Context())
		},
		logger:     w.Logger(),
		now:        time.Now,
		limits:     newLimiter(time.Now),
		deadline:   callDeadline,
		marks:      marks,
		registered: registeredApp,
		recorder:   record,
		approvals:  approvalsOf(w, marks),
	}
	d.tools = append(d.catalogueTools(), d.brandTools()...)
	d.tools = append(d.tools, d.readTools()...)
	d.tools = append(d.tools, d.actionTools()...)
	return d, nil
}

// runner runs an operation as the person a request's assistant works for, with
// its arguments by name. cursor is "", or the Cursor of the page before. It is
// the Engine's *app.CallerQuery.
type runner interface {
	Run(r *http.Request, operation string, args map[string]any, cursor string) (app.QueryResult, error)
}

type door struct {
	run    runner
	caller func(*http.Request) (app.Assistant, bool)
	logger *slog.Logger
	now    func() time.Time
	// limits holds each caller to what it may ask, and deadline is how long
	// one call of a tool lasts.
	limits   *limiter
	deadline time.Duration
	// tools are what every caller is offered, each made by newTool.
	tools []tool
	// marks are what the apps opened to assistants, and registered says
	// whether an app registered and what kind of record it takes.
	marks      []discovery.Mark
	registered func(app string) (recordType string, ok bool)
	// brand is Branding, and nil on an instance without it.
	brand brands
	// recorder writes down each action before it runs.
	recorder recorder
	// approvals asks the person before an action with a touch, and is nil where
	// nobody can be asked.
	approvals approvals
}

// handler answers the door's address. The door keeps no session and streams
// nothing: each request is read whole, answered by itself, and what the answer
// says of an error is in fixed words (outgoing.go).
func (d *door) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The Engine lets nobody else reach this handler. A mistake in the
		// mounting must not become an open door.
		who, ok := d.caller(r)
		if !ok {
			d.logger.Error("a request without an assistant reached the door for assistants")
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		// The node cuts an answer off after its write timeout, without telling
		// the handler.
		if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(answerTime)); err != nil {
			d.logger.Warn("the door for assistants cannot give an answer more time", "error", err)
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
		if err != nil {
			d.unread(r.Context(), w, err)
			return
		}
		// An array is several messages in one request. Only one old version of
		// the protocol has them, and refusing them leaves one answer to each
		// request, to word and to count.
		if several(body) {
			d.turnAway(w, http.StatusBadRequest, kindMany, oneMessageWords)
			return
		}
		// The library is handed the body from memory and gives its answer back
		// into memory.
		in := r.WithContext(r.Context())
		in.Body, in.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		// One server per request, bound to this request's caller, is what
		// keeps one person's offer out of another's answer. Nothing built
		// here may be kept for the next request.
		out := &held{header: http.Header{}}
		mcp.NewStreamableHTTPHandler(
			func(*http.Request) *mcp.Server { return d.server(r, who) },
			&mcp.StreamableHTTPOptions{
				Stateless:    true,
				JSONResponse: true,
				// Nothing may write to the answer while the door reads it.
				StreamKeepAlive: -1,
				// That check refuses a request that arrives over loopback
				// under a public name, as one from a proxy beside the node
				// does. It guards servers that take no credential.
				DisableLocalhostProtection: true,
			},
		).ServeHTTP(out, in)
		d.send(r.Context(), w, out)
	})
}

// several reports whether body is a JSON array. It looks at how the array
// opens and not at whether it parses, so that nothing the library would read
// as one gets past.
func several(body []byte) bool {
	return bytes.HasPrefix(bytes.TrimLeft(body, " \t\r\n"), []byte("["))
}

// server is what one request's caller is offered.
func (d *door) server(r *http.Request, who app.Assistant) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "memql", Version: "1"}, &mcp.ServerOptions{
		// Tools alone, and no notice that they changed: the door has no
		// stream to send one on.
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
		Instructions: note,
		// What one caller is told is for that caller's client alone to keep.
		SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) { c.CacheScope = "private" },
	})
	for _, t := range d.tools {
		t.add(d, s, r, who)
	}
	return s
}

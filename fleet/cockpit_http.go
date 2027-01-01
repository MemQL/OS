package fleet

import (
	"context"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/fleet/cockpit"
	"github.com/MemQL/OS/fleet/machine/contract"
)

// cockpitCommand is what a person types on the machine they add, for each system,
// or nil where the interface has no https address.
func cockpitCommand(home *url.URL) map[string]string {
	if home == nil || home.Scheme != "https" || home.Host == "" {
		return nil
	}
	commands := map[string]string{}
	for _, system := range contract.Systems {
		commands[system] = cockpit.CommandFor("https://"+home.Host, system)
	}
	return commands
}

// The sites node hands Cockpit out, so what counts is whether that one has it
// inside. It writes it down when it starts, and the others go by that and not by
// themselves: a company with an app of its own builds the API node apart from the
// sites node, and Cockpit need not be in there.
func (p *provider) writeCockpit(ctx context.Context, included bool) error {
	published := ""
	if included {
		published = cockpit.Release()
	}
	_, err := p.db.ExecContext(ctx, `INSERT INTO fleet_cockpit(included,published) VALUES($1,$2)
 ON CONFLICT(one) DO UPDATE SET included=excluded.included, published=excluded.published
 WHERE fleet_cockpit.included<>excluded.included OR fleet_cockpit.published<>excluded.published`, included, published)
	return err
}

// cockpitMissing is whether the sites node has written that it has none. While
// nothing is written or can be read, it counts as there: the command itself says
// why, should there be none.
func (p *provider) cockpitMissing(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	included := true
	_ = p.db.QueryRowContext(ctx, "SELECT included FROM fleet_cockpit").Scan(&included)
	return !included
}

// The original installer only supported Apple Silicon and used this address
// without following redirects. It still gets the uncompressed Mac program.
const macProgram = cockpit.Path + "/program"

// serveCockpit hands Cockpit out beside the interface.
func (p *provider) serveCockpit(w *app.Wiring, home *url.URL) error {
	if home.Scheme != "https" {
		return nil // nobody is asked to run what came without encryption
	}
	handler, err := p.handOut("https://"+home.Host, cockpit.Programs())
	if err != nil {
		return err
	}
	for _, path := range append(cockpit.Paths(), macProgram) {
		if err := w.Handle(app.Route{Pattern: "GET " + home.Hostname() + path, Surface: app.Public, Handler: handler}); err != nil {
			return err
		}
	}
	return nil
}

// handOut answers with the scripts and the programs, if there are any. Where no
// machine can be added a script says why, and does nothing else.
func (p *provider) handOut(origin string, programs fs.FS) (http.Handler, error) {
	var whole http.Handler = http.NotFoundHandler()
	if programs != nil {
		var err error
		if whole, err = cockpit.BundleHandler(origin, programs); err != nil {
			return nil, err
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, why := p.ready(r.Context())
		script := cockpit.Script(r.URL.Path)
		switch {
		case why != nil && script:
			cockpit.RefuseAt(w, r.URL.Path, *why)
			return
		case why != nil:
			http.NotFound(w, r)
			return
		case !script:
			if within, err := p.attempt(r.Context(), "program "+visitor(r), programsPerMinute); err != nil {
				w.WriteHeader(503)
				return
			} else if !within {
				w.WriteHeader(429)
				return
			}
		}
		if r.URL.Path == macProgram {
			r = r.Clone(r.Context())
			r.URL.Path = macProgram + "/darwin-arm64"
		}
		whole.ServeHTTP(w, r)
	}), nil
}

// programsPerMinute is how often a visitor may fetch a program. It is a few
// megabytes, and a slow line may hold it for minutes.
const programsPerMinute = 30

// approvalPage knows whether the sign-in node has the page on which people
// approve. It has it only while it takes assistants, and one of an older version
// never does. No setting of this node says either.
type approvalPage struct {
	signIn string // the node's address, as the other nodes reach it
	now    func() time.Time

	mu    sync.Mutex
	none  bool // what it said last
	again time.Time
}

// missing is whether there is none. A node that does not answer leaves it as it
// was, and at first the page counts as there: a silence switches nothing off.
func (a *approvalPage) missing(ctx context.Context) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.now().Before(a.again) {
		return a.none
	}
	a.again = a.now().Add(10 * time.Second)
	switch a.ask(context.WithoutCancel(ctx)) {
	case http.StatusOK:
		a.none, a.again = false, a.now().Add(time.Minute)
	case http.StatusNotFound:
		a.none, a.again = true, a.now().Add(time.Minute)
	}
	return a.none
}

// ask asks for the page's script, which is there when the page is. The page
// itself answers "not found" to whoever names no request.
func (a *approvalPage) ask(ctx context.Context) (status int) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "HEAD", strings.TrimRight(a.signIn, "/")+"/assistant/static/approve.js", nil)
	if err != nil {
		return 0
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	return res.StatusCode
}

// namesOf are a company of the instance and a person, as a machine's screen names
// them. Neither decides anything, so one that cannot be read is "".
func (p *provider) namesOf(ctx context.Context, account, person string) (company, owner string) {
	ctx, err := memql.ContextAsInstance(ctx, "system:fleet:names")
	if err != nil {
		return "", ""
	}
	name := func(field, query string, args map[string]any) string {
		statement, err := parser.RenderCall("query "+query, args)
		if err != nil {
			return ""
		}
		res, err := p.engine.Execute(memql.ContextWithFreshRead(ctx), statement)
		if err != nil {
			return ""
		}
		for _, row := range memql.MaterializeRows(res) {
			text, _ := row[field].(string)
			return contract.PlainName(text)
		}
		return ""
	}
	company = name("name", "clientAccountById", map[string]any{"accountId": "v1:accounts:account:" + account})
	owner = name("displayName", "userDisplayById", map[string]any{"userId": "v1:identity:user:" + person})
	return company, owner
}

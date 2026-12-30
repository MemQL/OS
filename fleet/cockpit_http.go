package fleet

import (
	"context"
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

// cockpitCommand is what a person types on the Mac they add, or "" where the
// interface has no https address.
func cockpitCommand(home *url.URL) string {
	if home == nil || home.Scheme != "https" || home.Host == "" {
		return ""
	}
	return cockpit.Command("https://" + home.Host)
}

// The sites node hands Cockpit out, so what counts is whether that one has it
// inside. It writes it down when it starts, and the others go by that and not by
// themselves: a company with an app of its own builds the API node apart from the
// sites node, and Cockpit need not be in there.
func (p *provider) writeCockpit(ctx context.Context, included bool) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO fleet_cockpit(included) VALUES($1)
 ON CONFLICT(one) DO UPDATE SET included=excluded.included`, included)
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

// serveCockpit hands Cockpit out beside the interface.
func (p *provider) serveCockpit(w *app.Wiring, home *url.URL) error {
	if home.Scheme != "https" {
		return nil // nobody is asked to run what came without encryption
	}
	handler, err := p.handOut("https://"+home.Host, cockpit.Program())
	if err != nil {
		return err
	}
	for _, path := range []string{cockpit.Path, cockpit.Path + "/program"} {
		if err := w.Handle(app.Route{Pattern: "GET " + home.Hostname() + path, Surface: app.Public, Handler: handler}); err != nil {
			return err
		}
	}
	return nil
}

// handOut answers with the script and the program. Where no machine can be added
// the script says why, and does nothing else.
func (p *provider) handOut(origin string, program []byte) (http.Handler, error) {
	var whole http.Handler = http.NotFoundHandler()
	if len(program) > 0 {
		var err error
		if whole, err = cockpit.Handler(origin, program); err != nil {
			return nil, err
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, why := p.ready(r.Context())
		script := r.URL.Path == cockpit.Path
		switch {
		case why != nil && script:
			cockpit.Refuse(w, *why)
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
		whole.ServeHTTP(w, r)
	}), nil
}

// programsPerMinute is how often a visitor may fetch the program. It is a few
// megabytes, and a slow line may hold it for minutes.
const programsPerMinute = 30

// approvalPage knows whether the sign-in node has the page on which people
// approve. It has it only while it takes assistants, and one of an older version
// never does. No setting of this node says either.
type approvalPage struct {
	signIn string // the node's address, as the other nodes reach it
	now    func() time.Time

	mu        sync.Mutex
	confirmed bool // last probe was a successful response
	none      bool // what it said last
	again     time.Time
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
	a.confirmed = false
	switch a.ask(context.WithoutCancel(ctx)) {
	case http.StatusOK:
		a.confirmed = true
		a.none, a.again = false, a.now().Add(time.Minute)
	case http.StatusNotFound:
		a.none, a.again = true, a.now().Add(time.Minute)
	}
	return a.none
}

// verified is stricter than the ordinary command path. Preparing an
// installer requires a positive result from the sign-in service.
func (a *approvalPage) verified(ctx context.Context) bool {
	a.missing(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.confirmed && a.now().Before(a.again)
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

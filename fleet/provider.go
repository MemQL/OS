package fleet

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet/cockpit"
	"github.com/MemQL/OS/fleet/queue"
	"github.com/MemQL/OS/internal/nodedb"
)

//go:embed *.memql memql.toml
var tree embed.FS

//go:embed schema.sql
var schema string

type provider struct {
	media         *workstationRelease
	approvalReady func(context.Context) bool
	engine        *memql.MemQLEngine
	db            nodedb.DB
	now           func() time.Time
	resolve       func(context.Context, queue.Actor) (queue.Access, error)
	people        directory
	events        *events
	lists         *turns
	waiting       waits
	adding
}

var operations = map[string]queue.Area{
	"workstations":        queue.Machines,
	"workstationProfile":  queue.Manage,
	"workstationReserve":  queue.Machines,
	"workstationDownload": queue.Machines,
	"workstationCancel":   queue.Machines,
	"workstationRebuild":  queue.Machines,

	"machines": queue.Read, "pair": queue.Machines, "rename": queue.Machines, "pause": queue.Machines, "revoke": queue.Machines, "private": queue.Machines,
	"share": queue.Lend, "settings": queue.Manage, "manageRevoke": queue.Manage, "ask": queue.Inference, "collect": queue.Inference, "cancel": queue.Inference,
	"lend": queue.Lend, "lendSays": queue.Lend, "recipients": queue.Lend, "unlend": queue.Machines, "remove": queue.Machines, "removeSays": queue.Machines,
	"models": queue.Manage, "modelUse": queue.Manage, "changes": queue.Read, "expect": queue.Machines, "expected": queue.Machines,
}

// lasting are the methods that give something which goes on after the session of whoever
// asked for it. A code gives a machine a key that has no end. "Add machine" stays pressed for
// half an hour, and a loan until it is taken back. The Engine asks about the caller of these
// before Fleet does anything (memql.IntegrationCapability.Outlasts). So whoever came in by the
// link of an invitation, and may be another than the one it was for, leaves nothing behind when
// the person has shown that the address is theirs. lendSays refuses what lend would refuse.
var lasting = map[string]bool{
	"workstationProfile":  true,
	"workstationReserve":  true,
	"workstationDownload": true,
	"workstationCancel":   true,
	"workstationRebuild":  true,
	"pair":                true, "expect": true, "lend": true, "lendSays": true, "share": true}

// ownAddress is the Engine's refusal of these to somebody who has to show their address first,
// in the words of who adds a machine or lends one.
var ownAddress = discovery.OfferedRefusal{Code: memql.ErrOwnAddressNotShown.Code, As: discovery.NotPossible,
	Says: "Sign in once by email or with your work account first: until then you can't add a machine or share one."}

// takes are the arguments of each method. Any other is refused.
var takes = map[string][]string{
	"workstationProfile":  {"profile", "revision"},
	"workstationReserve":  {"requestId", "platform", "arch", "profileId", "revision"},
	"workstationDownload": {"id", "generation"},
	"workstationCancel":   {"id", "generation"},
	"workstationRebuild":  {"id", "generation", "requestId", "resumeEnrollment"},

	"rename": {"id", "name"}, "pause": {"id", "paused"}, "revoke": {"id"}, "manageRevoke": {"id"}, "private": {"id"}, "share": {"id", "share"},
	"ask": {"request"}, "settings": {"models", "limits"}, "collect": {"ticket"}, "cancel": {"ticket"},
	"lend": {"id", "capability", "kind", "who"}, "lendSays": {"id", "capability", "kind", "who"}, "unlend": {"id", "capability", "kind", "who"},
	"remove": {"id"}, "removeSays": {"id"}, "modelUse": {"size", "model", "chosen"}, "changes": {"after"}, "expect": {"name"}, "machines": {"after"},
}

// apart are the methods that do more than one transaction of the account can:
// they ask the Engine for names or the sign-in node for its page, or wait. Each
// opens what it needs, and asks for the right to its area there.
var apart = map[string]func(*provider, context.Context, queue.Actor, map[string]any) (any, error){
	"machines": (*provider).machines, "recipients": (*provider).recipients, "changes": (*provider).changes,
	"lend": (*provider).lend, "lendSays": (*provider).lendSays, "removeSays": (*provider).removeSays, "expected": (*provider).expected,
}

func areaVerb(area queue.Area) (string, bool) {
	switch area {
	case queue.Read:
		return "read", true
	case queue.Machines, queue.Lend, queue.Inference, queue.Manage:
		return "execute", true
	}
	return "", false
}
func init() {
	dsl.RegisterTree("fleet", tree)
	memql.RegisterPlugin("fleet", func(pc memql.PluginContext) (memql.IntegrationProvider, error) {
		e, ok := pc.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, unavailable
		}
		p := &provider{engine: e, now: time.Now, people: engineDirectory{e}, lists: newTurns()}
		p.resolve = p.authority
		return p, nil
	})
	app.RegisterWiring("fleet", wire)
}
func validateAreas(ops map[string]queue.Area) error {
	for _, area := range ops {
		if _, ok := areaVerb(area); !ok {
			return errors.New("unknown fleet area")
		}
	}
	return nil
}

// Each database operation during startup has its own deadline. Reading and
// verifying a multi-gigabyte image between them can take longer than either.
func startupStorage(step func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := step(ctx); err != nil {
		return fmt.Errorf("fleet storage: %w", err)
	}
	return nil
}

func wire(w *app.Wiring) error {
	p, ok := w.Plugin("fleet").(*provider)
	if !ok {
		return unavailable
	}
	if err := validateAreas(operations); err != nil {
		return err
	}
	if os.Getenv("MEMQL_FLEET") != "on" {
		return nil
	}
	open := w.PluginContext().BunDB
	db := nodedb.Of(open)
	if db == nil {
		return unavailable
	}
	p.db = db
	if err := startupStorage(p.install); err != nil {
		return err
	}
	home, err := url.Parse(identity.ShellHomeURL("", os.Getenv("MEMQL_IDENTITY_BASE_URL")))
	if os.Getenv("MEMQL_WORKSTATION_IMAGE") != "" {
		if err != nil || home == nil || home.Scheme != "https" {
			return errors.New("a workstation image needs an HTTPS instance")
		}
		p.media, err = configureRelease("https://" + home.Host)
		if err != nil {
			return err
		}
	}
	p.names, p.log = p.namesOf, w.Logger()
	// Where nobody can be asked there is no command to type, and a sentence says
	// why. A machine can still be paired with a code.
	p.command, p.noProgram = cockpitCommand(home), p.cockpitMissing
	page := &approvalPage{signIn: os.Getenv("MEMQL_IDENTITY_VERIFIER_BASE_URL"), now: time.Now}
	p.noPage = page.missing
	p.approvalReady = page.verified
	if asks, none := w.Approvals(); none == nil {
		p.approvals = asks
	} else {
		w.Logger().Warn("no machine can be added with a passkey here", "reason", none)
	}
	if w.NodeType() != "sites" {
		return nil
	}
	if err != nil || home.Hostname() == "" {
		return errors.New("fleet needs the interface host")
	}
	if _, err := memql.CanonicalHostname(home.Hostname()); err != nil {
		return err
	}
	p.events = newEvents(p, open())
	if err = w.AddComponent(p.events); err != nil {
		return err
	}
	p.noProgram = func(context.Context) bool { return !cockpit.Included() }
	if err = startupStorage(func(ctx context.Context) error {
		return p.writeCockpit(ctx, cockpit.Included())
	}); err != nil {
		return err
	}
	if p.media != nil {
		if err = w.Handle(app.Route{Pattern: "GET " + home.Hostname() + downloadPrefix, Surface: app.Public, Handler: http.HandlerFunc(p.serveWorkstation)}); err != nil {
			return err
		}
	}
	if err = p.serveCockpit(w, home); err != nil {
		return err
	}
	return w.Handle(app.Route{Pattern: "POST " + home.Hostname() + "/fleet/v1/", Surface: app.Public, Handler: p})
}
func (p *provider) IntegrationName() string { return "fleet" }
func (p *provider) Capabilities() []memql.IntegrationCapability {
	caps := []memql.IntegrationCapability{}
	for name := range operations {
		caps = append(caps, memql.IntegrationCapability{Name: name, Outlasts: lasting[name], Handler: func(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
			return p.run(ctx, name, args)
		}})
	}
	return caps
}
func (p *provider) actor(ctx context.Context) (queue.Actor, error) {
	if ac, ok := auth.AccessFromContext(ctx); ok && ac != nil && ac.Synthetic && auth.IsSystemActorId(ac.UserId) {
		return queue.Actor{System: true, Account: "self"}, nil
	}
	id, _, err := discovery.Caller(ctx)
	if err != nil || p.engine == nil || auth.IsRoleTestContext(ctx) {
		return queue.Actor{}, denied
	}
	asked, failures := auth.ContextWithReadFailures(ctx)
	account := p.engine.CallAccount(asked)
	if err := failures.Err(); err != nil {
		// A catalogue question asking who calls hears this failure too.
		discovery.NoteReadFailure(ctx, err)
		return queue.Actor{}, unread
	}
	if account == "" {
		return queue.Actor{}, denied
	}
	return queue.Actor{Account: memql.BareShortId(account), Person: memql.BareShortId(id)}, nil
}

// Re-resolve the stored user and their memberships on every transition.
// A worker has no session and cannot supply identity or grants.
func (p *provider) authority(ctx context.Context, a queue.Actor) (queue.Access, error) {
	e := p.engine
	ctx = auth.ContextWithUserActor(ctx, a.Person)
	ctx, failures := e.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	accounts, err := e.PersonAccounts(ctx, a.Person)
	if err != nil {
		return queue.Access{}, err
	}
	var role string
	for _, account := range accounts {
		if account.AccountID == a.Account {
			role = account.Role
			break
		}
	}
	if role == "" || !e.MayAccessAccountContent(ctx, a.Account) {
		return queue.Access{}, discovery.Unread(ctx, failures)
	}
	// Use an explicit decision for every verb. Never let a role default
	// override a denial returned by the account hierarchy.
	access := queue.Access{Role: "user", PersonGrants: map[queue.Area]bool{}}
	// While it is open whether this app is there, the Engine gives nobody a right of it. Then it
	// goes by what they were given, so that no machine loses its work, or a try at it, to that.
	var place *auth.Standing
	if auth.AppNow("fleet") == auth.AppUndecided && !discovery.NeedsDataRight() {
		standing, err := e.StandingOf(ctx, a.Person)
		if err != nil {
			return queue.Access{}, err
		}
		place = &standing
	}
	for _, area := range []queue.Area{queue.Read, queue.Machines, queue.Inference, queue.Manage, queue.Lend} {
		verb, _ := areaVerb(area)
		if place != nil {
			app, permission, ok := auth.PermissionThatOpens(verb, string(area))
			access.PersonGrants[area] = ok && place.GivenPermission(app, permission.ID)
			continue
		}
		access.PersonGrants[area] = e.OrganizationCapable(ctx, a.Account, verb, string(area))
	}
	for _, g := range e.ResolveAccessGrant(ctx).Groups {
		if !groupsBorrow() {
			break
		}
		if g.AccountID == "" || memql.BareShortId(g.AccountID) == a.Account {
			access.Groups = append(access.Groups, memql.BareShortId(g.ID))
		}
	}
	return access, discovery.Unread(ctx, failures)
}
func decode(v any, out any) bool {
	b, err := json.Marshal(v)
	if err != nil || len(b) > 65536 || string(b) == "null" {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(out) == nil
}

// The public names of the three sizes are stable across storage revisions.
func publicSettings(s queue.Settings) map[string]any {
	names := map[string][]string{}
	for name, size := range sizes {
		if models, ok := s.Models[size]; ok {
			names[name] = models
		}
	}
	s.Models = nil
	return map[string]any{"settings": struct {
		queue.Settings
		Models map[string][]string `json:"models"`
	}{s, names}}
}

func (p *provider) run(ctx context.Context, name string, args map[string]any) ([]memorynodes.MemoryNode, error) {
	if _, err := discovery.Admit(ctx, p.engine, "fleet", name); err != nil {
		return nil, err
	}
	for k := range args {
		if !slices.Contains(takes[name], k) {
			return nil, memql.ErrInvalidArgument
		}
	}
	a, err := p.actor(ctx)
	if errors.Is(err, unread) {
		return nil, discovery.NotRead(err)
	}
	area, known := operations[name]
	if p.db == nil || err != nil || !known || a.System {
		return nil, memql.ErrCapabilityNotHeld
	}
	var result any
	if strings.HasPrefix(name, "workstation") {
		result, err = p.workstation(ctx, a, name, args)
	} else if method := apart[name]; method != nil {
		result, err = method(p, ctx, a, args)
	} else {
		result, err = p.transact(ctx, a, area, name, args)
	}
	var refusal *memql.BuiltinRefusal
	switch {
	case errors.Is(err, unread):
		return nil, discovery.NotRead(err)
	case errors.Is(err, unavailable):
		// The cause is for the log. A refusal in it is of something Fleet asked
		// for, and not of this call.
		return nil, fmt.Errorf("%w (%v)", unavailable, err)
	case errors.Is(err, denied):
		return nil, memql.ErrCapabilityNotHeld
	case errors.Is(err, memql.ErrInvalidArgument), errors.As(err, &refusal):
		return nil, err
	case err != nil:
		return nil, unavailable
	}
	b, err := json.Marshal(result)
	if err != nil {
		return nil, unavailable
	}
	now := p.now()
	return []memorynodes.MemoryNode{{ID: "fleet@" + strconv.FormatInt(now.UnixNano(), 36), Concept: "fleet", Type: memorynodes.NodeTypeObject, Payload: b, CreatedAt: now}}, nil
}

// text is an argument that is a text, or "".
func text(args map[string]any, name string) string { v, _ := args[name].(string); return v }

// open is with, for somebody who needs the right to an area.
func (p *provider) open(ctx context.Context, a queue.Actor, area queue.Area, fn func(*session) error) error {
	return p.with(ctx, a.Account, func(s *session) error {
		if !s.access(a).Allows(area) {
			return denied
		}
		return fn(s)
	})
}

// transact is every method that is one transaction of the account.
func (p *provider) transact(ctx context.Context, a queue.Actor, area queue.Area, name string, args map[string]any) (result any, err error) {
	err = p.open(ctx, a, area, func(s *session) error {
		q := s.q
		id := queue.Agent{Account: a.Account, ID: text(args, "id")}
		ok := false
		switch name {
		case "models":
			result = s.models(a.Account)
			return nil
		case "modelUse":
			if e := s.useModel(a, args); e != nil {
				return e
			}
			ok = true
		case "unlend":
			if e := s.unlend(a, id, args); e != nil {
				return e
			}
			ok = true
		case "pair":
			code, e := s.invite(ctx, a)
			result = map[string]any{"code": code}
			return e
		case "expect":
			if v := args["name"]; v != nil && v != text(args, "name") {
				return memql.ErrInvalidArgument
			}
			result = done
			return s.expect(ctx, a, text(args, "name"))
		case "rename":
			if !queue.ValidName(text(args, "name")) {
				return memql.ErrInvalidArgument
			}
			ok = q.Rename(a, id, text(args, "name"))
		case "pause":
			paused, valid := args["paused"].(bool)
			enabled := q.Enabled(id)
			// The replacement proof belongs to this pause. Check again under
			// the same account lock as preparation, even for a direct call.
			if !enabled {
				locked, err := workstationLocked(ctx, s.tx, id, s.now)
				if err != nil {
					return unavailable
				}
				if locked {
					return denied
				}
			}
			changes := enabled == paused
			ok = valid && q.Pause(a, id, paused)
			// This ends the machine's open request for work, and a machine that
			// is turned away asks again only minutes later.
			if ok && changes {
				_, e := s.tx.ExecContext(ctx, "UPDATE fleet_device SET generation=generation+1 WHERE account=$1 AND id=$2", a.Account, id.ID)
				if e != nil {
					return unavailable
				}
			}
		case "revoke", "manageRevoke", "remove":
			ok = q.Revoke(a, id)
			if ok {
				_, e := s.tx.ExecContext(ctx, "UPDATE fleet_device SET digest=NULL,revoked_by=$3,revoked_at=$4 WHERE account=$1 AND id=$2", a.Account, id.ID, a.Person, s.now)
				if e != nil {
					return unavailable
				}
			}
		case "private":
			ok = q.Share(a, id, queue.Share{})
		case "share":
			var share queue.Share
			valid := decode(args["share"], &share)
			if len(share.Groups) > 0 && !groupsBorrow() {
				return memql.ErrInvalidArgument
			}
			ok = valid && len(share.Groups)+len(share.People) <= 200 && q.Share(a, id, share)
		case "settings":
			settings := q.Settings(a.Account)
			if len(args) == 0 {
				result = publicSettings(settings)
				return nil
			}
			if limits := args["limits"]; limits != nil {
				fields, valid := limits.(map[string]any)
				if !valid {
					return denied
				}
				for k := range fields {
					if strings.EqualFold(k, "models") {
						return denied
					}
				}
				if !decode(fields, &settings) {
					return denied
				}
			}
			if v := args["models"]; v != nil {
				var assignments map[string][]string
				if !decode(v, &assignments) {
					return denied
				}
				settings.Models = map[queue.Size][]string{}
				for size, names := range assignments {
					settings.Models[sizes[size]] = names
				}
			}
			if !q.Configure(a, settings) {
				return denied
			}
			s.notify = true
			result = publicSettings(settings)
			return nil
		case "ask":
			body, e := json.Marshal(args["request"])
			if e != nil {
				return denied
			}
			r := New(q, func(context.Context) queue.Actor { return a }).ask(ctx, body)
			result = response{Ticket: r.Ticket, Refused: r.Refused}
			s.notify = r.Waiting
			return nil
		case "collect":
			body, e := encode(q.Collect(a, text(args, "ticket")))
			if e != nil {
				return e
			}
			result = json.RawMessage(body)
			return nil
		case "cancel":
			ok = q.Cancel(a, text(args, "ticket"))
		}
		if !ok {
			return denied
		}
		result = done
		s.notify = true
		return nil
	})
	return result, err
}

var sizes = map[string]queue.Size{"small": queue.Small, "medium": queue.Medium, "large": queue.Large}

// call serves the other apps of this node, which ask in Go and name no method
// that Fleet could offer. So an assistant is refused here. Whom else to refuse
// is left to actor: the cluster asks as well, and Caller refuses it.
func (p *provider) call(ctx context.Context, fn func(*Service) ([]byte, error), notify bool) ([]byte, error) {
	_, viaAssistant, _ := discovery.Caller(ctx)
	if viaAssistant {
		return nil, denied
	}
	a, err := p.actor(ctx)
	if err != nil {
		return nil, err
	}
	var result []byte
	err = p.with(ctx, a.Account, func(s *session) error {
		svc := New(s.q, func(context.Context) queue.Actor { return a })
		var e error
		result, e = fn(svc)
		s.notify = notify
		return e
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
func (p *provider) Ask(ctx context.Context, b []byte) ([]byte, error) {
	return p.call(ctx, func(s *Service) ([]byte, error) { return s.Ask(ctx, b) }, true)
}
func (p *provider) Collect(ctx context.Context, id string) ([]byte, error) {
	return p.call(ctx, func(s *Service) ([]byte, error) { return s.Collect(ctx, id) }, false)
}
func (p *provider) Cancel(ctx context.Context, id string) error {
	_, err := p.call(ctx, func(s *Service) ([]byte, error) { return nil, s.Cancel(ctx, id) }, true)
	return err
}
func (p *provider) Complete(ctx context.Context, b []byte) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("completion needs a deadline")
	}
	data, err := p.Ask(ctx, b)
	if err != nil {
		return nil, err
	}
	var pending response
	if json.Unmarshal(data, &pending) != nil || pending.Ticket == "" {
		return data, nil
	}
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = p.Cancel(context.WithoutCancel(ctx), pending.Ticket)
			return nil, ctx.Err()
		case <-tick.C:
			data, err = p.Collect(ctx, pending.Ticket)
			var r response
			if ctx.Err() != nil {
				continue
			}
			if err != nil || json.Unmarshal(data, &r) != nil || r.State != "waiting" {
				return data, err
			}
		}
	}
}

func (p *provider) Resolve(ctx context.Context, ticket, purpose, reference string, cancel bool) ([]byte, error) {
	return p.call(ctx, func(s *Service) ([]byte, error) { return s.Resolve(ctx, ticket, purpose, reference, cancel) }, cancel)
}

package fleet

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/MemQL/OS/fleet/queue"
)

//go:embed *.memql memql.toml
var tree embed.FS

//go:embed schema.sql
var schema string

type provider struct {
	engine  *memql.MemQLEngine
	db      *sql.DB
	now     func() time.Time
	resolve func(context.Context, queue.Actor) (queue.Access, error)
	events  *events
}

var operations = map[string]queue.Area{
	"machines": queue.Read, "pair": queue.Machines, "rename": queue.Machines, "pause": queue.Machines, "revoke": queue.Machines, "private": queue.Machines,
	"share": queue.Lend, "settings": queue.Manage, "manageRevoke": queue.Manage, "ask": queue.Inference, "collect": queue.Inference, "cancel": queue.Inference,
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
		p := &provider{engine: e, now: time.Now}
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
	if open == nil || open() == nil {
		return unavailable
	}
	p.db = open().DB
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := p.install(ctx); err != nil {
		return fmt.Errorf("fleet storage: %w", err)
	}
	if w.NodeType() != "sites" {
		return nil
	}
	home, err := url.Parse(identity.ShellHomeURL("", os.Getenv("MEMQL_IDENTITY_BASE_URL")))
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
	return w.Handle(app.Route{Pattern: "POST " + home.Hostname() + "/fleet/v1/", Surface: app.Public, Handler: p})
}
func (p *provider) IntegrationName() string { return "fleet" }
func (p *provider) Capabilities() []memql.IntegrationCapability {
	caps := []memql.IntegrationCapability{}
	for name := range operations {
		caps = append(caps, memql.IntegrationCapability{Name: name, Handler: func(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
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
		return queue.Actor{}, unavailable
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
	for _, area := range []queue.Area{queue.Read, queue.Machines, queue.Inference, queue.Manage, queue.Lend} {
		verb, _ := areaVerb(area)
		access.PersonGrants[area] = e.OrganizationCapable(ctx, a.Account, verb, string(area))
	}
	for _, g := range e.ResolveAccessGrant(ctx).Groups {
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
	allowed := map[string][]string{"rename": {"id", "name", "expectedVersion"}, "pause": {"id", "paused"}, "revoke": {"id"}, "manageRevoke": {"id"}, "private": {"id"}, "share": {"id", "share"}, "ask": {"request"}, "settings": {"models", "limits"}, "collect": {"ticket"}, "cancel": {"ticket"}}
	for k := range args {
		if !slices.Contains(allowed[name], k) {
			return nil, memql.ErrInvalidArgument
		}
	}
	a, err := p.actor(ctx)
	if errors.Is(err, unavailable) {
		return nil, err
	}
	area, known := operations[name]
	if p.db == nil || err != nil || !known || a.System {
		return nil, memql.ErrCapabilityNotHeld
	}
	var result any
	err = p.with(ctx, a.Account, func(s *session) error {
		if !s.access(a).Allows(area) {
			return denied
		}
		q := s.q
		value := func(k string) string { v, _ := args[k].(string); return v }
		id := queue.Agent{Account: a.Account, ID: value("id")}
		ok := false
		switch name {
		case "machines":
			result = map[string]any{"machines": q.Machines(a)}
			return nil
		case "pair":
			code, e := s.invite(ctx, a)
			result = map[string]any{"code": code}
			return e
		case "rename":
			if _, provided := args["expectedVersion"]; provided && value("expectedVersion") == "" {
				return memql.ErrInvalidArgument
			}
			ok = q.RenameReviewed(a, id, value("name"), value("expectedVersion"))
		case "pause":
			paused, valid := args["paused"].(bool)
			changes := q.Enabled(id) == paused
			ok = valid && q.Pause(a, id, paused)
			// This ends the machine's open request for work, and a machine that
			// is turned away asks again only minutes later.
			if ok && changes {
				_, e := s.tx.ExecContext(ctx, "UPDATE fleet_device SET generation=generation+1 WHERE account=$1 AND id=$2", a.Account, id.ID)
				if e != nil {
					return unavailable
				}
			}
		case "revoke", "manageRevoke":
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
			ok = decode(args["share"], &share) && len(share.Groups)+len(share.People) <= 200 && q.Share(a, id, share)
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
			body, e := encode(q.Collect(a, value("ticket")))
			if e != nil {
				return e
			}
			result = json.RawMessage(body)
			return nil
		case "cancel":
			ok = q.Cancel(a, value("ticket"))
		}
		if !ok {
			return denied
		}
		result = map[string]bool{"ok": true}
		s.notify = true
		return nil
	})
	if err != nil {
		if errors.Is(err, denied) {
			return nil, memql.ErrCapabilityNotHeld
		}
		return nil, unavailable
	}
	b, err := json.Marshal(result)
	if err != nil {
		return nil, unavailable
	}
	now := p.now()
	return []memorynodes.MemoryNode{{ID: "fleet@" + strconv.FormatInt(now.UnixNano(), 36), Concept: "fleet", Type: memorynodes.NodeTypeObject, Payload: b, CreatedAt: now}}, nil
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

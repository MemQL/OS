package people

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/internal/nodedb"
)

// The app's grants: one to see it, and one to change something through it.
const (
	resource       = "app:people"
	manageResource = "app:people/manage"
)

type provider struct {
	engine *memql.MemQLEngine
	db     nodedb.DB // nil on a node without a database
	// ask has the Engine run a statement as whoever calls, and answers all its rows.
	ask func(ctx context.Context, statement string) ([]map[string]any, error)
}

// mostPages bounds how long one answer of the Engine is followed. A page has 500
// rows at most.
const mostPages = 100

// newProvider asks e. An answer that goes on is followed to its end, and one that
// cannot be is an error: with a part of it somebody would be missing, and nobody told.
func newProvider(e *memql.MemQLEngine) *provider {
	return &provider{engine: e, ask: func(ctx context.Context, statement string) (rows []map[string]any, err error) {
		err = memql.WalkQueryPages(ctx, e.Execute, statement, mostPages, func(page *memql.ExecuteResult) error {
			rows = append(rows, memql.MaterializeRows(page)...)
			return nil
		})
		return rows, err
	}}
}

// call has the Engine run one of its operations with these arguments.
func (p *provider) call(ctx context.Context, operation string, args map[string]any) ([]map[string]any, error) {
	statement, err := parser.RenderCall(operation, args)
	if err != nil {
		return nil, err
	}
	return p.ask(ctx, statement)
}

func (p *provider) IntegrationName() string { return pluginName }

// says is what the name of the words of a change ends in.
const says = "Says"

func (p *provider) Capabilities() []memql.IntegrationCapability {
	methods := []string{firstLook, mine}
	for method := range reads {
		methods = append(methods, method)
	}
	for method := range changes {
		methods = append(methods, method)
	}
	for method := range touched {
		methods = append(methods, method+says)
	}
	for method := range teamReads {
		methods = append(methods, method)
	}
	for method := range teamAsks {
		methods = append(methods, method)
	}
	for method := range teamWords {
		methods = append(methods, method+says)
	}
	var capabilities []memql.IntegrationCapability
	for _, method := range methods {
		capabilities = append(capabilities, memql.IntegrationCapability{Name: method, Handler: func(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
			return p.run(ctx, method, args)
		}})
	}
	return capabilities
}

func (p *provider) run(ctx context.Context, method string, args map[string]any) ([]memorynodes.MemoryNode, error) {
	person, err := discovery.Admit(ctx, p.engine, pluginName, method)
	if err != nil {
		return nil, err
	}
	session, _ := auth.SessionAccountFromContext(ctx)
	who := caller{person: memql.BareShortId(person), account: session.Account}
	var data any
	if of, isRead := reads[method]; isRead {
		data, err = p.list(ctx, who, of, args)
	} else if worded, isWords := strings.CutSuffix(method, says); isWords && touched[worded] {
		data, err = p.words(ctx, who, changes[worded], args)
	} else if isWords && teamWords[worded] != nil {
		data, err = p.wordsOfTeam(ctx, who, worded, args)
	} else if judge, isChange := changes[method]; isChange {
		data, err = p.change(ctx, who, judge, args)
	} else if read, ofTeam := teamReads[method]; ofTeam {
		var d *directory
		if d, err = p.onTeam(ctx, who); err == nil {
			data, err = read(p, ctx, d, args)
		}
	} else if _, ofTeam := teamAsks[method]; ofTeam {
		data, err = p.askTheTeam(ctx, who, method, args)
	} else if method == firstLook {
		data, err = p.whoCameOver(ctx, who, args)
	} else if method == mine {
		data, err = p.teamMine(ctx, who, args)
	} else {
		err = memql.ErrCapabilityNotHeld
	}
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	return []memorynodes.MemoryNode{{ID: pluginName + "@" + strconv.FormatInt(now.UnixNano(), 36), Concept: pluginName,
		Type: memorynodes.NodeTypeObject, Payload: payload, CreatedAt: now}}, nil
}

func (p *provider) list(ctx context.Context, who caller, of list, args map[string]any) (any, error) {
	if !of.pages && len(args) > 0 {
		return nil, invalid("an input that this list does not take")
	}
	after, err := pageAfter(args)
	if err != nil {
		return nil, err
	}
	d, err := p.lookOver(ctx, who, auth.VerbRead, resource)
	if err != nil {
		return nil, err
	}
	switch {
	case of.name != "people":
	case d.teamRoles != nil:
		d.sales, err = p.seesSales(ctx, d)
	case d.onlyLooks() && memql.BareShortId(who.account) == ownAccount:
		err = p.themselves(ctx, d)
	}
	if err != nil {
		return nil, err
	}
	return page(of.name, of.rows(d), after)
}

// words says what a change would do. It judges as the change does, so it refuses
// what that refuses. Where the Engine can say beforehand what it would refuse, it is
// asked, so that nobody approves something for nothing.
func (p *provider) words(ctx context.Context, who caller, judge judge, args map[string]any) (any, error) {
	d, err := p.lookOver(ctx, who, auth.VerbExecute, manageResource)
	if err != nil {
		return nil, err
	}
	c, err := d.judged(judge, args)
	if err != nil {
		return nil, err
	}
	if c.checks != "" {
		rows, err := p.call(ctx, "builtin "+c.checks, c.ask)
		if err != nil {
			return nil, uninvited(err)
		}
		if c.brings {
			if c.details, err = approvalOf(rows, c.details); err != nil {
				return nil, err
			}
		}
	}
	return map[string]any{"says": c.says, "details": discovery.Lines(c.details)}, nil
}

// attempts is how often a change is tried while others change the same company.
const attempts = 3

// change makes one change through the Engine, which judges it once more, by its
// own rows and under its own lock, and records who made it. What accountAccessUpdate
// is asked for names the company as it was when it was judged here. When somebody
// changed it since, the Engine changes nothing, and it is looked at and judged anew.
func (p *provider) change(ctx context.Context, who caller, judge judge, args map[string]any) (any, error) {
	for range attempts {
		d, err := p.lookOver(ctx, who, auth.VerbExecute, manageResource)
		if err != nil {
			return nil, err
		}
		c, err := d.judged(judge, args)
		if err != nil {
			return nil, err
		}
		if c.run == "" {
			c.run, c.ask["accountId"], c.ask["revision"] = "accountAccessUpdate", who.account, d.revision
		}
		rows, err := p.call(ctx, "builtin "+c.run, c.ask)
		if err == nil {
			return c.done(rows), nil
		}
		switch c.run {
		case invites:
			return nil, uninvited(err)
		case callsOff:
			return nil, stillOpen(err)
		}
		if refusalCode(err) != "account_access_changed" {
			return nil, refused(err)
		}
	}
	return nil, refusal(changedMeanwhile)
}

// done is what a change that was made answers: the id of what the Engine made, and where
// the link of an invitation went. Nothing else of the Engine's answer is passed on.
func (c change) done(rows []map[string]any) map[string]any {
	done := map[string]any{"ok": true}
	if c.makes == "" || len(rows) != 1 {
		return done
	}
	if id, _ := rows[0][c.makes].(string); id != "" {
		done["id"] = memql.BareShortId(id)
	}
	if given := rows[0]["given"]; c.run == invites && (given == "email" || given == "page") {
		done["delivery"] = given
	}
	return done
}

// refusalCode is the code of a refusal of the Engine's, or "". That of its account
// access is the word that the refusal begins with.
func refusalCode(err error) string {
	if refusal := (*memql.BuiltinRefusal)(nil); errors.As(err, &refusal) {
		return refusal.Code
	}
	code, _, _ := strings.Cut(err.Error(), ":")
	if !strings.HasPrefix(code, "account_") || strings.ContainsAny(code, " \n") {
		return ""
	}
	return code
}

// addressNotShown is the Engine's code for ownAddress.
const addressNotShown = "address_not_shown"

// refusals are the Engine's own to a change that this app judged to be open. It
// makes a change whole or not at all, so nothing was changed.
var refusals = []string{"account_access_refused", "account_unavailable", "account_owner_required", "account_member_refused", "account_member_unavailable",
	"account_group_refused", "account_membership_required", "invitation_not_found", "account_owner_invitation_refused"}

// engineUnread is err where the Engine says that it could not read what it was asked
// about, or whether whoever asks still has their session, and nil for any other. It has
// changed nothing then.
func engineUnread(err error) error {
	if refusal := (*memql.BuiltinRefusal)(nil); errors.As(err, &refusal) && refusal.Status == unavailable {
		return refusal
	}
	if session := (*verifier.StandingUnavailableError)(nil); errors.As(err, &session) {
		return session
	}
	return nil
}

// refused is an error of the Engine as this app passes it on. What it could not do
// stays a failure.
func refused(err error) error {
	if unread := engineUnread(err); unread != nil {
		return discovery.NotRead(unread)
	}
	code := refusalCode(err)
	if code == addressNotShown {
		return refusal(ownAddress)
	}
	if slices.Contains(refusals, code) {
		return memql.ErrCapabilityNotHeld
	}
	return err
}

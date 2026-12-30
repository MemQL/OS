package wholesale

// store_access.go -- the checks of buyers' access that a worker of its own does in
// the store (wholesale/access): after an approval the buyer's customer gets the
// wholesale tag, and after a revocation loses it. The schedule's pass records what
// the worker verified as the same checks a person records, and leaves it the ones
// that wait. An instance with no worker configured leaves every check to a person.
//
// An application's address is whatever somebody typed. So the worker is given a
// buyer only when the terms were accepted through the link in the email to that
// address, and it tags no customer who has not proven the address to the store.
// Every other check stays with a person, who knows the buyer some other way.

import (
	"cmp"
	"context"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/wholesale/access"
	"github.com/MemQL/OS/wholesale/decisions"
	"github.com/MemQL/OS/wholesale/program"
)

const (
	// accessActor is the system actor of the pass.
	accessActor = decisions.Worker
	// AccessWaitsLine is the line of a check that could not be recorded, and
	// AccessFailedLine the one for a person: the store did not take a change.
	AccessWaitsLine  = "wholesale: checks of buyers' access wait for the next pass"
	AccessFailedLine = "wholesale: a buyer's access was not changed in the store"
	// AccessStuckLine is the line of checks the worker has had for longer than
	// accessStuck: it is stopped, set up wrong or refused by the store.
	AccessStuckLine = "wholesale: checks of buyers' access are not being done by the worker"
	accessStuck     = time.Hour
)

// storeCheck is one check for the worker, with the review it is recorded under.
type storeCheck struct {
	access.Check
	*programReview
	since time.Time // since when it waits
}

// syncAccess runs one pass, for the schedule alone.
func (p *Provider) syncAccess(ctx context.Context, _ map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	pass, end, err := p.scheduled(ctx, accessActor)
	if err != nil {
		return nil, err
	}
	defer end()
	recorded, waiting := 0, 0
	if dir := os.Getenv("MEMQL_WHOLESALE_ACCESS_DIR"); dir != "" {
		if recorded, waiting, err = p.syncStore(pass, dir); err != nil {
			return nil, err
		}
	}
	return receipt("wholesale:access:synced", map[string]any{"recorded": recorded, "waiting": waiting})
}

func (p *Provider) syncStore(ctx context.Context, dir string) (recorded, waiting int, err error) {
	pin, ok := access.ParsePin(os.Getenv("MEMQL_WHOLESALE_STORE"))
	if !ok {
		return 0, 0, errors.New("wholesale: MEMQL_WHOLESALE_STORE is not ACCOUNT/STORE/SHOP.myshopify.com")
	}
	if err := access.Open(dir); err != nil {
		return 0, 0, err
	}
	at := p.clock()
	checks, err := p.storeChecks(ctx, pin)
	if err != nil {
		return 0, 0, err
	}
	done, err := access.LoadDone(dir, pin)
	if err != nil {
		return 0, 0, err
	}
	work := access.Work{Pin: pin.String(), At: at.UTC(), Checks: []access.Check{}}
	stuck := 0
	for _, c := range checks {
		i := slices.IndexFunc(done.Results, func(r access.Result) bool { return r.Position == c.Check.Position && r.Change == c.Change })
		if i < 0 {
			if at.Sub(c.since) >= accessStuck {
				stuck++
			}
			// Without this app in the instance the worker gets nothing more to do. What it did is recorded.
			if len(work.Checks) < access.Most && auth.AppNow("wholesale") != auth.AppOff {
				work.Checks = append(work.Checks, c.Check)
			}
			continue
		}
		if err := p.recordAccess(ctx, c, done.Results[i]); err != nil {
			// A person decided or recorded it meanwhile, or the row waits: the next
			// pass reads what stands then.
			p.log().Warn(AccessWaitsLine, "component", "wholesale", "storeId", pin.Store, "applicationId", c.Application, "error", err)
			continue
		}
		recorded++
	}
	if stuck > 0 {
		p.log().Warn(AccessStuckLine, "component", "wholesale", "storeId", pin.Store, "checks", stuck)
	}
	return recorded, len(work.Checks), access.SaveWork(dir, work)
}

// history is an application's decision log, read whole.
type history struct {
	decisions.Status
	application string
	granted     bool   // access was verified once
	customer    string // the store's customer the worker verified it for
	since       time.Time
}

// storeChecks are the checks of the pinned store that wait and are the worker's:
// the removals before the approvals, each the longest waiting first.
func (p *Provider) storeChecks(ctx context.Context, pin access.Pin) ([]storeCheck, error) {
	settings, err := p.settingsRowAt(ctx, pin.Store)
	if err != nil {
		return nil, err
	}
	store, err := p.one(ctx, "storeById", map[string]any{"storeId": pin.Store})
	if err != nil {
		return nil, err
	}
	account, site := trimmed(settings["accountId"]), bareID(trimmed(settings["siteId"]))
	if settings == nil || bareID(account) != pin.Account || trimmed(store["domain"]) != pin.Domain {
		return nil, errors.New("wholesale: MEMQL_WHOLESALE_STORE does not name a store of the instance, its organization and its shop")
	}
	logs, err := p.histories(ctx, pin.Store, site)
	if err != nil {
		return nil, err
	}
	var out []storeCheck
	for _, h := range logs {
		if h.Queue != "accessPending" {
			continue
		}
		app, err := p.one(ctx, "applicationById", map[string]any{"applicationId": h.application})
		if err != nil {
			return nil, err
		}
		if app == nil {
			continue
		}
		v, err := p.reviewOf(ctx, account, site, pin.Store, app)
		if err != nil {
			return nil, err
		}
		c := storeCheck{access.Check{Position: v.Review.Position, Change: access.Grant, Email: trimmed(app["applicantEmail"]), Customer: h.customer}, v, h.since}
		proven := v.Check.By == program.Applicant
		switch v.Decision {
		case "Approved":
			c.Customer = "" // whoever holds the address now
		case "Revoked":
			c.Change = access.Remove
			// What a person set up by hand, a person takes down: only they know
			// which customer they gave it to.
			proven = h.customer != "" || proven && !h.granted
		default:
			continue
		}
		if !proven {
			continue
		}
		free, err := p.addressIsFree(ctx, logs, c)
		if err != nil {
			return nil, err
		}
		if free {
			out = append(out, c)
		}
	}
	slices.SortStableFunc(out, func(a, b storeCheck) int { return cmp.Compare(b.Change, a.Change) }) // "remove" first
	return out, nil
}

// addressIsFree reports whether no other application of the same address or
// customer is in the way: one address is one customer, so an approval waits until an earlier removal
// is over, and a removal leaves alone a buyer who has access by another.
func (p *Provider) addressIsFree(ctx context.Context, logs []history, c storeCheck) (bool, error) {
	// The same customer may be approved under another address too: a removal
	// leaves alone what that one stands on.
	if c.Change == access.Remove && c.Customer != "" && slices.ContainsFunc(logs, func(h history) bool {
		return h.application != c.Application && h.customer == c.Customer && h.Decision == "Approved" && h.Queue == ""
	}) {
		return false, nil
	}
	same, err := p.allRows(auth.ContextWithInternalOrigin(ctx), "applicationsOfAddress",
		map[string]any{"storeId": c.Store, "spaced": " " + comparedAddress(c.Email) + " "})
	if err != nil {
		return false, err
	}
	for _, app := range same {
		id := bareID(trimmed(app["id"]))
		i := slices.IndexFunc(logs, func(h history) bool { return h.application == id })
		if id == c.Application || i < 0 || !sameAddress(trimmed(app["applicantEmail"]), c.Email) {
			continue
		}
		if c.Change == access.Grant && logs[i].Decision == "Revoked" && logs[i].Queue != "" ||
			c.Change == access.Remove && logs[i].Decision == "Approved" && logs[i].Queue == "" {
			return false, nil
		}
	}
	return true, nil
}

// histories are the decision logs of a store's site, the longest at rest first.
//
// ponytail: it reads the store's whole log each pass, fifty entries a query. Keep a
// row of what waits once a store has some thousands of decisions.
func (p *Provider) histories(ctx context.Context, store, site string) ([]history, error) {
	rows, err := p.allRows(ctx, "applicationDecisionsSince", map[string]any{"storeId": store, "since": stamp(time.Unix(0, 0))})
	if err != nil {
		return nil, err
	}
	at, ids := map[string]map[string]any{}, []string{}
	for _, row := range rows {
		id := bareID(trimmed(row["applicationId"]))
		if bareID(trimmed(row["siteId"])) != site {
			continue
		}
		if at[bareID(trimmed(row["id"]))] = row; !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	out := make([]history, 0, len(ids))
	for _, id := range ids {
		h := history{application: id}
		var events []string
		for {
			row := at[decisions.Key(id, len(events))]
			if row == nil {
				break
			}
			event := trimmed(row["transition"])
			if event == "grantVerified" {
				h.granted, h.customer = true, trimmed(row["customerRef"])
			}
			events, h.since = append(events, event), rowTime(row["decidedAt"])
		}
		h.Status = decisions.Assess(events)
		out = append(out, h)
	}
	slices.SortStableFunc(out, func(a, b history) int { return a.since.Compare(b.since) })
	return out, nil
}

// recordAccess records what the worker came to as the check's next entry. The
// review's fences are on it, so a decision made meanwhile keeps it out.
func (p *Provider) recordAccess(ctx context.Context, c storeCheck, r access.Result) error {
	transition := map[string]string{access.Grant: "grantVerified", access.Remove: "removalVerified"}[r.Change]
	if r.Fault != "" {
		transition = map[string]string{access.Grant: "grantFailed", access.Remove: "removalFailed"}[r.Change]
	}
	if !r.Valid() || !decisions.Allows(c.Application, c.events, transition, r.Position) {
		return errors.New("wholesale: the worker's result is not one of this check")
	}
	err := p.write(c.ctx, "appendApplicationDecision", decisions.Concept, r.Position, map[string]any{
		"decisionId": r.Position, "applicationId": c.Application, "accountId": c.Account, "storeId": c.Store, "siteId": c.Site,
		"transition": transition, "decidedBy": accessActor, "ownerUserId": c.Owner, "decidedAt": p.clock().UTC().Format(time.RFC3339Nano),
		"customerRef": r.Customer, "reason": r.Fault,
	})
	if err == nil && r.Fault != "" {
		p.log().Warn(AccessFailedLine, "component", "wholesale", "storeId", c.Store, "applicationId", c.Application, "change", r.Change, "reason", r.Fault)
	}
	if memql.IsRowVersionChanged(err) {
		return errors.New("wholesale: the application changed meanwhile")
	}
	return err
}

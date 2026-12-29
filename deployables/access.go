package deployables

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/siteaccess"
	"github.com/MemQL/OS/discovery"
)

type accessReader struct {
	actor  string
	policy func(map[string]any) (*siteaccess.Policy, error)
	list   func(context.Context, *siteaccess.Policy) (siteaccess.State, error)
	edit   func(context.Context, map[string]any, *siteaccess.Policy, int64, siteaccess.Change) error
}

func (r inventoryReader) accessControls(ctx context.Context, p *publisher, e *memql.MemQLEngine, account, user string) *accessReader {
	ac, ok := auth.AccessFromContext(ctx)
	if !siteaccess.Enabled() || !ok || ac == nil || discovery.NeedsDataRight() && discovery.HelpsRunInstance(ac.Role, account) || !r.canRead || !r.can(partPrefix+"access") || p.reviewDB == nil {
		return nil
	}
	db := p.reviewDB()
	a := &accessReader{policy: func(site map[string]any) (*siteaccess.Policy, error) {
		return siteaccess.Resolve(e, siteText(site, "id"), site)
	}, list: func(ctx context.Context, policy *siteaccess.Policy) (siteaccess.State, error) {
		return (siteaccess.Store{DB: db, Policy: policy}).List(ctx)
	}}
	if discovery.NeedsDataRight() && !p.capable(ctx, account, "update", "data") {
		return a
	}
	a.actor = memql.BareShortId(user)
	a.edit = func(ctx context.Context, site map[string]any, policy *siteaccess.Policy, revision int64, in siteaccess.Change) error {
		return (siteaccess.Store{DB: db, Policy: policy}).Edit(ctx, a.actor, revision, in, func(ctx context.Context) error {
			called := ctx
			ctx, failures := e.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
			ctx = discovery.Asking(ctx)
			// Whoever makes the change hears of what was not read, and not only that it is denied.
			defer func() { discovery.PassOn(called, discovery.Unread(ctx, failures)) }()
			actor, err := auth.RequirePersonSession(ctx)
			if err != nil || actor != user || os.Getenv("MEMQL_GENERATED_CHANGES") != "on" {
				return inventoryDenied
			}
			members, err := e.PersonAccounts(ctx, user)
			discovery.NoteReadFailure(ctx, err)
			if err != nil {
				return inventoryDenied
			}
			member := false
			for _, m := range members {
				if "v1:accounts:account:"+m.AccountID == account {
					member = true
					break
				}
			}
			if !member || !e.MayAccessAccountContent(ctx, account) || r.accessControls(ctx, p, e, account, user) == nil || !e.OrganizationCapable(ctx, account, "read", "app:deployables") || !e.OrganizationCapable(ctx, account, "execute", partPrefix+"access") || !e.OrganizationCapable(ctx, account, "read", "data") || discovery.NeedsDataRight() && !e.OrganizationCapable(ctx, account, "update", "data") {
				return inventoryDenied
			}
			latest, err := r.site(ctx, account, memql.BareShortId(policy.Site))
			if err != nil || !rowTime(site, "createdAt").Equal(rowTime(latest, "createdAt")) {
				return inventoryDenied
			}
			fresh, err := a.policy(latest)
			if err != nil || fresh == nil || fresh.Scope != policy.Scope {
				return inventoryDenied
			}
			return failures.Err()
		})
	}
	return a
}

func (r inventoryReader) accessPage(ctx context.Context, v *operationPage, site map[string]any, selection string) ([]string, error) {
	empty := func() ([]string, error) {
		if selection != "" {
			return nil, inventoryDenied
		}
		v.fact("Access codes", "No gates are configured for this website. Public pages and private sandbox sign-in are unchanged.")
		return nil, nil
	}
	if !siteaccess.Enabled() {
		return empty()
	}
	a := r.access
	if a == nil || r.can == nil || !r.can(partPrefix+"access") {
		return nil, inventoryDenied
	}
	policy, err := a.policy(site)
	if err != nil {
		return nil, inventoryDenied
	}
	if policy == nil {
		return empty()
	}
	state, err := a.list(ctx, policy)
	discovery.NoteReadFailure(ctx, err)
	if err != nil {
		return nil, inventoryDenied
	}
	version := []string{a.actor, policy.Scope, fmt.Sprint(state.Revision)}
	now := time.Now().UTC()
	guest := false
	for _, c := range state.Codes {
		if c.Guest && c.Expires.After(now) {
			guest = true
		}
	}
	show := func(id, label, note string) {
		if a.actor != "" && a.edit != nil {
			v.change(site, id, label, note, "access", nil)
		}
	}
	var gate, id string
	if selection == "" {
		v.fact("Scope", "Only the named operations require a pass. The website and sandbox keep their separate access rules.")
		for _, g := range policy.Gates {
			v.Records = append(v.Records, inventoryRecord{"gate-" + g, g, "View gate and available passes"})
		}
		for _, c := range state.Codes {
			status := "Valid until "
			if !c.Expires.After(now) {
				status = "Expired "
			}
			v.Records = append(v.Records, inventoryRecord{"pass-" + c.ID, c.Label, c.Gate + " · " + status + c.Expires.UTC().Format(time.RFC3339)})
		}
		return version, nil
	}
	if strings.HasPrefix(selection, "gate-") {
		gate = strings.TrimPrefix(selection, "gate-")
		if !slices.Contains(policy.Gates, gate) {
			return nil, inventoryDenied
		}
		v.Subject = gate
		v.fact("Gate", gate)
		if len(state.Codes) < 100 {
			show("issueAccess", "Create access code", "Copy the new code once. If delivery is interrupted, check the pass list and rotate it.")
			if !guest {
				show("issueGuest", "Enable guest pass", "Anyone can enter this gate without a code until the guest pass expires or is removed.")
			}
		} else {
			v.fact("Capacity", "Remove an old pass before creating another.")
		}
	} else {
		id = strings.TrimPrefix(selection, "pass-")
		if id == selection {
			return nil, inventoryDenied
		}
		index := slices.IndexFunc(state.Codes, func(c siteaccess.Code) bool { return c.ID == id })
		if index < 0 {
			return nil, inventoryDenied
		}
		c := state.Codes[index]
		v.Subject = c.Label + " · " + c.Gate
		v.fact("Subject", c.Subject)
		v.fact("Digest hint", c.Hint)
		v.fact("Expires", c.Expires.UTC().Format(time.RFC3339))
		if c.LastUsed.IsZero() {
			v.fact("Last sign-in", "Never")
		} else {
			v.fact("Last sign-in", c.LastUsed.UTC().Format(time.RFC3339))
		}
		if !c.Guest && c.Expires.After(now) {
			show("rotateAccess", "Replace code", "End existing sessions and display the replacement once.")
		}
		if !c.Guest || c.Expires.After(now) || !guest {
			show("accessExpiry", "Set expiry", "End existing sessions and set a new duration from confirmation. This can reactivate an expired pass.")
		}
		show("revokeAccess", "Remove pass", "Revoke the pass and end existing sessions.")
	}
	v.access = func(ctx context.Context, op string, args map[string]any) error {
		change := siteaccess.Change{Action: op, Gate: gate, ID: id}
		allowed := map[string]bool{}
		if op == "issueAccess" || op == "rotateAccess" {
			allowed["passDigestKey"] = true
			change.Digest = siteText(args, "passDigestKey")
		}
		if op == "issueAccess" {
			allowed["passSubjectKey"], allowed["passLabelKey"], allowed["passMinutesKey"] = true, true, true
			change.Label, change.Subject = siteText(args, "passLabelKey"), siteText(args, "passSubjectKey")
		}
		if op == "issueGuest" || op == "accessExpiry" {
			allowed["lifetimeKey"] = true
		}
		for _, key := range accessKeys {
			value, present := args[key]
			if !present {
				continue
			}
			text, valid := value.(string)
			if !valid || !allowed[key] {
				return memql.ErrInvalidArgument
			}
			if key == "passMinutesKey" || key == "lifetimeKey" {
				n, err := strconv.Atoi(text)
				if err != nil || strconv.Itoa(n) != text || n < 1 || n > 366*1440 {
					return memql.ErrInvalidArgument
				}
				change.Minutes = n
			}
		}
		if a.edit == nil {
			return inventoryDenied
		}
		// Only what the store refuses is not theirs to do. Anything else is told as what it
		// is: after a commit that failed, nobody knows whether the change was kept.
		if err := a.edit(ctx, site, policy, state.Revision, change); !errors.Is(err, siteaccess.Denied) {
			return err
		}
		return inventoryDenied
	}
	return version, nil
}

var accessKeys = []string{"passDigestKey", "passSubjectKey", "passLabelKey", "passMinutesKey", "lifetimeKey"}

package people

// mine.go -- what somebody on the team reads of themselves: their roles with what each gives, what
// they have beside them, and what is waiting for them. Nobody reads of anybody else here, but for
// the Owner and the Manager of what waits for one of the two, as far as they can read it elsewhere.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/internal/goeson"
)

// mine is the method of teamMine.
const mine = "mine"

type (
	heldRole struct {
		named
		Permissions []allowance `json:"permissions"`
	}
	offered struct {
		Name  string `json:"name"`
		Email string `json:"email"`
		Until string `json:"until"`
	}
	// waiting is something of an app that worked through somebody's connection and stands still, until
	// somebody connects it again.
	waiting struct {
		App     string `json:"app"`
		AppName string `json:"appName"`
		Kind    string `json:"kind"`
		ID      string `json:"id"`
		Name    string `json:"name"`
		Says    string `json:"says"`
		Person  named  `json:"person"`
	}
	ofOneself struct {
		Place       auth.Place      `json:"place"`
		Roles       []heldRole      `json:"roles"`
		Permissions []allowance     `json:"permissions"`
		Passkeys    int             `json:"passkeys"`
		Offer       *offered        `json:"offer"`
		RecoveryKey any             `json:"recoveryKey"`
		WaysBack    []memql.WayBack `json:"waysBack"`
		Waits       []waiting       `json:"waits"`
	}
)

// theirPasskeys counts those that open the instance for somebody now.
const theirPasskeys = `SELECT count(*) FROM (SELECT DISTINCT ON (id) payload FROM "MemoryNodes" WHERE concept = 'v1:identity:identity' ORDER BY id, "createdAt" DESC) newest
	WHERE payload->>'identityType' = 'passkey' AND payload->>'active' = 'true' AND payload->>'userId' IN ($1, 'v1:identity:user:' || $1)`

// noKeyFetched says whether somebody has no recovery key that they fetched. The instance makes one
// by itself, whose text nobody has seen, and that is none for a person.
const noKeyFetched = `SELECT NOT EXISTS (SELECT FROM (SELECT DISTINCT ON (id) payload FROM "MemoryNodes" WHERE concept = 'v1:identity:identity' ORDER BY id, "createdAt" DESC) newest
	WHERE payload->>'identityType' = 'recovery_key' AND payload->>'active' = 'true' AND coalesce(payload->'credentials'->>'claimedAt', '') <> ''
		AND coalesce(nullif(payload->'credentials'->>'boundOwnerUserId', ''), payload->>'userId') IN ($1, 'v1:identity:user:' || $1))`

// whoLeft is everybody who is off the team, by the bare id.
const whoLeft = `SELECT regexp_replace(id, '^v1:identity:user:', '') FROM (
		SELECT DISTINCT ON (id) id, payload FROM "MemoryNodes" WHERE concept = 'v1:identity:user' ORDER BY id, "createdAt" DESC) newest
	WHERE coalesce(payload->>'removedAt', '') <> '' OR coalesce(payload->>'erasedAt', '') <> '' ORDER BY 1`

func inWordsOfTheApps(permissions []string) []allowance {
	says := map[string]string{}
	for _, one := range memql.PermissionsInWords(permissions) {
		says[one["permission"].(string)], _ = one["says"].(string)
	}
	list := []allowance{}
	for _, permission := range permissions {
		app, _, _ := strings.Cut(permission, "/")
		list = append(list, allowance{permission, app, appCalled(app), says[permission], auth.GivenByARole(permission)})
	}
	return list
}

func (p *provider) teamMine(ctx context.Context, who caller, args map[string]any) (any, error) {
	if discovery.NeedsDataRight() {
		return nil, memql.ErrNoPermissionsHere
	}
	if auth.BadgeCredential(ctx) || memql.BareShortId(who.account) != ownAccount {
		return nil, memql.ErrCapabilityNotHeld
	}
	if len(args) > 0 {
		return nil, invalid("an input that this does not take")
	}
	d, err := p.look(ctx, who, auth.VerbRead, resource)
	if err != nil {
		return nil, err
	}
	ctx = memql.ContextWithFreshRead(ctx)
	is, err := p.engine.PersonsTicks(ctx, d.me)
	if err != nil {
		return nil, discovery.NotRead(err)
	}
	if is.Standing.Place == auth.PlaceNone {
		return nil, memql.ErrCapabilityNotHeld
	}
	if p.db == nil {
		return nil, discovery.NotRead(errors.New("people: no database"))
	}
	out := ofOneself{Place: is.Standing.Place, Roles: []heldRole{}, Permissions: inWordsOfTheApps(is.Ticks), WaysBack: []memql.WayBack{}, Waits: []waiting{}}
	for i, role := range namesOf(is.Roles) {
		out.Roles = append(out.Roles, heldRole{role, inWordsOfTheApps(is.Roles[i].Permissions)})
	}
	if err := p.db.QueryRowContext(ctx, theirPasskeys, d.me).Scan(&out.Passkeys); err != nil {
		return nil, discovery.NotRead(err)
	}
	if out.Place != auth.PlaceOwner && out.Place != auth.PlaceManager {
		return out, nil
	}
	ways, err := p.engine.WaysBack(ctx, d.me, time.Now())
	if err != nil {
		return nil, discovery.NotRead(err)
	}
	out.WaysBack = append(out.WaysBack, ways...)
	if out.Waits, err = p.waits(ctx); err != nil {
		return nil, discovery.NotRead(err)
	}
	if out.Place != auth.PlaceOwner {
		return out, nil
	}
	now, err := p.engine.ManagerNow(ctx, d.me)
	if err != nil {
		return nil, discovery.NotRead(err)
	}
	if now.Offered != "" {
		out.Offer = &offered{Email: now.Offered, Until: now.Until.UTC().Format(time.RFC3339)}
		for _, m := range d.people {
			if strings.EqualFold(m.Email, now.Offered) {
				out.Offer.Name = m.Name
			}
		}
	}
	if !d.signedIn { // whether one is missing, and nothing of a key that there is
		var missing bool
		if err := p.db.QueryRowContext(ctx, noKeyFetched, d.me).Scan(&missing); err != nil {
			return nil, discovery.NotRead(err)
		}
		out.RecoveryKey = map[string]bool{"missing": missing}
	} else {
		rows, err := p.call(ctx, "builtin myAccounts", nil)
		if err == nil && len(rows) != 1 {
			err = errors.New("people: myAccounts answers nothing")
		}
		if err != nil {
			return nil, discovery.NotRead(err)
		}
		out.RecoveryKey = rows[0]["recoveryKey"]
	}
	return out, nil
}

// waits is what of the apps stands still until somebody connects it again: because its person is off
// the team, came back without the permission, or lost it, or because the connection itself ended.
func (p *provider) waits(ctx context.Context) ([]waiting, error) {
	gone, err := p.offNow(ctx)
	if err != nil {
		return nil, err
	}
	things, err := goeson.StandsStill(ctx, p.db, gone)
	if err == nil {
		things, err = goeson.Readable(ctx, p.ask, things)
	}
	if err != nil {
		return nil, err
	}
	people := []string{}
	for _, one := range things {
		people = append(people, one.Person)
	}
	names, err := p.namesNow(ctx, people)
	if err != nil {
		return nil, err
	}
	all := []waiting{}
	for _, one := range things {
		all = append(all, waiting{one.App, appCalled(one.App), one.Kind, one.ID, one.Name, one.Says, named{one.Person, names[one.Person]}})
	}
	slices.SortFunc(all, func(a, b waiting) int {
		return slices.Compare([]string{a.App, strings.ToLower(a.Name), a.ID}, []string{b.App, strings.ToLower(b.Name), b.ID})
	})
	return all, nil
}

// offNow is everybody who is off the team.
func (p *provider) offNow(ctx context.Context) (gone []string, err error) {
	rows, err := p.db.QueryContext(ctx, whoLeft)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		gone = append(gone, id)
	}
	return gone, rows.Err()
}

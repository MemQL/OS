package people

// first_look.go -- who came over. While roles decided, a title said what somebody may do. Where
// places decide it says nothing, so whoever is stored from then is a member with nothing open, and
// whoever belonged to other accounts alone is not on the team. The Owner is told who they are, and
// nobody else is.

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
)

// firstLook is the method of ownerFirstLook.
const firstLook = "firstLook"

// cameOver is everybody whom the answer can be about, by their bare id, each with the newest version
// of their row. Who is let in where places decide has a place in it, and who comes from before has
// none. A role or a tick that was ever given or taken away says that somebody has seen to them. here
// says whether they were ever in the organization.
//
// Whoever handed the instance on to the next Owner where places decide is a member with nothing open
// too, and comes from no other time. That handover writes, in this order, the person without the
// owner's role, their membership of the organization as active, and the organization. Where roles
// decide it ends the membership there, or leaves it as it is.
const cameOver = `WITH newest AS (
	SELECT DISTINCT ON (concept, id) concept, id AS whole, regexp_replace(id, '^v1:identity:user:', '') AS id, payload,
		regexp_replace(payload->>'userId', '^v1:identity:user:', '') AS person,
		payload->>'groupId' IN ('acct-self', 'v1:identity:group:acct-self') OR regexp_replace(payload->>'accountId', '^.*:', '') = 'self' AS here
	FROM "MemoryNodes" WHERE concept IN ('v1:identity:user', 'v1:identity:groupMembership', 'v1:rbac:tick', 'v1:rbac:personSet')
	ORDER BY concept, id, "createdAt" DESC)
SELECT u.id, coalesce(u.payload->>'displayName', ''), coalesce(u.payload->>'primaryEmail', ''),
	EXISTS (SELECT FROM newest m WHERE m.concept = 'v1:identity:groupMembership' AND m.person = u.id AND m.here)
FROM newest u WHERE u.concept = 'v1:identity:user' AND u.payload->>'active' = 'true' AND u.payload->>'deleted' IS DISTINCT FROM 'true'
	AND u.payload->>'place' IS NULL AND u.payload->>'role' IS DISTINCT FROM 'owner'
	AND NOT EXISTS (SELECT FROM newest t WHERE t.concept IN ('v1:rbac:tick', 'v1:rbac:personSet') AND t.person = u.id)
	AND NOT EXISTS (SELECT FROM (
			SELECT "createdAt" AS at, payload->>'role' AS role, lag(payload->>'role') OVER (ORDER BY "createdAt") AS had
			FROM "MemoryNodes" WHERE concept = 'v1:identity:user' AND id = u.whole) handed
		WHERE handed.had = 'owner' AND handed.role IS DISTINCT FROM 'owner' AND 'active' = (
			SELECT m.payload->>'status' FROM "MemoryNodes" m
			WHERE m.concept = 'v1:identity:groupMembership' AND m.id = 'v1:identity:groupMembership:acct-self-' || u.id AND m."createdAt" BETWEEN handed.at AND (
				SELECT min(a."createdAt") FROM "MemoryNodes" a WHERE a.concept = 'v1:accounts:account' AND a.id = 'v1:accounts:account:self' AND a."createdAt" >= handed.at)
			ORDER BY m."createdAt" DESC LIMIT 1))`

// hasManager says whether somebody is the Manager, suspended or not. Whoever was removed has no place.
const hasManager = `SELECT EXISTS (SELECT FROM (SELECT DISTINCT ON (id) payload FROM "MemoryNodes" WHERE concept = 'v1:identity:user' ORDER BY id, "createdAt" DESC) newest
	WHERE payload->>'place' = 'manager' AND payload->>'deleted' IS DISTINCT FROM 'true')`

// mostShown is how many of each are answered, for a page that shows them at once.
const mostShown = 200

type looked struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// whoCameOver answers the Owner who came over and has not been seen to. The
// Engine says where each of them stands now.
func (p *provider) whoCameOver(ctx context.Context, who caller, args map[string]any) (any, error) {
	if auth.BadgeCredential(ctx) || discovery.NeedsDataRight() || !discovery.InstanceOwnerIn(ctx, who.account, who.person) {
		return nil, memql.ErrCapabilityNotHeld
	}
	if len(args) > 0 {
		return nil, invalid("an input that this does not take")
	}
	if p.db == nil {
		return nil, discovery.NotRead(errors.New("people: no database"))
	}
	rows, err := p.db.QueryContext(ctx, cameOver)
	if err != nil {
		return nil, discovery.NotRead(err)
	}
	defer rows.Close()
	here := map[looked]bool{}
	for rows.Next() {
		var one looked
		var was bool
		if err := rows.Scan(&one.ID, &one.Name, &one.Email, &was); err != nil {
			return nil, discovery.NotRead(err)
		}
		here[one] = was
	}
	if err := rows.Err(); err != nil {
		return nil, discovery.NotRead(err)
	}
	members, elsewhere := []looked{}, []looked{}
	for one, was := range here {
		stands, err := p.engine.PersonsTicks(ctx, one.ID)
		if err != nil {
			return nil, discovery.NotRead(err)
		}
		if discovery.Shown(one.Name) == "" {
			one.Name = one.Email
		}
		switch {
		case !stands.Known || stands.Suspended:
		case stands.Place == auth.PlaceMember:
			members = append(members, one)
		case stands.Place == auth.PlaceNone && !was:
			elsewhere = append(elsewhere, one)
		}
	}
	more := false
	for _, list := range []*[]looked{&members, &elsewhere} {
		slices.SortFunc(*list, func(a, b looked) int {
			return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
		})
		if len(*list) > mostShown {
			*list, more = (*list)[:mostShown], true
		}
	}
	var manager bool
	if err := p.db.QueryRowContext(ctx, hasManager).Scan(&manager); err != nil {
		return nil, discovery.NotRead(err)
	}
	return map[string]any{"members": members, "elsewhere": elsewhere, "more": more, "manager": manager}, nil
}

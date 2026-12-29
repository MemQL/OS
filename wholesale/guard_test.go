package wholesale

// guard_test.go -- only the app's builtins write its rows.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/wholesale/decisions"
)

// The guard admits a write only at internal origin and under the permit of a
// builtin that decided on exactly that write. An application is written once,
// and a settings row stays with the account it is tied to.
func TestTheGuardAdmitsOnlyThePermittedWrite(t *testing.T) {
	permitted := func(mutation, concept, id string) context.Context {
		return context.WithValue(auth.ContextWithInternalOrigin(context.Background()), permitKey{}, permit{mutation, concept, id})
	}
	application := func(id string, prior map[string]any) *memql.GuardedWrite {
		return &memql.GuardedWrite{Concept: applicationConcept, ID: id, Mutation: "createApplicationRow", Prior: prior}
	}
	settings := func(held, supplied string) *memql.GuardedWrite {
		w := &memql.GuardedWrite{Concept: settingsConcept, ID: settingsConcept + ":" + theStore, Mutation: "setWholesaleSettingsRow",
			Supplied: map[string]any{"accountId": supplied}}
		if held != "-" {
			w.Prior = map[string]any{"accountId": held}
		}
		return w
	}
	decisionPermit := permitted("appendApplicationDecision", decisions.Concept, "sub-1-2")
	appPermit := permitted("createApplicationRow", applicationConcept, "sub-1")
	setPermit := permitted("setWholesaleSettingsRow", settingsConcept, theStore)
	notice := func(prior map[string]any) *memql.GuardedWrite {
		return &memql.GuardedWrite{Concept: noticeConcept, ID: "sub-1-received", Mutation: "recordApplicationNotice", Prior: prior}
	}
	noticePermit := permitted("recordApplicationNotice", noticeConcept, "sub-1-received")
	team := func(prior map[string]any) *memql.GuardedWrite {
		return &memql.GuardedWrite{Concept: teamConcept, ID: theStore, Mutation: "setWholesaleTeamRow", Prior: prior}
	}
	for _, c := range []struct {
		name    string
		ctx     context.Context
		write   *memql.GuardedWrite
		refused error
	}{
		{"the permitted application", appPermit, application(applicationConcept+":sub-1", nil), nil},
		{"the permitted application at its bare id", appPermit, application("sub-1", nil), nil},
		{"no permit", auth.ContextWithInternalOrigin(context.Background()), application("sub-1", nil), memql.ErrCapabilityNotHeld},
		{"no internal origin", context.WithValue(context.Background(), permitKey{}, permit{"createApplicationRow", applicationConcept, "sub-1"}),
			application("sub-1", nil), memql.ErrCapabilityNotHeld},
		{"a permit for another mutation", permitted("setWholesaleSettingsRow", applicationConcept, "sub-1"), application("sub-1", nil), memql.ErrCapabilityNotHeld},
		{"a permit for another concept", permitted("createApplicationRow", settingsConcept, "sub-1"), application("sub-1", nil), memql.ErrCapabilityNotHeld},
		{"a permit for another row", appPermit, application("sub-2", nil), memql.ErrCapabilityNotHeld},
		{"a permit naming no row", permitted("createApplicationRow", applicationConcept, ""), application("", nil), memql.ErrCapabilityNotHeld},
		{"a raw insert", appPermit, &memql.GuardedWrite{Concept: applicationConcept, ID: "sub-1"}, memql.ErrCapabilityNotHeld},
		{"an application written again", appPermit, application("sub-1", map[string]any{"storeId": theStore}), errWrittenOnce},
		{"a direct decision insert", auth.ContextWithInternalOrigin(context.Background()), &memql.GuardedWrite{Concept: decisions.Concept, ID: "sub-1-2", Mutation: "appendApplicationDecision"}, memql.ErrCapabilityNotHeld},
		{"a permitted outcome", decisionPermit, &memql.GuardedWrite{Concept: decisions.Concept, ID: "sub-1-2", Mutation: "appendApplicationDecision"}, nil},
		{"an outcome overwritten", decisionPermit, &memql.GuardedWrite{Concept: decisions.Concept, ID: "sub-1-2", Mutation: "appendApplicationDecision", Prior: map[string]any{"transition": "grantFailed"}}, errWrittenOnce},
		{"a direct notice insert", auth.ContextWithInternalOrigin(context.Background()), notice(nil), memql.ErrCapabilityNotHeld},
		{"a permitted notice", noticePermit, notice(nil), nil},
		{"a notice recorded again", noticePermit, notice(map[string]any{"status": "held"}), nil},
		{"a team named directly", auth.ContextWithInternalOrigin(context.Background()), team(nil), memql.ErrCapabilityNotHeld},
		{"a team named under the settings' permit", setPermit, team(nil), memql.ErrCapabilityNotHeld},
		{"a permitted team", permitted("setWholesaleTeamRow", teamConcept, theStore), team(map[string]any{"email": theTeam}), nil},
		{"a new settings row", setPermit, settings("-", theAccount), nil},
		{"a settings row in its account", setPermit, settings("self", theAccount), nil},
		{"a settings row tied for the first time", setPermit, settings("", theAccount), nil},
		{"a settings row moved to another account", setPermit, settings(theAccount, "v1:accounts:account:client-b"), memql.ErrCapabilityNotHeld},
	} {
		err := guardWrite(c.ctx, c.write)
		if c.refused == nil && err != nil || c.refused != nil && !errors.Is(err, c.refused) {
			t.Errorf("%s: %v, want %v", c.name, err, c.refused)
		}
	}
	if !errors.Is(errWrittenOnce, memql.ErrInvalidArgument) {
		t.Errorf("a second write of an application is refused as %v, want an invalid argument", errWrittenOnce)
	}
}

// Every record type the app declares has its guard and its organization
// boundary: the engine refuses a second registration of a guard.
func TestEveryConceptIsGuardedAndOwnedByAnOrganization(t *testing.T) {
	declared, err := tree.ReadFile("concepts.memql")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for line := range strings.SplitSeq(string(declared), "\n") {
		name, ok := strings.CutPrefix(line, "concept ")
		if !ok {
			continue
		}
		found++
		concept := "v1:wholesale:" + strings.TrimSuffix(name, " {")
		func() {
			defer func() {
				if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), "already has a write guard") {
					t.Errorf("%s: a second guard was not refused as one: %v", concept, r)
					memql.UnregisterWriteGuard(concept)
				}
			}()
			memql.RegisterWriteGuard(concept, guardWrite)
		}()
		if !memql.HasOrganizationBoundary(concept) {
			t.Errorf("%s has no organization boundary", concept)
		}
	}
	if found != 9 {
		t.Errorf("the app declares %d record types, want 9", found)
	}
}

// holding answers the guard's question for a writer who holds parts in the
// store's account and nowhere else, and records each question, as "account
// resource".
type holding struct {
	parts []string
	asked []string
}

func (h *holding) holds(account, resource string) bool {
	h.asked = append(h.asked, account+" "+resource)
	return account == theAccount && slices.Contains(h.parts, resource)
}

// A settings write that changes the fields its store declares asks its writer
// for the reveal part in the row's account, since the declaration says which
// fields are sealed; a writer with the manage part alone is refused. The lists
// are compared by what they say, not by how they are spelled, so a write that
// keeps them asks for nothing. Their order counts, and a list that is no
// declaration is a change.
func TestTheGuardAsksTheRevealPartOfAChangeOfTheDeclaredFields(t *testing.T) {
	discoverytest.BothWays(t, testTheGuardAsksTheRevealPartOfAChangeOfTheDeclaredFields)
}

func testTheGuardAsksTheRevealPartOfAChangeOfTheDeclaredFields(t *testing.T) {
	stored := asStored(t, sealingDeclaration()...)
	respelled := []any{
		map[string]any{"enum": []any{"A", "B"}, "name": "segment", "required": true, "sealed": false},
		map[string]any{"name": "taxId", "maxLength": int64(20), "sealed": true, "numeric": false},
	}
	unsealed := []any{
		map[string]any{"name": "segment", "required": true, "enum": []any{"A", "B"}},
		map[string]any{"name": "taxId", "maxLength": int64(20)},
	}
	row := func(decl any) map[string]any {
		r := map[string]any{"accountId": theAccount, "applicationsOpen": true}
		if decl != nil {
			r["applicationFields"] = decl
		}
		return r
	}
	manage := []string{"app:wholesale/manage"}
	reveal := []string{"app:wholesale/manage", "app:wholesale/reveal"}
	for _, c := range []struct {
		name       string
		prior, row map[string]any
		parts      []string
		changes    bool
		refused    bool
	}{
		{"the stored fields carried over", row(stored), row(stored), manage, false, false},
		{"the stored fields in another spelling", row(stored), row(respelled), manage, false, false},
		{"no fields before or after", row(nil), row(nil), manage, false, false},
		{"a new row that declares none", nil, row([]any{}), manage, false, false},
		{"a new row that declares fields", nil, row(stored), manage, true, true},
		{"a field unsealed", row(stored), row(unsealed), manage, true, true},
		{"the fields cleared", row(stored), row([]any{}), manage, true, true},
		{"the fields left out of the row", row(stored), row(nil), manage, true, true},
		{"the fields reordered", row(stored), row([]any{stored[1], stored[0]}), manage, true, true},
		{"a list that is no declaration", row(stored), row([]any{"taxId"}), manage, true, true},
		{"a field unsealed by a holder of the reveal part", row(stored), row(unsealed), reveal, true, false},
		{"a new row that declares fields, by a holder", nil, row(stored), reveal, true, false},
	} {
		h := &holding{parts: c.parts}
		err := checkDeclaredFields(c.prior, c.row, h.holds)
		if c.refused != (err != nil) || c.refused && !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v, want refused %v", c.name, err, c.refused)
		}
		var want []string
		if c.changes {
			want = []string{theAccount + " app:wholesale/reveal"}
		}
		if !slices.Equal(h.asked, want) {
			t.Errorf("%s: asked %v, want %v", c.name, h.asked, want)
		}
	}

	// Through the guard: a permitted write that would leave the row without
	// the fields it declares is refused to a developer signed in, whom a write
	// built here answers as holding no part, and admitted for the instance's
	// own run, a synthetic actor, which holds every part.
	permitted := func(ctx context.Context) context.Context {
		return context.WithValue(auth.ContextWithInternalOrigin(ctx), permitKey{}, permit{"setWholesaleSettingsRow", settingsConcept, theStore})
	}
	declaring := &memql.GuardedWrite{Concept: settingsConcept, ID: theStore, Mutation: "setWholesaleSettingsRow",
		Prior: row(stored), Supplied: map[string]any{"accountId": theAccount}}
	if err := guardWrite(permitted(signedIn(theDeveloper, auth.RoleDeveloper)), declaring); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a developer's write dropping the declared fields: %v, want the reveal part not held", err)
	}
	if err := guardWrite(permitted(auth.ContextWithSystemActor(context.Background(), "wholesale-test")), declaring); err != nil {
		t.Errorf("the instance's own write dropping the declared fields: %v", err)
	}
}

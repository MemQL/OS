package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	_ "github.com/MemQL/OS/discovery/reads" // opens the interface to every role
)

func TestListRefusals(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.do(context.Background(), opList, signIn(nil)); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("no session: %v", err)
	}
	// A session that names somebody else than its sign-in is not a person's own.
	forged := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), map[string]any{"sub": stranger}), &auth.AccessContext{UserId: owner, Role: auth.RoleOwner})
	if _, err := f.s.do(forged, opList, signIn(nil)); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a session on somebody's behalf: %v", err)
	}
	_, err := f.call(stranger, opList, signIn(nil))
	if !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), "no access to this account's screens") {
		t.Errorf("a person who is not in the account: %v", err)
	}
	if _, err := f.call(developer, opList, signIn(map[string]any{"accountId": "client-b"})); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a developer of another account: %v", err)
	}
	if _, err := f.call(owner, opList, signIn(map[string]any{"accountId": "nosuch"})); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("an account that does not exist: %v", err)
	}
	for _, bad := range []map[string]any{
		{"screen": "identity/nosuch"},
		{"screen": ""},
		{"screen": nil},
		{"accountId": "v1:identity:user:owner-one"},
		{"accountId": ""},
		{"accountId": 7},
	} {
		if _, err := f.call(owner, opList, signIn(bad)); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%v: want a bad argument, got %v", bad, err)
		}
	}
	// The engine not answering is not a refusal.
	f.people.broken = errors.New("the accounts cannot be read")
	if _, err := f.call(owner, opList, signIn(nil)); err == nil || errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a failed read of the accounts: %v", err)
	}
}

// With the two owner roles apart, the primary account names its owners by
// them. Owning the organization takes from nobody what their cluster role
// opens, and opens nothing by itself.
func TestAnOwnersClusterRoleSaysWhoMayChangeScreens(t *testing.T) {
	discoverytest.BothWays(t, testAnOwnersClusterRoleSaysWhoMayChangeScreens)
}

func testAnOwnersClusterRoleSaysWhoMayChangeScreens(t *testing.T) {
	for _, tc := range []struct {
		label   string
		cluster auth.Role
		want    bool
	}{
		{"instance-owner", auth.RoleOwner, true},
		{"organization-owner", auth.RoleDeveloper, true},
		{"organization-owner", auth.RoleAdmin, false},
		{"organization-owner", "viewer", false},
	} {
		f := newFixture(t)
		f.people.accounts[owner] = []memql.PersonAccount{{AccountID: "self", Primary: true, Role: tc.label, ClusterRole: tc.cluster}}
		if got := f.must(owner, opList, signIn(nil)).MayManage; got != tc.want {
			t.Errorf("%s with the cluster role %s: may change screens %v", tc.label, tc.cluster, got)
		}
	}
}

func TestEitherFormOfTheAccount(t *testing.T) {
	f := newFixture(t)
	short := f.must(viewer, opList, signIn(nil))
	long := f.must(viewer, opList, signIn(map[string]any{"accountId": "v1:accounts:account:self"}))
	if short.AccountID != primaryAccount || long.AccountID != primaryAccount || short.Default != long.Default {
		t.Errorf("self answers %s %s, the full id %s %s", short.AccountID, short.Default, long.AccountID, long.Default)
	}
}

func TestWriteGuard(t *testing.T) {
	const account = primaryAccount
	id := voteRowID(account, "identity/sign-in", strings.Repeat("a", 64), viewer)
	row := map[string]any{"accountId": account, "screen": "identity/sign-in"}
	ok := permit{account: account, mutation: saveVote, id: id}
	internal := func(p *permit) context.Context {
		ctx := auth.ContextWithInternalOrigin(context.Background())
		if p != nil {
			ctx = context.WithValue(ctx, permitKey{}, *p)
		}
		return ctx
	}
	yes := func(string, string, string) bool { return true }
	write := attempt{concept: voteConcept, id: id, mutation: saveVote, row: row}
	if err := checkWrite(internal(&ok), write, yes); err != nil {
		t.Fatalf("the write the store means is refused: %v", err)
	}
	again := write
	again.prior = map[string]any{"accountId": account}
	if err := checkWrite(internal(&ok), again, yes); err != nil {
		t.Fatalf("a second vote onto the same row is refused: %v", err)
	}
	other := func(change func(*permit)) *permit {
		p := ok
		change(&p)
		return &p
	}
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		write   attempt
		capable func(string, string, string) bool
	}{
		{"no permit", internal(nil), write, yes},
		{"a permit for another mutation", internal(other(func(p *permit) { p.mutation = saveChoice })), write, yes},
		{"a permit for another id", internal(other(func(p *permit) { p.id = voteRowID(account, "identity/sign-in", strings.Repeat("b", 64), viewer) })), write, yes},
		{"a permit for another account", internal(other(func(p *permit) { p.account = otherAccount })), write, yes},
		{"an origin that is not internal", context.WithValue(context.Background(), permitKey{}, ok), write, yes},
		{"onto a row of another account", internal(&ok), attempt{concept: voteConcept, id: id, mutation: saveVote, row: row, prior: map[string]any{"accountId": otherAccount}}, yes},
		{"a mutation of another concept", internal(&ok), attempt{concept: choiceConcept, id: id, mutation: saveVote, row: row}, yes},
		{"a direct write", internal(other(func(p *permit) { p.mutation = "" })), attempt{concept: voteConcept, id: id, row: row}, yes},
		{"a writer who may not use the interface there", internal(&ok), write, func(string, string, string) bool { return false }},
	} {
		if err := checkWrite(tc.ctx, tc.write, tc.capable); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// A version is written once.
	vid := versionRowID(account, "identity/sign-in", strings.Repeat("a", 64))
	p := permit{account: account, mutation: saveVersion, id: vid}
	twice := attempt{concept: versionConcept, id: vid, mutation: saveVersion, row: row, prior: map[string]any{"accountId": account}}
	if err := checkWrite(internal(&p), twice, yes); err == nil {
		t.Error("a version was written twice")
	}
	// The engine's own guard entry refuses a write it was not told about.
	if err := guardWrite(context.Background(), &memql.GuardedWrite{Concept: voteConcept, ID: id, Mutation: saveVote}); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("the guard let through a write with no permit: %v", err)
	}
}

// A read the engine cut short is noted, not answered: the store neither
// answers from it nor writes, and does not call it a refusal.
func TestAReadCutShortIsNotAnswered(t *testing.T) {
	discoverytest.BothWays(t, testAReadCutShortIsNotAnswered)
}

func testAReadCutShortIsNotAnswered(t *testing.T) {
	blink := errors.New("a membership read failed")
	for _, moment := range []string{"membership", "rows"} {
		for _, op := range []string{opList, opGenerate} {
			f := newFixture(t)
			if moment == "membership" {
				f.people.blink = blink
			} else {
				f.rows.blink = blink
			}
			l, err := f.call(owner, op, signIn(nil))
			if !errors.Is(err, blink) || errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("%s cut short, %s: answered %d versions, error %v", moment, op, len(l.Versions), err)
			}
			if n := len(f.rows.seen()); n != 0 {
				t.Errorf("%s cut short, %s: %d writes", moment, op, n)
			}
		}
	}
}

// The look and the view enter through the same guarded check: a membership
// read cut short is returned as it is, never as a refusal, and nothing is
// written.
func TestAReadCutShortIsNotAnsweredForTheLookAndTheView(t *testing.T) {
	blink := errors.New("a membership read failed")
	for name, run := range map[string]func(f *fixture) (any, error){
		"interfaceAppearanceRead": func(f *fixture) (any, error) { return f.appearance(owner, opAppearanceRead, self(nil)) },
		"interfaceAppearanceSet": func(f *fixture) (any, error) {
			return f.appearance(owner, opAppearanceSet, self(map[string]any{"look": "paper", "draw": "plain"}))
		},
		"interfaceViewRead": func(f *fixture) (any, error) { return f.s.viewRead(as(owner), signIn(nil)) },
	} {
		f := newFixture(t)
		f.people.blink = blink
		answer, err := run(f)
		if !errors.Is(err, blink) || errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: answered %+v, error %v", name, answer, err)
		}
		if n := len(f.rows.seen()); n != 0 {
			t.Errorf("%s: %d writes", name, n)
		}
	}
}

// Whoever may use an account's screens is let in, or is told that something could
// not be read. They are not told that the screens are not theirs.
func TestNoScreenIsRefusedForWhatWasNotRead(t *testing.T) {
	discoverytest.BothWays(t, testNoScreenIsRefusedForWhatWasNotRead)
}

func testNoScreenIsRefusedForWhatWasNotRead(t *testing.T) {
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper, auth.RoleAdmin, auth.RoleWriter} {
		s := &service{people: discoverytest.Instance(t, role, false, "", discoverytest.Ticked(discoverytest.Person, "branding/see")...)}
		for _, account := range discoverytest.Accounts() {
			discoverytest.NeverRefused(t, fmt.Sprintf("the screens of %s for its %s", account, role), discoverytest.CallIn(role, account, nil), func(ctx context.Context) error {
				_, _, _, err := s.enter(ctx, "v1:accounts:account:"+account)
				return err
			})
		}
	}
}

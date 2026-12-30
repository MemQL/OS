package fleet

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/queue"
)

// Whoever came in by the link of an invitation may be another than the one it was for. What
// they did in Fleet by then must not go on once the person has shown that the address is
// theirs: a code gives a machine a key that has no end, "Add machine" stays pressed for half an
// hour, and what is lent stays lent. So they get none of that, nor does a stream of theirs from
// before. Nothing changes for anybody else, nor for them in the rest of Fleet. Who asks
// through an assistant, as a page does, is told in one sentence what to do.
func TestNothingThatLastsBeforeAnAddressIsShown(t *testing.T) {
	discoverytest.BothWays(t, testNothingThatLastsBeforeAnAddressIsShown)
}

func testNothingThatLastsBeforeAnAddressIsShown(t *testing.T) {
	lasts := []string{"workstationProfile", "workstationReserve", "workstationDownload", "workstationCancel", "workstationRebuild", "expect", "lend", "lendSays", "pair", "share"}
	ended := errors.New("the credential has ended")
	seeds, err := tree.ReadFile("seeds.memql")
	if err != nil {
		t.Fatal(err)
	}
	var grants []discoverytest.Row
	for _, seed := range regexp.MustCompile(`seed capability (\S+) \{ roleSlug: "(\w+)" verb: "(\w+)" resourceType: "([^"]+)"`).FindAllStringSubmatch(string(seeds), -1) {
		grants = append(grants, discoverytest.Row{Kind: "v1:rbac:capability", ID: seed[1], Fields: map[string]any{"roleSlug": seed[2], "verb": seed[3], "resourceType": seed[4]}})
	}
	// outcome is what somebody is answered to a call, and whether Fleet's storage was opened.
	type outcome struct {
		err    error
		opened bool
	}
	calls := func(person map[string]any, over context.Context, stands error) map[string]outcome {
		t.Helper()
		p, store := withOneMachine(t)
		store.stored = bytes.ReplaceAll(store.stored, []byte(`"self"`), []byte(`"self"`))
		row := discoverytest.Row{Kind: "v1:identity:user", ID: discoverytest.Person, Fields: map[string]any{"role": "owner", "active": true, "displayName": "A Person", "primaryEmail": "person@example.test"}}
		for name, value := range person {
			row.Fields[name] = value
		}
		p.people = namesakes{{Kind: queue.Person, who: "u3", Name: "Ben Ito", Detail: "ben@example.test"}}
		p.engine = discoverytest.Instance(t, auth.RoleOwner, false, "", append(slices.Clone(grants), row)...)
		if err := p.engine.RegisterIntegration(p); err != nil {
			t.Fatal(err)
		}
		ctx := auth.ContextWithCredentialStanding(over, discoverytest.Person, func() error { return stands })
		answers := map[string]outcome{}
		for _, f := range p.engine.Functions().List() {
			method, ok := strings.CutPrefix(f.Executor, "integration.fleet.")
			if !ok {
				continue
			}
			text, err := parser.RenderCall("builtin "+f.Name, asked[method])
			if err != nil {
				t.Fatal(err)
			}
			store.opened = 0
			_, err = p.engine.Execute(ctx, text)
			answers[method] = outcome{err, store.opened > 0}
		}
		if len(answers) != len(operations) {
			t.Fatalf("%d operations are called, and there are %d", len(answers), len(operations))
		}
		return answers
	}
	marks := fleetsMarks(t)
	for _, name := range []string{"fleetExpect.add", "fleetLend.share"} {
		if own := marks[name].Offered.Action.Refusals; len(own) != 1 || own[0] != (discovery.OfferedRefusal{Code: memql.ErrOwnAddressNotShown.Code, As: discovery.NotPossible,
			Says: "Sign in once by email or with your work account first: until then you can't add a machine or share one."}) {
			t.Errorf("%s is refused in the words %+v", name, own)
		}
	}
	theirs := discoverytest.CallIn(auth.RoleOwner, "self", nil)
	byALink := map[string]any{"letInBy": "an-invitation"}
	shown := map[string]any{"letInBy": "an-invitation", "addressShownAt": "2026-12-24T10:00:00Z"}
	before := calls(nil, theirs, nil)
	for method, was := range before {
		// There is no ticket to cancel, and nothing else is refused to the owner of all of it.
		if method != "cancel" && was.err != nil || !was.opened {
			t.Errorf("%s of somebody without a mark: %v, with the storage opened: %v", method, was.err, was.opened)
		}
	}
	for who, c := range map[string]struct {
		person  map[string]any
		stands  error
		refused func(error) bool
	}{
		"whoever came in by a link": {byALink, nil, func(err error) bool {
			refusal := (*memql.BuiltinRefusal)(nil)
			return errors.As(err, &refusal) && refusal.Code == memql.ErrOwnAddressNotShown.Code
		}},
		"their stream from before the address was shown": {shown, ended, func(err error) bool { return errors.Is(err, ended) }},
		"their sign-in that showed it":                   {shown, nil, nil},
	} {
		for method, got := range calls(c.person, theirs, c.stands) {
			if c.refused != nil && slices.Contains(lasts, method) {
				if !c.refused(got.err) || got.opened {
					t.Errorf("%s of %s: %v, with the storage opened: %v", method, who, got.err, got.opened)
				}
			} else if was := before[method]; got.opened != was.opened || (got.err == nil) != (was.err == nil) {
				t.Errorf("%s of %s: %v, with the storage opened: %v; and %v, %v without a mark", method, who, got.err, got.opened, was.err, was.opened)
			}
		}
	}
	// A badge at a shared terminal and a program that runs for a person get nothing from Fleet.
	// Of what lasts they hear where roles decide that it takes the person, signed in as
	// themselves. Where places decide they have no permission here at all.
	for _, class := range []string{"badge", "app_session"} {
		claims := map[string]any{"sub": discoverytest.Person, "sid": "s1", "class": class, "role": "developer", "role_ceiling": "developer"}
		for method, got := range calls(nil, auth.ContextWithAccess(auth.ContextWithClaims(theirs, claims), auth.FallbackFromClaims(claims)), nil) {
			// The developer role cannot write profiles even in a personal session.
			if method == "workstationProfile" && !auth.PlacesDecide() {
				if got.err == nil || got.opened || auth.IsPersonSessionRequired(got.err) {
					t.Errorf("profile access by %s: %v, opened %v", class, got.err, got.opened)
				}
				continue
			}
			asPerson := discovery.ByPlace(func() bool { return slices.Contains(lasts, method) }, func() bool { return auth.IsPersonSessionRequired(got.err) })
			if got.err == nil || got.opened || auth.IsPersonSessionRequired(got.err) != asPerson {
				t.Errorf("%s of a caller of the class %s: %v, with the storage opened: %v", method, class, got.err, got.opened)
			}
		}
	}
}

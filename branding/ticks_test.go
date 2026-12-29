package branding

// ticks_test.go -- the look where places decide: whoever is ticked for it sees it, and whoever
// is ticked to change it changes it. Whose title the person has says nothing there.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func theTeam(t *testing.T) *service {
	t.Helper()
	t.Cleanup(auth.SetPlacesDecide(true))
	rows := slices.Concat(
		discoverytest.OnTheTeam("sees", auth.PlaceMember, "branding/see"),
		discoverytest.OnTheTeam("changes", auth.PlaceMember, "branding/see", "branding/change"),
		discoverytest.OnTheTeam("nothing", auth.PlaceMember, "deployables/see"),
		discoverytest.OnTheTeam("manages", auth.PlaceManager),
		[]discoverytest.Row{
			{Kind: "v1:accounts:account", ID: "self", Fields: map[string]any{"name": "Example", "status": "active", "configuredAt": "2026-01-01T00:00:00Z",
				"ownerUserId": "v1:identity:user:" + discoverytest.Person}},
			{Kind: kitConcept, ID: "harbor", Fields: storedKit()},
			{Kind: defaultConcept, ID: "self", Fields: map[string]any{"accountId": primaryAccount, "kitId": kitConcept + ":harbor"}},
		})
	s := &service{engine: discoverytest.Instance(t, auth.RoleOwner, false, "", rows...)}
	if err := s.engine.RegisterIntegration(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func storedKit() map[string]any {
	k := starterKit(primaryAccount, "Harbor")
	k.Revision = "r1"
	return k.fields()
}

func TestTheLookGoesByItsPermissions(t *testing.T) {
	s := theTeam(t)
	for who, may := range map[string]struct{ see, change bool }{
		discoverytest.Person: {true, true}, "manages": {true, true}, "changes": {true, true}, "sees": {true, false}, "nothing": {false, false},
	} {
		role := map[string]auth.Role{discoverytest.Person: auth.RoleOwner, "manages": auth.RoleManager}[who]
		if role == "" {
			role = auth.RoleMember
		}
		ctx := discoverytest.CallOf("v1:identity:user:"+who, role, "self", nil)
		listed, err := discoverytest.Builtin(ctx, s.engine, "brandKitResolve", map[string]any{"accountId": "self"})
		if may.see && (err != nil || listed["name"] != "Harbor" || listed["isDefault"] != true) || !may.see && !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s reads the default kit: %v, %v", who, listed, err)
		}
		_, _, _, err = s.admit(ctx, "v1:identity:user:"+who, primaryAccount, true)
		if may.change != (err == nil) || err != nil && !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s changes the look: %v", who, err)
		}
		if who == "sees" && !strings.Contains(err.Error(), `"Change the look"`) {
			t.Errorf("%s is told %v", who, err)
		}
		// The catalogue offers what the handlers let through.
		r := discovery.Request{Engine: s.engine, Session: memql.DiscoverySession{Person: "v1:identity:user:" + who, Account: memql.PersonAccount{AccountID: "self", Primary: true}},
			Target: discovery.Target{ID: "harbor", Kind: "kit"}}
		asking := discovery.Asking(ctx)
		r.Facts = inspectKit(asking, r)
		if got := mayReadKit(asking, r); got != may.see {
			t.Errorf("%s is offered to read a kit: %v", who, got)
		}
		if got := mayCreateKit(asking, r); got != may.change {
			t.Errorf("%s is offered to make a kit: %v", who, got)
		}
	}
}

// A right that could not be read is no refusal.
func TestNoLookIsRefusedByPlaceForWhatWasNotRead(t *testing.T) {
	s := theTeam(t)
	for _, write := range []bool{false, true} {
		discoverytest.NeverRefused(t, "the look", discoverytest.CallOf("v1:identity:user:changes", auth.RoleMember, "self", nil), func(ctx context.Context) error {
			_, _, _, err := s.admit(ctx, "v1:identity:user:changes", primaryAccount, write)
			return err
		})
	}
}

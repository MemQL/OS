package deployables

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

const self = "v1:accounts:account:self"

// holding answers for the parts a writer holds in each account, and records
// every account and resource it was asked about.
type holding struct {
	held  map[string][]string // account -> parts held there
	asked []string            // "account resource", in order
}

func (h *holding) holds(account, resource string) bool {
	h.asked = append(h.asked, account+" "+resource)
	for _, part := range h.held[account] {
		if "app:deployables/"+part == resource {
			return true
		}
	}
	return false
}

func in(account string, parts ...string) map[string][]string {
	return map[string][]string{account: parts}
}

func TestCheckSiteWriteSettings(t *testing.T) {
	discoverytest.BothWays(t, testCheckSiteWriteSettings)
}

func testCheckSiteWriteSettings(t *testing.T) {
	start := map[string]any{"apiBase": "https://api.example.test/v1"}
	many := map[string]any{}
	for i := range 65 {
		many[fmt.Sprintf("k%d", i)] = ""
	}
	site := func(settings any) map[string]any {
		return map[string]any{"accountId": self, "sandboxSettings": settings}
	}
	for _, tc := range []struct {
		name    string
		prior   map[string]any
		row     map[string]any
		holds   bool
		refusal string // "" for accepted; else what the refusal names
		notHeld bool   // the refusal is the capability's
		asked   bool   // the preview part was asked for
	}{
		{"settings untouched, no permission asked", site(start), site(map[string]any{"apiBase": "https://api.example.test/v1"}), false, "", false, false},
		{"a create without settings", nil, site(nil), false, "", false, false},
		{"a change by a holder", site(start), site(map[string]any{"apiBase": "x"}), true, "", false, true},
		{"cleared by a holder", site(start), site(map[string]any{}), true, "", false, true},
		{"a change without the preview part", site(start), site(map[string]any{"apiBase": "x"}), false, "app:deployables/preview", true, true},
		{"a create with settings without the part", nil, site(start), false, "app:deployables/preview", true, true},
		{"a key a bundle cannot read", site(start), site(map[string]any{"display-label": "x"}), true, `"display-label"`, false, false},
		{"a key starting with a digit", site(start), site(map[string]any{"1a": "x"}), true, `"1a"`, false, false},
		{"a key of 65 characters", site(start), site(map[string]any{strings.Repeat("a", 65): "x"}), true, "invalid settings key", false, false},
		{"a key ending in Ref", site(start), site(map[string]any{"tokenRef": "x"}), true, `"tokenRef"`, false, false},
		{"a value that is not a string", site(start), site(map[string]any{"a": 1.0}), true, `"a"`, false, false},
		{"a value of 2049 characters", site(start), site(map[string]any{"a": strings.Repeat("é", 2049)}), true, `"a"`, false, false},
		{"a value of 2048 characters", site(start), site(map[string]any{"a": strings.Repeat("é", 2048)}), true, "", false, true},
		{"65 keys", site(start), site(many), true, "65 keys", false, false},
		{"not an object", site(start), site("x"), true, "not an object", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &holding{}
			if tc.holds {
				h.held = in(self, "preview")
			}
			var want []string
			if tc.prior == nil && !discovery.NeedsDataRight() {
				// Where places decide, whoever makes a website may build.
				h.held, want = in(self, append(h.held[self], "deploy")...), []string{self + " app:deployables/deploy"}
			}
			err := checkSiteWrite(tc.prior, tc.row, h.holds)
			if (err == nil) != (tc.refusal == "") || (err != nil && !strings.Contains(err.Error(), tc.refusal)) {
				t.Errorf("got %v, want a refusal naming %q", err, tc.refusal)
			}
			if errors.Is(err, memql.ErrCapabilityNotHeld) != tc.notHeld {
				t.Errorf("%v is the capability's refusal: %v, want %v", err, !tc.notHeld, tc.notHeld)
			}
			if tc.asked {
				want = append(want, self+" app:deployables/preview")
			}
			if fmt.Sprint(h.asked) != fmt.Sprint(want) {
				t.Errorf("asked %v, want %v", h.asked, want)
			}
		})
	}
}

// The parts a change to each field of a site asks: a refused write names the
// part it needed, and a write holding one of the alternatives passes.
func TestCheckSiteWriteFieldParts(t *testing.T) {
	discoverytest.BothWays(t, testCheckSiteWriteFieldParts)
}

func testCheckSiteWriteFieldParts(t *testing.T) {
	const other = "v1:accounts:account:other"
	live := func(changes map[string]any) map[string]any {
		row := map[string]any{
			"accountId":             self,
			"ownerUserId":           "v1:identity:user:owner",
			"hostname":              "shop.example.test",
			"kind":                  "spa",
			"status":                "live",
			"bundleRef":             "blob://sites/s1/v1/",
			"candidateRef":          "blob://sites/s1/v2/",
			"candidateArtifactId":   "v1:library:artifact:a2",
			"binding":               map[string]any{"storeId": "v1:deployables:store:st1"},
			"previewBinding":        map[string]any{"storeId": "v1:deployables:store:st1"},
			"packageId":             "v1:deployables:package:p1",
			"packageDeployableName": "web",
			"settings":              map[string]any{"apiBase": "https://api.example.test"},
			"storeSettings":         map[string]any{"st1": map[string]any{"clientId": "c1"}},
			"sandboxSettings":       map[string]any{"apiBase": "https://sandbox.example.test"},
		}
		maps.Copy(row, changes)
		return row
	}
	draft := func(changes map[string]any) map[string]any {
		row := map[string]any{"accountId": self, "hostname": "shop.example.test", "kind": "spa", "status": "draft", "bundleRef": ""}
		maps.Copy(row, changes)
		return row
	}
	all := in(self, "deploy", "publish", "preview", "store")
	// Where places decide, what visitors get is the publisher's alone, and what a store is given
	// here goes with its connection. Whoever makes a website may build.
	serves, deployer, stores, storeParts := "app:deployables/deploy or app:deployables/publish", "", "app:deployables/publish", in(self, "deploy", "preview", "store")
	var creates map[string][]string
	if !discovery.NeedsDataRight() {
		serves, deployer, stores, storeParts = "requires execute on app:deployables/publish", "app:deployables/publish", "app:deployables/store", in(self, "deploy", "preview", "publish")
		creates = in(self, "deploy")
	}
	for _, tc := range []struct {
		name    string
		prior   map[string]any
		row     map[string]any
		held    map[string][]string
		refusal string // "" for accepted; else the parts the refusal names
	}{
		{"an empty draft is ordinary data", nil, draft(nil), creates, ""},
		{"a draft created serving a bundle", nil, draft(map[string]any{"bundleRef": "blob://sites/s1/v1/"}), in(self, append([]string{"preview", "store"}, creates[self]...)...), serves},
		{"a draft created serving a bundle by a deployer", nil, draft(map[string]any{"bundleRef": "blob://sites/s1/v1/"}), in(self, "deploy"), deployer},
		{"a site created live", nil, draft(map[string]any{"status": "live"}), in(self, "deploy", "preview", "store"), "app:deployables/publish"},
		{"a site created with a candidate", nil, draft(map[string]any{"candidateRef": "blob://sites/s1/v2/"}), in(self, "deploy", "publish", "store"), "app:deployables/preview"},
		{"a site created bound to a store", nil, draft(map[string]any{"binding": map[string]any{"storeId": "st1"}}), in(self, "deploy", "publish", "preview"), "app:deployables/store"},
		{"a write that changes nothing", live(nil), live(nil), nil, ""},
		{"the served bundle changed", live(nil), live(map[string]any{"bundleRef": "blob://sites/s1/v3/"}), in(self, "preview", "store"), serves},
		{"the served bundle changed by a publisher", live(nil), live(map[string]any{"bundleRef": "blob://sites/s1/v3/"}), in(self, "publish"), ""},
		{"the served bundle cleared", live(nil), live(map[string]any{"bundleRef": ""}), in(self, "preview"), serves},
		{"going live", draft(nil), draft(map[string]any{"status": "live"}), in(self, "deploy", "preview", "store"), "app:deployables/publish"},
		{"going live by a publisher", draft(nil), draft(map[string]any{"status": "live"}), in(self, "publish"), ""},
		{"paused", live(nil), live(map[string]any{"status": "disabled"}), in(self, "deploy"), "app:deployables/publish"},
		{"taken back to draft by a publisher", live(nil), live(map[string]any{"status": "draft"}), in(self, "publish"), ""},
		{"archived", live(nil), live(map[string]any{"status": "archived"}), all, "app:deployables/retire"},
		{"deleted", live(nil), live(map[string]any{"deleted": true}), all, "app:deployables/retire"},
		{"production settings", live(nil), live(map[string]any{"settings": map[string]any{"apiBase": "x"}}), in(self, "deploy", "preview", "store"), "app:deployables/publish"},
		{"production settings by a publisher", live(nil), live(map[string]any{"settings": map[string]any{"apiBase": "x"}}), in(self, "publish"), ""},
		{"store settings", live(nil), live(map[string]any{"storeSettings": map[string]any{}}), storeParts, stores},
		{"the store binding", live(nil), live(map[string]any{"binding": map[string]any{"storeId": "st2"}}), in(self, "deploy", "publish", "preview"), "app:deployables/store"},
		{"the store binding by a store holder", live(nil), live(map[string]any{"binding": map[string]any{"storeId": "st2"}}), in(self, "store"), ""},
		{"the same store written bare", live(nil), live(map[string]any{"binding": map[string]any{"storeId": "st1"}}), nil, ""},
		{"the preview store", live(nil), live(map[string]any{"previewBinding": nil}), in(self, "deploy", "publish", "preview"), "app:deployables/store"},
		{"sandbox settings", live(nil), live(map[string]any{"sandboxSettings": map[string]any{"apiBase": "x"}}), in(self, "deploy", "publish", "store"), "app:deployables/preview"},
		{"a candidate selected", live(nil), live(map[string]any{"candidateRef": "blob://sites/s1/v3/"}), in(self, "deploy", "publish", "store"), "app:deployables/preview"},
		{"the candidate promoted by a publisher", live(nil), live(map[string]any{"bundleRef": "blob://sites/s1/v2/", "candidateRef": ""}), in(self, "publish"), ""},
		{"the candidate promoted by a previewer", live(nil), live(map[string]any{"bundleRef": "blob://sites/s1/v2/", "candidateRef": ""}), in(self, "preview"), serves},
		{"the candidate's artifact", live(nil), live(map[string]any{"candidateArtifactId": "a3"}), in(self, "publish", "store"), "app:deployables/deploy or app:deployables/preview"},
		{"the hostname", live(nil), live(map[string]any{"hostname": "other.example.test"}), in(self, "deploy", "preview", "store"), "app:deployables/publish"},
		{"the kind", live(nil), live(map[string]any{"kind": "static"}), in(self, "deploy", "preview", "store"), "app:deployables/publish"},
		{"the resolution tail", live(nil), live(map[string]any{"resolutionTail": "not_found"}), in(self, "deploy", "preview", "store"), "app:deployables/publish"},
		{"the owner", live(nil), live(map[string]any{"ownerUserId": "v1:identity:user:dev"}), in(self, "deploy", "preview", "store"), "app:deployables/publish"},
		{"the same owner written bare", live(nil), live(map[string]any{"ownerUserId": "owner"}), nil, ""},
		{"the package", live(nil), live(map[string]any{"packageId": "p2"}), in(self, "preview", "store"), "app:deployables/deploy or app:deployables/publish"},
		{"the package deployable", live(nil), live(map[string]any{"packageDeployableName": "docs"}), in(self, "preview", "store"), "app:deployables/deploy or app:deployables/publish"},
		{"moved alone", live(nil), live(map[string]any{"accountId": other}), nil, ""},
		{"moved with a protected change, held only where it goes", live(nil), live(map[string]any{"accountId": other, "settings": map[string]any{}}), in(other, "publish"), `app:deployables/publish in account "` + self + `"`},
		{"moved with a protected change, held only where it was", live(nil), live(map[string]any{"accountId": other, "settings": map[string]any{}}), in(self, "publish"), `app:deployables/publish in account "` + other + `"`},
		{"moved with a protected change, held in both", live(nil), live(map[string]any{"accountId": other, "settings": map[string]any{}}), map[string][]string{self: {"publish"}, other: {"publish"}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &holding{held: tc.held}
			err := checkSiteWrite(tc.prior, tc.row, h.holds)
			if (err == nil) != (tc.refusal == "") || (err != nil && !strings.Contains(err.Error(), tc.refusal)) {
				t.Errorf("got %v, want a refusal naming %q", err, tc.refusal)
			}
			if err != nil && !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("%v is not the capability's refusal", err)
			}
		})
	}
}

// Switching a site's forms and reads on or off is the publish part's: it
// changes what visitors can reach.
func TestShopperFormsChangeAsksPublish(t *testing.T) {
	prior := map[string]any{"accountId": self, "hostname": "shop.example.test", "kind": "spa", "status": "live", "bundleRef": "blob://sites/s1/v1/"}
	row := map[string]any{"accountId": self, "hostname": "shop.example.test", "kind": "spa", "status": "live", "bundleRef": "blob://sites/s1/v1/", "shopperForms": true}
	h := &holding{held: in(self, "deploy", "preview", "store")}
	err := checkSiteWrite(prior, row, h.holds)
	if err == nil || !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), "app:deployables/publish") {
		t.Errorf("without publish: %v", err)
	}
	h = &holding{held: in(self, "publish")}
	if err := checkSiteWrite(prior, row, h.holds); err != nil {
		t.Errorf("with publish: %v", err)
	}
	off := map[string]any{"accountId": self, "hostname": "shop.example.test", "kind": "spa", "status": "live", "bundleRef": "blob://sites/s1/v1/", "shopperForms": false}
	h = &holding{held: in(self, "deploy")}
	if err := checkSiteWrite(row, off, h.holds); err == nil {
		t.Error("switching off without publish was allowed")
	}
}

// The site's guard and its organization are registered with the tree: the
// engine refuses a second registration of either.
func TestTheSiteIsRegisteredOnce(t *testing.T) {
	for name, again := range map[string]func(){
		"write guard":        func() { memql.RegisterWriteGuard("v1:deployables:site", guardSite) },
		"organization owned": func() { memql.RegisterOrganizationOwned("v1:deployables:site", "app:deployables") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: a second registration passed, so init registered none", name)
				}
			}()
			again()
		}()
	}
}

// Outside a node the engine gives a guard no answer about an account, so the
// guard itself refuses a person's change and passes a write that makes none.
// The instance's own work is not a person's and is not asked.
func TestGuardSiteAsksTheEngine(t *testing.T) {
	discoverytest.RolesDecide(t)
	changed := func(system bool) *memql.GuardedWrite {
		w := &memql.GuardedWrite{Prior: map[string]any{"accountId": self, "sandboxSettings": map[string]any{"a": "b"}}}
		w.Writer.System = system
		return w
	}
	if err := guardSite(context.Background(), &memql.GuardedWrite{}); err != nil {
		t.Errorf("a write that changes nothing: %v", err)
	}
	for _, c := range []struct {
		name   string
		ctx    context.Context
		system bool
		exempt bool
	}{
		{"a person, with no answer from the engine", context.Background(), false, false},
		{"the instance's own run", auth.ContextWithSystemActor(context.Background(), "siteSeed"), true, true},
		{"an automation run for a person who holds no part", auth.ContextWithUserActor(context.Background(), "v1:identity:user:p1"), true, false},
		{"a system writer with no access context", context.Background(), true, false},
	} {
		err := guardSite(c.ctx, changed(c.system))
		if c.exempt && err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
		}
		if !c.exempt && !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: want %v, got %v", c.name, memql.ErrCapabilityNotHeld, err)
		}
	}
}

func TestTheInstancesOwnRunStillChecksSettings(t *testing.T) {
	holds := holdsFor(auth.ContextWithSystemActor(context.Background(), "siteSeed"), &memql.GuardedWrite{})
	if !holds(self, "app:deployables/preview") {
		t.Fatal("the instance's own run is asked for a part")
	}
	bad := map[string]any{"accountId": self, "sandboxSettings": map[string]any{"apiRef": "x"}}
	if err := checkSiteWrite(nil, bad, holds); err == nil || errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("invalid settings from the instance's own run: %v", err)
	}
}

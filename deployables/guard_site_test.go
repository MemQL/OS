package deployables

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

func TestCheckSiteWrite(t *testing.T) {
	start := map[string]any{"apiBase": "https://api.example.test/v1"}
	many := map[string]any{}
	for i := range 65 {
		many[fmt.Sprintf("k%d", i)] = ""
	}
	site := func(settings any) map[string]any {
		return map[string]any{"accountId": "v1:accounts:account:self", "sandboxSettings": settings}
	}
	for _, tc := range []struct {
		name     string
		prior    map[string]any
		row      map[string]any
		holds    bool
		refusal  string // "" for accepted; else what the refusal names
		notHeld  bool   // the refusal is the capability's
		askedFor string // the account the permission was asked in, "" for never
	}{
		{"settings untouched, no permission asked", site(start), site(map[string]any{"apiBase": "https://api.example.test/v1"}), false, "", false, ""},
		{"a create without settings", nil, site(nil), false, "", false, ""},
		{"a change by a holder", site(start), site(map[string]any{"apiBase": "x"}), true, "", false, "v1:accounts:account:self"},
		{"cleared by a holder", site(start), site(map[string]any{}), true, "", false, "v1:accounts:account:self"},
		{"a change without the preview part", site(start), site(map[string]any{"apiBase": "x"}), false, "app:deployables/preview", true, "v1:accounts:account:self"},
		{"a create with settings without the part", nil, site(start), false, "app:deployables/preview", true, "v1:accounts:account:self"},
		{"a key a bundle cannot read", site(start), site(map[string]any{"display-label": "x"}), true, `"display-label"`, false, ""},
		{"a key starting with a digit", site(start), site(map[string]any{"1a": "x"}), true, `"1a"`, false, ""},
		{"a key of 65 characters", site(start), site(map[string]any{strings.Repeat("a", 65): "x"}), true, "invalid settings key", false, ""},
		{"a key ending in Ref", site(start), site(map[string]any{"tokenRef": "x"}), true, `"tokenRef"`, false, ""},
		{"a value that is not a string", site(start), site(map[string]any{"a": 1.0}), true, `"a"`, false, ""},
		{"a value of 2049 characters", site(start), site(map[string]any{"a": strings.Repeat("é", 2049)}), true, `"a"`, false, ""},
		{"a value of 2048 characters", site(start), site(map[string]any{"a": strings.Repeat("é", 2048)}), true, "", false, "v1:accounts:account:self"},
		{"65 keys", site(start), site(many), true, "65 keys", false, ""},
		{"not an object", site(start), site("x"), true, "not an object", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := ""
			err := checkSiteWrite(tc.prior, tc.row, func(account string) bool { asked = account; return tc.holds })
			if (err == nil) != (tc.refusal == "") || (err != nil && !strings.Contains(err.Error(), tc.refusal)) {
				t.Errorf("got %v, want a refusal naming %q", err, tc.refusal)
			}
			if errors.Is(err, memql.ErrCapabilityNotHeld) != tc.notHeld {
				t.Errorf("%v is the capability's refusal: %v, want %v", err, !tc.notHeld, tc.notHeld)
			}
			if asked != tc.askedFor {
				t.Errorf("asked the preview part in %q, want %q", asked, tc.askedFor)
			}
		})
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
// guard itself refuses a change and passes a write that makes none.
func TestGuardSiteAsksTheEngine(t *testing.T) {
	changed := &memql.GuardedWrite{Prior: map[string]any{"sandboxSettings": map[string]any{"a": "b"}}}
	if err := guardSite(context.Background(), changed); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a change with no answer from the engine: %v", err)
	}
	if err := guardSite(context.Background(), &memql.GuardedWrite{}); err != nil {
		t.Errorf("a write that changes nothing: %v", err)
	}
}

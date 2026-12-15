package campaigns

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// TestCampaignsTreeLoads: the engine's strict boot loads the campaigns tree
// with nothing skipped and refuses none of it, and every row it declares is
// loaded with the ownership and the guard registered for it.
func TestCampaignsTreeLoads(t *testing.T) {
	t.Setenv("MEMQL_DSL_ALLOW_SKIPS", "")
	_, skips, err := memql.LoadUnifiedConceptsWithSkips(nil)
	if err != nil {
		t.Fatalf("the concepts did not load: %v", err)
	}
	for _, skip := range skips {
		if strings.HasPrefix(skip.File, "campaigns/") || strings.HasPrefix(skip.Concept, "v1:campaigns:") {
			t.Errorf("the loader skipped %s in %s: %v", skip.Concept, skip.File, skip.Err)
		}
	}
	registry := memorynodes.DefaultRegistry()
	for _, name := range slices.Sorted(maps.Keys(rowClasses)) {
		if c, err := registry.Get(name); err != nil || c == nil {
			t.Errorf("%s is not loaded: %v", name, err)
		}
	}

	engine, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	var refusals bytes.Buffer
	engine.Logger = slog.New(slog.NewTextHandler(&refusals, &slog.HandlerOptions{Level: slog.LevelError}))
	if err := engine.Init(registry); err != nil {
		t.Fatalf("the engine's boot refused the tree: %v\n%s", err, refusals.String())
	}
	if err := memql.CheckOrganizationOwned(registry); err != nil {
		t.Error(err)
	}
	if err := memql.CheckWriteGuards(registry); err != nil {
		t.Error(err)
	}
}

// TestEveryAccountRowIsGuarded: the thirteen concepts the tree declares are
// the thirteen the guard knows, each already has its guard, and the eleven
// that belong to an organization are bound to the app; the private receipt and
// the suppression list are not. The link host is an owner's row of its
// organization.
func TestEveryAccountRowIsGuarded(t *testing.T) {
	data, err := tree.ReadFile("concepts.memql")
	if err != nil {
		t.Fatal(err)
	}
	var declared []string
	for line := range strings.SplitSeq(string(data), "\n") {
		header, ok := strings.CutPrefix(line, "concept ")
		if !ok {
			continue
		}
		name, ok := strings.CutSuffix(header, " {")
		if !ok {
			t.Errorf("a concept header is not of the form \"concept <name> {\": %q", line)
			continue
		}
		declared = append(declared, "v1:campaigns:"+name)
	}
	slices.Sort(declared)
	known := slices.Sorted(maps.Keys(rowClasses))
	if len(known) != 13 || !slices.Equal(declared, known) {
		t.Fatalf("concepts.memql declares %v, and the guard knows the rows %v: want the same thirteen", declared, known)
	}

	for _, name := range known {
		func() {
			defer func() {
				if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), "already has a write guard") {
					t.Errorf("%s: a second guard was not refused as one: %v", name, r)
				}
			}()
			memql.RegisterWriteGuard(name, func(context.Context, *memql.GuardedWrite) error { return nil })
		}()
	}

	if len(organizationOwned) != 11 {
		t.Errorf("%d concepts are organization-owned, want eleven: %v", len(organizationOwned), organizationOwned)
	}
	for _, name := range known {
		if got, want := memql.HasOrganizationBoundary(name), slices.Contains(organizationOwned, name); got != want {
			t.Errorf("%s: organization boundary %v, want %v", name, got, want)
		}
	}
	for _, name := range []string{"v1:campaigns:singleSendReceipt", "v1:campaigns:suppression"} {
		if memql.HasOrganizationBoundary(name) {
			t.Errorf("%s has an organization boundary, want none", name)
		}
	}
	if class, guarded := rowClasses["v1:campaigns:emailLinks"]; !guarded || class != ownerMade || !slices.Contains(organizationOwned, "v1:campaigns:emailLinks") {
		t.Errorf("the link host is guarded %v, of the class %v, organization-owned %v; want an owner's row of its organization",
			guarded, class, slices.Contains(organizationOwned, "v1:campaigns:emailLinks"))
	}
}

// TestTheCampaignsPluginRefusesAContextWithNoGatePool: the app takes write
// gates on the gate pool, so a plug-in context without one is refused when the
// plug-in is built, not by the first locked write.
func TestTheCampaignsPluginRefusesAContextWithNoGatePool(t *testing.T) {
	for _, p := range memql.RegisteredPlugins() {
		if p.Name != "campaigns" {
			continue
		}
		provider, err := p.Factory(memql.PluginContext{})
		if err == nil || provider != nil {
			t.Fatalf("the campaigns plug-in materialized without a gate pool: %v", provider)
		}
		if !strings.Contains(err.Error(), "GateDB") {
			t.Errorf("the refusal does not name PluginContext.GateDB: %v", err)
		}
		return
	}
	t.Fatal("the campaigns plug-in is not registered")
}

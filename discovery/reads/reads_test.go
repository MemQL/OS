package reads

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"

	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/ast"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
)

// loaded loads the DSL as a node does, strictly, with only this package's
// tree beside the engine's own: nothing of an interface is linked here.
func loaded(t *testing.T) *memql.MemQLEngine {
	t.Helper()
	t.Setenv("MEMQL_DATABASE_DSN", "")
	t.Setenv("MEMQL_DSL_PATH", "")
	t.Setenv("MEMQL_DSL_ALLOW_SKIPS", "")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, skips, err := memql.LoadUnifiedConceptsWithSkips(logger); err != nil || len(skips) > 0 {
		t.Fatal("the DSL", err, skips)
	}
	e, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Logger = logger
	if err := e.Init(nodes.DefaultRegistry()); err != nil {
		t.Fatal(err)
	}
	return e
}

// The reads are builtins of the domain discovery, run by its plug-in, each
// behind the grant it asked for in the interface's domain.
func TestTheReadsAreBuiltinsOfTheirOwnDomain(t *testing.T) {
	e := loaded(t)
	for _, c := range []struct{ name, verb, resource string }{
		{"myApps", "read", "app:interface"},
		{"appForMe", "read", "app:interface"},
		{"appDiscoveryGaps", "execute", "app:interface"},
		{"instanceApps", "read", "app:interface/instance"},
	} {
		f, ok := e.Functions().Lookup(c.name)
		if !ok || f == nil || !f.IsBuiltin() || !f.Enabled || f.ServerOnly {
			t.Errorf("%s is not a builtin a caller can call", c.name)
			continue
		}
		if !strings.HasPrefix(f.Origin, "unified:discovery/") {
			t.Errorf("%s is declared at %s, outside the domain discovery", c.name, f.Origin)
		}
		if want := "integration.discovery." + c.name; f.Executor != want {
			t.Errorf("%s runs on %s, want %s", c.name, f.Executor, want)
		}
		if f.RequiresCapability.Verb != c.verb || f.RequiresCapability.Resource != c.resource {
			t.Errorf("%s requires %q on %q, want %q on %q", c.name, f.RequiresCapability.Verb, f.RequiresCapability.Resource, c.verb, c.resource)
		}
	}
}

// The grants the reads require moved with them: read and execute on
// app:interface for each of the five roles, declared in the domain discovery
// and loaded from it.
func TestTheGrantsMovedWithTheReads(t *testing.T) {
	want := []string{
		"cap-admin-execute-app-interface admin execute app:interface true",
		"cap-admin-read-app-interface admin read app:interface true",
		"cap-developer-execute-app-interface developer execute app:interface true",
		"cap-developer-read-app-interface developer read app:interface true",
		"cap-developer-read-app-interface-instance developer read app:interface/instance true",
		"cap-owner-execute-app-interface owner execute app:interface true",
		"cap-owner-read-app-interface owner read app:interface true",
		"cap-owner-read-app-interface-instance owner read app:interface/instance true",
		"cap-user-execute-app-interface user execute app:interface true",
		"cap-user-read-app-interface user read app:interface true",
		"cap-viewer-execute-app-interface viewer execute app:interface true",
		"cap-viewer-read-app-interface viewer read app:interface true",
	}
	tree := dsl.Tree()
	files, err := fs.Glob(tree, "discovery/*.memql")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, name := range files {
		src, err := fs.ReadFile(tree, name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(string(src))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, def := range file.Definitions {
			seed, ok := def.(*parser.SeedDecl)
			if !ok || seed.SignatureConcept != "capability" {
				continue
			}
			text := func(field string) string {
				v := seed.Body.Fields[field]
				switch {
				case v == nil:
					return "-"
				case v.Kind == ast.SeedValueBool:
					return strconv.FormatBool(v.Bool)
				}
				return v.String
			}
			got = append(got, strings.Join([]string{seed.Name, text("roleSlug"), text("verb"), text("resourceType"), text("predefined")}, " "))
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("the domain discovery grants\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	e := loaded(t)
	for _, grant := range want {
		id, _, _ := strings.Cut(grant, " ")
		if def, ok := e.Seeds().Get(id); !ok || !strings.HasPrefix(def.Origin, "unified:discovery/") {
			t.Errorf("the engine did not load %s from the domain discovery", id)
		}
	}
}

// plugIn makes the plug-in discovery as a node's start-up does, on an engine.
func plugIn(t *testing.T) memql.IntegrationProvider {
	t.Helper()
	e, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range memql.RegisteredPlugins() {
		if r.Name != "discovery" {
			continue
		}
		if _, err := r.Factory(memql.PluginContext{}); err == nil {
			t.Error("the reads were made without the instance engine")
		}
		p, err := r.Factory(memql.PluginContext{Engine: e})
		if err != nil || p == nil {
			t.Fatalf("the plug-in discovery: %v", err)
		}
		return p
	}
	t.Fatal("no plug-in named discovery is registered")
	return nil
}

// The plug-in discovery runs the four reads and nothing else.
func TestThePlugInRunsTheFourReads(t *testing.T) {
	p := plugIn(t)
	if p.IntegrationName() != "discovery" {
		t.Errorf("the plug-in calls itself %s", p.IntegrationName())
	}
	var names []string
	for _, c := range p.Capabilities() {
		names = append(names, c.Name)
	}
	slices.Sort(names)
	if want := []string{"appDiscoveryGaps", "appForMe", "instanceApps", "myApps"}; !slices.Equal(names, want) {
		t.Fatalf("capabilities %v, want %v", names, want)
	}
}

// Each capability is discovery's read of its own name: only appForMe takes
// the app it describes, and with no signed-in session every read is refused.
func TestEachCapabilityIsTheReadOfItsName(t *testing.T) {
	capabilities := map[string]memql.IntegrationCapability{}
	for _, c := range plugIn(t).Capabilities() {
		capabilities[c.Name] = c
	}
	app := map[string]any{"app": "interface"}
	for _, c := range []struct {
		name string
		args map[string]any
		want error
	}{
		{"myApps", nil, memql.ErrCapabilityNotHeld},
		{"myApps", app, memql.ErrInvalidArgument},
		{"appForMe", app, memql.ErrCapabilityNotHeld},
		{"appForMe", nil, memql.ErrInvalidArgument},
		{"appDiscoveryGaps", nil, memql.ErrCapabilityNotHeld},
		{"appDiscoveryGaps", app, memql.ErrInvalidArgument},
		{"instanceApps", nil, memql.ErrCapabilityNotHeld},
		{"instanceApps", app, memql.ErrInvalidArgument},
	} {
		capability, ok := capabilities[c.name]
		if !ok {
			t.Errorf("no capability %s", c.name)
			continue
		}
		answer, err := capability.Handler(context.Background(), c.args, 0)
		if !errors.Is(err, c.want) || len(answer) != 0 {
			t.Errorf("%s with %v answered %d nodes and %v, want %v", c.name, c.args, len(answer), err, c.want)
		}
	}
}

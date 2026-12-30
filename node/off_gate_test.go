package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/internal/licensetest"
)

// Whoever asks for something of an app that the instance does not have is told that, and not
// that they may not. So every call of such an app is asked here as the Owner, who may
// everything. The handlers that decide by themselves (clientCalls, and what is open by place) do not run
// here: each has a test of its own.
func TestACallOfAnAppThatIsNotThereSaysThat(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	engine := discoverytest.Instance(t, auth.RoleOwner, true, "")
	licensetest.Names(t)
	byPlace := memql.OpenByPlace()
	elsewhere, functions, asked := appsFromElsewhere(t, repository), engine.Functions().Snapshot(), 0
	for _, name := range slices.Sorted(maps.Keys(functions)) {
		f := functions[name]
		folder, may := clientMayCall(f, elsewhere)
		if !may || discovery.NotThere(auth.AppOfFolder(folder)) == nil || strings.HasPrefix(clientCalls[folder+" "+f.Name], "its handler: ") || byPlace[folder+"."+f.Name] != "" {
			continue
		}
		call, err := parser.RenderCall(strings.TrimSpace(f.FunctionKind+" "+f.Name), needed(f))
		if err != nil {
			t.Fatal(err)
		}
		asked++
		if _, err := engine.Execute(discoverytest.CallIn(auth.RoleOwner, "self", nil), call); !errors.Is(err, memql.ErrNotLicensed) {
			t.Errorf("%s of %s is refused with: %v", f.Name, folder, err)
		}
	}
	if asked < 100 {
		t.Errorf("only %d calls were asked", asked)
	}
}

// needed are arguments that a call accepts.
func needed(f *memql.Function) map[string]any {
	args := map[string]any{}
	add := func(name, kind string, values []any) {
		switch {
		case len(values) > 0:
			args[name] = values[0]
		case strings.HasPrefix(kind, "bool"):
			args[name] = true
		case strings.HasPrefix(kind, "int"), kind == "number":
			args[name] = 1
		case kind == "datetime":
			args[name] = "2027-01-01T00:00:00Z"
		case strings.HasPrefix(kind, "[]"), kind == "array":
			args[name] = []any{}
		case kind == "object":
			args[name] = map[string]any{}
		default:
			args[name] = "example"
		}
	}
	if f.BuiltinArgs != nil {
		for _, a := range f.BuiltinArgs.Fields {
			if !a.Optional {
				add(a.Name, string(a.Type), a.Enum)
			}
		}
	} else if f.ArgsSchema != nil {
		for _, a := range f.ArgsSchema.Fields {
			if !a.Optional {
				add(a.Name, fmt.Sprint(a.Type), nil)
			}
		}
	}
	return args
}

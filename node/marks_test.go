package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/assistantdoor"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// While a node starts, the door for assistants names to the Engine its own two
// reads and every operation the apps offer, and one the Engine would not run
// stops the node. Every app a node has is in this program, so the Engine is
// asked here, before any node is.
func TestTheEngineRunsWhatTheAppsOffer(t *testing.T) {
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "")
	var offered []string
	for _, m := range discovery.Marks() {
		if !slices.Contains(offered, m.Operation) {
			offered = append(offered, m.Operation)
		}
	}
	if err := app.CheckDoorOperations(engine, slices.Concat([]string{"myApps", "appForMe"}, offered)...); err != nil {
		t.Errorf("no node with a door for assistants would start: %v", err)
	}
	// That check does not ask who answers. The catalogue leaves an app out, without
	// a word, when its plug-in is not in the node.
	for _, m := range discovery.Marks() {
		if !slices.ContainsFunc(memql.RegisteredPlugins(), func(p memql.PluginRegistration) bool { return p.Name == m.Provider }) {
			t.Errorf("%s of %s is answered by the plug-in %q, which no node has", m.Operation, m.AppName, m.Provider)
		}
	}

	// Each of these would stop it.
	fn, err := engine.Functions().Get(offered[0])
	if err != nil {
		t.Fatal(err)
	}
	for says, c := range map[string]struct {
		name                string
		serverOnly, enabled bool
	}{
		"not found":   {"no name of an operation", false, true},
		"server-only": {offered[0], true, true},
		"disabled":    {offered[0], false, false},
	} {
		// The registry hands out copies.
		fn.ServerOnly, fn.Enabled = c.serverOnly, c.enabled
		if err := engine.Functions().Upsert(fn); err != nil {
			t.Fatal(err)
		}
		if err := app.CheckDoorOperations(engine, c.name); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("the Engine's check of one that is %s: %v", says, err)
		}
	}
}

// The door holds each value it is sent for a task to what the operation declares
// of that input. Where it cannot, a call that gives one fails, on a node that
// started without a word. So the door is asked here, about every task the apps
// offer.
func TestTheDoorCanHoldWhatIsSentToWhatTheAppsDeclare(t *testing.T) {
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "")
	if err := assistantdoor.CheckInputs(engine); err != nil {
		t.Errorf("the door cannot take what a person or an assistant gives for a task:\n%v", err)
	}

	// What the check says while one operation is declared otherwise.
	says := func(operation string, otherwise func(*memql.Function)) string {
		// The registry hands out copies.
		asDeclared, err := engine.Functions().Get(operation)
		changed, _ := engine.Functions().Get(operation)
		if err != nil {
			t.Fatal(err)
		}
		otherwise(changed)
		if err := engine.Functions().Upsert(changed); err != nil {
			t.Fatal(err)
		}
		said := fmt.Sprint(assistantdoor.CheckInputs(engine))
		if err := engine.Functions().Upsert(asDeclared); err != nil {
			t.Fatal(err)
		}
		return said
	}
	texts := map[string]int{}
	for _, m := range discovery.Marks() {
		task := m.Operation + "." + m.Intent
		said := says(m.Operation, func(fn *memql.Function) {
			for _, field := range fn.BuiltinArgs.Fields {
				field.Format = "a format the door does not know"
			}
		})
		for name, source := range m.Inputs {
			// What the door fills by itself is nobody's to send.
			sent := source != discovery.Account && source != discovery.Fixed
			if strings.Contains(said, fmt.Sprintf("%s: the input %q: ", task, name)) != sent {
				t.Errorf("with a format the door does not know for %s of %s, which comes from %q, the check says: %s", name, task, source, said)
			}
		}
		// It sends a record's id and the marker of a next page as text.
		said = says(m.Operation, func(fn *memql.Function) {
			for _, field := range fn.BuiltinArgs.Fields {
				*field = memql.FunctionArgsField{Name: field.Name, Type: "int"}
			}
		})
		for name, source := range m.Inputs {
			text := source == discovery.Record || source == discovery.Cursor
			if text {
				texts[source]++
			}
			if strings.Contains(said, fmt.Sprintf("%s: the input %q: ", task, name)) != text {
				t.Errorf("with a number for %s of %s, which comes from %q, the check says: %s", name, task, source, said)
			}
		}
		if said := says(m.Operation, func(fn *memql.Function) { fn.BuiltinArgs = nil }); !strings.Contains(said, task+": the operation is no builtin") {
			t.Errorf("with %s no builtin, the check says: %s", m.Operation, said)
		}
	}
	if texts[discovery.Record] == 0 || texts[discovery.Cursor] == 0 {
		t.Errorf("of the inputs the apps offer, these are sent as text: %v. That is not both kinds, so one has not been tried", texts)
	}
}

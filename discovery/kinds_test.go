package discovery

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// kindFixture is a small app as a provider declares it: items read through
// queries of their concept, notes read through a builtin that answers one
// row holding them, and a setting that belongs to no kind.
func kindFixture(t *testing.T) (App, map[string]*memql.Function, nodes.Registry) {
	t.Helper()
	concepts := map[string]*nodes.Concept{}
	for path, raw := range map[string]string{
		"v1/demo/item": `concept item {
  name string!
  status enum("open", "closed")!
  flag bool
  size int
  note string
}`,
	} {
		c, err := nodes.ParseConceptMemQL([]byte(raw), path)
		if err != nil {
			t.Fatal(err)
		}
		concepts[c.Name] = c
	}
	fields := func(names ...string) []*memql.FunctionArgsField {
		var out []*memql.FunctionArgsField
		for _, n := range names {
			out = append(out, &memql.FunctionArgsField{Name: n, Type: "string"})
		}
		return out
	}
	query := func(name string, args ...string) *memql.Function {
		return &memql.Function{Name: name, Origin: "unified:demo/queries.memql:" + name, FunctionKind: "query", Enabled: true,
			BoundConcept: "v1:demo:item", ArgsSchema: &memql.ArgsSchemaConfig{Fields: fields(args...)}}
	}
	builtin := func(name, verb string, args ...string) *memql.Function {
		return &memql.Function{Name: name, Origin: "unified:demo/builtins.memql:" + name, Enabled: true, Type: memql.FunctionTypeBuiltin,
			FunctionKind: "builtin", Executor: "integration.demo." + name,
			RequiresCapability: memql.CapabilityRequirement{Verb: verb, Resource: "app:demo"},
			BuiltinArgs:        &memql.BuiltinArgContract{Fields: fields(args...)}}
	}
	functions := map[string]*memql.Function{
		"items":       query("items", "accountId"),
		"itemById":    query("itemById", "itemId"),
		"itemSize":    query("itemSize", "itemId"),
		"itemDetails": builtin("itemDetails", "read", "itemId"),
		"saveItem":    builtin("saveItem", "execute", "accountId", "itemId", "name"),
		"setItem":     builtin("setItem", "execute", "itemId", "state"),
		"noteList":    builtin("noteList", "read", "accountId"),
		"settings":    builtin("settings", "read", "accountId"),
	}
	manager := func(_ context.Context, r Request) bool { return r.Session.Role == auth.RoleOwner }
	selected := func(_ context.Context, r Request) bool { return r.Target.ID != "" }
	a := App{ID: "demo", Domain: "demo", Provider: "demo", Resource: "app:demo", RecordType: "item", RecordTypes: []string{"item", "note"},
		Tasks: []Binding{
			{Channel: "query", Operation: "items", Subject: "item", Intent: "list", Effect: "List items.", Shape: "page",
				Inputs: map[string]string{"accountId": Account}, Outputs: []string{"id", "name", "status", "size"}},
			{Channel: "query", Operation: "itemById", Subject: "item", Intent: "read", Effect: "Read the item.", Shape: "one", RequiresRecord: true, Check: selected,
				Inputs: map[string]string{"itemId": Record}, Outputs: []string{"id", "name", "status", "flag", "size", "note"}},
			{Channel: "builtin", Operation: "itemDetails", Subject: "item details", Intent: "read", Effect: "Read the item's details.", Shape: "one", RequiresRecord: true, Check: selected,
				Inputs: map[string]string{"itemId": Record}, Outputs: []string{"id", "name", "status"}},
			{Channel: "builtin", Operation: "saveItem", Subject: "item", Intent: "create", Effect: "Create an item.", Shape: "one", Confirm: true, Check: manager,
				Inputs: map[string]string{"accountId": Account, "itemId": Generated, "name": Person}, Outputs: []string{"itemId"}},
			{Channel: "builtin", Operation: "setItem", Subject: "item", Intent: "change", Effect: "Change the item.", Shape: "one", RequiresRecord: true, Confirm: true,
				Affects: []string{"items"}, Inputs: map[string]string{"itemId": Record, "state": Fixed}, Outputs: []string{"itemId", "status"},
				Variants: func(ctx context.Context, r Request) []Variant {
					if !manager(ctx, r) {
						return nil
					}
					return []Variant{{Intent: "open", Fixed: map[string]any{"state": "open"}}, {Intent: "close", Fixed: map[string]any{"state": "closed"}}}
				}},
			{Channel: "query", Operation: "itemSize", Subject: "item", Intent: "size", Effect: "Count the item's parts.", Shape: "one", RequiresRecord: true, Check: selected,
				Inputs: map[string]string{"itemId": Record}, Outputs: []string{"count", "atLeast"}},
			{Channel: "builtin", Operation: "noteList", Subject: "note", Intent: "list", Effect: "List notes.", Shape: "many", Check: manager,
				Inputs: map[string]string{"accountId": Account}, Outputs: []string{"notes"}},
			{Channel: "builtin", Operation: "settings", Subject: "settings", Intent: "read", Effect: "Read the settings.", Shape: "one",
				Inputs: map[string]string{"accountId": Account}, Outputs: []string{"mode"}},
		},
		Kinds: []Kind{
			{ID: "item", Name: "item", Plural: "items", List: "items.list", Read: "itemById.read", Create: []string{"saveItem.create"},
				Title: "name", States: []State{{Field: "status", Values: []Value{{"open", "Taking changes"}, {"closed", "Closed for good"}}}},
				Changes: []string{"setItem.open", "setItem.close"}, Final: []string{"setItem.close"},
				Units: map[string]string{"count": "parts", "size": "bytes"}, Facts: []string{"itemSize.size"}},
			{ID: "note", Name: "note", Plural: "notes", List: "noteList.list", Rows: "notes",
				Title: "title", States: []State{{Field: "pinned", Values: []Value{{false, "Kept with the others"}, {true, "Shown first"}}}}},
		}}
	return a, functions, nodes.NewRegistry(concepts)
}

func lookupIn(functions map[string]*memql.Function) func(string) (*memql.Function, bool) {
	return func(name string) (*memql.Function, bool) {
		f, ok := functions[name]
		return f, ok
	}
}

func findIn(functions map[string]*memql.Function) func(context.Context, string) (*memql.Function, bool) {
	return func(_ context.Context, name string) (*memql.Function, bool) {
		f, ok := functions[name]
		return f, ok
	}
}

// Every task a kind names is one the app binds and that compiles, its title
// and state fields are fields its read answers with, and a fact is a read
// without side effects. Each state declares values its field allows, in
// their order, and the last declares all of them, so every object has
// exactly one state. Each broken rule is reported.
func TestKindsAreHeldToTheInstalledDeclarations(t *testing.T) {
	a, functions, concepts := kindFixture(t)
	if problems := checkKinds(a, lookupIn(functions), concepts); len(problems) != 0 {
		t.Fatalf("a sound declaration was refused: %v", problems)
	}
	item := func(a *App) *Kind { return &a.Kinds[0] }
	note := func(a *App) *Kind { return &a.Kinds[1] }
	sound := map[string]func(*App, map[string]*memql.Function){
		"a boolean field of the concept": func(a *App, _ map[string]*memql.Function) {
			item(a).States = []State{{Field: "flag", Values: []Value{{false, "Not flagged"}, {true, "Flagged"}}}}
		},
		"a builtin read that names the concept it copies": func(a *App, _ map[string]*memql.Function) {
			item(a).Read = "itemDetails.read"
			item(a).States[0].Concept = "v1:demo:item"
			item(a).Units = map[string]string{"count": "parts"}
		},
		"a state before the last, for some of its field's values": func(a *App, _ map[string]*memql.Function) {
			item(a).States = append([]State{{Field: "flag", Values: []Value{{true, "Flagged"}}}}, item(a).States...)
		},
	}
	for name, change := range sound {
		a, functions, concepts := kindFixture(t)
		change(&a, functions)
		if problems := checkKinds(a, lookupIn(functions), concepts); len(problems) != 0 {
			t.Errorf("%s was refused: %v", name, problems)
		}
	}
	broken := map[string]func(*App, map[string]*memql.Function){
		"an unknown task":                   func(a *App, _ map[string]*memql.Function) { item(a).List = "missing.list" },
		"an intent the binding never takes": func(a *App, _ map[string]*memql.Function) { item(a).Create = []string{"saveItem.copy"} },
		"a task that does not compile":      func(_ *App, f map[string]*memql.Function) { delete(f, "items") },
		"a title the read does not answer":  func(a *App, _ map[string]*memql.Function) { item(a).Title = "label" },
		"a state the read does not answer":  func(a *App, _ map[string]*memql.Function) { item(a).States[0].Field = "phase" },
		"values out of order":               func(a *App, _ map[string]*memql.Function) { slices.Reverse(item(a).States[0].Values) },
		"a missing value":                   func(a *App, _ map[string]*memql.Function) { item(a).States[0].Values = item(a).States[0].Values[:1] },
		"an extra value": func(a *App, _ map[string]*memql.Function) {
			item(a).States[0].Values = append(item(a).States[0].Values, Value{"archived", "Gone"})
		},
		"a value of another type": func(a *App, _ map[string]*memql.Function) { item(a).States[0].Values[0].Value = 1 },
		"an empty meaning":        func(a *App, _ map[string]*memql.Function) { item(a).States[0].Values[1].Meaning = " " },
		"a boolean field out of order": func(a *App, _ map[string]*memql.Function) {
			item(a).States = []State{{Field: "flag", Values: []Value{{true, "Flagged"}, {false, "Not flagged"}}}}
		},
		"a field that holds no state": func(a *App, _ map[string]*memql.Function) {
			item(a).States = []State{{Field: "note", Values: []Value{{"a", "One"}, {"b", "Two"}}}}
		},
		"words for a builtin's boolean": func(a *App, _ map[string]*memql.Function) {
			note(a).States[0].Values = []Value{{"no", "Kept with the others"}, {"yes", "Shown first"}}
		},
		"an earlier state with a value its field does not allow": func(a *App, _ map[string]*memql.Function) {
			item(a).States = append([]State{{Field: "flag", Values: []Value{{"yes", "Flagged"}}}}, item(a).States...)
		},
		"an earlier state with values out of order": func(a *App, _ map[string]*memql.Function) {
			item(a).States = append([]State{{Field: "flag", Values: []Value{{true, "Flagged"}, {false, "Not flagged"}}}}, item(a).States...)
		},
		"an earlier state that repeats a value": func(a *App, _ map[string]*memql.Function) {
			item(a).States = append([]State{{Field: "flag", Values: []Value{{true, "Flagged"}, {true, "Flagged again"}}}}, item(a).States...)
		},
		"an earlier state the read does not answer": func(a *App, _ map[string]*memql.Function) {
			item(a).States = append([]State{{Field: "phase", Values: []Value{{"late", "Late"}}}}, item(a).States...)
		},
		"a state without values": func(a *App, _ map[string]*memql.Function) {
			item(a).States = append([]State{{Field: "flag"}}, item(a).States...)
		},
		"a field that holds two states": func(a *App, _ map[string]*memql.Function) {
			item(a).States = append([]State{{Field: "status", Values: []Value{{"closed", "Closed for good"}}}}, item(a).States...)
		},
		"a last state that leaves a value out": func(a *App, _ map[string]*memql.Function) {
			item(a).States = []State{{Field: "flag", Values: []Value{{true, "Flagged"}}}, {Field: "status", Values: []Value{{"open", "Taking changes"}}}}
		},
		"a builtin read without its concept": func(a *App, _ map[string]*memql.Function) {
			item(a).Read = "itemDetails.read"
			item(a).Units = nil
		},
		"a concept of another domain": func(a *App, _ map[string]*memql.Function) {
			item(a).Read = "itemDetails.read"
			item(a).Units = nil
			item(a).States[0].Concept = "v1:other:item"
		},
		"a fact that writes":                   func(a *App, _ map[string]*memql.Function) { item(a).Facts = []string{"setItem.open"} },
		"a fact read by an unreviewed builtin": func(a *App, _ map[string]*memql.Function) { item(a).Facts = []string{"itemDetails.read"} },
		"a fact about no selected object":      func(a *App, _ map[string]*memql.Function) { item(a).Facts = []string{"items.list"} },
		"a final task that changes nothing":    func(a *App, _ map[string]*memql.Function) { item(a).Final = []string{"itemSize.size"} },
		"a change that is no record task": func(a *App, _ map[string]*memql.Function) {
			item(a).Changes = []string{"saveItem.create"}
			item(a).Final = nil
		},
		"a list that is not a list":             func(a *App, _ map[string]*memql.Function) { item(a).List = "settings.read" },
		"a read of no selected object":          func(a *App, _ map[string]*memql.Function) { item(a).Read = "settings.read" },
		"a create that needs the object":        func(a *App, _ map[string]*memql.Function) { item(a).Create = []string{"setItem.open"} },
		"rows beside a read":                    func(a *App, _ map[string]*memql.Function) { item(a).Rows = "records" },
		"rows the list does not answer":         func(a *App, _ map[string]*memql.Function) { note(a).Rows = "records" },
		"a title outside the rows of a builtin": func(a *App, _ map[string]*memql.Function) { note(a).Rows = "" },
		"a kind that is no record type":         func(a *App, _ map[string]*memql.Function) { item(a).ID = "thing" },
		"a kind declared twice":                 func(a *App, _ map[string]*memql.Function) { a.Kinds = append(a.Kinds, a.Kinds[0]) },
		"a kind without a name":                 func(a *App, _ map[string]*memql.Function) { item(a).Plural = "" },
		"nothing to list, read or create": func(a *App, _ map[string]*memql.Function) {
			item(a).List, item(a).Read, item(a).Create = "", "", nil
		},
		"a unit on text":                    func(a *App, _ map[string]*memql.Function) { item(a).Units = map[string]string{"name": "letters"} },
		"a unit on a field nothing answers": func(a *App, _ map[string]*memql.Function) { item(a).Units = map[string]string{"weight": "grams"} },
		"an empty unit":                     func(a *App, _ map[string]*memql.Function) { item(a).Units = map[string]string{"size": ""} },
	}
	for name, change := range broken {
		a, functions, concepts := kindFixture(t)
		change(&a, functions)
		if problems := checkKinds(a, lookupIn(functions), concepts); len(problems) == 0 {
			t.Errorf("accepted %s", name)
		}
	}
}

// A fact may also come from a builtin the review inventory lists as the
// projection of reviewed reads, but never from one that changes anything.
func TestFactsComeOnlyFromReadsWithoutSideEffects(t *testing.T) {
	a := App{ID: "sites", Domain: "deployables", Provider: "packages", Resource: "app:deployables", RecordType: "website",
		Tasks: []Binding{
			{Channel: "builtin", Operation: "deployableInventory", Subject: "website", Intent: "list", Effect: "List websites.", Shape: "page",
				Inputs: map[string]string{"accountId": Account}, Outputs: []string{"records"}},
			{Channel: "builtin", Operation: "deployableSection", Subject: "website section", Intent: "read", Effect: "Read a section.", Shape: "page", RequiresRecord: true,
				Check: func(context.Context, Request) bool { return true }, Inputs: map[string]string{"siteId": Record}, Outputs: []string{"facts"}},
			{Channel: "builtin", Operation: "deployableChange", Subject: "website change", Intent: "apply", Effect: "Apply a change.", Shape: "one", RequiresRecord: true, Confirm: true,
				Affects: []string{"deployableSection"}, Check: func(context.Context, Request) bool { return true }, Inputs: map[string]string{"siteId": Record}, Outputs: []string{"applied"}},
		},
		Kinds: []Kind{{ID: "website", Name: "website", Plural: "websites", List: "deployableInventory.list", Rows: "records", Title: "label",
			Facts: []string{"deployableSection.read"}}}}
	functions := map[string]*memql.Function{}
	for name, arg := range map[string]string{"deployableInventory": "accountId", "deployableSection": "siteId", "deployableChange": "siteId"} {
		functions[name] = &memql.Function{Name: name, Origin: "unified:deployables/builtins.memql:" + name, Enabled: true, Type: memql.FunctionTypeBuiltin,
			FunctionKind: "builtin", Executor: "integration.packages." + name, RequiresCapability: memql.CapabilityRequirement{Verb: "read", Resource: "app:deployables"},
			BuiltinArgs: &memql.BuiltinArgContract{Fields: []*memql.FunctionArgsField{{Name: arg, Type: "string"}}}}
	}
	if problems := checkKinds(a, lookupIn(functions), nil); len(problems) != 0 {
		t.Fatalf("a reviewed projection was refused as a fact: %v", problems)
	}
	a.Kinds[0].Facts = []string{"deployableChange.apply"}
	if problems := checkKinds(a, lookupIn(functions), nil); len(problems) == 0 {
		t.Fatal("a change was accepted as a fact")
	}
}

func kindIDs(kinds []Kind) []string {
	var ids []string
	for _, k := range kinds {
		ids = append(ids, k.ID)
	}
	return ids
}

// A kind is part of an answer only when the answer offers its list, its read
// or one of its creates, and it keeps only the tasks the answer offers.
// Declaring kinds never changes which tasks are offered, and myApps names
// the kinds of each app by the same rule.
func TestKindsFollowTheOffer(t *testing.T) {
	a, functions, concepts := kindFixture(t)
	find := findIn(functions)
	manager := Request{Session: memql.DiscoverySession{Role: auth.RoleOwner}, Target: Target{Kind: "item"}}
	reader := Request{Session: memql.DiscoverySession{Role: auth.RoleReader}, Target: Target{Kind: "item"}}
	describe := func(r Request) ([]Task, []Kind) {
		tasks := offer(t.Context(), a, r, find, concepts, nil)
		return tasks, offeredKinds(a, tasks)
	}

	_, kinds := describe(manager)
	if !slices.Equal(kindIDs(kinds), []string{"item", "note"}) {
		t.Fatalf("the manager's kinds are %v", kindIDs(kinds))
	}
	if k := kinds[0]; k.List != "items.list" || k.Read != "" || !slices.Equal(k.Create, []string{"saveItem.create"}) || k.Changes != nil || k.Final != nil || k.Facts != nil {
		t.Errorf("the manager's items name tasks outside the answer: %+v", k)
	}
	_, kinds = describe(reader)
	if !slices.Equal(kindIDs(kinds), []string{"item"}) || kinds[0].Create != nil || kinds[0].List != "items.list" {
		t.Fatalf("the reader got kinds or tasks it may not use: %+v", kinds)
	}

	manager.Target.ID, reader.Target.ID = "one", "one"
	_, kinds = describe(manager)
	if k := kinds[0]; k.Read != "itemById.read" || !slices.Equal(k.Changes, []string{"setItem.open", "setItem.close"}) ||
		!slices.Equal(k.Final, []string{"setItem.close"}) || !slices.Equal(k.Facts, []string{"itemSize.size"}) {
		t.Errorf("the selected item lost its tasks: %+v", k)
	}
	_, kinds = describe(reader)
	if k := kinds[0]; k.Read != "itemById.read" || k.Changes != nil || k.Final != nil || k.Create != nil || !slices.Equal(k.Facts, []string{"itemSize.size"}) {
		t.Errorf("the reader's item names changes it may not make: %+v", k)
	}
	if len(kinds[0].States) != 1 || kinds[0].Title != "name" || kinds[0].Units["count"] != "parts" {
		t.Error("the facts about the item were dropped")
	}

	// The same answer without any kind.
	for _, r := range []Request{manager, reader, {Session: manager.Session, Target: Target{Kind: "item"}}} {
		with, _ := describe(r)
		bare := a
		bare.Kinds = nil
		without := offer(t.Context(), bare, r, find, concepts, nil)
		if !reflect.DeepEqual(with, without) || len(with) == 0 {
			t.Fatalf("kinds changed the tasks: %v %v", with, without)
		}
		if offeredKinds(App{}, with) != nil {
			t.Fatal("an app without kinds answered some")
		}
	}

	// myApps compiles only the tasks that decide a kind, never another
	// binding's checks, and names the same kinds as the app's answer.
	other := 0
	a.Tasks[len(a.Tasks)-1].Check = func(context.Context, Request) bool { other++; return true }
	summaryKinds := func(ctx context.Context, a App, r Request, find func(context.Context, string) (*memql.Function, bool), concepts nodes.Registry) []KindName {
		names, pages := summarize(ctx, a, r, find, concepts, nil)
		if pages != nil {
			t.Fatalf("an app without pages named %v", pages)
		}
		return names
	}
	for _, r := range []Request{manager, reader} {
		r.Target = Target{}
		names := summaryKinds(t.Context(), a, r, find, concepts)
		r.Target.Kind = a.RecordType
		_, kinds := describe(r)
		if len(names) != len(kinds) {
			t.Fatalf("myApps named %v for %v", names, kindIDs(kinds))
		}
		for i, k := range kinds {
			if names[i] != (KindName{ID: k.ID, Name: k.Name, Plural: k.Plural}) {
				t.Errorf("myApps named %+v for %+v", names[i], k)
			}
		}
	}
	other = 0
	summaryKinds(t.Context(), a, Request{Session: manager.Session}, find, concepts)
	if other != 0 {
		t.Error("myApps compiled a task that decides no kind")
	}
	// A kind is named once one of its tasks is offered: an offered list
	// leaves its creates' checks unrun.
	creates := 0
	for i, b := range a.Tasks {
		if b.Operation == "saveItem" {
			check := b.Check
			a.Tasks[i].Check = func(ctx context.Context, r Request) bool { creates++; return check(ctx, r) }
		}
	}
	if names := summaryKinds(t.Context(), a, Request{Session: manager.Session}, find, concepts); len(names) != 2 || creates != 0 {
		t.Errorf("myApps named %v after %d checks of a create", names, creates)
	}
	a.Kinds = nil
	if summaryKinds(t.Context(), a, Request{Session: manager.Session}, find, concepts) != nil || other != 0 {
		t.Error("an app without kinds compiled its tasks for myApps")
	}
}

// The wire carries the whole kind in appForMe and only its names in myApps.
// The concept a builtin's state is checked against stays on the server.
func TestKindsOnTheWire(t *testing.T) {
	a, _, _ := kindFixture(t)
	k := a.Kinds[0]
	k.States = []State{{Field: "status", Concept: "v1:demo:item", Values: k.States[0].Values}}
	d := Description{Summary: Summary{ID: "demo", Name: "Demo", Purpose: "Try kinds."}, Tasks: []Task{}, Kinds: []Kind{k}}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var app struct{ Kinds []map[string]any }
	if json.Unmarshal(raw, &app) != nil || len(app.Kinds) != 1 || app.Kinds[0]["title"] != "name" || app.Kinds[0]["list"] != "items.list" || app.Kinds[0]["states"] == nil {
		t.Fatalf("appForMe lost the kind: %s", raw)
	}
	if strings.Contains(string(raw), "v1:demo") {
		t.Fatalf("the state's concept reached the wire: %s", raw)
	}
	raw, _ = json.Marshal(Summary{ID: "demo", Name: "Demo", Purpose: "Try kinds.", Kinds: []KindName{{ID: k.ID, Name: k.Name, Plural: k.Plural}}})
	if string(raw) != `{"id":"demo","name":"Demo","purpose":"Try kinds.","resource":"","kinds":[{"id":"item","name":"item","plural":"items"}]}` {
		t.Fatalf("myApps sent %s", raw)
	}
	raw, _ = json.Marshal(Description{Summary: Summary{ID: "demo"}, Tasks: []Task{}})
	if strings.Contains(string(raw), "kinds") {
		t.Fatalf("an app without kinds sent some: %s", raw)
	}
}

// A kind is part of an answer when the answer offers any of its tasks: its
// list, its read, a create, a fact, a change, or a task that needs a record
// of its type, which the kind need not name. It then names only the tasks
// offered, and a task of no kind brings none. myApps names a kind by the same
// rule, at no selected record.
func TestAKindAppearsForAnyOfItsTasks(t *testing.T) {
	a, functions, concepts := kindFixture(t)
	only := func(edit func(*Kind)) Kind {
		k := a.Kinds[0]
		k.List, k.Read, k.Create, k.Changes, k.Final, k.Facts = "", "", nil, nil, nil, nil
		edit(&k)
		return k
	}
	for id, want := range map[string]Kind{
		"items.list":       only(func(k *Kind) { k.List = "items.list" }),
		"itemById.read":    only(func(k *Kind) { k.Read = "itemById.read" }),
		"saveItem.create":  only(func(k *Kind) { k.Create = []string{"saveItem.create"} }),
		"itemSize.size":    only(func(k *Kind) { k.Facts = []string{"itemSize.size"} }),
		"setItem.open":     only(func(k *Kind) { k.Changes = []string{"setItem.open"} }),
		"setItem.close":    only(func(k *Kind) { k.Changes, k.Final = []string{"setItem.close"}, []string{"setItem.close"} }),
		"itemDetails.read": only(func(*Kind) {}),
	} {
		if got := offeredKinds(a, []Task{{ID: id}}); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("an answer offering only %s sends %+v", id, got)
		}
	}
	if got := offeredKinds(a, []Task{{ID: "settings.read"}}); got != nil {
		t.Errorf("a task of no kind brought %+v", got)
	}

	// Here an item's only task offered at no selected record is a fact, one
	// that needs no record.
	never := func(context.Context, Request) bool { return false }
	a.Tasks[0].Check, a.Tasks[3].Check = never, never
	a.Kinds[0].Facts = append(a.Kinds[0].Facts, "settings.read")
	if got := offeredKinds(a, []Task{{ID: "settings.read"}}); len(got) != 1 || got[0].ID != "item" || !slices.Equal(got[0].Facts, []string{"settings.read"}) {
		t.Errorf("an answer offering only a fact that needs no record sends %+v", got)
	}
	owner := Request{Session: memql.DiscoverySession{Role: auth.RoleOwner}}
	kinds, _ := summaryOf(t.Context(), &namingStandIn{functions: functions, concepts: concepts}, a, owner)
	if !slices.Contains(kinds, KindName{ID: "item", Name: "item", Plural: "items"}) {
		t.Errorf("myApps named %v for an item whose fact is offered", kinds)
	}
}

// The first of a kind's states whose field holds one of its values names an
// object's state: an earlier state comes before a later one, and an object
// that holds none of the declared values has none.
func TestTheFirstStateThatHoldsNamesTheObject(t *testing.T) {
	k := Kind{States: []State{
		{Field: "flag", Values: []Value{{true, "Flagged"}}},
		{Field: "status", Values: []Value{{"open", "Taking changes"}, {"closed", "Closed for good"}}},
	}}
	for _, c := range []struct {
		object  map[string]any
		field   string
		value   any
		meaning string
	}{
		{map[string]any{"flag": true, "status": "open"}, "flag", true, "Flagged"},
		{map[string]any{"flag": true, "status": "closed"}, "flag", true, "Flagged"},
		{map[string]any{"flag": false, "status": "closed"}, "status", "closed", "Closed for good"},
		{map[string]any{"status": "open"}, "status", "open", "Taking changes"},
	} {
		s, v, ok := k.StateOf(c.object)
		if !ok || s.Field != c.field || v.Value != c.value || v.Meaning != c.meaning {
			t.Errorf("%v is named %s %v %q", c.object, s.Field, v.Value, v.Meaning)
		}
	}
	for _, object := range []map[string]any{{"status": "gone"}, {"flag": false}, {"status": []any{"open"}}, {}} {
		if s, v, ok := k.StateOf(object); ok {
			t.Errorf("%v is named %s %v, which no state declares", object, s.Field, v.Value)
		}
	}
	if _, _, ok := (Kind{}).StateOf(map[string]any{"status": "open"}); ok {
		t.Error("a kind without states named one")
	}
}

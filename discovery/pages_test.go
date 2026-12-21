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

// pageFixture adds to the kind fixture what belongs to no kind: its
// settings, read by a task and set up through a protected workflow, and an
// export that only a workflow offers.
func pageFixture(t *testing.T) (App, map[string]*memql.Function, nodes.Registry) {
	t.Helper()
	a, functions, concepts := kindFixture(t)
	manager := func(_ context.Context, r Request) bool { return r.Session.Role == auth.RoleOwner }
	a.Protected = []Protected{
		{ID: "setup", Title: "Set up the demo", Operations: "demoSetup", Check: manager},
		{ID: "export", Title: "Export the items", Operations: "demoExport", Check: manager},
	}
	a.Pages = []Page{
		{ID: "settings", Name: "Settings", Tasks: []string{"settings.read"}, Workflows: []string{"demo.setup"}},
		{ID: "export", Name: "Item export", Workflows: []string{"demo.export"}},
	}
	return a, functions, concepts
}

// offeredFlows stands in for the protected workflows an answer offers: here,
// those whose check passes.
func offeredFlows(ctx context.Context, a App, r Request) []Workflow {
	var out []Workflow
	for _, w := range a.Protected {
		if w.Check(ctx, r) {
			out = append(out, Workflow{a.ID + "." + w.ID, w.Title})
		}
	}
	return out
}

// answerFor builds an app's answer as appForMe does, with the stand-in
// workflows.
func answerFor(ctx context.Context, a App, r Request, find func(context.Context, string) (*memql.Function, bool), concepts nodes.Registry) Description {
	d := Description{Summary: Summary{ID: a.ID}}
	d.Tasks = offer(ctx, a, r, find, concepts, nil)
	d.Kinds = offeredKinds(a, d.Tasks)
	d.Workflows = offeredFlows(ctx, a, r)
	d.Pages = offeredPages(a.Pages, d.Tasks, d.Workflows)
	return d
}

func pageIDs(pages []Page) []string {
	var ids []string
	for _, p := range pages {
		ids = append(ids, p.ID)
	}
	return ids
}

// withExtras lets an app's answer carry tasks beyond its bindings for one
// test.
func withExtras(t *testing.T, app string, ids ...string) {
	t.Helper()
	old, had := extraTaskIDs[app]
	extraTaskIDs[app] = ids
	t.Cleanup(func() {
		if had {
			extraTaskIDs[app] = old
		} else {
			delete(extraTaskIDs, app)
		}
	})
}

// Every task a page holds is one the app binds and that compiles, or one its
// answer carries beyond them, and every workflow is one of the app's. Every
// binding, every such task and every workflow has exactly one home: the kind
// whose list, read, create or fact it is or whose record it needs, or else a
// page. Each broken rule is reported.
func TestPagesHoldToTheApp(t *testing.T) {
	a, functions, concepts := pageFixture(t)
	if problems := checkPages(a, lookupIn(functions), concepts); len(problems) != 0 {
		t.Fatalf("a sound declaration was refused: %v", problems)
	}
	t.Run("a task beyond the bindings on its own page", func(t *testing.T) {
		a, functions, concepts := pageFixture(t)
		withExtras(t, "demo", "extra.list")
		a.Pages = append(a.Pages, Page{ID: "extras", Name: "Extras", Tasks: []string{"extra.list"}})
		if problems := checkPages(a, lookupIn(functions), concepts); len(problems) != 0 {
			t.Errorf("refused: %v", problems)
		}
	})
	broken := map[string]func(*testing.T, *App, map[string]*memql.Function){
		"a task on no page": func(_ *testing.T, a *App, _ map[string]*memql.Function) { a.Pages[0].Tasks = nil },
		"a task on a page and in a kind": func(_ *testing.T, a *App, _ map[string]*memql.Function) {
			a.Pages[0].Tasks = append(a.Pages[0].Tasks, "items.list")
		},
		"a record task of a kind on a page": func(_ *testing.T, a *App, _ map[string]*memql.Function) {
			a.Pages[0].Tasks = append(a.Pages[0].Tasks, "itemSize.size")
		},
		"a task on two pages": func(_ *testing.T, a *App, _ map[string]*memql.Function) { a.Pages[1].Tasks = []string{"settings.read"} },
		"an unknown task": func(_ *testing.T, a *App, _ map[string]*memql.Function) {
			a.Pages[0].Tasks = append(a.Pages[0].Tasks, "missing.read")
		},
		"a task that does not compile": func(_ *testing.T, _ *App, f map[string]*memql.Function) { delete(f, "settings") },
		"an unknown workflow": func(_ *testing.T, a *App, _ map[string]*memql.Function) {
			a.Pages[1].Workflows = append(a.Pages[1].Workflows, "demo.missing")
		},
		"a workflow of another app": func(_ *testing.T, a *App, _ map[string]*memql.Function) {
			a.Pages[1].Workflows = []string{"other.export"}
		},
		"a workflow on no page": func(_ *testing.T, a *App, _ map[string]*memql.Function) { a.Pages = a.Pages[:1] },
		"a workflow on two pages": func(_ *testing.T, a *App, _ map[string]*memql.Function) {
			a.Pages[0].Workflows = append(a.Pages[0].Workflows, "demo.export")
		},
		"a page declared twice":           func(_ *testing.T, a *App, _ map[string]*memql.Function) { a.Pages = append(a.Pages, a.Pages[1]) },
		"a page with a kind's ID":         func(_ *testing.T, a *App, _ map[string]*memql.Function) { a.Pages[1].ID = "item" },
		"a page ID that is no identifier": func(_ *testing.T, a *App, _ map[string]*memql.Function) { a.Pages[1].ID = "item export" },
		"a page without a name":           func(_ *testing.T, a *App, _ map[string]*memql.Function) { a.Pages[1].Name = " " },
		"two pages with one name":         func(_ *testing.T, a *App, _ map[string]*memql.Function) { a.Pages[1].Name = "Settings" },
		"a page that holds nothing": func(_ *testing.T, a *App, _ map[string]*memql.Function) {
			a.Pages = append(a.Pages, Page{ID: "empty", Name: "Nothing"})
		},
		"a task beyond the bindings on no page": func(t *testing.T, _ *App, _ map[string]*memql.Function) { withExtras(t, "demo", "extra.list") },
		"a task beyond the bindings on two pages": func(t *testing.T, a *App, _ map[string]*memql.Function) {
			withExtras(t, "demo", "extra.list")
			a.Pages[0].Tasks = append(a.Pages[0].Tasks, "extra.list")
			a.Pages[1].Tasks = []string{"extra.list"}
		},
	}
	for name, change := range broken {
		t.Run(name, func(t *testing.T) {
			a, functions, concepts := pageFixture(t)
			change(t, &a, functions)
			if problems := checkPages(a, lookupIn(functions), concepts); len(problems) == 0 {
				t.Error("accepted")
			}
		})
	}
}

// A page is part of an answer only when the answer offers one of its tasks
// or workflows, and it keeps only those. Declaring pages changes no task and
// no workflow, and myApps names each app's pages by the same rule, asking a
// page's workflows only when none of its tasks is offered. A page that only
// the tasks an answer carries beyond its bindings decide is appForMe's alone.
func TestPagesFollowTheOffer(t *testing.T) {
	a, functions, concepts := pageFixture(t)
	find := findIn(functions)
	ctx := t.Context()
	manager := Request{Session: memql.DiscoverySession{Role: auth.RoleOwner}, Target: Target{Kind: "item"}}
	reader := Request{Session: memql.DiscoverySession{Role: auth.RoleReader}, Target: Target{Kind: "item"}}

	d := answerFor(ctx, a, manager, find, concepts)
	if !slices.Equal(pageIDs(d.Pages), []string{"settings", "export"}) || !slices.Equal(d.Pages[0].Workflows, []string{"demo.setup"}) {
		t.Fatalf("the manager's pages are %+v", d.Pages)
	}
	d = answerFor(ctx, a, reader, find, concepts)
	if !slices.Equal(pageIDs(d.Pages), []string{"settings"}) || d.Pages[0].Workflows != nil || !slices.Equal(d.Pages[0].Tasks, []string{"settings.read"}) {
		t.Fatalf("the reader got pages or workflows it may not use: %+v", d.Pages)
	}
	for _, r := range []Request{manager, reader} {
		bare := a
		bare.Pages = nil
		with, without := answerFor(ctx, a, r, find, concepts), answerFor(ctx, bare, r, find, concepts)
		if !reflect.DeepEqual(with.Tasks, without.Tasks) || !reflect.DeepEqual(with.Workflows, without.Workflows) || len(with.Tasks) == 0 || without.Pages != nil {
			t.Fatalf("pages changed the answer: %+v %+v", with, without)
		}
	}

	asked := map[string]int{}
	flow := func(ctx context.Context, r Request, w Protected) bool { asked[w.ID]++; return w.Check(ctx, r) }
	for _, r := range []Request{manager, reader} {
		clear(asked)
		_, names := summarize(ctx, a, Request{Session: r.Session}, find, concepts, flow)
		var want []PageName
		for _, p := range answerFor(ctx, a, r, find, concepts).Pages {
			want = append(want, PageName{ID: p.ID, Name: p.Name})
		}
		if !slices.Equal(names, want) {
			t.Errorf("myApps named %v for %v", names, want)
		}
		if asked["setup"] != 0 || asked["export"] != 1 {
			t.Errorf("myApps asked the workflows %v", asked)
		}
	}
	// With its task offered to no one, the settings page is decided by its
	// workflow.
	a.Tasks[len(a.Tasks)-1].Check = func(context.Context, Request) bool { return false }
	clear(asked)
	if _, names := summarize(ctx, a, Request{Session: manager.Session}, find, concepts, flow); asked["setup"] != 1 || !slices.Contains(names, PageName{ID: "settings", Name: "Settings"}) {
		t.Errorf("myApps named %v after asking %v", names, asked)
	}
	if _, names := summarize(ctx, a, Request{Session: reader.Session}, find, concepts, flow); slices.Contains(names, PageName{ID: "settings", Name: "Settings"}) {
		t.Errorf("myApps named a page the reader cannot use: %v", names)
	}

	// An answer that carries tasks beyond its bindings holds a page that only
	// they decide, and myApps leaves that page to appForMe. A page that also
	// holds an offered task of the app's own is named as before.
	withExtras(t, "demo", "extra.list", "extra.switch")
	b, _, _ := pageFixture(t)
	b.Pages = []Page{
		{ID: "extras", Name: "Extras", Tasks: []string{"extra.list", "extra.switch"}},
		{ID: "settings", Name: "Settings", Tasks: []string{"extra.switch", "settings.read"}},
	}
	d = answerFor(ctx, b, manager, find, concepts)
	d.Tasks = append(d.Tasks, Task{ID: "extra.list"}, Task{ID: "extra.switch"})
	if pages := offeredPages(b.Pages, d.Tasks, d.Workflows); !slices.Equal(pageIDs(pages), []string{"extras", "settings"}) {
		t.Fatalf("an answer carrying the tasks holds the pages %+v", pages)
	}
	if _, names := summarize(ctx, b, Request{Session: manager.Session}, find, concepts, flow); !slices.Equal(names, []PageName{{ID: "settings", Name: "Settings"}}) {
		t.Errorf("myApps named %v where only the settings hold a task of the app's own", names)
	}
}

// In every answer, every task has exactly one home and every workflow is on
// exactly one page, for each person and with or without a selected record,
// so that nothing offered is out of reach, and every kind sent is the home of
// a task.
func TestEveryTaskHasOneHome(t *testing.T) {
	a, functions, concepts := pageFixture(t)
	find := findIn(functions)
	ctx := t.Context()
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleReader} {
		for _, id := range []string{"", "one"} {
			d := answerFor(ctx, a, Request{Session: memql.DiscoverySession{Role: role}, Target: Target{Kind: "item", ID: id}}, find, concepts)
			if len(d.Tasks) == 0 {
				t.Fatalf("%s at %q was offered nothing", role, id)
			}
			if problems := homeless(a, d); len(problems) != 0 {
				t.Errorf("%s at %q: %v", role, id, problems)
			}
		}
	}
	manager := Request{Session: memql.DiscoverySession{Role: auth.RoleOwner}, Target: Target{Kind: "item", ID: "one"}}

	// Someone offered an item's record tasks, but not its list, read or
	// create, still finds the item: the home of those tasks.
	changer := a
	changer.Tasks = slices.Clone(a.Tasks)
	for _, i := range []int{0, 1, 3} {
		changer.Tasks[i].Check = func(context.Context, Request) bool { return false }
	}
	d := answerFor(ctx, changer, manager, find, concepts)
	if !slices.ContainsFunc(d.Kinds, func(k Kind) bool { return k.ID == "item" && k.List == "" && k.Read == "" && k.Create == nil }) {
		t.Errorf("the item's record tasks %v came without the item: %+v", d.Tasks, d.Kinds)
	}
	if problems := homeless(changer, d); len(problems) != 0 {
		t.Errorf("record tasks without the list, read or create: %v", problems)
	}

	broken := map[string]func(*Description){
		"a task in a kind and on a page":    func(d *Description) { d.Pages[0].Tasks = append(d.Pages[0].Tasks, "items.list") },
		"a task on no page":                 func(d *Description) { d.Pages[0].Tasks = nil },
		"a record task without its kind":    func(d *Description) { d.Kinds = d.Kinds[1:] },
		"a record task of a kind on a page": func(d *Description) { d.Pages[1].Tasks = []string{"itemDetails.read"} },
		"a workflow on no page":             func(d *Description) { d.Pages = d.Pages[:1] },
		"a workflow on two pages":           func(d *Description) { d.Pages[0].Workflows = append(d.Pages[0].Workflows, "demo.export") },
		"a kind that is home to no task":    func(d *Description) { d.Kinds = append(d.Kinds, Kind{ID: "box", Name: "box", Plural: "boxes"}) },
	}
	for name, change := range broken {
		d := answerFor(ctx, a, manager, find, concepts)
		change(&d)
		if len(homeless(a, d)) == 0 {
			t.Errorf("accepted %s", name)
		}
	}
}

// The wire carries the whole page in appForMe and only its name in myApps.
func TestPagesOnTheWire(t *testing.T) {
	a, _, _ := pageFixture(t)
	raw, err := json.Marshal(Description{Summary: Summary{ID: "demo", Pages: []PageName{{ID: "shadowed", Name: "Shadowed"}}}, Tasks: []Task{}, Pages: a.Pages})
	var app struct{ Pages []Page }
	if err != nil || json.Unmarshal(raw, &app) != nil || !reflect.DeepEqual(app.Pages, a.Pages) || strings.Contains(string(raw), "shadowed") {
		t.Fatalf("appForMe lost the pages: %s", raw)
	}
	raw, _ = json.Marshal(Summary{ID: "demo", Name: "Demo", Purpose: "Try pages.", Pages: []PageName{{ID: "settings", Name: "Settings"}}})
	if string(raw) != `{"id":"demo","name":"Demo","purpose":"Try pages.","resource":"","pages":[{"id":"settings","name":"Settings"}]}` {
		t.Fatalf("myApps sent %s", raw)
	}
	raw, _ = json.Marshal(Description{Summary: Summary{ID: "demo"}, Tasks: []Task{}})
	if strings.Contains(string(raw), "pages") {
		t.Fatalf("an app without pages sent some: %s", raw)
	}
}

// Beyond its bindings, Identity's answer carries the session's account tasks
// and a task for each ownership offer the engine makes. Each has its own ID
// and the wording reviewed for it.
func TestIdentityCarriesItsAccountAndOwnershipTasks(t *testing.T) {
	ids := extraTaskIDs["identity"]
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Errorf("%s is carried twice", id)
		}
		seen[id] = true
	}
	for _, o := range ownershipOffers {
		if task := ownershipTask(o); task.Label == "" || !seen[task.ID] {
			t.Errorf("the offer %+v is carried as %+v", o, task)
		}
	}
	if !seen["accounts.list"] || !seen["accounts.switch"] || len(ids) != len(ownershipOffers)+2 {
		t.Errorf("Identity carries %v", ids)
	}
}

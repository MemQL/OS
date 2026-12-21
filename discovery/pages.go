package discovery

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// Page is one of an app's own pages: what the app holds outside every kind,
// such as its settings, a report or a protected workflow. Its name says what
// it shows, in the app's own words. It holds tasks by their IDs in an answer,
// and protected workflows by theirs: the app's ID and the workflow's, joined
// by a dot.
//
// A page adds no task or workflow and removes none. An answer carries a page
// only when it offers one of the page's tasks or workflows, and the page then
// holds only those.
type Page struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Tasks     []string `json:"tasks,omitempty"`
	Workflows []string `json:"workflows,omitempty"`
}

// PageName is what myApps says of a page.
type PageName struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// extraTaskIDs names, by app, the tasks its answer may carry beyond its
// bindings.
var extraTaskIDs = map[string][]string{"identity": identityExtraTaskIDs()}

// CarriedTaskIDs are the tasks an app's answer may carry beyond its bindings.
// appForMe alone decides them, and myApps names no page that only they
// decide.
func CarriedTaskIDs(app string) []string {
	return slices.Clone(extraTaskIDs[app])
}

// offeredPages keeps the pages that hold a task or workflow the answer
// offers, each holding only those.
func offeredPages(pages []Page, tasks []Task, flows []Workflow) []Page {
	offeredTasks, offeredFlows := map[string]bool{}, map[string]bool{}
	for _, t := range tasks {
		offeredTasks[t.ID] = true
	}
	for _, w := range flows {
		offeredFlows[w.ID] = true
	}
	var out []Page
	for _, p := range pages {
		p.Tasks, p.Workflows = kept(p.Tasks, offeredTasks), kept(p.Workflows, offeredFlows)
		if len(p.Tasks) > 0 || len(p.Workflows) > 0 {
			out = append(out, p)
		}
	}
	return out
}

func kept(ids []string, offered map[string]bool) []string {
	var out []string
	for _, id := range ids {
		if offered[id] {
			out = append(out, id)
		}
	}
	return out
}

// namingEngine is what myApps needs of the engine to name an app's kinds
// and pages.
type namingEngine interface {
	OrganizationReadContext(context.Context) (context.Context, *auth.ReadFailures)
	DiscoverableFunction(context.Context, string) (*memql.Function, bool)
	Concepts() nodes.Registry
}

// summaryOf names an app's kinds and pages for myApps, deciding its
// workflows as appForMe does. It decides them under a holder of their own
// for failed authorization reads: when a read fails it names nothing of the
// app, and the failure reaches neither myApps nor another app's names. Names
// grant nothing.
func summaryOf(ctx context.Context, e namingEngine, a App, r Request) ([]KindName, []PageName) {
	ctx, failures := e.OrganizationReadContext(ctx)
	flow := func(ctx context.Context, r Request, w Protected) bool {
		one := a
		one.Protected = []Protected{w}
		return len(workflows(ctx, one, r)) == 1
	}
	kinds, pages := summarize(ctx, a, r, e.DiscoverableFunction, e.Concepts(), flow)
	if failures.Err() != nil {
		return nil, nil
	}
	return kinds, pages
}

// summarize names the kinds and pages the app's own answer would carry for
// this person at no selected record. It asks only what decides them, one
// binding or workflow at a time, and stops at the first of each kind's or
// page's references that is offered: the tasks a kind names, then those that
// need a record of its type; a page's tasks, then its workflows. flow says
// whether the answer offers a protected workflow.
//
// It never asks for the tasks an answer carries beyond its bindings, such as
// Identity's account tasks and ownership offers, which appForMe alone
// decides: a page that only they decide is not named. myApps thus names part
// of what each answer offers, and never more.
func summarize(ctx context.Context, a App, r Request, find func(context.Context, string) (*memql.Function, bool), concepts nodes.Registry,
	flow func(context.Context, Request, Protected) bool) ([]KindName, []PageName) {
	r.Target, r.Facts = Target{Kind: a.RecordType}, nil
	answered := map[int][]Task{}
	offeredAt := func(i int) []Task {
		tasks, done := answered[i]
		if !done {
			tasks = offer(ctx, a, r, find, concepts, func(j int) bool { return j == i })
			answered[i] = tasks
		}
		return tasks
	}
	offered := func(id string) bool {
		if slices.Contains(extraTaskIDs[a.ID], id) {
			return false
		}
		i, ok := taskBinding(a, id)
		return ok && slices.ContainsFunc(offeredAt(i), func(t Task) bool { return t.ID == id })
	}
	flowOffered := func(id string) bool {
		for _, w := range a.Protected {
			if a.ID+"."+w.ID == id {
				return flow != nil && flow(ctx, r, w)
			}
		}
		return false
	}
	var kinds []KindName
	for _, k := range a.Kinds {
		if slices.ContainsFunc(kindTasks(k), offered) || slices.ContainsFunc(recordBindings(a, k), func(i int) bool { return len(offeredAt(i)) > 0 }) {
			kinds = append(kinds, KindName{ID: k.ID, Name: k.Name, Plural: k.Plural})
		}
	}
	var pages []PageName
	for _, p := range a.Pages {
		if slices.ContainsFunc(p.Tasks, offered) || slices.ContainsFunc(p.Workflows, flowOffered) {
			pages = append(pages, PageName{ID: p.ID, Name: p.Name})
		}
	}
	return kinds, pages
}

// recordKind is the record type a binding's task needs.
func recordKind(a App, b Binding) string {
	if b.RecordType != "" {
		return b.RecordType
	}
	return a.RecordType
}

// homeless reports each task of an answer that has no home or more than one,
// each workflow that is on no page or on more than one, and each kind that is
// home to no task. A task's home is a kind of the answer whose list, read,
// create or fact it is, or whose record type is the one the task needs;
// otherwise a page that holds it.
func homeless(a App, d Description) []string {
	var problems []string
	used := map[string]bool{}
	for _, t := range d.Tasks {
		needs := ""
		if !slices.Contains(extraTaskIDs[a.ID], t.ID) {
			if i, ok := taskBinding(a, t.ID); ok && a.Tasks[i].RequiresRecord {
				needs = recordKind(a, a.Tasks[i])
			}
		}
		var homes []string
		for _, k := range d.Kinds {
			if k.List == t.ID || k.Read == t.ID || slices.Contains(k.Create, t.ID) || slices.Contains(k.Facts, t.ID) || needs != "" && needs == k.ID {
				homes = append(homes, "kind "+k.ID)
				used[k.ID] = true
			}
		}
		for _, p := range d.Pages {
			if slices.Contains(p.Tasks, t.ID) {
				homes = append(homes, "page "+p.ID)
			}
		}
		if len(homes) != 1 {
			problems = append(problems, fmt.Sprintf("%s task %s has %d homes %v", a.ID, t.ID, len(homes), homes))
		}
	}
	for _, w := range d.Workflows {
		var homes []string
		for _, p := range d.Pages {
			if slices.Contains(p.Workflows, w.ID) {
				homes = append(homes, "page "+p.ID)
			}
		}
		if len(homes) != 1 {
			problems = append(problems, fmt.Sprintf("%s workflow %s is on %d pages %v", a.ID, w.ID, len(homes), homes))
		}
	}
	for _, k := range d.Kinds {
		if !used[k.ID] {
			problems = append(problems, fmt.Sprintf("%s kind %s is home to no task", a.ID, k.ID))
		}
	}
	return problems
}

// CheckHomes holds an answer of a registered app to the rule that each of
// its tasks has exactly one home, each of its workflows is on exactly one
// page and each of its kinds is the home of a task. It answers one line for
// each task, workflow or kind that breaks it.
func CheckHomes(d Description) []string {
	a, ok := apps[d.ID]
	if !ok {
		return []string{"no app is registered as " + d.ID}
	}
	return homeless(a, d)
}

// CheckPages holds the pages of every registered app to its bindings and
// workflows, and gives every binding, every task the app's answer carries
// beyond them and every workflow exactly one home. It answers one line for
// each rule broken, and nothing when every rule holds.
func CheckPages(e *memql.MemQLEngine) []string {
	if e == nil {
		return []string{"no engine"}
	}
	var problems []string
	for _, id := range slices.Sorted(maps.Keys(apps)) {
		problems = append(problems, checkPages(apps[id], e.Functions().Lookup, e.Concepts())...)
	}
	return problems
}

func checkPages(a App, lookup func(string) (*memql.Function, bool), concepts nodes.Registry) []string {
	var problems []string
	fail := func(format string, args ...any) {
		problems = append(problems, a.ID+" "+fmt.Sprintf(format, args...))
	}
	carried := extraTaskIDs[a.ID]
	kinds := map[string]bool{}
	for _, k := range a.Kinds {
		kinds[k.ID] = true
	}
	// The homes of each binding, by its index, of each carried task and of
	// each workflow.
	bindings := make([][]string, len(a.Tasks))
	others := map[string][]string{}
	home := func(homes []string, place string) []string {
		if slices.Contains(homes, place) {
			return homes
		}
		return append(homes, place)
	}
	for i, b := range a.Tasks {
		if b.RequiresRecord && kinds[recordKind(a, b)] {
			bindings[i] = home(bindings[i], "kind "+recordKind(a, b))
		}
	}
	for _, k := range a.Kinds {
		for _, id := range slices.Concat([]string{k.List, k.Read}, k.Create, k.Facts) {
			if i, ok := taskBinding(a, id); ok {
				bindings[i] = home(bindings[i], "kind "+k.ID)
			}
		}
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for _, p := range a.Pages {
		switch {
		case !identifier.MatchString(p.ID):
			fail("page %q has no identifier for an ID", p.ID)
		case ids[p.ID]:
			fail("page %s is declared twice", p.ID)
		case kinds[p.ID]:
			fail("page %s has the ID of a kind", p.ID)
		}
		ids[p.ID] = true
		if name := strings.TrimSpace(p.Name); name == "" {
			fail("page %s has no name", p.ID)
		} else if names[name] {
			fail("page %s has the name of another page: %s", p.ID, name)
		} else {
			names[name] = true
		}
		if len(p.Tasks) == 0 && len(p.Workflows) == 0 {
			fail("page %s holds nothing", p.ID)
		}
		for _, id := range p.Tasks {
			if slices.Contains(carried, id) {
				others["task "+id] = home(others["task "+id], "page "+p.ID)
				continue
			}
			i, ok := taskBinding(a, id)
			if !ok {
				fail("page %s holds %s, which is no task of the app", p.ID, id)
				continue
			}
			f, _ := lookup(a.Tasks[i].Operation)
			if _, why := compileInstalled(a, a.Tasks[i], f, concepts); why != "" {
				fail("page %s holds %s, which does not compile: %s", p.ID, id, why)
			}
			bindings[i] = home(bindings[i], "page "+p.ID)
		}
		for _, id := range p.Workflows {
			if !slices.ContainsFunc(a.Protected, func(w Protected) bool { return a.ID+"."+w.ID == id }) {
				fail("page %s holds %s, which is no workflow of the app", p.ID, id)
				continue
			}
			others["workflow "+id] = home(others["workflow "+id], "page "+p.ID)
		}
	}
	for i, b := range a.Tasks {
		if n := len(bindings[i]); n != 1 {
			fail("task %s.%s has %d homes %v", b.Operation, b.Intent, n, bindings[i])
		}
	}
	for _, id := range carried {
		if n := len(others["task "+id]); n != 1 {
			fail("task %s has %d homes %v", id, n, others["task "+id])
		}
	}
	for _, w := range a.Protected {
		id := "workflow " + a.ID + "." + w.ID
		if n := len(others[id]); n != 1 {
			fail("%s is on %d pages %v", id, n, others[id])
		}
	}
	return problems
}

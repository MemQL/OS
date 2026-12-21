package discovery

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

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

// summaryOf names an app's kinds and pages for myApps, deciding its workflows
// and the tasks Identity carries as appForMe does.
func summaryOf(ctx context.Context, e *memql.MemQLEngine, a App, r Request) ([]KindName, []PageName) {
	flow := func(r Request, w Protected) bool {
		one := a
		one.Protected = []Protected{w}
		return len(workflows(ctx, one, r)) == 1
	}
	carried := func(r Request) ([]Task, error) {
		if a.ID != "identity" {
			return nil, nil
		}
		d := &Description{}
		err := identityExtras(ctx, e, r, d)
		return d.Tasks, err
	}
	return summarize(ctx, a, r, e.DiscoverableFunction, e.Concepts(), flow, carried)
}

// summarize names the kinds and pages the app's own answer would carry for
// this person at no selected record. It asks only what decides them, one
// binding or workflow at a time, and stops at the first of each kind's or
// page's references that is offered: a kind's list, read and creates, a
// page's tasks and then its workflows. flow says whether the answer offers a
// protected workflow, and carried gives the tasks the answer carries beyond
// the bindings, asked for once and only when a page needs them. When those
// cannot be read the answer is refused, and it names nothing.
func summarize(ctx context.Context, a App, r Request, find func(context.Context, string) (*memql.Function, bool), concepts nodes.Registry,
	flow func(Request, Protected) bool, carried func(Request) ([]Task, error)) ([]KindName, []PageName) {
	r.Target, r.Facts = Target{Kind: a.RecordType}, nil
	answered := map[int][]Task{}
	var extra []Task
	asked, refused := false, false
	offered := func(id string) bool {
		if slices.Contains(extraTaskIDs[a.ID], id) {
			if !asked && carried != nil {
				var err error
				extra, err = carried(r)
				refused = err != nil
			}
			asked = true
			return slices.ContainsFunc(extra, func(t Task) bool { return t.ID == id })
		}
		i, ok := taskBinding(a, id)
		if !ok {
			return false
		}
		tasks, done := answered[i]
		if !done {
			tasks = offer(ctx, a, r, find, concepts, func(j int) bool { return j == i })
			answered[i] = tasks
		}
		return slices.ContainsFunc(tasks, func(t Task) bool { return t.ID == id })
	}
	flowOffered := func(id string) bool {
		for _, w := range a.Protected {
			if a.ID+"."+w.ID == id {
				return flow != nil && flow(r, w)
			}
		}
		return false
	}
	var kinds []KindName
	for _, k := range a.Kinds {
		if slices.ContainsFunc(append([]string{k.List, k.Read}, k.Create...), offered) {
			kinds = append(kinds, KindName{ID: k.ID, Name: k.Name, Plural: k.Plural})
		}
	}
	var pages []PageName
	for _, p := range a.Pages {
		if slices.ContainsFunc(p.Tasks, offered) || slices.ContainsFunc(p.Workflows, flowOffered) {
			pages = append(pages, PageName{ID: p.ID, Name: p.Name})
		}
	}
	if refused {
		return nil, nil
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
// and each workflow that is on no page or on more than one. A task's home is
// a kind of the answer whose list, read, create or fact it is, or whose
// record type is the one the task needs; otherwise a page that holds it.
func homeless(a App, d Description) []string {
	var problems []string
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
	return problems
}

// CheckHomes holds an answer of a registered app to the rule that each of
// its tasks has exactly one home and each of its workflows is on exactly one
// page. It answers one line for each task or workflow that breaks it.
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

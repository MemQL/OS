package discovery

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// Kind is one sort of object an app holds, such as an audience or a website.
// The app declares it beside its tasks, and it says what no installed
// declaration says on its own: which tasks list, read and create the
// objects, which output names one and which hold its state, what each state
// means, which record tasks change that state and which cannot be undone,
// the unit of a number and which reads each give one fact about an object.
//
// A kind adds no task and removes none. An answer carries a kind only when it
// offers the kind's list, its read or one of its creates, and the kind then
// names only tasks that answer offers. Each name of a task is its ID in an
// answer: an operation and an intent, which a variant may set.
type Kind struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Plural string   `json:"plural"`
	List   string   `json:"list,omitempty"`
	Read   string   `json:"read,omitempty"`
	Create []string `json:"create,omitempty"`
	// Rows is the output of a list that holds one entry for each object,
	// for a kind with no read. Title and State then name fields of an entry.
	Rows string `json:"rows,omitempty"`
	// Title is the output that names one object.
	Title string `json:"title"`
	// States are the outputs that may hold an object's state, in order. The
	// first whose field holds one of its values names the object's state.
	States []State `json:"states,omitempty"`
	// Changes are the record tasks that change the state of the selected
	// object. Final are those among them that cannot be undone.
	Changes []string `json:"changes,omitempty"`
	Final   []string `json:"final,omitempty"`
	// Units gives the unit of each numeric output that has one.
	Units map[string]string `json:"units,omitempty"`
	// Facts are reads without side effects that each give one fact about
	// the selected object.
	Facts []string `json:"facts,omitempty"`
}

// State names an output that may hold an object's state, with a plain
// meaning for each value that names it, in the order its declaration allows
// them. A kind's last state declares every value its field allows, so that
// every object has exactly one state; an earlier one declares only the values
// that come before the rest.
type State struct {
	Field  string  `json:"field"`
	Values []Value `json:"values"`
	// Concept names the installed concept a builtin read copies the field
	// from. A query's own concept needs no naming. It is never sent.
	Concept string `json:"-"`
}

// Value is one value of a state, a string or a boolean, and what it means.
type Value struct {
	Value   any    `json:"value"`
	Meaning string `json:"meaning"`
}

// StateOf names an object's state: the first of the kind's states whose field
// holds one of its values, and that value with its meaning.
func (k Kind) StateOf(object map[string]any) (State, Value, bool) {
	for _, s := range k.States {
		for _, v := range s.Values {
			if object[s.Field] == v.Value {
				return s, v, true
			}
		}
	}
	return State{}, Value{}, false
}

// KindName is what myApps says of a kind, so that navigation needs no
// second read.
type KindName struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Plural string `json:"plural"`
}

// offeredKinds keeps the kinds of which the answer offers a task: one the
// kind names, or one that needs a record of its type. Each names only the
// tasks the answer offers. The registered kinds stay as they are.
func offeredKinds(a App, tasks []Task) []Kind {
	kinds := a.Kinds
	if len(kinds) == 0 {
		return nil
	}
	offered, records := map[string]bool{}, map[string]bool{}
	for _, t := range tasks {
		offered[t.ID] = true
		if i, ok := taskBinding(a, t.ID); ok && a.Tasks[i].RequiresRecord && !slices.Contains(extraTaskIDs[a.ID], t.ID) {
			records[recordKind(a, a.Tasks[i])] = true
		}
	}
	one := func(id string) string {
		if offered[id] {
			return id
		}
		return ""
	}
	some := func(ids []string) []string {
		var out []string
		for _, id := range ids {
			if offered[id] {
				out = append(out, id)
			}
		}
		return out
	}
	var out []Kind
	for _, k := range kinds {
		k.List, k.Read, k.Create = one(k.List), one(k.Read), some(k.Create)
		k.Changes, k.Final, k.Facts = some(k.Changes), some(k.Final), some(k.Facts)
		if k.List == "" && k.Read == "" && len(k.Create) == 0 && len(k.Facts) == 0 && len(k.Changes) == 0 && len(k.Final) == 0 && !records[k.ID] {
			continue
		}
		k.States = slices.Clone(k.States)
		for i := range k.States {
			k.States[i].Values = slices.Clone(k.States[i].Values)
		}
		k.Units = maps.Clone(k.Units)
		out = append(out, k)
	}
	return out
}

// kindTasks are the tasks a kind names, in the order myApps asks for them.
func kindTasks(k Kind) []string {
	var ids []string
	for _, id := range slices.Concat([]string{k.List, k.Read}, k.Create, k.Facts, k.Changes, k.Final) {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// recordBindings are the bindings whose tasks need a record of the kind's
// type.
func recordBindings(a App, k Kind) []int {
	var out []int
	for i, b := range a.Tasks {
		if b.RequiresRecord && recordKind(a, b) == k.ID {
			out = append(out, i)
		}
	}
	return out
}

// taskBinding finds the binding that offers a task: the one whose intent the
// ID names, or else the only binding of that operation whose variants may
// set the intent.
func taskBinding(a App, id string) (int, bool) {
	op, intent, ok := strings.Cut(id, ".")
	if !ok || op == "" || intent == "" {
		return 0, false
	}
	found, renaming := -1, 0
	for i, b := range a.Tasks {
		switch {
		case b.Operation != op:
		case b.Intent == intent:
			return i, true
		case b.Variants != nil:
			found = i
			renaming++
		}
	}
	return found, renaming == 1
}

// CheckKinds holds the kinds of every registered app to the declarations
// the engine has installed. It answers one line for each rule a kind breaks,
// and nothing when every kind holds.
func CheckKinds(e *memql.MemQLEngine) []string {
	if e == nil {
		return []string{"no engine"}
	}
	var problems []string
	for _, id := range slices.Sorted(maps.Keys(apps)) {
		problems = append(problems, checkKinds(apps[id], e.Functions().Lookup, e.Concepts())...)
	}
	return problems
}

// use is one task a kind names, with its binding and installed contract.
type use struct {
	b    Binding
	f    *memql.Function
	task Task
}

func checkKinds(a App, lookup func(string) (*memql.Function, bool), concepts nodes.Registry) []string {
	var problems []string
	seen := map[string]bool{}
	for _, k := range a.Kinds {
		fail := func(format string, args ...any) {
			problems = append(problems, a.ID+" "+k.ID+": "+fmt.Sprintf(format, args...))
		}
		if k.ID == "" || k.ID != a.RecordType && !slices.Contains(a.RecordTypes, k.ID) {
			fail("is not a record type of the app")
		}
		if seen[k.ID] {
			fail("is declared twice")
		}
		seen[k.ID] = true
		if strings.TrimSpace(k.Name) == "" || strings.TrimSpace(k.Plural) == "" || strings.TrimSpace(k.Title) == "" {
			fail("needs a name, a plural and a title")
		}
		if k.List == "" && k.Read == "" {
			fail("names no task that lists or reads it")
		}
		find := func(role, id string) (use, bool) {
			i, ok := taskBinding(a, id)
			if !ok {
				fail("%s %s is no task of the app", role, id)
				return use{}, false
			}
			b := a.Tasks[i]
			f, _ := lookup(b.Operation)
			task, why := compileInstalled(a, b, f, concepts)
			if why != "" {
				fail("%s %s does not compile: %s", role, id, why)
				return use{}, false
			}
			return use{b, f, task}, true
		}
		record := func(b Binding) bool {
			kind := b.RecordType
			if kind == "" {
				kind = a.RecordType
			}
			return b.RequiresRecord && kind == k.ID
		}
		writes := func(b Binding) bool { return b.Confirm || len(b.Affects) > 0 || b.Adapter != "" }

		var list, read *use
		if k.List != "" {
			if u, ok := find("list", k.List); ok {
				list = &u
				if u.b.Shape != "page" && u.b.Shape != "many" || writes(u.b) || record(u.b) {
					fail("list %s does not list objects", k.List)
				}
			}
		}
		if k.Read != "" {
			if u, ok := find("read", k.Read); ok {
				read = &u
				if !record(u.b) || u.b.Shape != "one" || writes(u.b) {
					fail("read %s does not read one selected %s", k.Read, k.ID)
				}
			}
		}
		for _, id := range k.Create {
			if u, ok := find("create", id); ok && (record(u.b) || !writes(u.b)) {
				fail("create %s does not make a new %s", id, k.ID)
			}
		}
		var changes []use
		for _, id := range k.Changes {
			if u, ok := find("change", id); ok {
				changes = append(changes, u)
				if !record(u.b) || !writes(u.b) {
					fail("change %s does not change one selected %s", id, k.ID)
				}
			}
		}
		for _, id := range k.Final {
			if !slices.Contains(k.Changes, id) {
				fail("final %s is not one of its changes", id)
			}
		}
		var facts []use
		for _, id := range k.Facts {
			u, ok := find("fact", id)
			if !ok {
				continue
			}
			facts = append(facts, u)
			switch {
			case !record(u.b):
				fail("fact %s is not about one selected %s", id, k.ID)
			case writes(u.b):
				fail("fact %s changes something", id)
			case u.task.Channel == "query":
			case u.f.IsBuiltin() && u.f.RequiresCapability.Verb == "read" && projection(a.Domain, u.b.Operation):
			default:
				fail("fact %s is neither a query nor a reviewed projection", id)
			}
		}

		// The title and state are fields of the object as its read answers
		// it, or as each entry of its list's rows does.
		source := read
		if source == nil {
			source = list
		}
		if source == nil {
			continue
		}
		fields := source.task.Outputs
		if k.Rows != "" {
			fields = nil
			if read != nil || list == nil {
				fail("rows %s belong to a kind with a list and no read", k.Rows)
			} else if !slices.Contains(list.task.Outputs, k.Rows) {
				fail("rows %s are no output of %s", k.Rows, k.List)
			}
		}
		if fields != nil && !slices.Contains(fields, k.Title) {
			fail("title %s is no output of %s", k.Title, source.task.ID)
		}
		stated := map[string]bool{}
		for i, s := range k.States {
			if fields != nil && !slices.Contains(fields, s.Field) {
				fail("state %s is no output of %s", s.Field, source.task.ID)
			}
			if stated[s.Field] {
				fail("state %s is declared twice", s.Field)
			}
			stated[s.Field] = true
			if len(s.Values) == 0 {
				fail("state %s declares no value", s.Field)
			}
			for _, v := range s.Values {
				if strings.TrimSpace(v.Meaning) == "" {
					fail("state value %v has no meaning", v.Value)
				}
			}
			allowed, why := stateValues(a, s, *source, changes, concepts)
			switch {
			case why != "":
				fail("state %s %s", s.Field, why)
			case i == len(k.States)-1 && !sameValues(s.Values, allowed):
				fail("state %s, the last, declares %v where its declaration allows %v", s.Field, valuesOf(s.Values), allowed)
			case !inOrder(s.Values, allowed):
				fail("state %s declares %v, which are not among %v in their order", s.Field, valuesOf(s.Values), allowed)
			}
		}
		answering := append([]use{*source}, facts...)
		if list != nil && list != source {
			answering = append(answering, *list)
		}
		for _, field := range slices.Sorted(maps.Keys(k.Units)) {
			if strings.TrimSpace(k.Units[field]) == "" {
				fail("unit of %s is empty", field)
			}
			answered, kind := false, ""
			for _, u := range answering {
				if !slices.Contains(u.task.Outputs, field) {
					continue
				}
				answered = true
				if t, ok := propertyType(a, u.f.BoundConcept, field, concepts); ok && t != "integer" && t != "number" {
					kind = t
				}
			}
			switch {
			case !answered:
				fail("unit of %s is on no output of its tasks", field)
			case kind != "":
				fail("unit of %s is on a %s", field, kind)
			}
		}
	}
	return problems
}

// projection reports whether the review inventory reaches operations of the
// domain through this builtin as authorized projections.
func projection(domain, op string) bool {
	for key, r := range routes {
		if strings.HasPrefix(key, domain+"/") && r.reason == "authorized projection" && r.through == op {
			return true
		}
	}
	return false
}

// stateValues are the values the installed declarations allow a state field
// to hold. A field of a concept of the app's own domain allows its choices
// or a boolean's two values. A builtin's own field allows the choices one of
// the kind's changes declares for it, and otherwise is a boolean, which the
// app's own tests show its entries hold.
func stateValues(a App, s State, source use, changes []use, concepts nodes.Registry) ([]any, string) {
	concept := s.Concept
	if concept == "" && !source.f.IsBuiltin() {
		concept = source.f.BoundConcept
	}
	if concept != "" {
		if !strings.HasPrefix(concept, "v1:"+a.Domain+":") {
			return nil, "is read from " + concept + ", which is not the app's own"
		}
		p, ok := property(concept, s.Field, concepts)
		switch {
		case !ok:
			return nil, "is no field of " + concept
		case p.Type == "boolean":
			return []any{false, true}, ""
		case p.Type == "string" && len(p.Enum) > 0:
			return p.Enum, ""
		}
		return nil, "holds no choice in " + concept
	}
	for _, c := range changes {
		if c.f == nil || c.f.BuiltinArgs == nil {
			continue
		}
		for _, field := range c.f.BuiltinArgs.Fields {
			if field == nil || field.Name != s.Field {
				continue
			}
			if len(field.Enum) > 0 {
				return field.Enum, ""
			}
			if field.Type == "bool" || field.Type == "boolean" {
				return []any{false, true}, ""
			}
			return nil, "holds no choice in " + c.task.ID
		}
	}
	return []any{false, true}, ""
}

type conceptProperty struct {
	Type string
	Enum []any
}

func property(concept, field string, concepts nodes.Registry) (conceptProperty, bool) {
	if concepts == nil {
		return conceptProperty{}, false
	}
	c, err := concepts.Get(concept)
	if err != nil || c == nil || c.Name != concept {
		return conceptProperty{}, false
	}
	raw, err := c.DefinitionSchema()
	var schema struct{ Properties map[string]conceptProperty }
	if err != nil || json.Unmarshal(raw, &schema) != nil {
		return conceptProperty{}, false
	}
	p, ok := schema.Properties[field]
	return p, ok
}

// propertyType is the type of a field of a concept of the app's own domain.
func propertyType(a App, concept, field string, concepts nodes.Registry) (string, bool) {
	if !strings.HasPrefix(concept, "v1:"+a.Domain+":") {
		return "", false
	}
	p, ok := property(concept, field, concepts)
	return p.Type, ok && p.Type != ""
}

// inOrder reports whether each value is an allowed one, each at most once and
// in the order allowed.
func inOrder(values []Value, allowed []any) bool {
	next := 0
	for _, v := range values {
		i := slices.Index(allowed[next:], v.Value)
		if i < 0 {
			return false
		}
		next += i + 1
	}
	return true
}

func sameValues(values []Value, allowed []any) bool {
	if len(values) != len(allowed) {
		return false
	}
	for i, v := range values {
		if v.Value != allowed[i] {
			return false
		}
	}
	return true
}

func valuesOf(values []Value) []any {
	var out []any
	for _, v := range values {
		out = append(out, v.Value)
	}
	return out
}

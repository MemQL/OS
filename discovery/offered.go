package discovery

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Offered opens one task to assistants, the programs a person has connected to
// act for them. It says what an assistant may use and grants nothing: the
// person's role and the provider's own checks decide about each call, as they
// do when the person makes it.
type Offered struct { // exactly one of the two
	Read   *OfferedRead
	Action *OfferedAction
}

// OfferedRead says what an assistant may see of a read's answer, how it asks
// for the next page, and how soon the answer is worth asking for again.
type OfferedRead struct {
	Rows             string         // the output that holds the rows, such as "machines"; "" when the answer is one thing
	Key              string         // where a row's record id is, as a dot path, such as "agent.ID"; needed with Rows
	Fields           []OfferedField // the top-level values of a row, or of the one thing, that an assistant may see
	Optional         []string       // the names of those of Fields that an answer can lack; an assistant is told null then
	Next             string         // the output that holds the marker of the next page; "" when there is one page
	After            string         // the input that takes that marker, and comes from Cursor
	ReadAgainSeconds int            // how soon a page reads again; 0 means 30
}

// OfferedField is one of those values, by its name in the answer. Says is what
// it is, in one sentence of at most 160 characters. An assistant knows nothing
// else about it, and passes on what it makes of it. So the sentence is for
// somebody who sees the answer and not the code. It says when the value is true,
// of what it is the count, or which words it can be. Where another value of the
// answer makes it false, empty or old, it names that one.
type OfferedField struct{ Name, Says string }

// OfferedAction offers a change in every form its task can take. Nothing here
// can see what its handler does, so whoever offers an action makes sure of three
// things:
//
//   - The handler refuses before it changes anything, or takes back what it did.
//     An assistant is told, and the person's record of work says, that what was
//     refused changed nothing.
//   - It refuses with an error. An answer without one counts as done.
//   - The change bears being made twice, or the handler notices the second time.
//     An assistant may try again after a failure that changed something.
type OfferedAction struct {
	Intents []OfferedIntent // the other intents this binding's variants can take
}

// OfferedIntent is one of those forms, in the words a person reads.
type OfferedIntent struct{ Intent, Effect string }

// validateOffered stops the program as it starts when an app offers what it
// could not keep.
func validateOffered(a App) {
	for _, b := range a.Tasks {
		if b.Offered == nil {
			continue
		}
		if why := unkept(a, b); why != "" {
			panic("app " + a.ID + " cannot offer " + b.Operation + "." + b.Intent + " to assistants: " + why)
		}
	}
}

// unkept is why an offer could not be kept, or "".
func unkept(a App, b Binding) string {
	read, action := b.Offered.Read, b.Offered.Action
	switch {
	case a.Domain == "identity":
		return "the identity domain offers nothing"
	case b.Confirm:
		return "the person has to confirm it"
	case b.Form != nil:
		return "it has a reviewed form"
	case b.Adapter != "":
		return "it needs a dedicated editor"
	case len(b.PrivateFields) > 0 || b.OmitRedacted != "":
		return "it has private fields"
	case b.Channel != "builtin":
		return "its channel is " + strconv.Quote(b.Channel) + " and not builtin"
	case (read == nil) == (action == nil):
		return "the offer has to be one of the two, a read or an action"
	}
	if read != nil {
		lacking := slices.DeleteFunc(slices.Clone(read.Optional), func(name string) bool {
			return slices.ContainsFunc(read.Fields, func(field OfferedField) bool { return field.Name == name })
		})
		switch {
		case len(read.Fields) == 0:
			return "the read names no fields"
		case len(lacking) > 0:
			return "an answer can lack " + strconv.Quote(lacking[0]) + ", which it does not offer"
		case read.Rows != "" && read.Key == "":
			return "its rows have no key"
		case (read.Next == "") != (read.After == ""):
			return "a next page needs both its marker and the input that takes it"
		case read.After != "" && b.Inputs[read.After] != Cursor:
			return "its next page is asked for with " + strconv.Quote(read.After) + ", which is no input that comes from " + strconv.Quote(Cursor)
		}
		named := map[string]bool{}
		for _, field := range read.Fields {
			if named[field.Name] {
				return "its value " + strconv.Quote(field.Name) + " is named twice"
			}
			named[field.Name] = true
			if !oneSentence(field.Says) {
				return "nothing says what its value " + strconv.Quote(field.Name) + " is in one sentence of at most 160 characters"
			}
		}
	}
	// What needs a record is described from the mark alone before any record is
	// named, and so is every other intent of an action. Neither has a
	// description to fall back on there.
	if b.RequiresRecord && b.Effect == "" {
		return "it needs a record and has no effect of its own to describe it with"
	}
	if action != nil {
		for _, other := range action.Intents {
			if other.Effect == "" {
				return "its intent " + strconv.Quote(other.Intent) + " has no effect to describe it with"
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(b.Inputs)) {
		switch source := b.Inputs[name]; source {
		case Account, Record, Cursor, Fixed, Person:
		default:
			return "its input " + name + " comes from " + strconv.Quote(source)
		}
	}
	if b.OptionalPrevious != "" {
		return "its input " + b.OptionalPrevious + " comes from " + strconv.Quote(Previous)
	}
	offered := map[string]bool{}
	for _, other := range a.Tasks {
		if other.Operation != b.Operation {
			continue
		}
		if other.Offered == nil {
			return "another task of that operation is not offered, and a provider cannot tell them apart"
		}
		// An assistant names a task by its operation and its intent.
		intents := []OfferedIntent{{Intent: other.Intent}}
		if other.Offered.Action != nil {
			intents = append(intents, other.Offered.Action.Intents...)
		}
		for _, form := range intents {
			if offered[form.Intent] {
				return "its intent " + strconv.Quote(form.Intent) + " is offered twice"
			}
			offered[form.Intent] = true
		}
	}
	return ""
}

// oneSentence is whether a text is a single sentence of at most 160 characters.
func oneSentence(text string) bool {
	says, more, ended := strings.Cut(text+" ", ". ")
	return ended && strings.TrimSpace(says) != "" && more == "" && utf8.RuneCountInString(text) <= 160
}

// Mark is one offered binding, for the program that puts the tasks in front of
// assistants. It says what an app offers, never who may use it.
type Mark struct {
	App, AppName, Provider string
	Operation              string
	// Effect is "" where the installed function's description says it.
	Subject, Intent, Effect, Shape string
	RecordType                     string // the binding's record type, else the app's, when the task needs a record
	RequiresRecord                 bool
	Inputs                         map[string]string // name → source
	Affects                        []string
	Offered                        Offered
}

// Marks is every offered binding of every registered app, in the order the
// apps registered. Each call answers copies of its own.
func Marks() []Mark {
	var marks []Mark
	for _, id := range order {
		a := apps[id]
		for _, b := range a.Tasks {
			if b.Offered == nil {
				continue
			}
			m := Mark{
				App: a.ID, AppName: a.Name, Provider: a.Provider, Operation: b.Operation,
				Subject: b.Subject, Intent: b.Intent, Effect: b.Effect, Shape: b.Shape,
				RequiresRecord: b.RequiresRecord, Inputs: maps.Clone(b.Inputs), Affects: slices.Clone(b.Affects),
				Offered: b.Offered.clone(),
			}
			if m.RequiresRecord {
				m.RecordType = b.RecordType
				if m.RecordType == "" {
					m.RecordType = a.RecordType
				}
			}
			marks = append(marks, m)
		}
	}
	return marks
}

func (o Offered) clone() Offered {
	if o.Read != nil {
		read := *o.Read
		read.Fields, read.Optional = slices.Clone(read.Fields), slices.Clone(read.Optional)
		o.Read = &read
	}
	if o.Action != nil {
		o.Action = &OfferedAction{Intents: slices.Clone(o.Action.Intents)}
	}
	return o
}

// Registered answers whether any app registered under that id, with the name
// and the purpose it gave.
func Registered(app string) (name, purpose string, ok bool) {
	a, ok := apps[app]
	return a.Name, a.Purpose, ok
}

// RecordType is the kind of record the app takes, or "" when it takes none or
// no app registered under that id.
func RecordType(app string) string { return apps[app].RecordType }

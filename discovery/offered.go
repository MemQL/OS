package discovery

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/auth"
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
	Rows             string         // the output that holds the rows, such as "machines"; "" when the answer is one record
	Key              string         // where a row's record id is, as a dot path, such as "agent.ID"; needed with Rows
	Fields           []OfferedField // the top-level values of a row, or of the one record, that an assistant may see
	Next             string         // the output that holds the marker of the next page; "" when there is one page
	After            string         // the input that takes that marker, and comes from Cursor
	SaysCut          bool           // whether the first page also says that it is cut when there is a next one, for whoever asks for no other
	ReadAgainSeconds int            // how soon a page reads again; 0 means 30
	// ByPlace is what some of the fields say instead where places decide, by their names.
	ByPlace map[string]string `json:"-"`
	// OnTeam are the values that there are only where places decide, beside Fields.
	OnTeam []OfferedField `json:"-"`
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
	// Touch is "" for a change that is made at once. Otherwise the person has to
	// approve each one with their passkey, on a page of the instance's own, and
	// Touch names the builtin that says what they approve. It takes the inputs of
	// the task's operation, refuses what that would refuse, changes nothing, and
	// answers one record: says, one or two sentences of at most 300 characters, and
	// details, at most 60 lines of at most 120 each. They name each value that the
	// person or their assistant sent, and what one that was left out comes to: nothing
	// here can see that one is missing. Nothing in them changes by itself, because they
	// are asked for again as the change is made and have to be the same.
	Touch string
	// Refusals are those of the handler that the person is told in the app's words. The
	// handler refuses with a memql.BuiltinRefusal, which has the code. Any other refusal
	// is told in the door's.
	Refusals []OfferedRefusal
}

// OfferedRefusal is one of those: the code, what it comes to, which is one of those
// below, and why, in one sentence to the person of at most 160 characters. It is the
// same for every record, so it names none. The builtin with the words of a touch
// refuses by the same codes.
type OfferedRefusal struct{ Code, As, Says string }

// What a refusal of an app's own can come to.
const (
	NeedsPerson = "needs_confirmation" // the person can do it themselves, signed in
	TryAgain    = "try_again"          // it can be asked for again shortly, as it is
	WrongInput  = "invalid_input"      // it can be asked for with something else
	NotPossible = "not_allowed"        // it cannot be done here, whoever asks and however
)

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
	case b.Confirm && (action == nil || action.Touch == ""):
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
		switch {
		case len(read.Fields) == 0:
			return "the read names no fields"
		case read.Rows != "" && read.Key == "":
			return "its rows have no key"
		case (read.Next == "") != (read.After == ""):
			return "a next page needs both its marker and the input that takes it"
		case read.After != "" && b.Inputs[read.After] != Cursor:
			return "its next page is asked for with " + strconv.Quote(read.After) + ", which is no input that comes from " + strconv.Quote(Cursor)
		}
		named := map[string]bool{}
		for _, field := range slices.Concat(read.Fields, read.OnTeam) {
			if named[field.Name] {
				return "its value " + strconv.Quote(field.Name) + " is named twice"
			}
			named[field.Name] = true
			if !oneSentence(field.Says) {
				return "nothing says what its value " + strconv.Quote(field.Name) + " is in one sentence of at most 160 characters"
			}
		}
		for _, name := range slices.Sorted(maps.Keys(read.ByPlace)) {
			if !named[name] || !oneSentence(read.ByPlace[name]) {
				return "what it says of " + strconv.Quote(name) + " where places decide is no sentence of at most 160 characters about one of its values"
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
		told := map[string]bool{}
		for _, own := range action.Refusals {
			switch {
			case own.Code == "" || told[own.Code]:
				return "a refusal of its own has no code, or that of another: " + strconv.Quote(own.Code)
			case !slices.Contains([]string{NeedsPerson, TryAgain, WrongInput, NotPossible}, own.As):
				return "its refusal " + strconv.Quote(own.Code) + " comes to " + strconv.Quote(own.As)
			case !oneSentence(own.Says):
				return "its refusal " + strconv.Quote(own.Code) + " does not say why in one sentence of at most 160 characters"
			}
			told[own.Code] = true
		}
		// It runs before the person has approved anything.
		if action.Touch != "" && slices.ContainsFunc(a.Tasks, func(task Binding) bool { return task.Operation == action.Touch }) {
			return "its touch is worded by " + strconv.Quote(action.Touch) + ", which is a task itself"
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
		// It takes the same inputs, and would be the way round the touch.
		if other.Offered.touch() != b.Offered.touch() {
			return "another task of that operation has another touch, or none"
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

// touch is the builtin that words the offer's touch, or "" for one without.
func (o Offered) touch() string {
	if o.Action == nil {
		return ""
	}
	return o.Action.Touch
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
// apps registered. Each call answers copies of its own, in the words that hold here
// (OfferedRead.ByPlace), and without what there is only where places decide, if they do not.
func Marks() []Mark {
	var marks []Mark
	for _, id := range order {
		a := apps[id]
		for _, b := range a.Tasks {
			if b.Offered == nil || b.OnTeam && NeedsDataRight() {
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
		read.Fields, read.ByPlace, read.OnTeam = slices.Clone(read.Fields), nil, nil
		for i, field := range read.Fields {
			if says := o.Read.ByPlace[field.Name]; says != "" && !NeedsDataRight() {
				read.Fields[i].Says = says
			}
		}
		if !NeedsDataRight() {
			read.Fields = append(read.Fields, o.Read.OnTeam...)
		}
		o.Read = &read
	}
	if o.Action != nil {
		o.Action = &OfferedAction{Intents: slices.Clone(o.Action.Intents), Touch: o.Action.Touch, Refusals: slices.Clone(o.Action.Refusals)}
	}
	return o
}

// Operations are those of every task of every registered app, offered or not, and
// those of the protected workflows.
func Operations() []string {
	var operations []string
	for _, id := range order {
		for _, b := range apps[id].Tasks {
			operations = append(operations, b.Operation)
		}
		for _, w := range apps[id].Protected {
			operations = append(operations, strings.Fields(w.Operations)...)
		}
	}
	return operations
}

// Registered answers whether any app registered under that id, with the name
// and the purpose it gave.
func Registered(app string) (name, purpose string, ok bool) {
	a, ok := apps[app]
	return a.Name, a.purpose(), ok
}

// appsWithoutScreens are what has permissions and may have no entry of its own in the catalogue.
var appsWithoutScreens = map[string]string{"settings": "Settings", "accounts": "Accounts", "reviews": "Reviews", "interface": "Interface"}

// AppName is what people call the app of a permission, and whether it has a name of its own here.
func AppName(app string) (name string, known bool) {
	if name, _, known = Registered(app); !known {
		name, known = appsWithoutScreens[app]
	}
	return cmp.Or(name, app), known
}

// Ended answers whether this instance has had that app, and has it no more.
func Ended(app string) bool { return auth.AppEnded(licensedAs(app)) }

// licensedAs is the app that an app of the catalogue is by license: itself, whatever right its page
// goes by, and the one of that right where it is none of its own.
func licensedAs(app string) string {
	if auth.Bundles()[app] != "" {
		return app
	}
	return auth.AppOfResource(apps[app].Resource)
}

// RegisteredTask answers whether that app registered the task, by the name an assistant
// has for it: its operation and its intent, or one of the other intents it is offered in.
func RegisteredTask(app, task string) bool {
	return slices.ContainsFunc(apps[app].Tasks, func(b Binding) bool {
		intents := []OfferedIntent{{Intent: b.Intent}}
		if b.Offered != nil && b.Offered.Action != nil {
			intents = append(intents, b.Offered.Action.Intents...)
		}
		return slices.ContainsFunc(intents, func(form OfferedIntent) bool { return task == b.Operation+"."+form.Intent })
	})
}

// TaskNamed is the registered name of what was done under this one: the name itself, the one of
// the page for a change that a page offers with its record, and "" where none is registered.
func TaskNamed(app, task string) string {
	if RegisteredTask(app, task) {
		return task
	}
	operation, _, does := strings.Cut(task, ".")
	for _, b := range apps[app].Tasks {
		if does && b.Operation == operation && b.Variants != nil {
			return b.Operation + "." + b.Intent
		}
	}
	return ""
}

// RecordType is the kind of record the app takes, or "" when it takes none or
// no app registered under that id.
func RecordType(app string) string { return apps[app].RecordType }

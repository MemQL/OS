package discovery

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
)

// emptyRegistry gives one test a registry of its own.
func emptyRegistry(t *testing.T) {
	t.Helper()
	held, was := apps, order
	apps, order = map[string]App{}, nil
	t.Cleanup(func() { apps, order = held, was })
}

// offeringApp has one task, a list offered to assistants.
func offeringApp() App {
	return App{ID: "demo", Domain: "demo", Name: "Demo", Purpose: "Keep things.", Resource: "app:demo", Provider: "demo", RecordType: "thing",
		Tasks: []Binding{{Channel: "builtin", Operation: "demoThings", Subject: "thing", Intent: "list", Effect: "List things.", Shape: "page",
			Inputs:  map[string]string{"accountId": Account, "after": Cursor, "kind": Person},
			Outputs: []string{"records", "next"},
			Offered: &Offered{Read: &OfferedRead{Rows: "records", Key: "id", Fields: []OfferedField{{"label", "What it is called."}}, Next: "next", After: "after"}}}}}
}

// refusal registers the app and answers what stopped it, or "".
func refusal(a App) (why string) {
	defer func() {
		if r := recover(); r != nil {
			why = fmt.Sprint(r)
		}
	}()
	Register(a)
	return ""
}

// An offer that could not be kept stops the program as it starts, and says
// which app, which task and why. The same tasks register when none is offered.
func TestRegisterRefusesAnOfferItCannotKeep(t *testing.T) {
	const unsaid = "nothing says what its value %q is in one sentence of at most 160 characters"
	says := func(text string) func(*App, *Binding) {
		return func(_ *App, b *Binding) { b.Offered.Read.Fields[0].Says = text }
	}
	for _, c := range []struct {
		what, why string
		change    func(*App, *Binding)
	}{
		{"a task that needs a confirmation", "confirm", func(_ *App, b *Binding) { b.Confirm = true }},
		{"a reviewed form", "form", func(_ *App, b *Binding) { b.Form = &Form{Method: "things", Resource: "app:demo"} }},
		{"a dedicated editor", "editor", func(_ *App, b *Binding) { b.Adapter = "things" }},
		{"private fields", "private", func(_ *App, b *Binding) { b.PrivateFields = []string{"secretKey"} }},
		{"a private filter", "private", func(_ *App, b *Binding) { b.OmitRedacted = "searchKey" }},
		{"a query", `"query"`, func(_ *App, b *Binding) { b.Channel = "query" }},
		{"a mutation", `"mutation"`, func(_ *App, b *Binding) { b.Channel = "mutation" }},
		{"no channel", "builtin", func(_ *App, b *Binding) { b.Channel = "" }},
		{"neither a read nor an action", "one of the two", func(_ *App, b *Binding) { b.Offered = &Offered{} }},
		{"a read that is also an action", "one of the two", func(_ *App, b *Binding) { b.Offered.Action = &OfferedAction{} }},
		{"a read with no fields", "fields", func(_ *App, b *Binding) { b.Offered.Read.Fields = nil }},
		{"a value without its sentence", fmt.Sprintf(unsaid, "label"), says("")},
		{"a value with a blank for a sentence", fmt.Sprintf(unsaid, "label"), says(" ")},
		{"a value with a full stop for a sentence", fmt.Sprintf(unsaid, "label"), says(".")},
		{"a value with a word that ends no sentence", fmt.Sprintf(unsaid, "label"), says("What it is called")},
		{"a value with two sentences", fmt.Sprintf(unsaid, "label"), says("What it is called. It can change.")},
		{"a value with a sentence of 161 characters", fmt.Sprintf(unsaid, "label"), says(strings.Repeat("a", 160) + ".")},
		{"another value without its sentence", fmt.Sprintf(unsaid, "note"), func(_ *App, b *Binding) {
			b.Offered.Read.Fields = append(b.Offered.Read.Fields, OfferedField{Name: "note"})
		}},
		{"two values of one name", `its value "label" is named twice`, func(_ *App, b *Binding) {
			b.Offered.Read.Fields = append(b.Offered.Read.Fields, OfferedField{"note", "Where it is."}, OfferedField{"label", "What it is for."})
		}},
		{"a value of the team's of that name", `its value "label" is named twice`, func(_ *App, b *Binding) {
			b.Offered.Read.OnTeam = []OfferedField{{"label", "What it is for."}}
		}},
		{"rows without a key", "key", func(_ *App, b *Binding) { b.Offered.Read.Key = "" }},
		{"a next page nobody can ask for", "next page", func(_ *App, b *Binding) { b.Offered.Read.After = "" }},
		{"a page to ask for that is never named", "next page", func(_ *App, b *Binding) { b.Offered.Read.Next = "" }},
		{"a next page asked for with the person's own input", `with "kind", which is no input that comes from "cursor"`, func(_ *App, b *Binding) { b.Offered.Read.After = "kind" }},
		{"a next page asked for with an input it does not have", `with "page", which is no input that comes from "cursor"`, func(_ *App, b *Binding) { b.Offered.Read.After = "page" }},
		{"an input the client makes up", `"generated"`, func(_ *App, b *Binding) { b.Inputs["kind"] = Generated }},
		{"an input from an earlier answer", `"previous"`, func(_ *App, b *Binding) { b.Inputs["kind"] = Previous }},
		{"an optional input from an earlier answer", `"previous"`, func(_ *App, b *Binding) { b.OptionalPrevious = "selection" }},
		{"an input from a placement", `"placement"`, func(_ *App, b *Binding) { b.Inputs["kind"] = Placement }},
		{"an input from an editor", `"adapter"`, func(_ *App, b *Binding) { b.Inputs["kind"] = Adapter }},
		{"an input with no source", "kind", func(_ *App, b *Binding) { b.Inputs["kind"] = "" }},
		{"a task that needs a record and has no words", "effect", func(_ *App, b *Binding) { b.RequiresRecord, b.Effect = true, "" }},
		{"another intent of an action with no words", "effect", func(_ *App, b *Binding) {
			b.Offered = &Offered{Action: &OfferedAction{Intents: []OfferedIntent{{Intent: "count", Effect: "Count things."}, {Intent: "sort"}}}}
		}},
		{"a task of the identity domain", "identity", func(a *App, _ *Binding) { a.Domain = "identity" }},
		{"one of the two tasks of an operation", "tell them apart", func(a *App, b *Binding) {
			other := *b
			other.Intent, other.Offered = "count", nil
			a.Tasks = append(a.Tasks, other)
		}},
		{"two tasks of an operation with one intent", `"list" is offered twice`, func(a *App, b *Binding) { a.Tasks = append(a.Tasks, *b) }},
		{"an action that can turn into another task of its operation", `"count" is offered twice`, func(a *App, b *Binding) {
			other := *b
			other.Intent, other.Offered = "change", &Offered{Action: &OfferedAction{Intents: []OfferedIntent{{Intent: "count", Effect: "Count them."}}}}
			b.Intent = "count"
			a.Tasks = append(a.Tasks, other)
		}},
	} {
		t.Run(c.what, func(t *testing.T) {
			emptyRegistry(t)
			a := offeringApp()
			c.change(&a, &a.Tasks[0])
			got := refusal(a)
			for _, part := range []string{"app demo ", "demoThings." + a.Tasks[0].Intent + " ", c.why} {
				if !strings.Contains(got, part) {
					t.Errorf("the refusal %q does not say %q", got, part)
				}
			}
			if _, _, ok := Registered("demo"); ok {
				t.Error("the app registered all the same")
			}
			for i := range a.Tasks {
				a.Tasks[i].Offered = nil
			}
			if got := refusal(a); got != "" {
				t.Errorf("without the offer it was refused too: %s", got)
			}
		})
	}
	for what, change := range map[string]func(*Binding){
		"a list with pages": func(*Binding) {},
		"a list on one page": func(b *Binding) {
			b.Offered.Read.Next, b.Offered.Read.After = "", ""
		},
		"a sentence of 160 characters, in any letters": func(b *Binding) {
			b.Offered.Read.Fields[0].Says = "At a.example, " + strings.Repeat("é", 145) + "."
		},
		"one record": func(b *Binding) {
			b.RequiresRecord, b.Shape, b.Inputs = true, "one", map[string]string{"id": Record}
			b.Offered = &Offered{Read: &OfferedRead{Fields: []OfferedField{{"label", "What it is called."}}, ReadAgainSeconds: 60}}
		},
		"an action": func(b *Binding) {
			b.RequiresRecord, b.Inputs = true, map[string]string{"id": Record, "paused": Fixed}
			b.Offered = &Offered{Action: &OfferedAction{Intents: []OfferedIntent{{Intent: "resume", Effect: "Start it again."}}}}
		},
		"an action with one intent": func(b *Binding) { b.Offered = &Offered{Action: &OfferedAction{}} },
	} {
		t.Run(what, func(t *testing.T) {
			emptyRegistry(t)
			a := offeringApp()
			change(&a.Tasks[0])
			if got := refusal(a); got != "" {
				t.Fatal("refused:", got)
			}
			if name, purpose, ok := Registered("demo"); !ok || name != "Demo" || purpose != "Keep things." {
				t.Error("registered as", name, purpose, ok)
			}
			if len(Marks()) != 1 {
				t.Error("no mark", Marks())
			}
		})
	}
	t.Run("both tasks of an operation", func(t *testing.T) {
		emptyRegistry(t)
		a := offeringApp()
		other := a.Tasks[0]
		other.Intent = "count"
		a.Tasks = append(a.Tasks, other)
		if got := refusal(a); got != "" || len(Marks()) != 2 {
			t.Error("two offered tasks of one operation:", got, len(Marks()))
		}
	})
}

// A mark is what its app offers and nothing else, in full.
func TestMarksHoldOfferedBindingsOnly(t *testing.T) {
	emptyRegistry(t)
	offered := Binding{Channel: "builtin", Operation: "demoPause", Subject: "thing", Intent: "pause", Effect: "Stop this thing.", Shape: "one", RequiresRecord: true,
		Inputs: map[string]string{"id": Record, "paused": Fixed}, Outputs: []string{"ok"}, Affects: []string{"demoThings"},
		Offered: &Offered{Action: &OfferedAction{Intents: []OfferedIntent{{Intent: "resume", Effect: "Start it again."}}}}}
	Register(App{ID: "other", Domain: "other", Name: "Other", Resource: "app:other", Provider: "other",
		Tasks: []Binding{{Channel: "builtin", Operation: "otherList", Subject: "note", Intent: "list", Effect: "List notes.", Shape: "many", Outputs: []string{"notes"}}}})
	Register(App{ID: "demo", Domain: "demoDomain", Name: "Demo", Purpose: "Keep things.", Resource: "app:demo", Provider: "demoProvider", RecordType: "thing",
		Tasks: []Binding{{Channel: "builtin", Operation: "demoThings", Subject: "thing", Intent: "list", Effect: "List things.", Shape: "many", Outputs: []string{"things"}}, offered}})
	want := []Mark{{
		App: "demo", AppName: "Demo", Provider: "demoProvider",
		Operation: "demoPause", Subject: "thing", Intent: "pause", Effect: "Stop this thing.", Shape: "one",
		RecordType: "thing", RequiresRecord: true,
		Inputs: map[string]string{"id": "record", "paused": "fixed"}, Affects: []string{"demoThings"},
		Offered: Offered{Action: &OfferedAction{Intents: []OfferedIntent{{Intent: "resume", Effect: "Start it again."}}}},
	}}
	if got := Marks(); !reflect.DeepEqual(got, want) {
		t.Fatalf("marks\n%+v\nwant\n%+v", got, want)
	}
	for id, there := range map[string]bool{"demo": true, "other": true, "demoDomain": false, "": false} {
		if _, _, ok := Registered(id); ok != there {
			t.Errorf("an app %q is registered: %t", id, ok)
		}
	}
}

// Marks answers in the order the apps registered, and names a record's kind
// only for a task that needs a record.
func TestMarksKeepTheirOrderAndNameTheirRecords(t *testing.T) {
	emptyRegistry(t)
	read := func(op string, change func(*Binding)) Binding {
		b := offeringApp().Tasks[0]
		b.Operation = op
		change(&b)
		return b
	}
	a, z := offeringApp(), offeringApp()
	a.ID, z.ID = "alpha", "zeta"
	z.Tasks = []Binding{read("zetaList", func(b *Binding) { b.RecordType = "shelf" }), read("zetaThing", func(b *Binding) { b.RequiresRecord = true })}
	a.Tasks = []Binding{read("alphaShelf", func(b *Binding) { b.RequiresRecord, b.RecordType = true, "shelf" })}
	Register(z)
	Register(a)
	// An order that came from a map would hold now and then.
	for range 50 {
		var got []string
		for _, m := range Marks() {
			got = append(got, m.App+"/"+m.Operation+"/"+m.RecordType)
		}
		if want := "zeta/zetaList/ zeta/zetaThing/thing alpha/alphaShelf/shelf"; strings.Join(got, " ") != want {
			t.Fatalf("got %s, want %s", strings.Join(got, " "), want)
		}
	}
}

// What there is only where places decide is in no mark elsewhere, a whole task or one value.
func TestWhatGoesByPlacesIsOfferedWhereTheyDecide(t *testing.T) {
	for _, places := range []bool{true, false} {
		t.Run(fmt.Sprint("places decide: ", places), func(t *testing.T) {
			t.Cleanup(auth.SetPlacesDecide(places))
			emptyRegistry(t)
			a := offeringApp()
			a.Tasks[0].Offered.Read.OnTeam = []OfferedField{{"team", "Which team it is for."}}
			more := offeringApp().Tasks[0]
			more.Operation, more.OnTeam = "demoTeam", true
			a.Tasks = append(a.Tasks, more)
			Register(a)
			var got []string
			for _, m := range Marks() {
				for _, field := range m.Offered.Read.Fields {
					got = append(got, m.Operation+"."+field.Name)
				}
				if m.Offered.Read.OnTeam != nil {
					t.Errorf("%s hands on what holds elsewhere", m.Operation)
				}
			}
			want := []string{"demoThings.label", "demoThings.team", "demoTeam.label"}
			if !places {
				want = want[:1]
			}
			if !slices.Equal(got, want) || len(apps["demo"].Tasks[0].Offered.Read.Fields) != 1 {
				t.Errorf("offered is %q, want %q", got, want)
			}
		})
	}
}

// What Marks hands out belongs to its reader. Nothing it does there changes
// what an app offers.
func TestAReaderCannotChangeAMark(t *testing.T) {
	emptyRegistry(t)
	a := offeringApp()
	action := a.Tasks[0]
	action.Operation, action.Affects = "demoPause", []string{"demoThings"}
	action.Offered = &Offered{Action: &OfferedAction{Intents: []OfferedIntent{{Intent: "resume", Effect: "Start it again."}}}}
	a.Tasks = append(a.Tasks, action)
	Register(a)
	shown := func() string { data, _ := json.Marshal(Marks()); return string(data) }
	before := shown()
	got := Marks()
	got[0].Inputs["kind"] = "changed"
	got[0].Offered.Read.Fields[0].Says = "changed"
	got[0].Offered.Read.Rows = "changed"
	got[1].Affects[0] = "changed"
	got[1].Offered.Action.Intents[0].Intent = "changed"
	got[1].Offered.Action.Intents = nil
	if after := shown(); after != before {
		t.Fatalf("a reader changed the marks from\n%s\nto\n%s", before, after)
	}
}

// A read of one record is asked for with the app's record type.
func TestRecordTypeIsTheAppsOwn(t *testing.T) {
	emptyRegistry(t)
	Register(offeringApp())
	if got := RecordType("demo"); got != "thing" {
		t.Errorf("record type %q", got)
	}
	if got := RecordType("nothing"); got != "" {
		t.Errorf("record type %q of an app nobody registered", got)
	}
}

// A task the person has to confirm can be offered as an action that they approve
// with their passkey, and as nothing else.
func TestAConfirmedTaskIsOfferedOnlyWithATouch(t *testing.T) {
	for _, c := range []struct {
		what    string
		offered Offered
		kept    bool
	}{
		{"an action with a touch", Offered{Action: &OfferedAction{Touch: "demoThingsSays"}}, true},
		{"an action without one", Offered{Action: &OfferedAction{}}, false},
	} {
		emptyRegistry(t)
		a := offeringApp()
		a.Tasks[0].Confirm, a.Tasks[0].Offered = true, &c.offered
		if why := refusal(a); (why == "") != c.kept {
			t.Errorf("%s: %q", c.what, why)
		}
		if c.kept && Marks()[0].Offered.Action.Touch != "demoThingsSays" {
			t.Errorf("%s: the mark does not say what words the touch", c.what)
		}
	}
}

// What words a touch runs before the person has approved anything. Named after a
// task, it would make that task's change with nobody asked.
func TestNoTaskWordsATouch(t *testing.T) {
	for _, touch := range []string{"demoShare", "demoRename"} {
		emptyRegistry(t)
		a := offeringApp()
		a.Tasks = append(a.Tasks,
			Binding{Channel: "builtin", Operation: "demoShare", Subject: "thing", Intent: "share", Effect: "Share it.",
				Offered: &Offered{Action: &OfferedAction{Touch: touch}}},
			Binding{Channel: "builtin", Operation: "demoRename", Subject: "thing", Intent: "rename", Effect: "Rename it."})
		if why := refusal(a); !strings.Contains(why, "demoShare.share") || !strings.Contains(why, `"`+touch+`"`) {
			t.Errorf("a touch worded by %s: %q", touch, why)
		}
	}
}

// Another form of the same operation takes the same inputs. Without the touch it
// would be the way round it, and with another one the person would read other
// words for the same call.
func TestTheFormsOfAnOperationHaveOneTouch(t *testing.T) {
	quick := Binding{Channel: "builtin", Operation: "demoShare", Subject: "thing", Intent: "quick", Effect: "Share it at once."}
	touched := func(by string) *Offered { return &Offered{Action: &OfferedAction{Touch: by}} }
	for what, c := range map[string]struct {
		offered *Offered
		why     string
	}{
		"no touch":      {touched(""), "touch"},
		"another touch": {touched("demoQuickSays"), "touch"},
		"a read":        {&Offered{Read: &OfferedRead{Fields: []OfferedField{{"label", "What it is called."}}}}, "touch"},
		"the same":      {touched("demoShareSays"), ""},
	} {
		for _, first := range []bool{true, false} {
			emptyRegistry(t)
			a := offeringApp()
			share := Binding{Channel: "builtin", Operation: "demoShare", Subject: "thing", Intent: "share", Effect: "Share it.", Confirm: true, Offered: touched("demoShareSays")}
			quick.Offered = c.offered
			if a.Tasks = append(a.Tasks, quick, share); !first {
				a.Tasks = append(offeringApp().Tasks, share, quick)
			}
			why := refusal(a)
			if c.why == "" && why != "" || c.why != "" && (!strings.Contains(why, "demoShare.") || !strings.Contains(why, c.why)) {
				t.Errorf("%s, listed first %v: %q", what, first, why)
			}
		}
	}
}

// What an app refuses by a code of its own can be told in its own words: as a refusal
// that the door has, and in one sentence.
func TestARefusalOfAnAppsOwnIsWhole(t *testing.T) {
	kept := OfferedRefusal{Code: "thing_kept", As: NeedsPerson, Says: "This one is kept, so you have to do it yourself, signed in."}
	for what, c := range map[string]struct {
		refusals []OfferedRefusal
		why      string
	}{
		"one": {[]OfferedRefusal{kept}, ""},
		"two": {[]OfferedRefusal{kept, {"thing_busy", TryAgain, "Others are changing this one just now."}}, ""},
		"one of each kind": {[]OfferedRefusal{kept, {"thing_busy", TryAgain, "Others are changing this one just now."}, {"name_taken", WrongInput, "Another one has this name."},
			{"thing_alone", NotPossible, "This is the only one, so it stays."}}, ""},
		"none by name":                  {[]OfferedRefusal{{"", NeedsPerson, kept.Says}}, "code"},
		"one that is named twice":       {[]OfferedRefusal{kept, kept}, `"thing_kept"`},
		"one that means something else": {[]OfferedRefusal{{"thing_kept", "stale_offer", kept.Says}}, `"stale_offer"`},
		"one that says nothing":         {[]OfferedRefusal{{"thing_kept", TryAgain, ""}}, "sentence"},
		"one that says two things":      {[]OfferedRefusal{{"thing_kept", TryAgain, "It is kept. Try again."}}, "sentence"},
	} {
		emptyRegistry(t)
		a := offeringApp()
		a.Tasks[0].Offered = &Offered{Action: &OfferedAction{Refusals: c.refusals}}
		if why := refusal(a); (why == "") != (c.why == "") || !strings.Contains(why, c.why) {
			t.Errorf("%s: %q", what, why)
		} else if c.why == "" {
			Marks()[0].Offered.Action.Refusals[0].Says = "Something else."
			if !slices.Equal(Marks()[0].Offered.Action.Refusals, c.refusals) || c.refusals[0].Says != kept.Says {
				t.Errorf("%s: the mark has %+v", what, Marks()[0].Offered.Action.Refusals)
			}
		}
	}
}

// Operations are what an app's words are held against, so none is left out: a task
// that is not offered makes its change too, and so does a protected workflow.
func TestOperationsAreThoseOfTasksAndProtectedWorkflows(t *testing.T) {
	emptyRegistry(t)
	a := offeringApp()
	a.Tasks = append(a.Tasks, Binding{Channel: "builtin", Operation: "demoRename", Subject: "thing", Intent: "rename", Effect: "Rename it."})
	Register(a)
	b := a
	b.ID, b.Tasks, b.Protected = "other", nil, []Protected{{Operations: "demoSeal demoOpen"}, {Operations: "demoBurn"}}
	apps[b.ID], order = b, append(order, b.ID) // what it protects would need a route
	if got, want := Operations(), []string{"demoThings", "demoRename", "demoSeal", "demoOpen", "demoBurn"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the operations are %q, want %q", got, want)
	}
}

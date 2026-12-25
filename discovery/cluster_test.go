package discovery

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/uptrace/bun"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/masterkey"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// Cluster is shown to exactly the people whom the Engine answers. Its handler
// asks for the owner's role by itself. So a role that an instance made and gave
// the right is told nothing, and is not shown the app either, and an owner in a
// client's account is there as one of its people.
//
// Whoever is not shown it is answered as if there were no such app.
func TestClusterIsShownToExactlyWhoIsAnswered(t *testing.T) {
	for _, c := range []struct {
		who
		shown, answered bool // in the instance's own account
	}{
		{who{"an owner", auth.RoleOwner, nil}, true, true},
		{who{"an admin", auth.RoleAdmin, nil}, false, false},
		{who{"an admin who was given the right themselves", auth.RoleAdmin, []discoverytest.Row{grant("allow", "read", "app:cluster/master-key")}}, false, false},
		{who{"a developer", auth.RoleDeveloper, nil}, false, false},
		{who{"a writer", auth.RoleWriter, nil}, false, false},
		{who{"a reader", auth.RoleReader, nil}, false, false},
		{who{"a viewer", discoverytest.Viewer, nil}, false, false},
		{ownRole("a-role-given-the-right", 250, []string{"read app:cluster/master-key"}), false, false},
		// Where somebody else owns the organization, the instance's owner can have no
		// place in its account. The Engine answers them, and its catalogue tells them
		// of Identity alone. The page is there for them.
		{who{"an owner without a place in the instance's account", auth.RoleOwner,
			[]discoverytest.Row{account("self", other, true), place("self", person, "", "removed"), user("other", "writer")}}, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := discoverytest.Instance(t, c.role, false, "", c.rows...)
			reads := theEnginesHandler(t, e)
			for _, in := range []string{"self", discoverytest.Client} {
				for by, ctx := range map[string]context.Context{"themselves": discoverytest.CallIn(c.role, in, nil), "their assistant": discoverytest.AssistantIn(c.role, in)} {
					if answered, why := reads(ctx); answered != (c.answered && in == "self") {
						t.Errorf("%s, in the account %s: the Engine reads for them: %t (%v)", by, in, answered, why)
					}
					shown := c.shown && in == "self"
					all, err := Read(ctx, e, "myApps", nil)
					if listed := slices.ContainsFunc(all.Apps, func(a Summary) bool { return a.ID == "cluster" }); err != nil || listed != shown {
						t.Errorf("%s, in the account %s: Cluster is listed: %t (%v)", by, in, listed, err)
					}
					one, refused := Read(ctx, e, "appForMe", map[string]any{"app": "cluster"})
					if !shown {
						if _, none := Read(ctx, e, "appForMe", map[string]any{"app": "nothing"}); one.App != nil || refused == nil || refused.Error() != none.Error() {
							t.Errorf("%s, in the account %s: answered %v, %v, and for no app at all %v", by, in, one.App, refused, none)
						}
						continue
					}
					if refused != nil {
						t.Fatalf("%s, in the account %s: %v", by, in, refused)
					}
					tasks, steps, _ := offered(one.App)
					if !slices.Equal(tasks, []string{"masterKeyReplacement.read"}) || !slices.Equal(steps, []string{"Replace the master key"}) {
						t.Errorf("%s, in the account %s: Cluster has the tasks %q and the steps %q", by, in, tasks, steps)
					}
				}
			}
		})
	}
}

// theEnginesHandler gives the instance the Engine's own handler, over a database
// that is not there. What it returns makes the call and says whether anything
// was to be read for it: the handler judges who asks before it reads.
func theEnginesHandler(t *testing.T, e *memql.MemQLEngine) func(context.Context) (bool, error) {
	t.Helper()
	t.Setenv(secret.EnvMasterKey, strings.Repeat("ab", 32))
	t.Setenv(secret.EnvSecondMasterKey, "")
	plugins := memql.RegisteredPlugins()
	at := slices.IndexFunc(plugins, func(p memql.PluginRegistration) bool { return p.Name == "masterkey" })
	if at < 0 {
		t.Fatal("the Engine has no plug-in for the master key")
	}
	asked := false
	plugin, err := plugins[at].Factory(memql.PluginContext{
		BunDB:                  func() *bun.DB { asked = true; return nil },
		OpenMaintenanceSession: func(context.Context) (*sql.Conn, func(), error) { return nil, nil, errors.New("no database") },
	})
	if err == nil {
		err = e.RegisterIntegration(plugin)
	}
	if err != nil {
		t.Fatal(err)
	}
	return func(ctx context.Context) (bool, error) {
		asked = false
		_, err := e.Execute(ctx, "builtin masterKeyReplacement()")
		return asked, err
	}
}

// clustersMark is the one read that Cluster opens to assistants.
func clustersMark(t *testing.T) Mark {
	t.Helper()
	marks := slices.DeleteFunc(Marks(), func(m Mark) bool { return m.App != "cluster" })
	if len(marks) != 1 || marks[0].Offered.Read == nil {
		t.Fatalf("Cluster offers %+v, want one read", marks)
	}
	return marks[0]
}

// Every field that an assistant is offered is one of the Engine's answer, and
// those that the answer can lack are the ones the Engine leaves out of it. The
// rest is named here, so that a field that comes new to the answer is looked at
// before anybody offers it.
func TestClusterOffersWhatTheEngineAnswers(t *testing.T) {
	read := clustersMark(t).Offered.Read
	var offers, has, optional, kept []string
	for _, field := range read.Fields {
		offers = append(offers, field.Name)
	}
	answer := reflect.TypeFor[masterkey.Status]()
	for i := range answer.NumField() {
		name, more, _ := strings.Cut(answer.Field(i).Tag.Get("json"), ",")
		if !slices.Contains(offers, name) {
			kept = append(kept, name)
			continue
		}
		has = append(has, name)
		if more == "omitempty" {
			optional = append(optional, name)
		}
	}
	if !slices.Equal(has, offers) {
		t.Errorf("offered are %v, and the Engine answers %v of them", offers, has)
	}
	if !slices.Equal(optional, read.Optional) {
		t.Errorf("an answer may lack %v, and the Engine leaves out %v", read.Optional, optional)
	}
	if want := []string{"from", "to", "pass", "nodes", "credentials", "counted"}; !slices.Equal(kept, want) {
		t.Errorf("kept back are %v, want %v", kept, want)
	}
	if read.Rows != "" || read.ReadAgainSeconds != 30 {
		t.Errorf("the read has its rows at %q and is worth asking for again after %d seconds", read.Rows, read.ReadAgainSeconds)
	}
}

// An assistant knows of a value what its sentence says, and passes that on. So the
// sentence of the state has every word that the Engine declares for it, a time is said
// to be in UTC, and where another value makes this one old or empty, or says more of
// it, the sentence names that one. offeredtest holds an app of another package to
// this. It is built from this one, so no test in here can import it.
func TestClusterSaysWhatEachOfItsValuesIs(t *testing.T) {
	f, err := discoverytest.Instance(t, auth.RoleOwner, false, "").Functions().Get("masterKeyReplacement")
	if err != nil {
		t.Fatal(err)
	}
	_, states, _ := strings.Cut(f.DocComment, "state (")
	states, _, _ = strings.Cut(states, ")")
	words := slices.DeleteFunc(regexp.MustCompile(`\w+`).FindAllString(states, -1), func(word string) bool { return word == "or" })
	if len(words) != 6 {
		t.Fatalf("the Engine declares the states %q", words)
	}
	says := map[string]string{}
	for _, field := range clustersMark(t).Offered.Read.Fields {
		says[field.Name] = field.Says
	}
	for name, words := range map[string][]string{
		"state":       append(words, "heldBy", "next"),
		"page":        {"empty when"},
		"startedAt":   {"in UTC", "null when"},
		"finishedAt":  {"in UTC", "while state is running or held that was an earlier run", "null when"},
		"quietSince":  {"in UTC", "more than ten minutes ago", "null while"},
		"sealedAgain": {"all runs between these two keys together", "0 also while startedAt is null"},
		"heldBy":      {"tables or views, then nodes", "null"},
		"gone":        {"the nodes in heldBy", "null when"},
	} {
		for _, word := range words {
			if !regexp.MustCompile(`(^|\W)` + regexp.QuoteMeta(word) + `(\W|$)`).MatchString(says[name]) {
				t.Errorf("of %q an assistant is told %q, and not %q", name, says[name], word)
			}
		}
	}
}

// The door for assistants cuts an answer down to the fields of the mark. Its
// tests read the answer from a file, so the file has to be what the Engine
// would write.
func TestTheFileTheDoorsTestsReadIsAnAnswerOfTheEngines(t *testing.T) {
	file, err := os.ReadFile("testdata/assistant/masterKeyReplacement.json")
	if err != nil {
		t.Fatal(err)
	}
	var is masterkey.Status
	strict := json.NewDecoder(bytes.NewReader(file))
	strict.DisallowUnknownFields()
	if err := strict.Decode(&is); err != nil {
		t.Fatal(err)
	}
	written, err := json.Marshal(is)
	var kept, answered any
	if err != nil || json.Unmarshal(file, &kept) != nil || json.Unmarshal(written, &answered) != nil || !reflect.DeepEqual(kept, answered) {
		t.Errorf("the Engine would write this (%v):\n%s", err, written)
	}
}

// The task stands for the one handler that was reviewed, behind the one right,
// and takes nothing. When the Engine declares it otherwise the catalogue drops
// it, until somebody has looked at it again. Any other builtin of the Engine's
// domain is one that nobody has looked at.
func TestClusterTellsOfTheReviewedHandlerAlone(t *testing.T) {
	e := discoverytest.Instance(t, auth.RoleOwner, false, "")
	a := apps["cluster"]
	if len(a.Tasks) != 1 {
		t.Fatalf("Cluster has %d tasks, want one", len(a.Tasks))
	}
	for what, c := range map[string]struct {
		change func(*memql.Function)
		why    string
	}{
		"as it is declared": {func(*memql.Function) {}, ""},
		"another builtin":   {func(f *memql.Function) { f.Name = "masterKeyStart" }, "reviewed handler changed"},
		"another handler":   {func(f *memql.Function) { f.Executor = "integration.masterkey.start" }, "reviewed handler changed"},
		"another right":     {func(f *memql.Function) { f.RequiresCapability.Resource = "app:cluster" }, "reviewed handler changed"},
		"another verb":      {func(f *memql.Function) { f.RequiresCapability.Verb = "execute" }, "reviewed handler changed"},
		"an argument": {func(f *memql.Function) {
			f.BuiltinArgs.Fields = []*memql.FunctionArgsField{{Name: "start", Type: "bool", Optional: true}}
		}, "reviewed handler changed"},
	} {
		// The registry hands out copies.
		f, err := e.Functions().Get("masterKeyReplacement")
		if err != nil {
			t.Fatal(err)
		}
		c.change(f)
		task := a.Tasks[0]
		task.Operation = f.Name
		if _, why := compile(a, task, f); why != c.why {
			t.Errorf("with %s the task is told: %q, want %q", what, why, c.why)
		}
	}
}

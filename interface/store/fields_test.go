package store

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	_ "github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet"
	"github.com/MemQL/OS/fleet/queue"
)

const (
	nameDoc    = "Choose a short name, such as Product updates."
	aboutDoc   = "Describe who belongs here and how they join."
	statusDoc  = "Only active audiences are available for new journeys. Archiving keeps their history."
	confirmDoc = "Choose Required to keep new members pending until they confirm by email."
	accountDoc = "The v1:accounts:account the audience belongs to. It never changes."
)

func person(name, doc string, choices ...any) discovery.Input {
	return discovery.Input{Name: name, Source: discovery.Person, Type: "string", Description: doc, Choices: choices}
}

// The permitted projections of one signed-in person, as discovery returns them.
func campaignsAnswer() discovery.Answer {
	name := discovery.FieldDoc{Name: "name", Documentation: nameDoc}
	about := discovery.FieldDoc{Name: "description", Documentation: aboutDoc}
	status := discovery.FieldDoc{Name: "status", Documentation: statusDoc, Choices: []string{"active", "archived"}}
	confirm := discovery.FieldDoc{Name: "confirmation", Documentation: confirmDoc, Choices: []string{"none", "required"}}
	record := discovery.Input{Name: "audienceId", Source: discovery.Record, Type: "string", Required: true}
	documented := []discovery.Input{person("name", nameDoc), person("description", aboutDoc), person("confirmation", confirmDoc, "none", "required")}
	return discovery.Answer{Scope: "hidden-scope", Revision: "hidden-revision", App: &discovery.Description{Summary: discovery.Summary{ID: "campaigns"}, Tasks: []discovery.Task{
		{ID: "audiences.list", Operation: "audiences", Subject: "audience", Intent: "list", Channel: "query", Shape: "page",
			Inputs:  []discovery.Input{{Name: "accountId", Source: discovery.Account, Type: "string", Required: true, Description: accountDoc}},
			Outputs: []string{"id", "name", "status", "confirmation"}, Fields: []discovery.FieldDoc{name, status, confirm}},
		{ID: "audienceById.read", Operation: "audienceById", Subject: "audience", Intent: "read", Channel: "query", Shape: "one",
			Inputs:  []discovery.Input{record},
			Outputs: []string{"id", "name", "description", "status", "confirmation"}, Fields: []discovery.FieldDoc{name, about, status, confirm}},
		{ID: "campaignSaveAudience.edit", Operation: "campaignSaveAudience", Subject: "audience", Intent: "edit", Channel: "builtin", Shape: "one", Confirm: true,
			Inputs: append([]discovery.Input{
				{Name: "expectedVersion", Source: discovery.Fixed, Type: "string", Value: "hidden-version", Description: "Use new for creation or the reviewed audience version for an edit."},
				{Name: "accountId", Source: discovery.Account, Type: "string", Required: true, Description: accountDoc},
				record,
			}, append(documented, person("status", statusDoc, "active", "archived"))...),
			Outputs: []string{"audienceId", "status", "saved"}},
		{ID: "journeys.list", Operation: "journeys", Subject: "journey", Intent: "list", Channel: "query", Shape: "page", Outputs: []string{"id", "name", "status"}},
		// The same documentation through a dedicated handler stays with it.
		{ID: "audienceAdapter.edit", Operation: "audienceAdapter", Subject: "audience", Intent: "edit", Channel: discovery.Adapter, Adapter: "campaigns.audienceAdapter", Shape: "one", Confirm: true, Inputs: documented, Outputs: []string{"saved"}},
		{ID: "audienceIdentity.edit", Operation: "audienceIdentity", Subject: "audience", Intent: "edit", Channel: "identity", Shape: "one", Confirm: true, Inputs: documented, Outputs: []string{"saved"}},
		{ID: "ownership", Operation: "ownership", Subject: "audience", Intent: "create", Channel: "builtin", Shape: "one", Confirm: true, Inputs: documented, Outputs: []string{"saved"}},
		{ID: "audienceOverview.read", Operation: "audienceOverview", Subject: "audience", Intent: "read", Channel: "query", Shape: "one",
			Outputs: []string{"name", "status"}, Fields: []discovery.FieldDoc{name, status}},
	}}}
}

func viewFields(v viewOffer) []string {
	var names []string
	for _, f := range v.view.Fields {
		names = append(names, f.Field)
	}
	return names
}

func viewFor(views []viewOffer, task string) (viewOffer, bool) {
	i := slices.IndexFunc(views, func(v viewOffer) bool { return v.Task == task })
	if i < 0 {
		return viewOffer{}, false
	}
	return views[i], true
}

func TestFieldViewsFollowThePermittedProjection(t *testing.T) {
	a := campaignsAnswer()
	views := makeViews(a, "personal")
	var got []string
	for _, v := range views {
		got = append(got, v.Task+" "+v.Kind+" "+strings.Join(viewFields(v), ","))
	}
	want := []string{
		"audiences.list table name,status,confirmation",
		"audienceById.read record name,description,status,confirmation",
		"campaignSaveAudience.edit form name,description,confirmation,status",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("views %q", got)
	}
	raw, _ := json.Marshal(guidedAnswer{Answer: a, Views: views})
	var wire struct {
		Views []map[string]string `json:"views"`
	}
	if json.Unmarshal(raw, &wire) != nil || len(wire.Views) != 3 {
		t.Fatalf("views not published %s", raw)
	}
	for _, v := range wire.Views {
		if len(v) != 3 || v["task"] == "" || v["kind"] == "" || len(v["revision"]) != 64 {
			t.Fatalf("unexpected view offer %v", v)
		}
	}
	// Form hints are already public inputs. The view offers add no text.
	published, _ := json.Marshal(views)
	for _, private := range []string{nameDoc, statusDoc, "Product updates", "new journeys", "Status", "hidden", "v1:accounts"} {
		if strings.Contains(string(published), private) {
			t.Fatal("documentation or bound value escaped", private)
		}
	}
	if strings.Contains(string(raw), "only active audiences") {
		t.Fatal("reviewed evidence is for the model question only")
	}

	revision := func(a discovery.Answer, personal, task string) string {
		v, ok := viewFor(makeViews(a, personal), task)
		if !ok {
			return ""
		}
		return v.Revision
	}
	table := views[0].Revision
	if table == views[1].Revision || table != revision(a, "personal", "audiences.list") {
		t.Fatal("unstable or shared revision")
	}
	for name, change := range map[string]func(*discovery.Answer) string{
		"personal": func(*discovery.Answer) string { return "changed" },
		"scope":    func(a *discovery.Answer) string { a.Scope = "other"; return "personal" },
		"answer":   func(a *discovery.Answer) string { a.Revision = "other"; return "personal" },
		"documentation": func(a *discovery.Answer) string {
			a.App.Tasks[0].Fields = slices.Clone(a.App.Tasks[0].Fields)
			a.App.Tasks[0].Fields[1].Documentation = "Unreviewed statement."
			return "personal"
		},
		// A narrower projection removes the field even if documentation remains.
		"narrowed": func(a *discovery.Answer) string {
			a.App.Tasks[0].Outputs = []string{"id", "name", "status"}
			return "personal"
		},
	} {
		changed := campaignsAnswer()
		personal := change(&changed)
		if now := revision(changed, personal, "audiences.list"); now == "" || now == table {
			t.Error("stale view revision after", name)
		}
	}
	// A provider-fixed value is not a person's input, even when documented.
	fixed := campaignsAnswer()
	inputs := fixed.App.Tasks[2].Inputs
	inputs[len(inputs)-1].Source = discovery.Fixed
	if v, ok := viewFor(makeViews(fixed, "personal"), "campaignSaveAudience.edit"); !ok || slices.Contains(viewFields(v), "status") {
		t.Error("explained a bound value as a form field", viewFields(v))
	}
	narrow := campaignsAnswer()
	narrow.App.Tasks[0].Outputs = []string{"id", "name"}
	if _, ok := viewFor(makeViews(narrow, "personal"), "audiences.list"); ok {
		t.Error("a single permitted field cannot be compared")
	}
	revoked := campaignsAnswer()
	revoked.App.Tasks = revoked.App.Tasks[1:]
	if _, ok := viewFor(makeViews(revoked, "personal"), "audiences.list"); ok {
		t.Error("a revoked task kept its view")
	}
	for name, a := range map[string]discovery.Answer{
		"no personal stamp": campaignsAnswer(),
		"no scope":          {Revision: "r", App: campaignsAnswer().App},
		"no revision":       {Scope: "s", App: campaignsAnswer().App},
		"no app":            {Scope: "s", Revision: "r"},
	} {
		personal := "personal"
		if name == "no personal stamp" {
			personal = ""
		}
		if makeViews(a, personal) != nil {
			t.Error("offered without", name)
		}
	}
}

func TestFieldGuideChecksAccessBeforeAndAfterCollection(t *testing.T) {
	actor := queue.Actor{Account: "test", Person: "member"}
	worker := queue.Agent{Account: actor.Account, ID: "memory"}
	q := queue.New(actor.Account, time.Now, func(queue.Actor) queue.Access { return queue.Access{Role: "owner"} })
	if !q.Pair(actor, worker, queue.Small) {
		t.Fatal("pair")
	}
	s := &service{fleet: fleet.New(q, func(context.Context) queue.Actor { return actor })}
	offer := func(a discovery.Answer, personal, task string) *guideOffer {
		v, ok := viewFor(makeViews(a, personal), task)
		if !ok {
			return nil
		}
		return v.offer()
	}
	for _, task := range []string{"audiences.list", "audienceById.read", "campaignSaveAudience.edit"} {
		for _, kind := range []string{"success", "revoked", "narrowed", "preference", "after", "invalid", "menu goal", "menu offer"} {
			o := offer(campaignsAnswer(), "personal", task)
			if o == nil {
				t.Fatal("missing view", task)
			}
			args := map[string]any{"app": "campaigns", "action": "ask", "goal": "fields", "revision": o.Revision, "task": task}
			fresh := func() *guideOffer { return o }
			ask := s.runGuide(t.Context(), args, fresh)
			job, ok := q.Take(worker)
			if !ok || ask.State != "waiting" {
				t.Fatal("no question", task, kind, ask)
			}
			prompt, _ := json.Marshal(job.Messages)
			for _, want := range []string{"Status", "new journeys"} {
				if !strings.Contains(string(prompt), want) {
					t.Fatal("missing reviewed evidence", want)
				}
			}
			for _, bad := range []string{nameDoc, statusDoc, confirmDoc, accountDoc, "Product updates", "hidden", "audienceId", "expectedVersion", o.Revision, "campaigns.audienceAdapter"} {
				if strings.Contains(string(prompt), bad) {
					t.Fatal("unreviewed model input", task, bad)
				}
			}
			reply := `{"explanation":"brief","values":"each","component":"facts"}`
			if kind == "invalid" {
				reply = `{"explanation":"brief","values":"each","component":"facts","field":"accountId"}`
			}
			q.Answer(worker, job.Ticket, job.Attempt, []byte(reply))
			args["action"] = "poll"
			args["ticket"] = ask.Ticket
			switch kind {
			case "revoked":
				o = nil
			case "narrowed":
				a := campaignsAnswer()
				for i := range a.App.Tasks {
					a.App.Tasks[i].Outputs = slices.DeleteFunc(slices.Clone(a.App.Tasks[i].Outputs), func(s string) bool { return s == "description" })
					a.App.Tasks[i].Inputs = slices.DeleteFunc(slices.Clone(a.App.Tasks[i].Inputs), func(in discovery.Input) bool { return in.Name == "description" })
				}
				a.App.Tasks[0].Outputs = []string{"id", "name", "status"}
				o = offer(a, "personal", task)
			case "preference":
				o = offer(campaignsAnswer(), "changed", task)
			case "after":
				fresh = func() *guideOffer { v := o; o = nil; return v }
			case "menu goal":
				args["goal"] = "explain"
			case "menu offer":
				o = makeOffer(campaignsAnswer(), "personal")
			}
			got := s.runGuide(t.Context(), args, fresh)
			if kind == "success" {
				p := got.Fields
				if got.State != "suggested" || p == nil || got.Presentation != nil || got.Subject != "" || p.Component != "facts" || len(p.Fields) < 2 {
					t.Fatal(task, kind, got)
				}
				raw, _ := json.Marshal(got)
				if strings.Contains(string(raw), statusDoc) || !strings.Contains(string(raw), "archived") {
					t.Fatal("the server must construct reviewed text", string(raw))
				}
			} else if got.State != "unavailable" || got.Fields != nil {
				t.Fatal(task, kind, got)
			}
		}
	}
}

func TestGuideArgumentsNameOneView(t *testing.T) {
	s := &service{}
	for _, args := range []map[string]any{
		{"app": "campaigns", "revision": "r", "goal": "explore", "action": "ask", "task": "audiences.list"},
		{"app": "campaigns", "revision": "r", "goal": "explain", "action": "ask", "recordId": "a1"},
		{"app": "campaigns", "revision": "r", "goal": "fields", "action": "ask"},
		{"app": "campaigns", "revision": "r", "goal": "fields", "action": "ask", "task": "audiences.list", "recordType": "audience"},
		{"app": "campaigns", "revision": "r", "goal": "fields", "action": "ask", "task": "audiences.list", "accountId": "a"},
	} {
		if _, _, err := s.guidePreview(t.Context(), args); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Error("accepted", args)
		}
	}
	for _, args := range []map[string]any{
		{"app": "campaigns", "revision": "r", "goal": "fields", "action": "ask", "task": "audiences.list"},
		{"app": "campaigns", "revision": "r", "goal": "fields", "action": "ask", "task": "audienceById.read", "recordId": "a1", "recordType": "audience"},
	} {
		_, result, err := s.guidePreview(t.Context(), args)
		if r, ok := result.(guideResult); err != nil || !ok || r.State != "unavailable" {
			t.Error("without Fleet a view stays unchanged", args, err)
		}
	}
}

// Read the installed Campaigns declarations with the Engine, never a domain
// operation. A changed declaration withdraws its field until reviewed again.
func TestDocumentedViews(t *testing.T) {
	t.Setenv("MEMQL_DATABASE_DSN", "")
	t.Setenv("MEMQL_DSL_PATH", "")
	t.Setenv("MEMQL_DSL_ALLOW_SKIPS", "")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, skips, err := memql.LoadUnifiedConceptsWithSkips(logger); err != nil || len(skips) > 0 {
		t.Fatal("embedded DSL", err, len(skips))
	}
	e, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Logger = logger
	if err := e.Init(nodes.DefaultRegistry()); err != nil {
		t.Fatal(err)
	}
	functions := map[string]*memql.Function{}
	for _, f := range e.Functions().Snapshot() {
		if f.Enabled && !f.ServerOnly {
			functions[f.Name] = f
		}
	}
	property := func(concept, name string) (discovery.FieldDoc, bool) {
		c, err := e.Concepts().Get(concept)
		if err != nil || c == nil {
			t.Fatal("missing concept", concept)
		}
		raw, _ := c.DefinitionSchema()
		var schema struct {
			Properties map[string]struct {
				Description string
				Enum        []string
			}
		}
		if json.Unmarshal(raw, &schema) != nil {
			t.Fatal("schema", concept)
		}
		p, ok := schema.Properties[name]
		return discovery.FieldDoc{Name: name, Documentation: p.Description, Choices: p.Enum}, ok && p.Description != ""
	}
	views := []struct {
		operation, subject, intent, shape string
		outputs                           []string
		documented                        int
	}{
		{"audiences", "audience", "list", "page", []string{"id", "name", "status", "confirmation"}, 3},
		{"templatesForAccount", "template", "list", "page", []string{"id", "name", "status", "purpose", "createdAt"}, 3},
		{"senderIdentitiesForAccount", "sender", "list", "page", []string{"id", "fromName", "status"}, 2},
		{"audienceById", "audience", "read", "one", []string{"id", "name", "description", "status", "confirmation"}, 4},
		{"templateById", "template", "read", "one", []string{"id", "name", "status", "purpose", "createdAt"}, 3},
		{"senderIdentityById", "sender", "read", "one", []string{"id", "address", "fromName", "replyTo", "status"}, 4},
		{"journeys", "journey", "list", "page", []string{"id", "name", "status"}, 0},
	}
	for _, v := range views {
		f := functions[v.operation]
		if f == nil || !strings.HasPrefix(f.BoundConcept, "v1:campaigns:") {
			t.Fatal("missing bound read", v.operation)
		}
		task := discovery.Task{ID: v.operation + "." + v.intent, Operation: v.operation, Subject: v.subject, Intent: v.intent, Channel: "query", Shape: v.shape, Outputs: v.outputs}
		if v.intent == "read" {
			task.Inputs = []discovery.Input{{Name: "selected", Source: discovery.Record, Type: "string", Required: true}}
		}
		for _, name := range v.outputs {
			if doc, ok := property(f.BoundConcept, name); ok {
				task.Fields = append(task.Fields, doc)
			}
		}
		answer := discovery.Answer{Scope: "fixture", Revision: "fixture", App: &discovery.Description{Summary: discovery.Summary{ID: "campaigns"}, Tasks: []discovery.Task{task}}}
		got := makeViews(answer, "test")
		if v.documented == 0 {
			if got != nil {
				t.Error("undocumented fields were explained", v.operation)
			}
			continue
		}
		if len(got) != 1 || len(got[0].view.Fields) != v.documented {
			t.Errorf("%s documentation drifted: %+v", v.operation, got)
		}
	}

	// The reviewed form reads its person inputs from the same concept.
	save := functions["campaignSaveAudience"]
	if save == nil || save.BuiltinArgs == nil {
		t.Fatal("missing audience form")
	}
	form := discovery.Task{ID: "campaignSaveAudience.create", Operation: "campaignSaveAudience", Subject: "audience", Intent: "create", Channel: "builtin", Shape: "one", Confirm: true, Outputs: []string{"audienceId", "status", "saved"}}
	for _, arg := range save.BuiltinArgs.Fields {
		in := discovery.Input{Name: arg.Name, Type: arg.Type, Source: discovery.Person, Description: arg.Description, Choices: arg.Enum}
		switch arg.Name {
		case "accountId":
			in.Source = discovery.Account
		case "audienceId":
			in.Source = discovery.Generated
		case "expectedVersion":
			in.Source = discovery.Fixed
		}
		if doc, ok := property("v1:campaigns:audience", arg.Name); ok && in.Source == discovery.Person && in.Description == "" {
			in.Description = doc.Documentation
		}
		form.Inputs = append(form.Inputs, in)
	}
	answer := discovery.Answer{Scope: "fixture", Revision: "fixture", App: &discovery.Description{Summary: discovery.Summary{ID: "campaigns"}, Tasks: []discovery.Task{form}}}
	if got := makeViews(answer, "test"); len(got) != 1 || len(got[0].view.Fields) != 4 {
		t.Errorf("audience form documentation drifted: %+v", got)
	}
}

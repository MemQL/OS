package campaigns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// journey_save_test.go -- campaignSaveJourney and campaignSetJourneyState: an
// organization's email automations, saved, turned on, paused and archived, on
// the savingEngine of template_test.go. The source tested them on an instance
// only; these tests are new, from its save and state cases and the rules in its
// code. A real write and its revision across two nodes are TestCampaignsLive's
// steps 8 and 9.

// The sentences a person reads, spelled out here so that a change of wording
// is a change of a test.
const (
	journeyNameRule        = "Name the automation (up to 200 characters)."
	journeyDescriptionRule = "Keep the description under 1000 characters."
	journeyTriggerFields   = "The trigger names only its kind and audience."
	journeyTriggerKind     = "Choose when the automation starts: when someone joins or when someone confirms."
	journeyStepCount       = "An automation has 1 to 20 steps."
	journeyStepKind        = "A step sends an email, asks for confirmation, or waits."
	journeyWholeNumbers    = "Use whole numbers for days, hours and minutes."
	journeyStepIDRule      = "Give each step a unique id of up to 40 letters, digits, hyphens or underscores."
	journeyWaitRule        = "A wait lasts from one minute to 365 days."
	journeyConfirmRule     = "A confirmation waits 1 to 30 days."

	chooseJourney         = "choose an organization and an automation identifier"
	selectJourney         = "select an automation while connected to the cluster"
	journeyUnreadable     = "automation is not readable"
	journeyMoved          = "an automation cannot change organizations"
	pauseBeforeEditing    = "Pause the automation before editing it."
	journeyArchived       = "An archived automation can't be changed."
	journeyChanged        = "This automation changed; reload before saving."
	onlyOffTurnsOn        = "Only a draft or paused automation can be turned on."
	onlyActivePauses      = "Only an active automation can be paused."
	chooseJourneyAction   = "choose activate, pause or archive"
	journeyLocked         = "Someone else is changing this automation. Try again in a moment."
	organizationNotActive = "The organization is not active. Make it active again to send this email."
	publishWelcome        = "Publish “Welcome” before turning this on."
)

// journeyArgs is a call that saves the journey j1 of self as storedJourneyRow
// stores it: when somebody joins letters, send them welcome from news. Each
// mutate changes the arguments.
func journeyArgs(mutate ...func(map[string]any)) map[string]any {
	args := map[string]any{
		"journeyId": "j1",
		"accountId": "self",
		"name":      "Welcome",
		"trigger":   map[string]any{"kind": "joined", "audienceId": "letters"},
		"steps":     []any{sendStep("hello", "welcome", "news")},
	}
	for _, m := range mutate {
		m(args)
	}
	return args
}

// sendStep and confirmStep are steps that mail, as a call names them.
func sendStep(id, template, sender string) map[string]any {
	return map[string]any{"id": id, "kind": "send", "templateId": template, "senderIdentityId": sender}
}

func confirmStep(id, template, sender string) map[string]any {
	return map[string]any{"id": id, "kind": "confirm", "templateId": template, "senderIdentityId": sender}
}

// waitStep is a wait of the fields given, the step rest.
func waitStep(fields map[string]any) map[string]any {
	step := map[string]any{"id": "rest", "kind": "wait"}
	maps.Copy(step, fields)
	return step
}

// withSteps makes a call name the steps given, in order.
func withSteps(steps ...map[string]any) func(map[string]any) {
	return func(a map[string]any) {
		list := make([]any, len(steps))
		for i, step := range steps {
			list[i] = step
		}
		a["steps"] = list
	}
}

// withTrigger makes a call start the journey when somebody does kind in the
// audience given.
func withTrigger(kind, audience string) func(map[string]any) {
	return func(a map[string]any) { a["trigger"] = map[string]any{"kind": kind, "audienceId": audience} }
}

// atJourneyRevision makes a call name the revision its caller holds.
func atJourneyRevision(revision string) func(map[string]any) {
	return func(a map[string]any) { a["expectedRevision"] = revision }
}

// journeyResourcesIn stores what the journeys here name, all of account and
// nothing in them keeping a journey from being turned on: the audience letters,
// the published template welcome, the published template confirm, which asks a
// person to confirm, and the active sender news.
func (sw *saveWorld) journeyResourcesIn(account string) {
	canonical := "v1:accounts:account:" + account
	sw.engine.setRow(audienceRow("letters", account, nil))
	sw.engine.setRow(storedTemplateRow("welcome", "ready", map[string]any{"accountId": canonical}))
	sw.engine.setRow(storedTemplateRow("confirm", "ready", map[string]any{"accountId": canonical, "name": "Confirm", "subject": "Please confirm",
		"textBody": "Confirm: {{confirmUrl}}", "htmlBody": `<p><a href="{{confirmUrl}}">Confirm</a></p>`}))
	sw.engine.setRow(senderRow("news", account, "news@example.test", "Example News", "active"))
}

// savedJourney is the receipt of a journey's save or change of state.
type savedJourney struct {
	Saved     bool           `json:"saved"`
	JourneyID string         `json:"journeyId"`
	Revision  string         `json:"revision"`
	Status    string         `json:"status"`
	Issues    []JourneyIssue `json:"issues"`
}

// decodeJourneyReceipt reads the receipt a caller reads: those five fields and
// no other, its issues a list and never null, since a caller reads
// issues.length.
func decodeJourneyReceipt(t *testing.T, nodes []memorynodes.MemoryNode) savedJourney {
	t.Helper()
	if len(nodes) != 1 || nodes[0].ID != "campaignJourneySaved" {
		t.Fatalf("expected one campaignJourneySaved node, got %+v", nodes)
	}
	var out savedJourney
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(nodes[0].Payload, &out); err != nil {
		t.Fatalf("decoding the receipt: %v", err)
	}
	if err := json.Unmarshal(nodes[0].Payload, &raw); err != nil {
		t.Fatalf("decoding the receipt: %v", err)
	}
	if keys := slices.Sorted(maps.Keys(raw)); !slices.Equal(keys, []string{"issues", "journeyId", "revision", "saved", "status"}) {
		t.Errorf("the receipt carries %v", keys)
	}
	if !strings.HasPrefix(string(raw["issues"]), "[") {
		t.Errorf("the receipt's issues are %s, want a list", raw["issues"])
	}
	return out
}

// saveJourney runs campaignSaveJourney as the owner.
func (sw *saveWorld) saveJourney(args map[string]any) (savedJourney, error) {
	sw.t.Helper()
	nodes, err := sw.w.handleSaveJourney(ownerCall(), args, 0)
	if err != nil {
		return savedJourney{}, err
	}
	return decodeJourneyReceipt(sw.t, nodes), nil
}

// savedJourneyOK is saveJourney for a call that must succeed.
func (sw *saveWorld) savedJourneyOK(args map[string]any) savedJourney {
	sw.t.Helper()
	receipt, err := sw.saveJourney(args)
	if err != nil {
		sw.t.Fatalf("campaignSaveJourney: %v", err)
	}
	return receipt
}

// setJourneyState runs campaignSetJourneyState as the owner.
func (sw *saveWorld) setJourneyState(id, action, revision string) (savedJourney, error) {
	sw.t.Helper()
	nodes, err := sw.w.handleSetJourneyState(ownerCall(), map[string]any{"journeyId": id, "action": action, "expectedRevision": revision}, 0)
	if err != nil {
		return savedJourney{}, err
	}
	return decodeJourneyReceipt(sw.t, nodes), nil
}

// noWritesSince fails the test if e was given a mutation after its first
// `before`.
func noWritesSince(t *testing.T, e *savingEngine, before int) {
	t.Helper()
	if writes := e.writes(); len(writes) != before {
		t.Errorf("a refused call wrote: %v", writes[before:])
	}
}

func TestParseJourneyDraftHoldsItsRules(t *testing.T) {
	sends := func(n int) []map[string]any {
		steps := make([]map[string]any, n)
		for i := range steps {
			steps[i] = sendStep(fmt.Sprintf("send-%d", i+1), "welcome", "news")
		}
		return steps
	}
	confirmFor := func(days any) map[string]any {
		step := confirmStep("ask", "confirm", "news")
		step["timeoutDays"] = days
		return step
	}
	sendWith := func(fields map[string]any) map[string]any {
		step := sendStep("hello", "welcome", "news")
		maps.Copy(step, fields)
		return step
	}
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any)
		want   string
	}{
		{"no name", func(a map[string]any) { a["name"] = "  " }, journeyNameRule},
		{"a name of 201 characters", func(a map[string]any) { a["name"] = strings.Repeat("é", 201) }, journeyNameRule},
		{"a name with a line break", func(a map[string]any) { a["name"] = "Wel\ncome" }, journeyNameRule},
		{"a description of 1001 characters", func(a map[string]any) { a["description"] = strings.Repeat("é", 1001) }, journeyDescriptionRule},
		{"a trigger with a third field", func(a map[string]any) {
			a["trigger"] = map[string]any{"kind": "joined", "audienceId": "letters", "templateId": "welcome"}
		}, journeyTriggerFields},
		{"a trigger of the kind left", withTrigger("left", "letters"), journeyTriggerKind},
		{"no trigger", func(a map[string]any) { delete(a, "trigger") }, journeyTriggerKind},
		{"no steps", withSteps(), journeyStepCount},
		{"21 steps", withSteps(sends(21)...), journeyStepCount},
		{"a step of the kind sms", withSteps(map[string]any{"id": "hello", "kind": "sms"}), journeyStepKind},
		{"a send step with days", withSteps(waitStep(map[string]any{"minutes": 5}), sendWith(map[string]any{"days": 1})),
			"Step 2 has a field it does not use: days."},
		{"a send step with minutes and days names days", withSteps(sendWith(map[string]any{"minutes": 1, "days": 1})),
			"Step 1 has a field it does not use: days."},
		{"a wait of 1.5 days", withSteps(waitStep(map[string]any{"days": 1.5})), journeyWholeNumbers},
		{"a repeated step id", withSteps(sendStep("hello", "welcome", "news"), sendStep("hello", "welcome", "news")), journeyStepIDRule},
		{"a step id of 41 characters", withSteps(sendStep(strings.Repeat("a", 41), "welcome", "news")), journeyStepIDRule},
		{"a step id with a space", withSteps(sendStep("say hello", "welcome", "news")), journeyStepIDRule},
		{"a wait of 0 minutes", withSteps(waitStep(map[string]any{"minutes": 0})), journeyWaitRule},
		{"a wait of 366 days", withSteps(waitStep(map[string]any{"days": 366})), journeyWaitRule},
		{"a wait of 24 hours", withSteps(waitStep(map[string]any{"hours": 24})), journeyWaitRule},
		{"a wait of 60 minutes", withSteps(waitStep(map[string]any{"minutes": 60})), journeyWaitRule},
		{"a wait of 365 days and an hour", withSteps(waitStep(map[string]any{"days": 365, "hours": 1})), journeyWaitRule},
		{"a confirmation of 31 days", withSteps(confirmFor(31)), journeyConfirmRule},
		{"a confirmation of 0 days", withSteps(confirmFor(0)), journeyConfirmRule},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseJourneyDraft(journeyArgs(tc.mutate))
			refusedAs(t, err, tc.want)
		})
	}

	t.Run("what passes, trimmed and with bare ids", func(t *testing.T) {
		d, err := parseJourneyDraft(journeyArgs(func(a map[string]any) {
			a["name"], a["description"] = "  Welcome  ", "  For everybody who joins.  "
			a["trigger"] = map[string]any{"kind": "joined", "audienceId": " v1:campaigns:audience:letters "}
		}, withSteps(
			confirmStep("ask", "v1:campaigns:template:confirm", " v1:campaigns:senderIdentity:news "),
			waitStep(map[string]any{"minutes": 1}),
			map[string]any{"id": "later", "kind": "wait", "days": 365},
			sendStep("hello", "welcome", "news"),
		)))
		if err != nil {
			t.Fatal(err)
		}
		want := journeyDraft{Name: "Welcome", Description: "For everybody who joins.", Trigger: journeyTrigger{Kind: "joined", AudienceID: "letters"},
			Steps: []journeyStep{
				// A confirmation that names no wait waits 7 days.
				{ID: "ask", Kind: "confirm", TemplateID: "confirm", SenderIdentityID: "news", TimeoutDays: 7},
				{ID: "rest", Kind: "wait", Minutes: 1},
				{ID: "later", Kind: "wait", Days: 365},
				{ID: "hello", Kind: "send", TemplateID: "welcome", SenderIdentityID: "news"},
			}}
		if !reflect.DeepEqual(d, want) {
			t.Errorf("draft = %+v, want %+v", d, want)
		}
		if d.Steps[1].wait() != time.Minute || d.Steps[2].wait() != 365*24*time.Hour {
			t.Errorf("the waits last %v and %v", d.Steps[1].wait(), d.Steps[2].wait())
		}
	})

	if got := (journeyStep{Kind: "wait", Days: 2, Hours: 3, Minutes: 4}).wait(); got != 51*time.Hour+4*time.Minute {
		t.Errorf("a wait of 2 days, 3 hours and 4 minutes lasts %v", got)
	}
}

func TestJourneyIssuesNameWhatBlocksTurningOn(t *testing.T) {
	confirming := func(sw *saveWorld) {
		sw.engine.setRow(audienceRow("letters", "self", map[string]any{"confirmation": "required"}))
	}
	draftWelcome := func(sw *saveWorld) { sw.engine.setRow(storedTemplateRow("welcome", "draft", nil)) }
	senderOff := func(sw *saveWorld) {
		sw.engine.setRow(senderRow("news", "self", "news@example.test", "Example News", "disabled"))
	}
	const askToConfirm = "This audience asks people to confirm, so the first email must ask them to confirm."
	for _, tc := range []struct {
		name  string
		setup func(*saveWorld)
		call  []func(map[string]any)
		want  []JourneyIssue
	}{
		{"nothing blocks it", nil, nil, []JourneyIssue{}},
		{"no audience", nil, []func(map[string]any){withTrigger("joined", "")}, []JourneyIssue{{"", "Choose an audience."}}},
		{"an audience that is not stored", nil, []func(map[string]any){withTrigger("joined", "gone")},
			[]JourneyIssue{{"", "Choose an audience in this organization."}}},
		{"an archived audience", func(sw *saveWorld) {
			sw.engine.setRow(audienceRow("letters", "self", map[string]any{"status": "archived"}))
		}, nil, []JourneyIssue{{"", "The audience “Letters” is archived."}}},
		{"an audience that asks people to confirm, and a first email that does not", confirming, nil,
			[]JourneyIssue{{"hello", askToConfirm}}},
		{"an audience that asks people to confirm, and a first email that does", confirming,
			[]func(map[string]any){withSteps(confirmStep("ask", "confirm", "news"), sendStep("hello", "welcome", "news"))}, []JourneyIssue{}},
		{"an audience that asks people to confirm, for people who have confirmed", confirming,
			[]func(map[string]any){withTrigger("confirmed", "letters")}, []JourneyIssue{}},
		{"a confirmation for people who have confirmed", nil, []func(map[string]any){withTrigger("confirmed", "letters"),
			withSteps(confirmStep("ask", "confirm", "news"), sendStep("hello", "welcome", "news"))},
			[]JourneyIssue{{"ask", "People in this automation have already confirmed. Remove this step."}}},
		{"two confirmations", nil, []func(map[string]any){withSteps(confirmStep("ask", "confirm", "news"), confirmStep("again", "confirm", "news"),
			sendStep("hello", "welcome", "news"))}, []JourneyIssue{{"again", "An automation asks people to confirm once."}}},
		{"no template", nil, []func(map[string]any){withSteps(sendStep("hello", "", "news"))}, []JourneyIssue{{"hello", "Choose a template."}}},
		{"a template that is not stored", nil, []func(map[string]any){withSteps(sendStep("hello", "gone", "news"))},
			[]JourneyIssue{{"hello", "Choose a template in this organization."}}},
		{"a draft template", draftWelcome, nil, []JourneyIssue{{"hello", publishWelcome}}},
		{"an archived template", func(sw *saveWorld) { sw.engine.setRow(storedTemplateRow("welcome", "archived", nil)) }, nil,
			[]JourneyIssue{{"hello", publishWelcome}}},
		{"a draft template with no name", func(sw *saveWorld) {
			sw.engine.setRow(storedTemplateRow("welcome", "draft", map[string]any{"name": "", "subject": "Hello there"}))
		}, nil, []JourneyIssue{{"hello", "Publish “Hello there” before turning this on."}}},
		{"a confirmation whose template asks nothing", nil, []func(map[string]any){withSteps(confirmStep("ask", "welcome", "news"))},
			[]JourneyIssue{{"ask", "Add {{confirmUrl}} to “Welcome” so people can confirm."}}},
		{"no sender, in self as in any organization", nil, []func(map[string]any){withSteps(sendStep("hello", "welcome", ""))},
			[]JourneyIssue{{"hello", "Choose a sender."}}},
		{"a sender that is not stored", nil, []func(map[string]any){withSteps(sendStep("hello", "welcome", "gone"))},
			[]JourneyIssue{{"hello", "Choose a sender in this organization."}}},
		{"a sender turned off", senderOff, nil, []JourneyIssue{{"hello", "The sender news@example.test is turned off."}}},
		{"only waits", nil, []func(map[string]any){withSteps(waitStep(map[string]any{"days": 3}))}, []JourneyIssue{{"", "Add at least one email."}}},
		{"every issue of a step, in order", func(sw *saveWorld) { confirming(sw); draftWelcome(sw); senderOff(sw) }, nil,
			[]JourneyIssue{{"hello", askToConfirm}, {"hello", publishWelcome}, {"hello", "The sender news@example.test is turned off."}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newSaveWorld(t)
			sw.journeyResourcesIn("self")
			if tc.setup != nil {
				tc.setup(sw)
			}
			d, err := parseJourneyDraft(journeyArgs(tc.call...))
			if err != nil {
				t.Fatal(err)
			}
			issues, err := sw.w.journeyIssues(ownerCall(), "self", d)
			if err != nil {
				t.Fatal(err)
			}
			if issues == nil || !slices.Equal(issues, tc.want) {
				t.Errorf("issues = %#v, want %#v", issues, tc.want)
			}
			if writes := sw.engine.writes(); len(writes) != 0 {
				t.Errorf("judging a journey wrote: %v", writes)
			}
		})
	}
}

// TestAJourneyNamesOnlyItsOwnOrganizationsResources: authority to read two
// organizations never lets one organization's automation mail another's list,
// with another's template, from another's mailbox. Such a journey is saved
// with what blocks it, and cannot be turned on while it stands.
func TestAJourneyNamesOnlyItsOwnOrganizationsResources(t *testing.T) {
	sw := newSaveWorld(t)
	sw.journeyResourcesIn("client-b")
	saved := sw.savedJourneyOK(journeyArgs())
	want := []JourneyIssue{
		{"", "Choose an audience in this organization."},
		{"hello", "Choose a template in this organization."},
		{"hello", "Choose a sender in this organization."},
	}
	if saved.Status != "draft" || !saved.Saved || !slices.Equal(saved.Issues, want) {
		t.Fatalf("the save answered %+v, want a draft with the issues %v", saved, want)
	}
	before := len(sw.engine.writes())
	_, err := sw.setJourneyState("j1", "activate", saved.Revision)
	refusedAs(t, err, "Choose an audience in this organization. Choose a template in this organization. Choose a sender in this organization.")
	noWritesSince(t, sw.engine, before)
	if status := sw.engine.row("journey", "j1")["status"]; status != "draft" {
		t.Errorf("the refused journey is %v", status)
	}

	// The same audience, template and sender in self are the journey's own.
	sw.journeyResourcesIn("self")
	if on, err := sw.setJourneyState("j1", "activate", saved.Revision); err != nil || on.Status != "active" || len(on.Issues) != 0 {
		t.Fatalf("with its own organization's resources: %+v %v", on, err)
	}
}

// TestAJourneyStepRefusesATransactionalTemplate: a journey mails everybody who
// joins an audience, so no step of it may send a template about one person's
// own request. A save naming one is refused and writes nothing; a journey saved
// while its template was marketing cannot be turned on once the template is
// transactional, nor saved again until the step names another.
func TestAJourneyStepRefusesATransactionalTemplate(t *testing.T) {
	sw := newSaveWorld(t)
	sw.journeyResourcesIn("self")
	setPurpose := func(purpose string) {
		sw.engine.setRow(storedTemplateRow("welcome", "ready", map[string]any{"purpose": purpose}))
	}

	setPurpose("transactional")
	if _, err := sw.saveJourney(journeyArgs(func(a map[string]any) { a["journeyId"] = "fresh" })); !errors.Is(err, errTransactionalTemplate) {
		t.Fatalf("saving a journey with a transactional step: err = %v", err)
	}
	if writes := sw.engine.writes(); len(writes) != 0 || sw.engine.row("journey", "fresh") != nil {
		t.Fatalf("a refused journey was written: %v", writes)
	}

	setPurpose("marketing")
	saved := sw.savedJourneyOK(journeyArgs(func(a map[string]any) { a["journeyId"] = "saved" }))
	if len(saved.Issues) != 0 {
		t.Fatalf("issues = %v", saved.Issues)
	}
	setPurpose("transactional")
	before := len(sw.engine.writes())
	if _, err := sw.setJourneyState("saved", "activate", saved.Revision); !errors.Is(err, errTransactionalTemplate) {
		t.Fatalf("turning on a journey whose step became transactional: err = %v", err)
	}
	renamed := journeyArgs(func(a map[string]any) { a["journeyId"], a["name"] = "saved", "Hello again" }, atJourneyRevision(saved.Revision))
	if _, err := sw.saveJourney(renamed); !errors.Is(err, errTransactionalTemplate) {
		t.Fatalf("saving a journey whose step became transactional: err = %v", err)
	}
	noWritesSince(t, sw.engine, before)
	if stored := sw.engine.row("journey", "saved"); stored["status"] != "draft" || stored["name"] != "Welcome" {
		t.Errorf("the refused journey reads %v", stored)
	}
}

// TestASavedJourneyIsWrittenUnderItsLock: a new journey is created as a draft,
// as its owner, with the app's permit and its organization canonical, under its
// one lock, which a caller who leaves does not end; an edit of a paused one is
// written in its organization, which the update does not name, and keeps it
// paused. Every read is the caller's own, fresh.
func TestASavedJourneyIsWrittenUnderItsLock(t *testing.T) {
	sw := newSaveWorld(t)
	sw.journeyResourcesIn("self")
	var lent []context.Context
	hold := sw.w.hold
	sw.w.hold = func(ctx context.Context, keys ...string) (gateHold, error) {
		lent = append(lent, ctx)
		return hold(ctx, keys...)
	}
	caller, leave := context.WithCancel(ownerCall())
	defer leave()

	nodes, err := sw.w.handleSaveJourney(caller, journeyArgs(func(a map[string]any) { a["description"] = "  For everybody who joins.  " }), 0)
	if err != nil {
		t.Fatal(err)
	}
	created := decodeJourneyReceipt(t, nodes)
	revision := templateNow.Format(time.RFC3339Nano)
	if want := (savedJourney{Saved: true, JourneyID: "j1", Revision: revision, Status: "draft", Issues: []JourneyIssue{}}); !reflect.DeepEqual(created, want) {
		t.Errorf("receipt = %+v, want %+v", created, want)
	}
	writes := sw.engine.writes()
	if len(writes) != 1 {
		t.Fatalf("writes = %v, want the creation alone", writes)
	}
	_, name, args := parseRenderedCall(writes[0].statement)
	wantArgs := map[string]any{"journeyId": "j1", "accountId": "v1:accounts:account:self", "name": "Welcome", "description": "For everybody who joins.",
		"trigger": map[string]any{"kind": "joined", "audienceId": "letters"},
		"steps":   []any{map[string]any{"id": "hello", "kind": "send", "templateId": "welcome", "senderIdentityId": "news"}}, "versionTime": revision}
	if name != "createJourney" || !reflect.DeepEqual(args, wantArgs) {
		t.Errorf("wrote %s(%v), want createJourney(%v)", name, args, wantArgs)
	}
	if p, ok := writes[0].ctx.Value(permitKey{}).(permit); !ok || p != (permit{mutation: "createJourney", id: "j1", account: "self"}) {
		t.Errorf("the creation carried the permit %+v (%v)", p, ok)
	}
	if !auth.OriginFromContext(writes[0].ctx).IsInternal() || callerUserID(writes[0].ctx) != "owner-1" {
		t.Errorf("the creation ran as %q, internal %v; want the owner with internal origin", callerUserID(writes[0].ctx), auth.OriginFromContext(writes[0].ctx).IsInternal())
	}
	if stored := sw.engine.row("journey", "j1"); stored["status"] != "draft" || stored["ownerUserId"] != "v1:identity:user:owner-1" || stored["createdAt"] != revision {
		t.Errorf("stored %v", stored)
	}
	if keys, held := sw.gate.snapshot(); held != 0 || !slices.Equal(keys, []string{"campaign-journey:journey:j1"}) {
		t.Errorf("locks taken %v, %d still held", keys, held)
	}
	if len(lent) != 1 || lent[0].Done() != nil {
		t.Errorf("the lock was taken on a context the caller's leaving ends")
	}
	looked := 0
	for _, read := range sw.engine.statements("query ") {
		if strings.HasPrefix(read.statement, "query clientAccountById") {
			continue // read as the instance (TestAJourneyChangeNeedsTheRightToSendInAnActiveOrganization)
		}
		if strings.HasPrefix(read.statement, "query journeyById") && runsAsInstance(read.ctx) && memql.FreshReadFromContext(read.ctx) {
			looked++ // whether one is stored (requireNew)
			continue
		}
		if !memql.FreshReadFromContext(read.ctx) || auth.OriginFromContext(read.ctx).IsInternal() || callerUserID(read.ctx) != "owner-1" {
			t.Errorf("%.40s was not a fresh read as the caller", read.statement)
		}
	}
	if looked != 1 {
		t.Errorf("the instance looked %d times for a stored journey, want once", looked)
	}

	sw.engine.setRow(storedJourneyRow("j1", "self", "paused", nil))
	edited := sw.savedJourneyOK(journeyArgs(func(a map[string]any) { a["name"] = "Welcome back" }, atJourneyRevision(templateStored.Format(time.RFC3339Nano))))
	if !edited.Saved || edited.Status != "paused" || edited.Revision != revision {
		t.Errorf("the edit answered %+v", edited)
	}
	writes = sw.engine.writes()
	_, name, args = parseRenderedCall(writes[len(writes)-1].statement)
	if _, named := args["accountId"]; name != "updateJourney" || named || args["name"] != "Welcome back" {
		t.Errorf("the edit wrote %s(%v)", name, args)
	}
	if p, _ := writes[len(writes)-1].ctx.Value(permitKey{}).(permit); p != (permit{mutation: "updateJourney", id: "j1", account: "self"}) {
		t.Errorf("the edit carried the permit %+v", p)
	}
	if stored := sw.engine.row("journey", "j1"); stored["status"] != "paused" || stored["name"] != "Welcome back" || stored["createdAt"] != revision {
		t.Errorf("after the edit the journey reads %v", stored)
	}
}

func TestSaveJourneyRefusesWhatItCannotChange(t *testing.T) {
	stored := templateStored.Format(time.RFC3339Nano)
	renamed := func(a map[string]any) { a["name"], a["expectedRevision"] = "Welcome back", stored }
	for _, tc := range []struct {
		name   string
		stored map[string]any
		mutate func(map[string]any)
		want   string
	}{
		{"an active automation", storedJourneyRow("j1", "self", "active", nil), renamed, pauseBeforeEditing},
		{"an archived automation", storedJourneyRow("j1", "self", "archived", nil), renamed, journeyArchived},
		// Only a draft or paused automation answers the same journey again with
		// saved: false (below): an active or archived one is refused before it
		// is compared.
		{"an unchanged active automation", storedJourneyRow("j1", "self", "active", nil), atJourneyRevision(stored), pauseBeforeEditing},
		{"an unchanged archived automation", storedJourneyRow("j1", "self", "archived", nil), atJourneyRevision(stored), journeyArchived},
		{"a stale revision", storedJourneyRow("j1", "self", "draft", nil), func(a map[string]any) {
			a["name"], a["expectedRevision"] = "Welcome back", "2028-01-01T00:00:00Z"
		}, journeyChanged},
		{"no revision for an automation that is stored", storedJourneyRow("j1", "self", "draft", nil),
			func(a map[string]any) { a["name"] = "Welcome back" }, journeyChanged},
		{"a stored automation with no revision", storedJourneyRow("j1", "self", "draft", map[string]any{"createdAt": ""}), renamed, journeyChanged},
		{"a revision for an automation never saved", nil, atJourneyRevision(stored), journeyChanged},
		{"another organization's automation", storedJourneyRow("j1", "client-b", "draft", nil), renamed, journeyMoved},
		{"no automation id", nil, func(a map[string]any) { a["journeyId"] = "" }, chooseJourney},
		{"an automation id with a space", nil, func(a map[string]any) { a["journeyId"] = "my journey" }, chooseJourney},
		{"no organization", nil, func(a map[string]any) { a["accountId"] = " " }, chooseJourney},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newSaveWorld(t)
			sw.journeyResourcesIn("self")
			if tc.stored != nil {
				sw.engine.setRow(tc.stored)
			}
			_, err := sw.saveJourney(journeyArgs(tc.mutate))
			refusedAs(t, err, tc.want)
			noWritesSince(t, sw.engine, 0)
			if _, held := sw.gate.snapshot(); held != 0 {
				t.Errorf("%d locks still held", held)
			}
		})
	}

	t.Run("nobody signed in", func(t *testing.T) {
		sw := newSaveWorld(t)
		_, err := sw.w.handleSaveJourney(context.Background(), journeyArgs(), 0)
		refusedAs(t, err, chooseJourney)
		if keys, _ := sw.gate.snapshot(); len(keys) != 0 || len(sw.engine.statements("")) != 0 {
			t.Errorf("a refused save took the lock or reached the engine: %v %v", keys, sw.engine.statements(""))
		}
	})

	// The same journey again is answered with what it is, and writes nothing,
	// whatever revision the call names: applying the same files again changes
	// nothing.
	for _, status := range []string{"draft", "paused"} {
		t.Run("an unchanged "+status+" automation", func(t *testing.T) {
			sw := newSaveWorld(t)
			sw.journeyResourcesIn("self")
			sw.engine.setRow(storedJourneyRow("j1", "self", status, nil))
			for _, revision := range []string{stored, "", "2028-01-01T00:00:00Z"} {
				receipt := sw.savedJourneyOK(journeyArgs(atJourneyRevision(revision)))
				if want := (savedJourney{Saved: false, JourneyID: "j1", Revision: stored, Status: status, Issues: []JourneyIssue{}}); !reflect.DeepEqual(receipt, want) {
					t.Errorf("with the revision %q: receipt = %+v, want %+v", revision, receipt, want)
				}
			}
			if writes := sw.engine.writes(); len(writes) != 0 {
				t.Errorf("an unchanged automation was written: %v", writes)
			}
			// What blocks it is still said.
			draftWelcome := storedTemplateRow("welcome", "draft", nil)
			sw.engine.setRow(draftWelcome)
			if receipt := sw.savedJourneyOK(journeyArgs()); receipt.Saved || !slices.Equal(receipt.Issues, []JourneyIssue{{"hello", publishWelcome}}) {
				t.Errorf("with a draft template: receipt = %+v", receipt)
			}
		})
	}
}

func TestJourneyStateMovesOnlyAlongItsLifecycle(t *testing.T) {
	sw := newSaveWorld(t)
	sw.journeyResourcesIn("self")
	sw.engine.setRow(storedJourneyRow("j1", "self", "draft", map[string]any{"lastError": "The sender news@example.test is turned off."}))
	revision := templateStored.Format(time.RFC3339Nano)
	move := func(action, want string) savedJourney {
		t.Helper()
		receipt, err := sw.setJourneyState("j1", action, revision)
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if !receipt.Saved || receipt.Status != want || receipt.JourneyID != "j1" || len(receipt.Issues) != 0 ||
			!templateTime(receipt.Revision).After(templateTime(revision)) {
			t.Fatalf("%s answered %+v, want it %s with a newer revision", action, receipt, want)
		}
		if stored := sw.engine.row("journey", "j1"); stored["status"] != want || stored["createdAt"] != receipt.Revision {
			t.Fatalf("after %s the journey reads %v", action, stored)
		}
		revision = receipt.Revision
		return receipt
	}
	refuse := func(action, want string) {
		t.Helper()
		before := len(sw.engine.writes())
		_, err := sw.setJourneyState("j1", action, revision)
		refusedAs(t, err, want)
		noWritesSince(t, sw.engine, before)
	}
	lastWrite := func() map[string]any {
		writes := sw.engine.writes()
		_, name, args := parseRenderedCall(writes[len(writes)-1].statement)
		if name != "setJourneyStatus" {
			t.Fatalf("the last write is %s", name)
		}
		return args
	}

	refuse("pause", onlyActivePauses)
	refuse("rename", chooseJourneyAction)
	// A first activation stamps when the journey started and clears its error.
	move("activate", "active")
	if args := lastWrite(); args["activatedAt"] != templateNow.Format(time.RFC3339Nano) || args["lastError"] != "" {
		t.Errorf("the first activation wrote %v", args)
	}
	if stored := sw.engine.row("journey", "j1"); stored["lastError"] != "" || stored["activatedAt"] != templateNow.Format(time.RFC3339Nano) {
		t.Errorf("after the first activation the journey reads %v", stored)
	}
	refuse("activate", onlyOffTurnsOn)
	move("pause", "paused")
	refuse("pause", onlyActivePauses)
	// A second keeps it.
	sw.w.now = func() time.Time { return templateNow.Add(time.Hour) }
	move("activate", "active")
	if _, named := lastWrite()["activatedAt"]; named {
		t.Error("a second activation wrote activatedAt")
	}
	if stored := sw.engine.row("journey", "j1"); stored["activatedAt"] != templateNow.Format(time.RFC3339Nano) {
		t.Errorf("after a second activation the journey started at %v", stored["activatedAt"])
	}
	// The exact revision, and nothing else.
	for _, stale := range []string{templateStored.Format(time.RFC3339Nano), "", "yesterday"} {
		before := len(sw.engine.writes())
		_, err := sw.setJourneyState("j1", "pause", stale)
		refusedAs(t, err, journeyChanged)
		noWritesSince(t, sw.engine, before)
	}
	move("archive", "archived")
	for _, action := range []string{"activate", "pause", "archive"} {
		refuse(action, journeyArchived)
	}

	// The automation is read before its lock, for whose organization to ask
	// about, and again under it: what it is then decides.
	t.Run("an automation archived while waiting for its lock", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.journeyResourcesIn("self")
		sw.engine.setRow(storedJourneyRow("j1", "self", "paused", nil))
		sw.gate.taking = func() { sw.engine.setRow(storedJourneyRow("j1", "self", "archived", nil)) }
		_, err := sw.setJourneyState("j1", "activate", templateStored.Format(time.RFC3339Nano))
		refusedAs(t, err, journeyArchived)
		noWritesSince(t, sw.engine, 0)
	})

	t.Run("archiving a draft", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.engine.setRow(storedJourneyRow("j1", "self", "draft", nil))
		if receipt, err := sw.setJourneyState("j1", "archive", templateStored.Format(time.RFC3339Nano)); err != nil || receipt.Status != "archived" {
			t.Fatalf("archiving a draft: %+v %v", receipt, err)
		}
	})

	t.Run("what blocks it refuses its activation, every sentence of it", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.journeyResourcesIn("self")
		sw.engine.setRow(storedTemplateRow("welcome", "draft", nil))
		sw.engine.setRow(senderRow("news", "self", "news@example.test", "Example News", "disabled"))
		sw.engine.setRow(storedJourneyRow("j1", "self", "paused", nil))
		_, err := sw.setJourneyState("j1", "activate", templateStored.Format(time.RFC3339Nano))
		refusedAs(t, err, publishWelcome+" The sender news@example.test is turned off.")
		noWritesSince(t, sw.engine, 0)
	})

	t.Run("an automation that is not there, or not to be named", func(t *testing.T) {
		sw := newSaveWorld(t)
		_, err := sw.setJourneyState("j1", "activate", templateStored.Format(time.RFC3339Nano))
		refusedAs(t, err, journeyUnreadable)
		_, err = sw.setJourneyState("my journey", "activate", templateStored.Format(time.RFC3339Nano))
		refusedAs(t, err, selectJourney)
		noWritesSince(t, sw.engine, 0)
		if _, held := sw.gate.snapshot(); held != 0 {
			t.Errorf("%d locks still held", held)
		}
	})
}

// TestAJourneyChangeNeedsTheRightToSendInAnActiveOrganization: saving a
// journey, changing its state and retrying its runs each ask the caller's
// right to send in its organization, and only then whether the organization is
// active, which is the instance's to say and is read as the instance. Somebody
// who may not send costs no lock: the automation's lock is every drain step's.
// An organization that is not active holds its automations' sends, and an
// owner's change to one is refused with the same sentence.
func TestAJourneyChangeNeedsTheRightToSendInAnActiveOrganization(t *testing.T) {
	discoverytest.BothWays(t, testAJourneyChangeNeedsTheRightToSendInAnActiveOrganization)
}

func testAJourneyChangeNeedsTheRightToSendInAnActiveOrganization(t *testing.T) {
	stored := templateStored.Format(time.RFC3339Nano)
	changes := []struct {
		name string
		call func(*saveWorld) error
	}{
		{"a save", func(sw *saveWorld) error {
			_, err := sw.saveJourney(journeyArgs(func(a map[string]any) { a["name"] = "Welcome back" }, atJourneyRevision(stored)))
			return err
		}},
		{"an activation", func(sw *saveWorld) error { _, err := sw.setJourneyState("j1", "activate", stored); return err }},
		{"a retry", func(sw *saveWorld) error { _, err := sw.retry(); return err }},
	}
	world := func(t *testing.T) *saveWorld {
		sw := newSaveWorld(t)
		sw.journeyResourcesIn("self")
		sw.engine.setRow(storedJourneyRow("j1", "self", "paused", nil))
		sw.engine.setRow(recipientRow("r1", "self"))
		sw.engine.setRow(enrollmentRow("e1", "self", "j1", "r1", "failed", nil))
		return sw
	}
	for _, change := range changes {
		t.Run(change.name+" by somebody who may not send", func(t *testing.T) {
			sw := world(t)
			sw.capable = func(account, verb, resource string) bool { return account != "self" }
			err := change.call(sw)
			if !errors.Is(err, without(errNoSendAuthority, "see")) || !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Fatalf("error = %v, want %q", err, without(errNoSendAuthority, "see"))
			}
			if reads := sw.engine.statements("query clientAccountById"); len(reads) != 0 {
				t.Errorf("read the organization before the right to send: %v", reads)
			}
			if !slices.Contains(sw.asked, firstAsked()) {
				t.Errorf("asked %+v, want %+v", sw.asked, firstAsked())
			}
			noWritesSince(t, sw.engine, 0)
			if keys, _ := sw.gate.snapshot(); len(keys) != 0 {
				t.Errorf("the refused change took the locks %v", keys)
			}
		})
		t.Run(change.name+" in an organization that is not active", func(t *testing.T) {
			sw := world(t)
			sw.engine.setAccountStatus("self", "archived")
			err := change.call(sw)
			refusedAs(t, err, organizationNotActive)
			if held, ok := errors.AsType[sendHeld](err); !ok || held.reason != organizationNotActive {
				t.Errorf("%v is not a held send", err)
			}
			noWritesSince(t, sw.engine, 0)
			reads := sw.engine.statements("query clientAccountById")
			if len(reads) == 0 {
				t.Fatal("the organization was never read")
			}
			for _, read := range reads {
				ac, _ := auth.AccessFromContext(read.ctx)
				if ac == nil || !ac.Synthetic || ac.UserId != "system:campaigns:accounts" || !memql.FreshReadFromContext(read.ctx) {
					t.Errorf("the organization was read as %+v, fresh %v; want the instance, system:campaigns:accounts, fresh", ac, memql.FreshReadFromContext(read.ctx))
				}
				if _, _, args := parseRenderedCall(read.statement); args["accountId"] != "v1:accounts:account:self" {
					t.Errorf("the organization was read as %v", args["accountId"])
				}
			}
		})
		t.Run(change.name+" in an organization there is not", func(t *testing.T) {
			sw := world(t)
			sw.engine.setAccountStatus("self", "")
			refusedAs(t, change.call(sw), notAccessible)
			noWritesSince(t, sw.engine, 0)
		})
	}
}

// TestAJourneyChangeNeedsItsPartInItsOrganization: changing an
// automation also asks its part in its organization, writing for a save and
// sending for the rest, which the engine asks of the builtins' caller by their
// session role alone. So somebody who holds the parts in their own
// organization, and may update another's data, can
// save, turn on, pause or archive none of the other's automations, nor start
// its failed runs again. A save and a change of state ask it before the
// automation's lock, which is every drain step's, so the refusal costs no
// lock, and again under it. A retry asks it before it looks for failed runs:
// it resets them as the instance, whose writes the guard asks no part of, so
// its own check is the only one.
func TestAJourneyChangeNeedsItsPartInItsOrganization(t *testing.T) {
	stored := templateStored.Format(time.RFC3339Nano)
	changes := []struct {
		name   string
		status string // the status of j1 the change is made from
		part   string // the part of the app the change asks for
		call   func(*saveWorld) error
	}{
		{"a save", "paused", writePart, func(sw *saveWorld) error {
			_, err := sw.saveJourney(journeyArgs(func(a map[string]any) { a["name"] = "Welcome back" }, atJourneyRevision(stored)))
			return err
		}},
		{"an activation", "paused", sendPart, func(sw *saveWorld) error { _, err := sw.setJourneyState("j1", "activate", stored); return err }},
		{"a pause", "active", sendPart, func(sw *saveWorld) error { _, err := sw.setJourneyState("j1", "pause", stored); return err }},
		{"an archive", "paused", sendPart, func(sw *saveWorld) error { _, err := sw.setJourneyState("j1", "archive", stored); return err }},
		{"a retry", "active", sendPart, func(sw *saveWorld) error { _, err := sw.retry(); return err }},
	}
	world := func(t *testing.T, status string) *saveWorld {
		sw := newSaveWorld(t)
		sw.journeyResourcesIn("self")
		sw.engine.setRow(storedJourneyRow("j1", "self", status, map[string]any{"lastError": runFailed}))
		sw.engine.setRow(recipientRow("r1", "self"))
		sw.engine.setRow(enrollmentRow("e1", "self", "j1", "r1", "failed", map[string]any{"lastError": runFailed}))
		return sw
	}
	// lacks is somebody who holds every part in client-b, their own
	// organization, and may do everything in self, whose automation it is, but
	// for one part.
	lacks := func(part string) func(account, verb, resource string) bool {
		return func(account, _, resource string) bool { return resource != part || account == "client-b" }
	}
	refusedForThePart := func(t *testing.T, err error, part string) {
		t.Helper()
		if !errors.Is(err, errNoPart(part)) || !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Fatalf("error = %v, want %q", err, errNoPart(part))
		}
	}
	for _, change := range changes {
		t.Run(change.name+" by somebody without its part", func(t *testing.T) {
			sw := world(t, change.status)
			journey, run := maps.Clone(sw.engine.row("journey", "j1")), maps.Clone(sw.engine.row("journeyEnrollment", "e1"))
			sw.capable = lacks(change.part)
			refusedForThePart(t, change.call(sw), change.part)
			if !slices.Contains(sw.asked, capabilityAsk{"self", auth.VerbExecute, change.part}) {
				t.Errorf("asked %+v, want %s in the automation's organization", sw.asked, change.part)
			}
			noWritesSince(t, sw.engine, 0)
			if keys, _ := sw.gate.snapshot(); len(keys) != 0 {
				t.Errorf("the refused change took the locks %v", keys)
			}
			if scans := sw.engine.statements("query failedEnrollmentsForJourney"); len(scans) != 0 {
				t.Errorf("the refused change looked for failed runs: %v", scans)
			}
			if !reflect.DeepEqual(sw.engine.row("journey", "j1"), journey) || !reflect.DeepEqual(sw.engine.row("journeyEnrollment", "e1"), run) {
				t.Errorf("the refused change left %v and %v", sw.engine.row("journey", "j1"), sw.engine.row("journeyEnrollment", "e1"))
			}
		})
	}
	// Under the lock it is asked again: the part may be gone by the time the
	// lock is the caller's.
	for _, change := range changes[:4] {
		t.Run(change.name+" by somebody who loses its part while waiting for the lock", func(t *testing.T) {
			sw := world(t, change.status)
			sw.gate.taking = func() { sw.capable = lacks(change.part) }
			refusedForThePart(t, change.call(sw), change.part)
			noWritesSince(t, sw.engine, 0)
			if _, held := sw.gate.snapshot(); held != 0 {
				t.Errorf("%d locks still held", held)
			}
		})
	}
	// The guard refuses a person's write of an automation in an organization
	// whose series they may not switch, and asks nothing of the instance's reset
	// of a run there.
	t.Run("what the guard asks", func(t *testing.T) {
		sw := world(t, "paused")
		sw.capable = lacks(sendPart)
		archive := map[string]any{"journeyId": "j1", "status": "archived", "versionTime": templateNow.Format(time.RFC3339Nano)}
		if err := sw.w.store.write(ownerCall(), "setJourneyStatus", "j1", "self", archive); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("a person's write of the automation: err = %v, want it refused", err)
		}
		instance, err := asInstance(ownerCall(), "journeys")
		if err != nil {
			t.Fatal(err)
		}
		now := templateNow.Format(time.RFC3339Nano)
		reset := map[string]any{"enrollmentId": "e1", "stepId": "hello", "stepIndex": 0, "nextAt": now, "status": "active", "exitReason": "",
			"completedAt": "", "lastError": "", "attempts": 0, "versionTime": now}
		if err := sw.w.store.write(instance, "advanceJourneyEnrollment", "e1", "self", reset); err != nil {
			t.Errorf("the instance's reset of a run: %v", err)
		}
	})
}

// TestAJourneyChangeTheNodeCannotMakeIsNotARefusal: a change somebody else is
// making is a refusal that says so; a failure of the node itself keeps its own
// error, so the caller is told Internal and the node logs it as a failure.
func TestAJourneyChangeTheNodeCannotMakeIsNotARefusal(t *testing.T) {
	stored := templateStored.Format(time.RFC3339Nano)
	// saveAnother saves a journey there is not yet, j2, so that the save
	// writes.
	saveAnother := func(sw *saveWorld) error {
		_, err := sw.saveJourney(journeyArgs(func(a map[string]any) { a["journeyId"] = "j2" }))
		return err
	}
	for _, tc := range []struct {
		name  string
		setup func(*saveWorld)
		call  func(*saveWorld) error
		want  string // "" for a refusal of journeyLocked
	}{
		{"a journey someone else is changing", func(sw *saveWorld) {
			sw.gate.err = fmt.Errorf("%w: lock wait ended", memql.ErrWriteGateBusy)
		}, saveAnother, ""},
		{"a state someone else is changing", func(sw *saveWorld) {
			sw.gate.err = fmt.Errorf("%w: lock wait ended", memql.ErrWriteGateBusy)
		}, func(sw *saveWorld) error { _, err := sw.setJourneyState("j1", "activate", stored); return err }, ""},
		{"no write coordination for a save", func(sw *saveWorld) { sw.w.hold = nil }, saveAnother, "automation coordination is unavailable"},
		{"no write coordination for a change of state", func(sw *saveWorld) { sw.w.hold = nil },
			func(sw *saveWorld) error { _, err := sw.setJourneyState("j1", "activate", stored); return err }, selectJourney},
		{"a gate that fails for another reason", func(sw *saveWorld) { sw.gate.err = errors.New("gate unavailable") }, saveAnother, "gate unavailable"},
		{"a lock lost before the write", func(sw *saveWorld) { sw.gate.lost = true }, saveAnother, memql.ErrWriteGateLost.Error()},
		{"a lock lost before a change of state", func(sw *saveWorld) { sw.gate.lost = true },
			func(sw *saveWorld) error { _, err := sw.setJourneyState("j1", "archive", stored); return err }, memql.ErrWriteGateLost.Error()},
		{"a write the engine fails", func(sw *saveWorld) {
			sw.engine.refuse = map[string]error{"setJourneyStatus": errors.New("connection reset")}
		}, func(sw *saveWorld) error { _, err := sw.setJourneyState("j1", "activate", stored); return err }, "connection reset"},
		{"a stored journey whose steps do not read", func(sw *saveWorld) {
			sw.engine.setRow(storedJourneyRow("j1", "self", "draft", map[string]any{"steps": "every day"}))
		}, func(sw *saveWorld) error { _, err := sw.setJourneyState("j1", "activate", stored); return err }, "json: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newSaveWorld(t)
			sw.journeyResourcesIn("self")
			sw.engine.setRow(storedJourneyRow("j1", "self", "draft", nil))
			tc.setup(sw)
			err := tc.call(sw)
			if tc.want == "" {
				refusedAs(t, err, journeyLocked)
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("the node's own failure %q is told as a refusal", err)
			}
			if _, held := sw.gate.snapshot(); held != 0 {
				t.Errorf("%d locks still held", held)
			}
		})
	}
}

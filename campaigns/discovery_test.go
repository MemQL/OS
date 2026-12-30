package campaigns

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

type unreadable struct{ err error }

func (u unreadable) Execute(context.Context, string) (*memql.ExecuteResult, error) {
	return nil, u.err
}

// Every check and inspection of Campaigns that reads a row records a read that
// failed, and records nothing for a refusal.
func TestACampaignsReadThatFailedIsRecorded(t *testing.T) {
	broken := errors.New("the database is unreachable")
	draft := journeyRow{AccountID: "a1", Status: "draft"}
	draft.Revision = draft.Revision.AddDate(2026, 0, 0)
	for _, c := range []struct {
		name, kind string
		facts      any
		ask        func(context.Context, discovery.Request)
	}{
		{"audience record", "audience", nil, func(ctx context.Context, r discovery.Request) { inspectCampaign(ctx, r) }},
		{"sender record", "sender", nil, func(ctx context.Context, r discovery.Request) { inspectCampaign(ctx, r) }},
		{"journey record", "journey", nil, func(ctx context.Context, r discovery.Request) { inspectCampaign(ctx, r) }},
		{"audience change", "audience", nil, func(ctx context.Context, r discovery.Request) { audienceWrite(ctx, r) }},
		{"automation editor", "journey", draft, func(ctx context.Context, r discovery.Request) { editAutomation(ctx, r) }},
		{"journey choices", "journey", draft, func(ctx context.Context, r discovery.Request) { journeyChoices(ctx, r) }},
	} {
		for _, read := range []struct{ err, want error }{{broken, broken}, {memql.ErrCapabilityNotHeld, nil}} {
			engine, err := memql.New(nil)
			if err != nil {
				t.Fatal(err)
			}
			w := &Worker{
				store:   NewStore(unreadable{read.err}),
				capable: func(context.Context, string, string, string) bool { return true },
				hold:    func(context.Context, ...string) (gateHold, error) { return nil, nil },
			}
			if err := engine.RegisterIntegration(w); err != nil {
				t.Fatal(err)
			}
			ctx, failures := auth.ContextWithReadFailures(context.Background())
			ctx = discovery.Asking(ctx)
			c.ask(ctx, discovery.Request{Engine: engine, Facts: c.facts,
				Session: memql.DiscoverySession{Account: memql.PersonAccount{AccountID: "a1"}},
				Target:  discovery.Target{ID: "r1", Kind: c.kind}})
			if got := failures.Err(); !errors.Is(got, read.want) || (got == nil) != (read.want == nil) {
				t.Errorf("%s: a read answering %v left %v", c.name, read.err, got)
			}
		}
	}
}

// A step reads its person, its template and its receipt, and whether its organization is
// active, as the app's own work. When one of the engine's own reads for that fails, the step
// hears of it. It never hears that the person has left, which would end their run for good, or
// that there is no receipt, or that the organization is closed. What the owner of the automation
// may do is no part of it: here they may only look.
func TestAStepHearsWhatCouldNotBeRead(t *testing.T) {
	discoverytest.BothWays(t, testAStepHearsWhatCouldNotBeRead)
}

func testAStepHearsWhatCouldNotBeRead(t *testing.T) {
	for _, account := range []string{"self", discoverytest.Client} {
		const owner = "v1:identity:user:" + discoverytest.Person
		theirs := map[string]any{"ownerUserId": owner, "accountId": "v1:accounts:account:" + account}
		row := func(kind, id string, fields map[string]any) discoverytest.Row {
			maps.Copy(fields, theirs)
			return discoverytest.Row{Kind: "v1:campaigns:" + kind, ID: id, Fields: fields}
		}
		e := discoverytest.Instance(t, discoverytest.Viewer, false, "",
			row("recipient", "r1", map[string]any{"audienceId": "a1", "email": "person@example.test", "subscriptionStatus": "subscribed"}),
			row("template", "t1", map[string]any{"name": "News", "subject": "News", "status": "ready"}),
			row("singleSendReceipt", "s1", map[string]any{"fingerprint": "f1", "status": receiptAttempting, "result": map[string]any{}}))
		w := &Worker{store: NewStore(e), capable: e.OrganizationCapable}
		step := forOrganization(context.Background(), "journeys", owner, account)
		missing := errors.New("not there")
		for what, ask := range map[string]func(context.Context) error{
			"the recipient": func(ctx context.Context) error {
				_, found, err := w.store.RecipientByID(ctx, "r1")
				if err == nil && !found {
					err = missing
				}
				return err
			},
			"the template": func(ctx context.Context) error {
				_, found, err := w.store.TemplateByID(ctx, "t1")
				if err == nil && !found {
					err = missing
				}
				return err
			},
			"how many people there are": func(ctx context.Context) error {
				_, err := w.store.RosterSize(ctx, "a1") // The stand-in for the database counts nothing.
				return err
			},
			"the receipt": func(ctx context.Context) error {
				receipt, err := w.store.sendReceipt(ctx, "s1")
				if err == nil && receipt == nil {
					err = missing
				}
				return err
			},
			"whether the organization is active": func(ctx context.Context) error { return w.requireSendAuthority(ctx, account) },
		} {
			discoverytest.NeverRefused(t, fmt.Sprintf("%s in %s", what, account), step, ask)
		}
	}
}

// What the catalogue offers for a newsletter is what campaignSetJourneyState does
// with it: the call that confirmed it starts its draft, nobody edits it, and one
// that is paused goes on, although it was judged when it was confirmed.
func TestTheCatalogueOffersForANewsletterWhatItsHandlerDoes(t *testing.T) {
	sg := newSendingWorld(t)
	id := sg.started()
	engine, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.RegisterIntegration(sg.w); err != nil {
		t.Fatal(err)
	}
	stored, err := sg.w.journeyByID(ownerCall(), id)
	if err != nil || stored == nil {
		t.Fatalf("the newsletter: %v %v", stored, err)
	}
	j, err := journeyFromRow(stored)
	if err != nil {
		t.Fatal(err)
	}
	for status, want := range map[string][]string{
		"draft":  {"archive"},
		"active": {"pause", "archive"},
		"paused": {"activate", "archive"},
	} {
		j.Status = status
		r := discovery.Request{Engine: engine, Facts: j,
			Session: memql.DiscoverySession{Account: memql.PersonAccount{AccountID: "self"}},
			Target:  discovery.Target{ID: id, Kind: "journey"}}
		var offered []string
		for _, choice := range journeyChoices(ownerCall(), r) {
			offered = append(offered, choice.Intent)
		}
		if !slices.Equal(offered, want) {
			t.Errorf("a %s newsletter is offered %v, want %v", status, offered, want)
		}
		if status == "paused" { // one that stopped with the app says first how many it still goes to
			n, err := sg.w.stillGoesTo(ownerCall(), id)
			j.ClosedAt = time.Now()
			r.Facts = j
			on := journeyChoices(ownerCall(), r)[0]
			if err != nil || n == "0" || on.Fixed["goesTo"] != n || on.Effect != "Go on with this newsletter. It still goes to "+n+" of its people." || len(on.Omit) != 0 {
				t.Errorf("it still goes to %s (%v), and is offered %+v", n, err, on)
			}
		}
		if editAutomation(ownerCall(), r) {
			t.Errorf("a %s newsletter is offered the editor of an automation", status)
		}
	}
}

// What the catalogue offers for a template that a running series sends is what
// campaignSaveTemplate takes: nothing from whoever may write and not send.
func TestTheCatalogueOffersNoChangeOfWhatARunningSeriesSends(t *testing.T) {
	for _, tc := range []struct {
		status string // the series'
		sends  bool   // the person may send too
		want   bool
	}{{"active", false, false}, {"active", true, true}, {"paused", false, true}} {
		sw := newSaveWorld(t)
		sw.engine.setRow(storedJourneyRow("j1", "self", tc.status, map[string]any{"steps": []any{sendStep("hello", "t1", "news")}}))
		sw.capable = func(_, _, resource string) bool { return tc.sends || resource != sendPart }
		engine, err := memql.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := engine.RegisterIntegration(sw.w); err != nil {
			t.Fatal(err)
		}
		r := discovery.Request{Engine: engine, Facts: Template{ID: "t1", AccountID: "self", Status: "draft", Revision: templateStored.Format(time.RFC3339Nano)},
			Session: memql.DiscoverySession{Account: memql.PersonAccount{AccountID: "self"}},
			Target:  discovery.Target{ID: "t1", Kind: "template"}}
		for _, intent := range []string{"save", "archive", "classify"} {
			if offered := len(templateTask(intent).Variants(ownerCall(), r)) > 0; offered != tc.want {
				t.Errorf("%s, with a series that is %s, sends %v: offered %v, want %v", intent, tc.status, tc.sends, offered, tc.want)
			}
		}
	}
}

// The same for a list that a running series is on: whoever may write and not
// send is offered its name and description, and neither its confirmation nor
// its status.
func TestTheCatalogueOffersNoChangeOfWhomARunningSeriesWritesTo(t *testing.T) {
	for _, tc := range []struct {
		status string // the series'
		sends  bool   // the person may send too
		kept   []string
	}{{"active", false, []string{"confirmation", "status"}}, {"active", true, nil}, {"paused", false, nil}} {
		sw := newSaveWorld(t)
		sw.engine.setRow(storedJourneyRow("j1", "self", tc.status, nil))
		sw.capable = func(_, _, resource string) bool { return tc.sends || resource != sendPart }
		engine, err := memql.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := engine.RegisterIntegration(sw.w); err != nil {
			t.Fatal(err)
		}
		offered := audienceSave(true).Variants(ownerCall(), discovery.Request{Engine: engine, Facts: Audience{ID: "letters", AccountID: "self", Name: "Letters"},
			Session: memql.DiscoverySession{Account: memql.PersonAccount{AccountID: "self"}},
			Target:  discovery.Target{ID: "letters", Kind: "audience"}})
		if len(offered) != 1 || !slices.Equal(offered[0].Omit, tc.kept) || offered[0].Fixed["expectedVersion"] == nil {
			t.Errorf("a series that is %s, sends %v: offered %+v, want one edit without %v", tc.status, tc.sends, offered, tc.kept)
		}
	}
}

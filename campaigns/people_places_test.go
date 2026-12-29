package campaigns

// people_places_test.go -- who gets the emails, where places decide: whoever sees, writes,
// sends or sets up newsletters does all of that, and is told numbers. Whose addresses the lists
// hold is told to whoever has the permission for it.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/email"
)

// aboutPeople are the queries whose rows are about one person each.
var aboutPeople = map[string]bool{
	"audienceRosterSize": true, "audienceSubscriberCount": true, "recipientById": true, "recipientInAudienceByDigest": true, "audienceRosterForSend": true,
	"consentEventsBySubscriber": true, "consentStatus": true, "newsletterConsentById": true, "newsletterSignupById": true,
	"journeyEnrollmentCounts": true, "journeyEnrollmentsByStatus": true, "journeyEnrollmentById": true, "deliveryCounts": true,
	"campaignSingleSendById": true,
}

// hidesPeople is an engine as it reads for somebody who may not see who gets the emails: their
// own reads about people find nobody and count none, and those of the instance go through.
// counts is what the counts that the stand-in behind it does not know come to.
type hidesPeople struct {
	Engine
	counts float64
	asked  *[]string // the counts that the instance asked for
}

func (h hidesPeople) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	_, call, _ := strings.Cut(statement, " ")
	name, _, _ := strings.Cut(call, "(")
	switch counts := strings.HasSuffix(name, "Counts") || strings.HasSuffix(name, "Count") || name == "audienceRosterSize"; {
	case aboutPeople[name] && !runsAsInstance(ctx) && counts:
		return memql.NewResultWithOutput([]any{map[string]any{"count": 0.0}}), nil
	case aboutPeople[name] && !runsAsInstance(ctx):
		return memql.NewResultWithOutput(nil), nil
	case counts && h.asked != nil:
		*h.asked = append(*h.asked, statement)
		return memql.NewResultWithOutput([]any{map[string]any{"count": h.counts, "atLeast": true}}), nil
	}
	return h.Engine.Execute(ctx, statement)
}

// withoutPeople has places decide, and has the world's worker answer somebody with these
// permissions.
func withoutPeople(t *testing.T, w *Worker, permissions ...string) {
	t.Helper()
	t.Cleanup(auth.SetPlacesDecide(true))
	w.capable = ticked(permissions...)
	if !slices.Contains(permissions, "people") {
		w.store = NewStore(hidesPeople{Engine: w.store.engine})
	}
}

// saysNobody fails when an answer holds an address of the test's or a person's name.
func saysNobody(t *testing.T, what string, nodes []memorynodes.MemoryNode, err error) {
	t.Helper()
	said, _ := json.Marshal(nodes)
	if err != nil {
		said = append(said, err.Error()...)
	}
	for _, name := range []string{"ada", "ben@", "cam@", "dee@", "eli@", "fay@", "gus@", "hal@", "ivy@", "example.test", "recipientId"} {
		if strings.Contains(strings.ReplaceAll(string(said), "news@example.test", ""), name) {
			t.Errorf("%s says %q: %s", what, name, said)
		}
	}
}

func TestAListOfPeopleTakesItsPermission(t *testing.T) {
	sw := peopleWorld(t)
	all := map[string]any{"audienceId": "letters"}
	counted, err := sw.people(with(all, "countOnly", true))
	if err != nil {
		t.Fatal(err)
	}
	withoutPeople(t, sw.w, "see", "write", "send", "set-up")
	for what, args := range map[string]map[string]any{"the list": all, "the blocked": with(all, "stands", standsBlocked), "after somebody": with(all, "after", "x")} {
		nodes, err := sw.w.handlePeople(aMember(), args, 0)
		if err == nil || err.Error() != discovery.NotPermitted("campaigns/people").Error() || !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v", what, err)
		}
		saysNobody(t, what, nodes, err)
	}
	// How many there are is told, and of the whole list: from where to count says who comes next.
	nodes, err := sw.w.handlePeople(aMember(), with(all, "countOnly", true), 0)
	if err != nil {
		t.Fatal(err)
	}
	saysNobody(t, "a count", nodes, nil)
	if got := commandAnswer(t, nodes); !reflect.DeepEqual(got, counted) {
		t.Errorf("counted %v, and the Owner %v", got, counted)
	}
	if nodes, err = sw.w.handlePeople(aMember(), with(with(all, "countOnly", true), "after", "x"), 0); err != nil || commandAnswer(t, nodes)["reason"] != "refused" {
		t.Errorf("a count from somebody on: %s, %v", nodes, err)
	}

	sw = peopleWorld(t)
	withoutPeople(t, sw.w, "see", "people")
	if nodes, err = sw.w.handlePeople(aMember(), all, 0); err != nil || len(commandAnswer(t, nodes)["people"].([]any)) != 9 {
		t.Errorf("with the permission: %s, %v", nodes, err)
	}
}

func with(args map[string]any, key string, value any) map[string]any {
	args = maps.Clone(args)
	args[key] = value
	return args
}

// The numbers stay for whoever sees newsletters, of what they are shown and of nothing else.
func TestTheNumbersStay(t *testing.T) {
	sw := newSendingWorld(t)
	at := slices.IndexFunc(sw.w.Capabilities(), func(c memql.IntegrationCapability) bool { return c.Name == "count" })
	if at < 0 {
		t.Fatal("nothing answers the numbers")
	}
	withoutPeople(t, sw.w, "see")
	var asked []string
	sw.w.store = NewStore(hidesPeople{Engine: sw.e, counts: 7, asked: &asked})
	count := func(args map[string]any) (map[string]any, error) {
		asked = nil
		nodes, err := sw.w.Capabilities()[at].Handler(aMember(), args, 0)
		saysNobody(t, "a number", nodes, err)
		if err != nil {
			return nil, err
		}
		return commandAnswer(t, nodes), nil
	}
	sw.e.setRow("journey", storedJourneyRow("j1", "self", "active", nil))
	for _, c := range []struct {
		args map[string]any
		runs string
		with map[string]any
	}{
		{map[string]any{"of": "people", "audienceId": "letters"}, "audienceRosterSize", map[string]any{"audienceId": "letters"}},
		{map[string]any{"of": "subscribers", "audienceId": "letters"}, "audienceSubscriberCount", map[string]any{"audienceId": "letters"}},
		{map[string]any{"of": "runs", "journeyId": "j1", "status": "failed"}, "journeyEnrollmentCounts", map[string]any{"journeyId": "j1", "status": "failed"}},
		{map[string]any{"of": "messages", "journeyId": "j1", "status": "sent"}, "deliveryCounts", map[string]any{"journeyId": "j1", "status": "sent"}},
		{map[string]any{"of": "messages", "templateId": "t1", "providerStatus": "bounced"}, "deliveryCounts", map[string]any{"templateId": "t1", "providerStatus": "bounced"}},
		{map[string]any{"of": "engagement", "journeyId": "j1", "kind": "opened"}, "newsletterEngagementCounts", map[string]any{"journeyId": "j1", "kind": "opened"}},
	} {
		got, err := count(c.args)
		want, _ := parser.RenderCall("query "+c.runs, c.with)
		if err != nil || got["count"] != 7.0 || got["atLeast"] != true || got["reason"] != "ok" || !slices.Equal(asked, []string{want}) {
			t.Errorf("%v: %v, %v, asked %q", c.args, got, err, asked)
		}
	}
	sw.e.setRow("audience", audienceRow("theirs", "client-b", nil))
	for what, args := range map[string]map[string]any{
		"no list":                    {"of": "people"},
		"a list that is not there":   {"of": "people", "audienceId": "none"},
		"a series that is not there": {"of": "runs", "journeyId": "none"},
		"messages of nothing":        {"of": "messages"},
		"one of two that is missing": {"of": "messages", "templateId": "t1", "journeyId": "none"},
		"openings of nothing":        {"of": "engagement", "kind": "opened"},
		"a newsletter's something":   {"of": "engagement", "journeyId": "j1"},
		"something else":             {"of": "addresses", "audienceId": "letters"},
	} {
		if got, err := count(args); err != nil || got["reason"] != "refused" || len(asked) > 0 {
			t.Errorf("%s: %v, %v, asked %q", what, got, err, asked)
		}
	}
	if _, err := count(map[string]any{"of": "people", "audienceId": "theirs"}); !errors.Is(err, memql.ErrCapabilityNotHeld) || len(asked) > 0 {
		t.Errorf("another organization's: %v, asked %q", err, asked)
	}
}

// Whoever adds somebody by hand is told the same whoever it is, unless they may see the people.
func TestAddingSomebodyDoesNotSayWhoIsThere(t *testing.T) {
	add := func(address string, set func(*sendWorld), permissions ...string) (string, []string) {
		sw := addingWorld(t)
		if set != nil {
			set(sw)
		}
		withoutPeople(t, sw.w, permissions...)
		nodes, err := sw.w.handleAddPerson(aMember(), map[string]any{"audienceId": "letters", "email": address}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(permissions, "people") {
			saysNobody(t, address, nodes, nil)
		}
		return string(nodes[0].Payload), sw.written()
	}
	for what, set := range map[string]func(*sendWorld){
		"a list that takes them": nil,
		"a list that is full":    func(sw *sendWorld) { sw.w.maxAudience = 9 },
		"one that nobody confirms": func(sw *sendWorld) {
			sw.e.change("audience", "letters", func(row map[string]any) { row["confirmation"] = "none" })
		},
		"one that asks nobody": func(sw *sendWorld) {
			sw.e.change("journey", "asks", func(row map[string]any) { row["status"] = "paused" })
		},
	} {
		want, wrote := add("new@example.test", set, "write")
		if (len(wrote) == 1) != (set == nil) {
			t.Errorf("%s: somebody new wrote %v", what, wrote)
		}
		for who, address := range map[string]string{"on it": "ada@example.test", "asked": "cam@example.test", "gone": "dee@example.test", "bounced": "gus@example.test", "on no list": "hal@example.test"} {
			if got, wrote := add(address, set, "write"); got != want || len(wrote) > 0 {
				t.Errorf("%s, somebody %s: %s, and somebody new %s. It wrote %v", what, who, got, want, wrote)
			}
		}
	}
	if got, _ := add("ada@example.test", nil, "write", "people"); !strings.Contains(got, `"stands":"confirmed"`) {
		t.Errorf("with the permission: %s", got)
	}
}

// A test email is answered alike for an address that may not be mailed, and none goes there.
func TestATestEmailDoesNotSayWhoIsBlocked(t *testing.T) {
	send := func(to string, set func(*sendingWorld), permissions ...string) (string, int) {
		sg := newSendingWorld(t)
		if set != nil {
			set(sg)
		}
		withoutPeople(t, sg.w, permissions...)
		nodes, err := sg.w.handleTestEmail(aMember(), map[string]any{"templateId": "t1", "senderIdentityId": "snd1", "to": to}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return string(nodes[0].Payload), len(sg.mailed())
	}
	for what, set := range map[string]func(*sendingWorld){
		"an instance that sends": nil,
		"one that is not connected": func(sg *sendingWorld) {
			sg.e.removeRow("globalSecret", "endpoint")
			sg.m.answer(mailAnswer{before: &email.SendError{Permanent: true, NotAccepted: true, Cause: email.ErrNotConfigured}})
		},
		"one that has sent enough": func(sg *sendingWorld) { sg.w.limiter = newRateLimiter(1, sg.clock.read); sg.w.limiter.Allow() },
	} {
		free, sent := send("me@example.test", set, "send")
		blocked, none := send("gus@example.test", set, "send")
		if free != blocked || none != 0 || (sent == 1) != (set == nil) {
			t.Errorf("%s: %s after %d emails, and to somebody blocked %s after %d", what, free, sent, blocked, none)
		}
	}
	if got, _ := send("gus@example.test", nil, "send", "people"); !strings.Contains(got, testAddressBlocked) {
		t.Errorf("with the permission: %s", got)
	}
}

// However the sending ends, somebody who may not see who gets the emails is answered alike, and
// the log says why without the address.
func TestATestEmailDoesNotSayHowItsSendingEnded(t *testing.T) {
	for what, c := range map[string]struct {
		answer mailAnswer
		logged string
	}{
		"taken":            {postAccepted, ""},
		"refused":          {postRefused(403), "why=key_refused"},
		"not taken":        {postRefused(400), "why=refused"},
		"never answered":   {postLost, "why=unconfirmed"},
		"no connection":    {mailAnswer{before: &email.SendError{Permanent: true, NotAccepted: true, Cause: email.ErrNotConfigured}}, "why=no_connection"},
		"too much at once": {postThrottled(time.Minute), "why=throttled"},
	} {
		send := func(to string, permissions ...string) (string, string) {
			sg := newSendingWorld(t)
			sg.m.answer(c.answer)
			var logged bytes.Buffer
			sg.w.logger = slog.New(slog.NewTextHandler(&logged, nil))
			withoutPeople(t, sg.w, permissions...)
			nodes, err := sg.w.handleTestEmail(aMember(), map[string]any{"templateId": "t1", "senderIdentityId": "snd1", "to": to}, 0)
			if err != nil {
				t.Fatal(err)
			}
			return string(nodes[0].Payload), logged.String()
		}
		free, log := send("me@example.test", "send")
		blocked, _ := send("gus@example.test", "send")
		if free != blocked || !strings.Contains(free, testHandedOver) {
			t.Errorf("%s: %s, and to somebody blocked %s", what, free, blocked)
		}
		if !strings.Contains(log, c.logged) || strings.Contains(log, "me@") {
			t.Errorf("%s: logged %s", what, log)
		}
		if got, _ := send("me@example.test", "send", "people"); what != "taken" && !strings.Contains(got, `"reason":"refused"`) {
			t.Errorf("%s, with the permission: %s", what, got)
		}
	}
}

// A newsletter goes to the people of its list, and what confirms it fits no guess.
func TestANewsletterIsSentWithoutSeeingItsPeople(t *testing.T) {
	discoverytest.RolesDecide(t)
	sg := newSendingWorld(t)
	before := sg.ask("")
	withoutPeople(t, sg.w, "send")
	ask := func(confirm string) map[string]any {
		nodes, err := sg.w.handleSendNewsletter(aMember(), map[string]any{"templateId": "t1", "audienceId": "letters", "senderIdentityId": "snd1", "confirm": confirm}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return commandAnswer(t, nodes)
	}
	plan := ask("")
	if plan["people"] != 2.0 || !reflect.DeepEqual(plan["leftOut"], before["leftOut"]) {
		t.Errorf("it would go to %v, and by the Owner to %v", plan, before)
	}
	if str(plan, "confirm") == "" || plan["confirm"] == before["confirm"] {
		t.Errorf("what confirms it is %v, which a guess at the list gives too", plan["confirm"])
	}
	if got := ask(str(before, "confirm")); got["reason"] != "refused" {
		t.Errorf("confirmed with something else: %v", got)
	}
	if got := ask(str(plan, "confirm")); got["status"] != "active" || got["enrolled"] != 2.0 {
		t.Errorf("confirmed, it answered %v", got)
	}
}

// Somebody moved is there as the Owner would have them, and whoever moves them is told the same
// of everybody.
func TestMovingSomebodyDoesNotSayWhoIsThere(t *testing.T) {
	const address = "someone@example.test"
	world := func(permissions ...string) *moveWorld {
		mw := newMoveWorld(t)
		if len(permissions) > 0 {
			withoutPeople(t, mw.w, permissions...)
		}
		return mw
	}
	move := func(mw *moveWorld, ctx context.Context, dryRun bool) string {
		nodes, err := mw.w.handleMovePerson(ctx, map[string]any{"siteId": "s1", "person": partwayRecord(address), "dryRun": dryRun}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return string(nodes[0].Payload)
	}
	owners := world()
	move(owners, ownerCall(), false)
	theirs := world("set-up")
	want := move(theirs, aMember(), true)
	for i := range 2 {
		if got := move(theirs, aMember(), false); got != want {
			t.Errorf("move %d answered %s, and looking %s", i, got, want)
		}
	}
	for _, kind := range []string{"recipient", "newsletterSignup", "consentEvent", "journeyEnrollment"} {
		if got, want := slices.Sorted(maps.Keys(theirs.e.allRows(kind))), slices.Sorted(maps.Keys(owners.e.allRows(kind))); !slices.Equal(got, want) {
			t.Errorf("%s: %v, and by the Owner %v", kind, got, want)
		}
	}
	other := world("set-up")
	other.here("r7", address, "signup", "unsubscribed", signupNow.Add(-time.Hour))
	writes := len(other.e.writes())
	if got := move(other, aMember(), false); got != want || len(other.e.writes()) != writes {
		t.Errorf("somebody who left answered %s and wrote %v, want %s", got, other.writesSince(writes), want)
	}
	if got := move(world("set-up", "people"), aMember(), true); !strings.Contains(got, `"outcome":"moved"`) {
		t.Errorf("with the permission: %s", got)
	}
}

// Whoever posts the form of their own website themself brings nobody back who left.
func TestSomebodysOwnPostFindsWhoIsThere(t *testing.T) {
	const address = "left@example.test"
	for what, c := range map[string]struct {
		here   bool
		writes []string
	}{"somebody new": {false, []string{"addRecipient", "recordNewsletterSignup"}}, "somebody who left": {true, []string{}}} {
		mw := newMoveWorld(t)
		if c.here {
			mw.here("r7", address, "signup", "unsubscribed", signupNow.Add(-time.Hour))
		}
		withoutPeople(t, mw.w, "write")
		n := len(mw.e.writes())
		_, args := storefrontPost(address)
		nodes, err := mw.w.handleSubscribe(aMember(), args, 0)
		saysNobody(t, what, nodes, err)
		if got := mw.writesSince(n); err != nil || !slices.Equal(got, c.writes) {
			t.Errorf("%s: wrote %v, want %v, %v", what, got, c.writes, err)
		}
	}
	mw := newMoveWorld(t)
	withoutPeople(t, mw.w, "see")
	_, args := storefrontPost(address)
	if _, err := mw.w.handleSubscribe(aMember(), args, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("without the permission to write: %v", err)
	}
}

// Every kind of the app says which permission shows it. A receipt of a send names whom it was
// for by a digest, so it is about them.
func TestEveryKindSaysWhoIsShownIt(t *testing.T) {
	for concept := range rowClasses {
		if shownBy[concept] == "" {
			t.Errorf("%s is shown by no permission", concept)
		}
	}
	if got := shownBy["v1:campaigns:singleSendReceipt"]; got != "campaigns/people" {
		t.Errorf("a receipt is shown by %q", got)
	}
}

// The app reads the receipts itself: somebody who is shown none sends once, and does not start
// a run again whose email may have gone.
func TestTheReceiptsStayTheApps(t *testing.T) {
	st := newStepWorld(t)
	withoutPeople(t, st.w, "see", "write", "send")
	st.stepped()
	if got := st.receipt("welcome"); got["status"] != receiptComplete || len(st.m.callsTo("Send")) != 1 {
		t.Errorf("the receipt of a step is %v", got)
	}

	sw := sendRetryWorld(t)
	sw.m.answer(postLost)
	if _, err := sw.step(stepRequest, singleSend{}); err == nil {
		t.Fatal("the step's send reported success")
	}
	sw.m.move("resource-b")
	withoutPeople(t, sw.w, "see", "write", "send")
	nodes, err := sw.w.handleRetryEnrollments(aMember(), map[string]any{"journeyId": "j1"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := commandAnswer(t, nodes); got["retried"] != 0.0 || got["unconfirmed"] != 1.0 {
		t.Errorf("the retry answered %v", got)
	}
}

// Why a series failed can have been written with an address in it. Where places decide the next
// pass takes it out, whatever state the series is in, and leaves every other reason as it is.
func TestAnAddressLeavesWhatASeriesSaidBefore(t *testing.T) {
	const failed, held = "campaigns.sendToRecipient: email: permanent failure (status 400): no mailbox <Person@example.test>", "The sender news@shop.example.test is turned off. Turn it on to send this email."
	for _, places := range []bool{false, true} {
		undo := auth.SetPlacesDecide(places)
		st := newStepWorld(t)
		for id, c := range map[string][2]string{"off": {"paused", failed}, "gone": {"archived", failed}, "waits": {"paused", held}} {
			st.e.setRow("journey", storedJourneyRow(id, "self", c[0], map[string]any{"lastError": c[1], "retiredAt": "2028-05-01T00:00:00Z"}))
		}
		sweepAnswer(t, scheduled(), st.w)
		wrote := len(st.e.writes())
		says := failed
		if places {
			says = strings.Replace(failed, "Person@example.test", "[address]", 1)
		}
		for id, want := range map[string]string{"off": says, "gone": says, "waits": held} {
			if got := str(st.e.row("journey", id), "lastError"); got != want {
				t.Errorf("places %v: the series %s says %q, want %q", places, id, got, want)
			}
		}
		if sweepAnswer(t, scheduled(), st.w); len(st.e.writes()) != wrote {
			t.Errorf("places %v: the next pass writes again", places)
		}
		undo()
	}
}

// The catalogue offers the numbers to whoever sees newsletters, and what reads the people
// themselves to whoever may see them.
func TestTheCatalogueOffersThePeopleByTheirPermission(t *testing.T) {
	offers := map[string]discovery.Check{"the people of a list": withPeople(selectedAudience), "who is in a series": withPeople(selectedJourney),
		"how many people": numbers("people", "audience", "").Check, "how many runs": numbers("runs", "journey", "").Check}
	for _, c := range []struct {
		places          bool
		permission      string
		people, howMany bool
	}{{false, "see", true, true}, {true, "see", false, true}, {true, "people", true, true}, {true, "", false, false}} {
		undo := auth.SetPlacesDecide(c.places)
		w := newSaveWorld(t).w
		if w.capable = ticked(c.permission); c.permission == "" {
			w.capable = ticked()
		}
		engine, err := memql.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := engine.RegisterIntegration(w); err != nil {
			t.Fatal(err)
		}
		for what, check := range offers {
			r := discovery.Request{Engine: engine, Session: memql.DiscoverySession{Account: memql.PersonAccount{AccountID: "self", Primary: true}}}
			r.Target.Kind, r.Facts = "audience", Audience{ID: "a1", AccountID: "self"}
			if strings.Contains(what, "series") || strings.Contains(what, "runs") {
				r.Target.Kind, r.Facts = "journey", journeyRow{ID: "j1", AccountID: "self"}
			}
			want := c.people
			if strings.HasPrefix(what, "how many") {
				want = c.howMany
			}
			if got := check(aMember(), r); got != want {
				t.Errorf("places %v, with %q: %s is offered: %v", c.places, c.permission, what, got)
			}
		}
		undo()
	}
}

// Why a series fails is read by whoever sees it, and names nobody it wrote to.
func TestWhyASeriesFailsNamesNobody(t *testing.T) {
	for _, places := range []bool{false, true} {
		undo := auth.SetPlacesDecide(places)
		st := newStepWorld(t)
		st.w.maxAttempts = 1
		st.m.answer(mailAnswer{before: &email.SendError{StatusCode: 400, Permanent: true, NotAccepted: true, Detail: "no mailbox <Person@example.test>"}})
		st.stepped()
		row, series := st.runRow(), st.automation()
		if str(row, "status") != "failed" || !strings.Contains(str(row, "lastError"), "Person@example.test") {
			t.Errorf("places %v: the run is %v", places, row)
		}
		if says := str(series, "lastError"); says == "" || strings.Contains(says, "Person@example.test") == places {
			t.Errorf("places %v: the series says %q", places, says)
		}
		// Started again, it no longer says so.
		said := str(series, "lastError")
		again := newStepWorld(t)
		again.w.maxAttempts = 1
		again.m.answer(postRefused(400))
		again.stepped()
		again.e.change("journeyEnrollment", again.run, func(r map[string]any) { r["lastError"] = str(row, "lastError") })
		again.e.change("journey", "j1", func(r map[string]any) { r["lastError"] = said })
		if n := again.retry(); n != 1 || str(again.automation(), "lastError") != "" {
			t.Errorf("places %v: %d started again, and the series says %q", places, n, str(again.automation(), "lastError"))
		}
		undo()
	}
}

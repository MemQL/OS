package campaigns

// journey_closed_test.go -- what becomes of a series when the instance no longer has this app
// (auth.AppNow), and when it has it again.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/MemQL/OS/internal/licensetest"
)

func TestASeriesIsPausedWhenTheAppEnds(t *testing.T) {
	st := newDrainWorld(t)
	st.e.setRow("audience", audienceRow("a1", "self", nil))
	license := licensetest.Names(t)
	st.joined("early", "early@example.test", "subscribed", stepStart.Add(-time.Minute))
	if counts := st.passed(); counts != (sweepCounts{Active: 1}) {
		t.Errorf("the pass counted %+v", counts)
	}
	is := st.e.row("journey", "j1")
	if str(is, "status") != "paused" || str(is, "lastError") != journeyClosed || !templateTime(is["closedAt"]).Equal(stepStart) {
		t.Errorf("the series is %v", is)
	}
	// Whoever joined since the pass before is in it, and nobody is sent anything.
	if n, enrolled := st.m.postCount(), st.e.statements("mutation enrollJourneyRecipient"); n != 0 || len(enrolled) != 1 || str(enrolled[0].args, "recipientId") != "early" {
		t.Errorf("%d emails went out, and the new runs are %v", n, enrolled)
	}
	if run := st.runRow(); str(run, "status") != "active" {
		t.Errorf("a run that waits is %v", run)
	}
	// It stays paused when the app is there again.
	license.Change("campaigns")
	writes := len(st.e.writes())
	st.passed()
	if n := len(st.e.writes()); n != writes || st.m.postCount() != 0 {
		t.Errorf("the app is there again: %d writes, %d emails", n-writes, st.m.postCount())
	}

	// Somebody turns it on. Whoever joined meanwhile is not sent the series, whoever joins from
	// then on is, and those who were in it go on where they were.
	st.joined("meanwhile", "meanwhile@example.test", "subscribed", stepStart.Add(24*time.Hour))
	st.clock.to(stepStart.Add(48 * time.Hour))
	st.turned("activate")
	is = st.e.row("journey", "j1")
	if str(is, "status") != "active" || !templateTime(is["activatedAt"]).Equal(stepStart.Add(48*time.Hour)) || str(is, "lastError") != "" {
		t.Errorf("turned on again it is %v", is)
	}
	st.clock.to(stepStart.Add(49 * time.Hour))
	st.joined("later", "later@example.test", "subscribed", stepStart.Add(48*time.Hour+time.Minute))
	st.passed()
	enrolled := st.e.statements("mutation enrollJourneyRecipient")
	if len(enrolled) != 2 || str(enrolled[1].args, "recipientId") != "later" {
		t.Errorf("new in the series are %v", enrolled)
	}
	if n := st.m.postCount(); n != 3 {
		t.Errorf("%d emails went out, want one to each who was in it and one to who is new", n)
	}
	// Paused and turned on by a person it keeps its beginning, as before.
	began := st.e.row("journey", "j1")["activatedAt"]
	st.turned("pause")
	st.turned("activate")
	if is := st.e.row("journey", "j1")["activatedAt"]; is != began {
		t.Errorf("it began at %v, and now at %v", began, is)
	}
}

// turned has somebody who may send change j1's state, and is what they are answered.
func (st *stepWorld) turned(action string, more ...any) map[string]any {
	st.t.Helper()
	args := map[string]any{"journeyId": "j1", "action": action, "expectedRevision": str(st.e.row("journey", "j1"), "createdAt")}
	if len(more) == 1 {
		args["goesTo"] = more[0]
	}
	nodes, err := st.w.handleSetJourneyState(ownerCall(), args, 0)
	if err != nil {
		st.t.Fatal(err)
	}
	var answer map[string]any
	if err := json.Unmarshal(nodes[0].Payload, &answer); err != nil {
		st.t.Fatal(err)
	}
	return answer
}

// Turned on again, a wait goes on where it was: nobody is sent at once what became due meanwhile.
func TestTheWaitsOfASeriesMoveByThePause(t *testing.T) {
	st := newDrainWorld(t)
	st.e.setRow("audience", audienceRow("a1", "self", nil))
	day := func(n int) time.Time { return stepStart.Add(time.Duration(n) * 24 * time.Hour) }
	due := func() time.Time { return templateTime(st.runRow()["nextAt"]) }
	license := licensetest.Names(t, "campaigns")
	st.passed() // the first email, and then the wait of three days
	st.passed()
	if st.m.postCount() != 1 || !due().Equal(day(3)) {
		t.Fatalf("%d emails, the next is due at %v", st.m.postCount(), due())
	}
	for _, c := range []struct{ off, on, due int }{{1, 11, 13}, {12, 32, 33}} { // it ends twice in one wait
		st.clock.to(day(c.off))
		license.Change()
		st.passed()
		st.clock.to(day(c.on))
		license.Change("campaigns")
		st.turned("activate")
		// A pass that fails on the way leaves the rest for the next one, which moves nobody twice.
		st.e.failOnce("mutation setJourneyStatus", errors.New("the database does not answer"))
		if counts := st.passed(); counts.Failed != 1 {
			t.Errorf("the pass counted %+v", counts)
		}
		st.passed()
		st.passed()
		if st.m.postCount() != 1 || !due().Equal(day(c.due)) {
			t.Errorf("%d emails, the next is due at %v, want %v", st.m.postCount(), due(), day(c.due))
		}
		if is := st.e.row("journey", "j1"); is["closedAt"] != nil {
			t.Errorf("the waits are moved, and it is %v", is)
		}
	}
	st.clock.to(day(33))
	st.passed()
	if n := st.m.postCount(); n != 2 {
		t.Errorf("%d emails went out after the wait", n)
	}
}

// One that a person had paused before begins anew as well, if the app was off in between.
func TestASeriesThatWasPausedBeforeTheEndBeginsAnew(t *testing.T) {
	for _, ended := range []bool{true, false} {
		st := newDrainWorld(t)
		st.e.setRow("audience", audienceRow("a1", "self", nil))
		license := licensetest.Names(t, "campaigns")
		st.passed()
		st.turned("pause")
		if ended {
			license.Change()
		}
		for range 2 {
			st.passed()
		}
		writes := st.e.statements("mutation setJourneyStatus")
		if is := st.e.row("journey", "j1"); str(is, "status") != "paused" || (is["closedAt"] != nil) != ended || str(is, "lastError") != "" || ended && len(writes) != 2 {
			t.Errorf("ended %v: it is %v, after %d writes", ended, is, len(writes))
		}
		license.Change("campaigns")
		st.joined("meanwhile", "meanwhile@example.test", "subscribed", stepStart.Add(time.Hour))
		st.clock.to(stepStart.Add(2 * time.Hour))
		st.turned("activate")
		st.passed()
		if n := len(st.e.statements("mutation enrollJourneyRecipient")); (n == 0) != ended {
			t.Errorf("ended %v: %d who joined meanwhile are in it", ended, n)
		}
	}
}

// Before the first license had its chance nothing is paused, and sending goes on.
func TestASeriesGoesOnWhileNothingIsDecided(t *testing.T) {
	st := newDrainWorld(t)
	licensetest.Names(t).Undecided()
	st.passed()
	if is := st.e.row("journey", "j1"); str(is, "status") != "active" || st.m.postCount() != 1 {
		t.Errorf("%d emails went out, and the series is %v", st.m.postCount(), is)
	}
}

// The app can end in the middle of a pass: no further email goes out.
func TestAPassEndsWithTheApp(t *testing.T) {
	st := newDrainWorld(t)
	license := licensetest.Names(t, "campaigns")
	st.enroll("r2", "r2@example.test", "subscribed")
	st.enroll("r3", "r3@example.test", "subscribed")
	st.e.after("mutation advanceJourneyEnrollment", func(context.Context, string) { license.Change() })
	st.passed()
	if n := st.m.postCount(); n != 1 {
		t.Errorf("%d emails went out", n)
	}
	if is := st.e.row("journey", "j1"); str(is, "status") != "active" {
		t.Errorf("the next pass pauses it, not this one: %v", is)
	}
}

// What a person has archived is ended all the same.
func TestAnArchivedSeriesIsRetiredWithoutTheApp(t *testing.T) {
	st := newDrainWorld(t)
	licensetest.Names(t)
	st.setStatus("archived")
	st.passed()
	if run := st.runRow(); str(run, "status") != "exited" {
		t.Errorf("its run is %v", run)
	}
}

// A newsletter that was on its way is paused as well. Turned on again, it goes to those who
// have not had it.
func TestANewsletterIsPausedWhenTheAppEnds(t *testing.T) {
	st := newDrainWorld(t)
	st.e.change("journey", "j1", func(row map[string]any) {
		row["trigger"] = map[string]any{"kind": newsletterKind, "audienceId": "a1"}
	})
	license := licensetest.Names(t)
	st.passed()
	if is := st.e.row("journey", "j1"); str(is, "status") != "paused" || str(is, "lastError") != journeyClosed {
		t.Errorf("it is %v", is)
	}
	license.Change("campaigns")
	st.enroll("r2", "r2@example.test", "subscribed")
	// The answer says first how many it still goes to, and nothing changes.
	for _, said := range [][]any{nil, {"1"}} {
		answer := st.turned("activate", said...)
		if is := st.e.row("journey", "j1"); answer["saved"] != false || answer["goesTo"] != "2" || str(answer, "status") != "paused" || str(is, "status") != "paused" {
			t.Errorf("told %v it answers %v, and it is %v", said, answer, is)
		}
	}
	if answer := st.turned("activate", "2"); answer["saved"] != true {
		t.Errorf("it answers %v", answer)
	}
	if is := st.e.row("journey", "j1"); str(is, "status") != "active" || !templateTime(is["activatedAt"]).Equal(drainActivated) || is["closedAt"] != nil {
		t.Errorf("turned on again it is %v", is)
	}
	// Paused by a person it goes on without that, as before.
	st.turned("pause")
	if answer := st.turned("activate"); answer["saved"] != true {
		t.Errorf("paused by a person and turned on, it answers %v", answer)
	}
}

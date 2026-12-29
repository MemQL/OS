package campaigns

// journey_switch_test.go -- turning a series on, automation or newsletter, while
// somebody who may write and set up, but not send, saves what it sends, to whom
// or from whom. On the send world (send_fakes_test.go), whose gate waits as the
// instance's does.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/email"
)

// The writes of somebody who saves a template, a list or a sender, which the send
// world keeps too for these tests.
func init() {
	for name, concept := range map[string]string{
		"updateTemplate": "template", "archiveAudience": "audience", "updateSenderIdentity": "senderIdentity", "setSenderIdentityStatus": "senderIdentity",
	} {
		write := sendWrites["updateJourney"]
		write.concept, write.id = concept, concept+"Id"
		sendWrites[name] = write
	}
}

// stampArchive marks a list archived, as archiveAudience's own stamp does.
func stampArchive(e *sendEngine) {
	e.after("mutation archiveAudience", func(_ context.Context, statement string) {
		_, _, args := parseRenderedCall(statement)
		e.change("audience", str(args, "audienceId"), func(row map[string]any) { row["status"] = "archived" })
	})
}

// quietSaver is another node's worker, for somebody who may do everything but send.
func quietSaver(w *Worker) *Worker {
	w.capable = func(_ context.Context, _, _, resource string) bool { return resource != sendPart }
	return w
}

// switchedSave is a save that keeps the series from being turned on: the lock it
// takes, its write, and the refusal it gets from a series that is on.
type switchedSave struct {
	key, write string
	running    forbidden
	save       func(*Worker) ([]memorynodes.MemoryNode, error)
}

func switchedSaves(list string) map[string]switchedSave {
	return map[string]switchedSave{
		"a template": {"campaign-template:t1", "mutation updateTemplate", errTemplateRunning, func(w *Worker) ([]memorynodes.MemoryNode, error) {
			return w.handleSaveTemplate(ownerCall(), saveTemplateArgs(nil, revised(templateStored.Format(time.RFC3339Nano), "archive")), 0)
		}},
		"a list": {"campaign-audience:" + list, "mutation archiveAudience", errAudienceRunning, func(w *Worker) ([]memorynodes.MemoryNode, error) {
			return w.handleSaveAudience(ownerCall(), map[string]any{"audienceId": list, "accountId": "self", "name": "Letters", "description": "", "status": "archived"}, 0)
		}},
		"a sender": {"campaign-sender:snd1", "mutation setSenderIdentityStatus", errSenderRunning, func(w *Worker) ([]memorynodes.MemoryNode, error) {
			return w.handleSaveSender(ownerCall(), map[string]any{"senderIdentityId": "snd1", "accountId": "self", "address": "news@shop.example.test", "fromName": "Shop News", "status": "disabled"}, 0)
		}},
	}
}

// seriesSwitch turns one kind of series on: its id, and the call.
type seriesSwitch struct {
	id   string
	turn func() error
}

func seriesSwitches(sg *sendingWorld) map[string]func() seriesSwitch {
	return map[string]func() seriesSwitch{
		"an automation": func() seriesSwitch {
			sg.e.setRow("journey", storedJourneyRow("j1", "self", "paused", map[string]any{"steps": []any{sendStep("hello", "t1", "snd1")}}))
			revision := str(sg.e.row("journey", "j1"), "createdAt")
			return seriesSwitch{"j1", func() error {
				_, err := sg.w.handleSetJourneyState(ownerCall(), map[string]any{"journeyId": "j1", "action": "activate", "expectedRevision": revision}, 0)
				return err
			}}
		},
		"a newsletter": func() seriesSwitch {
			confirm := str(sg.ask(""), "confirm")
			return seriesSwitch{newsletterJourneyID("self", "t1"), func() error {
				got, err := sg.asked(map[string]any{"confirm": confirm})
				if err == nil && got["status"] != "active" {
					err = errors.New(str(got, "message"))
				}
				return err
			}}
		},
	}
}

// waitsFor reports whether somebody asks g for key while it is held, before done
// is closed.
func waitsFor(g *fakeGate, key string, asked int, done <-chan struct{}) bool {
	for {
		n := 0
		for _, event := range g.events() {
			if strings.HasPrefix(event, "ask ") && slices.Contains(strings.Fields(event), key) {
				n++
			}
		}
		if n > asked {
			return true
		}
		select {
		case <-done:
			return false
		case <-time.After(time.Millisecond):
		}
	}
}

// Nobody who may not send changes what a series sends, to whom or from whom while
// it is turned on. A save that is on its way is waited for, and the series is
// judged by what it left; a save that comes later waits, and is refused.
func TestASeriesIsSwitchedOnOverWhatWasChecked(t *testing.T) {
	discoverytest.BothWays(t, testASeriesIsSwitchedOnOverWhatWasChecked)
}

func testASeriesIsSwitchedOnOverWhatWasChecked(t *testing.T) {
	for kind := range seriesSwitches(nil) {
		for what, change := range switchedSaves("letters") {
			t.Run(kind+", "+what+" on its way", func(t *testing.T) {
				sg := newSendingWorld(t)
				stampArchive(sg.e)
				series, saver := seriesSwitches(sg)[kind](), quietSaver(sg.second())
				entered, release := sg.e.block(change.write)
				defer release()
				saved, turned := make(chan error, 1), make(chan struct{})
				go func() { _, err := change.save(saver); saved <- err }()
				select {
				case <-entered:
				case err := <-saved:
					t.Fatalf("the save ended before its write: %v", err)
				}
				var err error
				go func() { defer close(turned); err = series.turn() }()
				if !waitsFor(sg.g, change.key, 1, turned) {
					t.Errorf("the switch did not wait for the save: %v", err)
				}
				release()
				if err := <-saved; err != nil {
					t.Fatalf("the save: %v", err)
				}
				<-turned
				if status := sg.e.row("journey", series.id)["status"]; err == nil || status == "active" {
					t.Errorf("turned on over what the save left: %v, %v", status, err)
				}
				if held := sg.g.held(); len(held) != 0 {
					t.Errorf("still held: %v", held)
				}
			})
			t.Run(kind+", "+what+" that comes later", func(t *testing.T) {
				sg := newSendingWorld(t)
				stampArchive(sg.e)
				series, saver := seriesSwitches(sg)[kind](), quietSaver(sg.second())
				entered, release := sg.e.block("mutation setJourneyStatus")
				defer release()
				turned, saved := make(chan error, 1), make(chan struct{})
				go func() { turned <- series.turn() }()
				select {
				case <-entered:
				case err := <-turned:
					t.Fatalf("the switch ended before its write: %v", err)
				}
				asked := 0
				if slices.Contains(sg.g.held(), change.key) {
					asked = 1
				}
				var err error
				go func() { defer close(saved); _, err = change.save(saver) }()
				if asked == 0 || !waitsFor(sg.g, change.key, asked, saved) {
					<-saved
					t.Errorf("the save did not wait for the switch: %v", err)
				}
				release()
				if err := <-turned; err != nil {
					t.Fatalf("the switch: %v", err)
				}
				<-saved
				if !errors.Is(err, alsoSends(change.running)) || len(sg.e.statements(change.write)) != 0 {
					t.Errorf("a series that is on let it change: %v", err)
				}
			})
		}
	}
}

// What changes while a newsletter's people are prepared is no longer what was
// confirmed, whoever changed it.
func TestANewsletterThatChangedWhileItWasPreparedDoesNotStart(t *testing.T) {
	for what, change := range map[string]struct {
		change func(*sendEngine)
		want   string
	}{
		"the email": {func(e *sendEngine) {
			e.editTemplate("t1", templateStored.Add(time.Hour), func(row map[string]any) { row["subject"] = "Other" })
		}, newsletterVoid},
		"an email put away": {func(e *sendEngine) {
			e.change("template", "t1", func(row map[string]any) { row["status"] = "archived" })
		}, newsletterVoid},
		"the list": {func(e *sendEngine) {
			e.change("audience", "letters", func(row map[string]any) { row["status"] = "archived" })
		}, fmt.Sprintf(newsletterArchived, "Letters")},
		"the sender": {func(e *sendEngine) {
			e.change("senderIdentity", "snd1", func(row map[string]any) { row["fromName"] = "Other" })
		}, newsletterVoid},
	} {
		t.Run(what, func(t *testing.T) {
			sg := newSendingWorld(t)
			confirm := str(sg.ask(""), "confirm")
			var once sync.Once
			sg.e.after("mutation enrollJourneyRecipient", func(context.Context, string) { once.Do(func() { change.change(sg.e) }) })
			got := sg.ask(confirm)
			if got["reason"] != "refused" || got["message"] != change.want {
				t.Errorf("answered %v, want %q", got, change.want)
			}
			if status := sg.e.row("journey", newsletterJourneyID("self", "t1"))["status"]; status != "draft" {
				t.Errorf("the newsletter is %v", status)
			}
		})
	}
}

// The locks of a switch are taken in one order, each once: the series, its
// templates, its list, its senders. Pausing takes the series' alone, as a pause
// must not wait for a save.
func TestTheLocksOfASwitch(t *testing.T) {
	sg := newSendingWorld(t)
	sg.e.setRow("template", sendTemplateRow("a-letter", "self"))
	sg.e.setRow("senderIdentity", sendSenderRow("desk", "self", "desk@shop.example.test", "Shop", "active"))
	sg.e.setRow("journey", storedJourneyRow("j1", "self", "paused", map[string]any{"steps": []any{
		sendStep("one", "t1", "snd1"), waitStep(map[string]any{"days": 1}), sendStep("two", "a-letter", "desk"), sendStep("three", "t1", "snd1"),
	}}))
	for _, action := range []string{"activate", "pause", "archive"} {
		before := len(sg.g.events())
		if _, err := sg.w.handleSetJourneyState(ownerCall(), map[string]any{"journeyId": "j1", "action": action, "expectedRevision": str(sg.e.row("journey", "j1"), "createdAt")}, 0); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		want := "campaign-journey:journey:j1"
		if action == "activate" {
			want += " campaign-template:a-letter campaign-template:t1 campaign-audience:letters campaign-sender:desk campaign-sender:snd1"
		}
		if got := sg.g.events()[before:]; !slices.Equal(got, []string{"ask " + want, "take " + want, "release " + want}) {
			t.Errorf("%s: the gate saw %q, want %q", action, got, want)
		}
	}
	// A newsletter's own are held around its last check and its switch alone: its
	// people are prepared without them.
	sg = newSendingWorld(t)
	sg.started()
	own := []string{"campaign-audience:letters", "campaign-sender:snd1", "campaign-template:t1"}
	for _, s := range sg.e.writes() {
		held := slices.DeleteFunc(s.held, func(key string) bool { return key == journeyLock(newsletterJourneyID("self", "t1")) })
		if s.name == "setJourneyStatus" && !slices.Equal(held, own) || s.name != "setJourneyStatus" && len(held) != 0 {
			t.Errorf("%s was written under %v", s.name, held)
		}
	}
}

// A series that changed while its switch waited for the locks is not turned on:
// they are not the locks of what it sends now.
func TestASeriesThatChangedWhileItWaitedIsNotTurnedOn(t *testing.T) {
	sg := newSendingWorld(t)
	sg.e.setRow("template", sendTemplateRow("t2", "self"))
	series := seriesSwitches(sg)["an automation"]()
	hold := sg.w.hold
	sg.w.hold = func(ctx context.Context, keys ...string) (gateHold, error) {
		sg.setSteps(sendStep("hello", "t2", "snd1"))
		return hold(ctx, keys...)
	}
	if err := series.turn(); !errors.Is(err, errJourneyChanged) {
		t.Errorf("answered %v, want %q", err, errJourneyChanged)
	}
	if status := sg.e.row("journey", "j1")["status"]; status != "paused" {
		t.Errorf("it is %v", status)
	}
}

// A sender that a series that is on sends from is changed, and turned off or on,
// only by somebody who may send.
func TestASenderThatARunningSeriesUsesIsItsSendersToChange(t *testing.T) {
	discoverytest.BothWays(t, testASenderThatARunningSeriesUsesIsItsSendersToChange)
}

func testASenderThatARunningSeriesUsesIsItsSendersToChange(t *testing.T) {
	with := func(key, value string) map[string]any {
		return saveSenderArgs(func(a map[string]any) { a[key] = value })
	}
	changes := map[string]struct {
		status string
		args   map[string]any
		asks   bool
	}{
		"its address":   {"active", with("address", "other@example.test"), true},
		"its name":      {"active", with("fromName", "Other"), true},
		"its reply-to":  {"active", with("replyTo", "desk@example.test"), true},
		"turned off":    {"active", with("status", "disabled"), true},
		"turned on":     {"disabled", with("status", "active"), true},
		"the same save": {"active", with("status", "active"), false},
	}
	for _, tc := range []struct {
		name    string
		series  map[string]any
		sending bool
		refused bool
	}{
		{"a running series", storedJourneyRow("j1", "self", "active", nil), false, true},
		{"a running series, and they may send", storedJourneyRow("j1", "self", "active", nil), true, false},
		{"a paused series", storedJourneyRow("j1", "self", "paused", nil), false, false},
		{"a series of another organization", storedJourneyRow("j1", "client-b", "active", nil), false, false},
		{"a running series from another sender", storedJourneyRow("j1", "self", "active", map[string]any{"steps": []any{sendStep("hello", "welcome", "other")}}), false, false},
	} {
		for name, change := range changes {
			t.Run(tc.name+", "+name, func(t *testing.T) {
				sw := newSaveWorld(t)
				sw.engine.setRow(senderRow("news", "self", "news@example.test", "Example News", change.status))
				sw.engine.setRow(tc.series)
				sw.capable = func(_, _, resource string) bool { return tc.sending || resource != sendPart }
				got, err := sw.saveSender(change.args)
				if tc.refused && change.asks {
					if !errors.Is(err, alsoSends(errSenderRunning)) || !errors.Is(err, memql.ErrCapabilityNotHeld) || len(sw.engine.writes()) != 0 {
						t.Errorf("answered %v after %d writes, want %q", err, len(sw.engine.writes()), alsoSends(errSenderRunning))
					}
					return
				}
				if err != nil || got.Saved != change.asks {
					t.Errorf("answered %+v, %v", got, err)
				}
			})
		}
	}
}

// lentGate is a gate that lends the transaction of a hold to the holds taken within
// it, as memql.GateHold does. What is taken within one is kept until that one ends.
type lentGate struct {
	*fakeGate
	mu     sync.Mutex
	lent   int
	beside []string // what was taken in a transaction of its own while another was held
	open   int
}

type lentHold struct {
	gateHold
	gate   *lentGate
	within []gateHold
}

type lentKey struct{}

func (h *lentHold) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, lentKey{}, h)
}

// keptHold is one that was taken within another.
type keptHold struct{ gateHold }

func (keptHold) Release() {}

func (h *lentHold) Release() {
	for _, kept := range h.within {
		kept.Release()
	}
	h.within = nil
	h.gateHold.Release()
	h.gate.mu.Lock()
	defer h.gate.mu.Unlock()
	h.gate.open--
}

func (g *lentGate) hold(ctx context.Context, keys ...string) (gateHold, error) {
	taken, err := g.fakeGate.hold(ctx, keys...)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if outer, ok := ctx.Value(lentKey{}).(*lentHold); ok {
		g.lent++
		outer.within = append(outer.within, taken)
		return keptHold{taken}, nil
	}
	if g.open > 0 {
		g.beside = append(g.beside, strings.Join(keys, " "))
	}
	g.open++
	return &lentHold{gateHold: taken, gate: g}, nil
}

// The locks of a switch meet those of a pass of the drain, a move, a sign-up, the
// start of a newsletter and the saves, and nobody waits for somebody who waits for
// them. The newsletter takes its second locks in the transaction that it has.
func TestASwitchNeverWaitsInACircle(t *testing.T) {
	if testing.Short() {
		t.Skip("200 rounds")
	}
	mw := newMoveWorld(t)
	mw.g.wait = time.Minute // a circle would end here, and be seen
	node := func() *Worker {
		w := sendWorker(t, mw.e, mw.g, mw.m)
		w.now = mw.clock.read
		return w
	}
	workers := []*Worker{node(), node(), node(), node(), node(), node(), node(), node()}
	lender := &lentGate{fakeGate: mw.g}
	workers[7].hold, workers[7].newsletterPace = lender.hold, newHourlyLimiter(3600, mw.clock.read)
	for _, row := range []map[string]any{secretRowOf("endpoint", email.EndpointSecret, "...test"), secretRowOf("key", email.AccessKeySecret, "...k3y9"), secretRowOf("links", linkKeySecret, "...a1b2")} {
		mw.e.setRow("globalSecret", row)
	}
	mw.e.setRow("audience", audienceRow("letters", "self", nil))
	reader := sendRecipientRow("reader", "self", "reader@example.test", "subscribed")
	reader["joinedAt"], reader["confirmedAt"] = stepJoined.Format(time.RFC3339Nano), stepJoined.Add(time.Hour).Format(time.RFC3339Nano)
	mw.e.setRow("recipient", reader)
	// Somebody may save the email or the sender between the look and the start. Then
	// it is looked at again.
	newsletter := func() error {
		args := map[string]any{"templateId": "t1", "audienceId": "letters", "senderIdentityId": "snd1"}
		for range 20 {
			delete(args, "confirm")
			nodes, err := workers[7].handleSendNewsletter(ownerCall(), args, 0)
			if err != nil {
				return err
			}
			looked := commandAnswer(t, nodes)
			if args["confirm"] = looked["confirm"]; looked["reason"] == "refused" {
				return fmt.Errorf("the look: %v", looked)
			}
			if nodes, err = workers[7].handleSendNewsletter(ownerCall(), args, 0); err != nil {
				return err
			}
			if started := commandAnswer(t, nodes); started["status"] == "active" {
				return nil
			} else if started["message"] != newsletterVoid {
				return fmt.Errorf("the start: %v", started)
			}
		}
		return errors.New("the newsletter never started")
	}
	forget := func() { // one email is a newsletter once
		mw.e.mu.Lock()
		defer mw.e.mu.Unlock()
		id := newsletterJourneyID("self", "t1")
		delete(mw.e.rows["journey"], id)
		maps.DeleteFunc(mw.e.rows["journeyEnrollment"], func(_ string, run map[string]any) bool { return bare(str(run, "journeyId")) == id })
	}
	instance, err := asInstance(scheduled(), "journeys")
	if err != nil {
		t.Fatal(err)
	}
	for round := range 200 {
		state := func(action string) error {
			_, err := workers[0].handleSetJourneyState(ownerCall(), map[string]any{"journeyId": "welcome", "action": action, "expectedRevision": str(mw.e.row("journey", "welcome"), "createdAt")}, 0)
			return err
		}
		calls := []func() error{
			func() error { return errors.Join(state("pause"), state("activate")) },
			func() error { _, err := workers[1].drainJourneys(instance); return err },
			func() error {
				_, err := workers[2].handleMovePerson(ownerCall(), map[string]any{"siteId": "s1", "person": partwayRecord(fmt.Sprintf("moved-%d@example.test", round))}, 0)
				return err
			},
			func() error {
				ctx, args := storefrontPost(fmt.Sprintf("joined-%d@example.test", round))
				_, err := workers[3].handleSubscribe(ctx, args, 0)
				return err
			},
			func() error {
				_, err := workers[4].handleSaveSender(ownerCall(), map[string]any{"senderIdentityId": "snd1", "accountId": "self", "address": "news@shop.example.test", "fromName": fmt.Sprintf("News %d", round)}, 0)
				return err
			},
			func() error {
				_, err := workers[5].handleSaveTemplate(ownerCall(), saveTemplateArgs(readyContent(), func(a map[string]any) {
					a["name"] = fmt.Sprintf("News %d", round)
				}, revised(str(mw.e.row("template", "t1"), "createdAt"), "publish")), 0)
				if errors.Is(err, errUnsavedTemplate) {
					return nil // it held its lock, which is what counts here
				}
				return err
			},
			func() error {
				_, err := workers[6].handleSaveAudience(ownerCall(), map[string]any{"audienceId": "a1", "accountId": "self", "name": "Letters", "description": "", "status": "active"}, 0)
				return err
			},
			newsletter,
		}
		var together sync.WaitGroup
		for i, call := range calls {
			together.Go(func() {
				if err := call(); err != nil {
					t.Errorf("round %d, call %d: %v", round, i, err)
				}
			})
		}
		together.Wait()
		if t.Failed() {
			break
		}
		forget()
	}
	if lender.lent == 0 || len(lender.beside) != 0 {
		t.Errorf("the newsletter took locks %d times in the transaction it had, and beside it %q", lender.lent, lender.beside)
	}
	for _, event := range mw.g.events() {
		if strings.HasPrefix(event, "busy ") {
			t.Errorf("the gate gave up: %s", event)
		}
	}
	if held := mw.g.held(); len(held) != 0 {
		t.Errorf("still held: %v", held)
	}
}

// The catalogue offers the change of a sender to whoever the save lets.
func TestTheCatalogueOffersNoChangeOfASenderThatARunningSeriesUses(t *testing.T) {
	for _, tc := range []struct {
		status  string // the series'
		sends   bool   // the person may send too
		offered bool
	}{{"active", false, false}, {"active", true, true}, {"paused", false, true}} {
		sw := newSaveWorld(t)
		sw.journeyResourcesIn("self")
		sw.engine.setRow(storedJourneyRow("j1", "self", tc.status, nil))
		sw.capable = func(_, _, resource string) bool { return tc.sends || resource != sendPart }
		engine, err := memql.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := engine.RegisterIntegration(sw.w); err != nil {
			t.Fatal(err)
		}
		request := discovery.Request{Engine: engine,
			Session: memql.DiscoverySession{Account: memql.PersonAccount{AccountID: "self"}},
			Target:  discovery.Target{ID: "news", Kind: "sender"}}
		request.Facts = inspectCampaign(ownerCall(), request)
		if got := senderSave(true).Check(ownerCall(), request); got != tc.offered {
			t.Errorf("a series that is %s, sends %v: the edit is offered %v", tc.status, tc.sends, got)
		}
		if !senderSave(false).Check(ownerCall(), request) {
			t.Errorf("a series that is %s, sends %v: a new sender is not offered", tc.status, tc.sends)
		}
	}
}

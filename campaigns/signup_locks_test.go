package campaigns

// signup_locks_test.go -- what a sign-up decides before its locks, and what it
// decides again under them, when sign-ups run side by side.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The keys every sign-up on s1 takes, sorted as fakeGate.held answers them.
var signupKeys = []string{"campaign-newsletter:audience:aud-1", "campaign-newsletter:site:s1"}

func TestASlowMailboxReadDoesNotBlockASecondSignupOnTheSameStorefront(t *testing.T) {
	g := &fakeGate{}
	e := newSignupEngine(g)
	entered, release := e.block("query recipientInAudienceByDigest")
	defer release()
	slow := make(chan error, 1)
	go func() {
		ctx, args := storefrontPost("slow@example.test")
		_, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
		slow <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first sign-up never read its mailbox")
	}
	if held := g.held(); len(held) != 0 {
		t.Fatalf("while the first sign-up reads its mailbox, the gate holds %v, want nothing", held)
	}
	ctx, args := storefrontPost("quick@example.test")
	if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
		t.Fatalf("the second sign-up, while the first reads: %v", err)
	}
	if e.signupRow("quick@example.test") == nil {
		t.Fatal("the second sign-up wrote no sign-up")
	}
	release()
	if err := <-slow; err != nil {
		t.Fatalf("the first sign-up: %v", err)
	}
	if e.signupRow("slow@example.test") == nil {
		t.Fatal("the first sign-up wrote no sign-up")
	}
}

func TestConcurrentSignupsAtTheCapAddOnlyUpToTheCap(t *testing.T) {
	g := &fakeGate{}
	e := newSignupEngine(g)
	e.member("r-0", "first@example.test", "subscribed")
	// The three count the audience before their locks on the same roster of
	// one, and all three find room for one more.
	e.after("query audienceRosterSize", signupMeeting(3))
	var calls []signupCall
	for _, address := range []string{"a@example.test", "b@example.test", "c@example.test"} {
		w := signupWorker(e, g)
		w.maxAudience = 2
		ctx, args := storefrontPost(address)
		calls = append(calls, signupCall{w, ctx, args})
	}
	errs := signupsTogether(calls...)
	taken := 0
	for _, err := range errs {
		if err == nil {
			taken++
			continue
		}
		refusedAs(t, err, "this newsletter cannot accept more subscribers right now")
	}
	if adds := e.statements("mutation addRecipient"); taken != 1 || len(adds) != 1 {
		t.Fatalf("%d sign-ups were taken and %d people added, want one of each: %v", taken, len(adds), errs)
	}
	if len(e.roster()) != 2 {
		t.Errorf("the audience holds %d people, want its ceiling, 2", len(e.roster()))
	}
	if grants := e.statements("mutation recordConsentGrant"); len(grants) != 1 {
		t.Errorf("%d grants were written, want only the one of the sign-up taken", len(grants))
	}
}

func TestTwoConcurrentSignupsForTheSameNewAddressMakeOneMember(t *testing.T) {
	g := &fakeGate{}
	e := newSignupEngine(g)
	// Both read the mailbox before their locks, and both find it new.
	e.after("query recipientInAudienceByDigest", signupMeeting(2))
	first, firstArgs := storefrontPost("twice@example.test")
	second, secondArgs := storefrontPost("Twice@Example.test")
	for i, err := range signupsTogether(signupCall{signupWorker(e, g), first, firstArgs}, signupCall{signupWorker(e, g), second, secondArgs}) {
		if err != nil {
			t.Fatalf("sign-up %d: %v", i+1, err)
		}
	}
	if adds := e.statements("mutation addRecipient"); len(adds) != 1 || len(e.roster()) != 1 {
		t.Errorf("%d people were added and the audience holds %d, want one", len(adds), len(e.roster()))
	}
	if signups := e.statements("mutation recordNewsletterSignup"); len(signups) != 1 {
		t.Errorf("%d sign-ups were written, want one", len(signups))
	}
	if grants := e.statements("mutation recordConsentGrant"); len(grants) != 1 {
		t.Errorf("%d grants were written, want one", len(grants))
	}
}

func TestTwoStorefrontsOnOneAudienceTakeOneMemberForOneAddress(t *testing.T) {
	g := &fakeGate{}
	e := newSignupEngine(g)
	e.sites["s2"] = newsletterSiteRow(map[string]any{
		"id": "v1:deployables:site:s2", "hostname": "s2.example.test", "binding": map[string]any{"storeId": "store-2"}, "shopperForms": true,
	})
	e.bindings["s2"] = newsletterBindingRow(map[string]any{
		"id": "v1:campaigns:newsletterBinding:" + newsletterID("s2"), "siteId": "v1:deployables:site:s2", "storeId": "v1:deployables:store:store-2",
	})
	e.after("query recipientInAudienceByDigest", signupMeeting(2))
	one, oneArgs := storefrontPost("both@example.test")
	other, otherArgs := storefrontPost("both@example.test")
	otherArgs["siteId"], otherArgs["storeId"] = "v1:deployables:site:s2", "store-2"
	for i, err := range signupsTogether(signupCall{signupWorker(e, g), one, oneArgs}, signupCall{signupWorker(e, g), other, otherArgs}) {
		if err != nil {
			t.Fatalf("sign-up %d: %v", i+1, err)
		}
	}
	if adds := e.statements("mutation addRecipient"); len(adds) != 1 || len(e.roster()) != 1 {
		t.Errorf("%d people were added and the audience holds %d, want one", len(adds), len(e.roster()))
	}
	signups := e.statements("mutation recordNewsletterSignup")
	if len(signups) != 1 {
		t.Fatalf("%d sign-ups were written, want one", len(signups))
	}
	// The one that wrote held the lock of the site it came through and the
	// audience's, which the two share.
	site := "campaign-newsletter:site:" + str(signups[0].args, "siteId")
	for _, s := range e.writes() {
		if !slices.Contains(s.held, "campaign-newsletter:audience:aud-1") || !slices.Contains(s.held, site) {
			t.Errorf("%s ran while the gate held %v, want the audience's lock and %s", s.name, s.held, site)
		}
	}
}

func TestAMailboxAddedAfterTheReadIsAdoptedNotAddedAgain(t *testing.T) {
	g := &fakeGate{}
	e := newSignupEngine(g)
	// Someone else adds the address just after the sign-up's first read of
	// it: the sign-up finds the row under its locks.
	var once sync.Once
	e.after("query recipientInAudienceByDigest", func(context.Context, string) {
		once.Do(func() { e.member("r-meanwhile", "late@example.test", "subscribed") })
	})
	ctx, args := storefrontPost("late@example.test")
	if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
		t.Fatalf("the sign-up: %v", err)
	}
	if adds := e.statements("mutation addRecipient"); len(adds) != 0 {
		t.Fatalf("the sign-up added the person again: %v", adds[0].args)
	}
	row := e.signupRow("late@example.test")
	if row == nil || row["recipientId"] != "r-meanwhile" {
		t.Fatalf("the sign-up is %v, want it to name r-meanwhile", row)
	}
	if e.consentRow("late@example.test") == nil {
		t.Error("the sign-up wrote no grant for the person it adopted")
	}
}

func TestAMailboxThatOptedOutMeanwhileIsNotWelcomed(t *testing.T) {
	g := &fakeGate{}
	e := newSignupEngine(g)
	var once sync.Once
	e.after("query recipientInAudienceByDigest", func(context.Context, string) {
		once.Do(func() { e.member("r-meanwhile", "left@example.test", "unsubscribed") })
	})
	ctx, args := storefrontPost("left@example.test")
	nodes, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
	if err != nil {
		t.Fatalf("the sign-up: %v", err)
	}
	signupAnswer(t, nodes)
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("the sign-up wrote %s for a person who opted out meanwhile", writes[0].name)
	}
}

func TestAGatePastItsWaitGivesThePersonTheSentence(t *testing.T) {
	g := &fakeGate{wait: 50 * time.Millisecond}
	e := newSignupEngine(g)
	other, err := g.hold(context.Background(), "campaign-newsletter:site:s1")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	ctx, args := storefrontPost("waiting@example.test")
	_, err = signupWorker(e, g).handleSubscribe(ctx, args, 0)
	refusedAs(t, err, "Too many signups at once. Try again in a moment.")
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("the sign-up wrote %s, want nothing", writes[0].name)
	}
	if held := g.held(); !slices.Equal(held, []string{"campaign-newsletter:site:s1"}) {
		t.Errorf("after the sign-up gave up, the gate holds %v, want only the other holder's key", held)
	}
}

func TestNothingSlowRunsWhileASignupHoldsItsLocks(t *testing.T) {
	// Under the keys, single-row reads, the two reads that decide a new
	// mailbox, and the writes. The fixture's audience is far under the
	// engine's count window, so its size is the count alone and no roster
	// page (audienceRosterForSend) is read.
	allowed := []string{
		"query siteById", "query newsletterForSite", "query newsletterSignupById", "query suppressionByDigest",
		"query suppressionForOrganization", "query recipientInAudienceByDigest", "query audienceRosterSize",
		"query audienceById", "query newsletterConsentById", "query clientAccountById",
		"mutation recordConsentGrant", "mutation addRecipient", "mutation recordNewsletterSignup",
	}
	locked := func(e *signupEngine) []string {
		var out []string
		for _, s := range e.statements("") {
			if slices.Equal(s.held, signupKeys) {
				out = append(out, s.kind+" "+s.name)
			}
		}
		return out
	}
	t.Run("a new mailbox", func(t *testing.T) {
		g := &fakeGate{}
		e := newSignupEngine(g)
		ctx, args := storefrontPost("new@example.test")
		if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
			t.Fatalf("the sign-up: %v", err)
		}
		ran := locked(e)
		for _, s := range ran {
			if !slices.Contains(allowed, s) {
				t.Errorf("%s ran under the sign-up's locks", s)
			}
		}
		for _, s := range []string{"query recipientInAudienceByDigest", "query audienceRosterSize", "mutation recordNewsletterSignup"} {
			if !slices.Contains(ran, s) {
				t.Errorf("%s did not run under the locks: %v", s, ran)
			}
		}
	})
	t.Run("a member", func(t *testing.T) {
		g := &fakeGate{}
		e := newSignupEngine(g)
		e.member("r-1", "member@example.test", "subscribed")
		ctx, args := storefrontPost("member@example.test")
		if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
			t.Fatalf("the sign-up: %v", err)
		}
		for _, s := range locked(e) {
			if !slices.Contains(allowed, s) || s == "query recipientInAudienceByDigest" || s == "query audienceRosterSize" {
				t.Errorf("%s ran under the locks of a member's sign-up", s)
			}
		}
	})
}

// A request that is over by the time its locks would be taken, the person gone
// or its deadline past, takes none, and is answered with its own end. A
// sign-up and a renewal take theirs alike (holdSignupLocks), each right after
// its last read before them.
func TestARequestAlreadyOverTakesNoLock(t *testing.T) {
	const address = "over@example.test"
	for _, tc := range []struct {
		name    string
		renewal bool   // a post that starts an expired membership again
		last    string // the last read before the locks
		want    error  // how the request ends
	}{
		{"a sign-up whose person left", false, "query audienceById", context.Canceled},
		{"a renewal past its deadline", true, "query recipientJourneyEnrollments", context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			if tc.renewal {
				expiredSignupOf(e, address)
			}
			request, args := storefrontPost(address)
			ctx, end := context.WithCancel(request)
			if tc.want == context.DeadlineExceeded {
				ctx, end = context.WithTimeout(request, 500*time.Millisecond)
			}
			defer end()
			// The request ends once the last read before the locks is
			// answered, and was alive while it was asked.
			var once sync.Once
			alive := false
			e.after(tc.last, func(read context.Context, _ string) {
				once.Do(func() {
					alive = read.Err() == nil
					if tc.want == context.Canceled {
						end()
					}
					<-read.Done()
				})
			})
			_, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
			if !alive {
				t.Fatalf("the request was over before %s, want it over only after", tc.last)
			}
			if !errors.Is(err, tc.want) {
				t.Errorf("the post answered %v, want %v", err, tc.want)
			}
			if events := g.events(); len(events) != 0 {
				t.Errorf("the gate was asked %v, want no lock", events)
			}
			if writes := e.writes(); len(writes) != 0 {
				t.Errorf("the post wrote %s, want nothing", writes[0].name)
			}
		})
	}
}

// A mailbox that fills the digest lookup cannot be ruled out of an opt-out.
// Met at the post's first look, or at its look under the locks, it is
// answered the same: the node's log names the audience and why, the person is
// told the newsletter cannot take them now rather than to try again at once,
// which would meet the same rows, and nothing is written.
func TestAnUndecidableMailboxIsAnsweredAtOnce(t *testing.T) {
	crowded := func(e *signupEngine) {
		var rows []map[string]any
		for i := range digestWindow {
			rows = append(rows, signupMemberRow(fmt.Sprintf("r-%d", i), "aud-1", "crowded@example.test", "subscribed"))
		}
		e.answer("query recipientInAudienceByDigest", rows...)
	}
	for _, tc := range []struct {
		name  string
		set   func(e *signupEngine)
		locks bool // whether the post met it under the locks
	}{
		{"at its first look", crowded, false},
		// The mailbox is new at the first look, and fills the lookup by the
		// look under the locks.
		{"under the locks", func(e *signupEngine) {
			var once sync.Once
			e.after("query recipientInAudienceByDigest", func(context.Context, string) { once.Do(func() { crowded(e) }) })
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			tc.set(e)
			var logged bytes.Buffer
			w := signupWorker(e, g)
			w.logger = slog.New(slog.NewTextHandler(&logged, nil))
			ctx, args := storefrontPost("crowded@example.test")
			_, err := w.handleSubscribe(ctx, args, 0)
			refusedAs(t, err, "this newsletter cannot take new subscriptions right now; please try again later")
			var warned []string
			for line := range strings.Lines(logged.String()) {
				if strings.Contains(line, "level=WARN") && strings.Contains(line, "audience=aud-1") &&
					strings.Contains(line, "could not be checked against the audience's opt-outs") && strings.Contains(line, "error=failed") {
					warned = append(warned, line)
				}
			}
			if len(warned) != 1 {
				t.Errorf("the log holds %d warnings naming the audience and why, want 1: %q", len(warned), logged.String())
			}
			if writes := e.writes(); len(writes) != 0 {
				t.Errorf("the post wrote %s, want nothing", writes[0].name)
			}
			if took := len(g.events()) > 0; took != tc.locks {
				t.Errorf("the post asked the gate %v, want it met under the locks: %v", g.events(), tc.locks)
			}
			if held := g.held(); len(held) != 0 {
				t.Errorf("after the post, the gate holds %v", held)
			}
		})
	}
}

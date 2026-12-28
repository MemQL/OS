package campaigns

// newsletter_rejoin_test.go -- a new post of the form after a membership's
// confirmation ran out (renewExpiredSignup): it starts the membership again,
// once, under the sign-up's locks and the person's, and only when the
// membership expired.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// expiredSince is when the person of expiredSignupOf joined: the membership
// whose confirmation ran out.
var expiredSince = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// expiredSignup is what expiredSignupOf placed: the person's id, the person,
// and the run of their membership.
type expiredSignup struct {
	recipient   string
	person, run map[string]any
}

// expiredSignupOf places on e the sign-up of address to aud-1, which asks
// people to confirm: made by the submission s-old, its person pending since
// expiredSince, and that membership's run of the automation j1 exited, not
// confirmed.
func expiredSignupOf(e *signupEngine, address string) expiredSignup {
	signup, _, recipient := signupIDsOf(address)
	e.audiences["aud-1"]["confirmation"] = "required"
	person := signupMemberRow(recipient, "aud-1", address, "pending")
	person["source"], person["joinedAt"] = "signup", expiredSince.Format(time.RFC3339Nano)
	e.members = append(e.members, person)
	e.signups[signup] = map[string]any{
		"id": "v1:campaigns:newsletterSignup:" + signup, "status": "none", "accountId": "v1:accounts:account:self",
		"audienceId": "aud-1", "recipientId": "v1:campaigns:recipient:" + recipient, "email": address,
		"emailDigest": EmailDigest(address), "submissionId": "s-old", "requestedAt": expiredSince.Format(time.RFC3339Nano),
	}
	run := enrollmentRow(journeyEnrollmentID("j1", recipient, expiredSince), "self", "j1", recipient, "exited",
		map[string]any{"exitReason": "not confirmed", "emailDigest": EmailDigest(address)})
	e.enrolled = append(e.enrolled, run)
	return expiredSignup{recipient: recipient, person: person, run: run}
}

// renewalKeys is the keys a renewal of address's membership takes, in the
// order it takes them: the site's, the audience's, the person's and the
// mailbox's.
func renewalKeys(recipient, address string) []string {
	return []string{"campaign-newsletter:site:s1", "campaign-newsletter:audience:aud-1",
		"campaign-journey:recipient:" + recipient, "campaign-email-mailbox:" + organizationSuppressionID("self", EmailDigest(address))}
}

// gateAsks is every set of keys the gate was asked for, as the keys in the
// order asked, joined by spaces.
func gateAsks(g *fakeGate) []string {
	var asked []string
	for _, event := range g.events() {
		if keys, ok := strings.CutPrefix(event, "ask "); ok {
			asked = append(asked, keys)
		}
	}
	return asked
}

func TestExpiredSignupStartsOneNewMembershipAcrossReplicas(t *testing.T) {
	const address = "again@example.test"
	// The new membership is newer than the one it replaces, whatever the
	// replicas' clock says, to the microsecond the server keeps.
	for _, tc := range []struct {
		name  string
		clock time.Time
	}{
		{"a clock past the old membership", signupNow},
		{"a clock behind it", expiredSince.Add(-time.Hour)},
		{"a clock between two microseconds", signupNow.Add(987654321 * time.Nanosecond)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			fx := expiredSignupOf(e, address)
			// The two read the person's runs before their locks, and both
			// find the membership expired.
			e.after("query recipientJourneyEnrollments", signupMeeting(2))
			var calls []signupCall
			for _, spelling := range []string{address, " Again@Example.test"} {
				w := signupWorker(e, g)
				w.now = func() time.Time { return tc.clock }
				ctx, args := storefrontPost(spelling)
				calls = append(calls, signupCall{w, ctx, args})
			}
			for i, err := range signupsTogether(calls...) {
				if err != nil {
					t.Fatalf("post %d: %v", i+1, err)
				}
			}

			restarts := e.statements("mutation restartRecipientMembership")
			if len(restarts) != 1 || len(e.writes()) != 1 {
				t.Fatalf("the two posts started the membership again %d times and wrote %d times, want once and nothing else", len(restarts), len(e.writes()))
			}
			joined := memql.VersionTimeAfter(expiredSince, tc.clock).Format(time.RFC3339Nano)
			if want := map[string]any{"recipientId": fx.recipient, "subscriptionStatus": "pending", "joinedAt": joined, "confirmedAt": ""}; !reflect.DeepEqual(restarts[0].args, want) {
				t.Errorf("the restart is %v, want %v", restarts[0].args, want)
			}
			keys := renewalKeys(fx.recipient, address)
			if held := restarts[0].held; !slices.Equal(held, slices.Sorted(slices.Values(keys))) {
				t.Errorf("the restart ran while the gate held %v, want the site's, the audience's, the person's and the mailbox's keys %v", held, keys)
			}
			// The app's own work, in the organization of the post's site.
			p, permitted := restarts[0].ctx.Value(permitKey{}).(permit)
			if restarts[0].user != "system:campaigns:signups" || !restarts[0].synthetic || !restarts[0].internal || !permitted ||
				p != (permit{mutation: "restartRecipientMembership", id: fx.recipient, account: "self"}) {
				t.Errorf("the restart ran as %q with internal origin %v and the permit %+v (%v), want the app itself, internal origin and the permit in self",
					restarts[0].user, restarts[0].internal, p, permitted)
			}
			// Each post took the four keys at once, in the order every
			// change takes them, and gave them back.
			if order := strings.Join(keys, " "); !slices.Equal(gateAsks(g), []string{order, order}) {
				t.Errorf("the gate was asked for %q, want %q once for each post", gateAsks(g), order)
			}
			if held := g.held(); len(held) != 0 {
				t.Errorf("after both posts the gate holds %v, want nothing", held)
			}
			if fx.person["subscriptionStatus"] != "pending" || fx.person["joinedAt"] != joined {
				t.Errorf("the person is %v since %v, want pending since %s", fx.person["subscriptionStatus"], fx.person["joinedAt"], joined)
			}
		})
	}
}

func TestOnlyAnExpiredMembershipStartsAgain(t *testing.T) {
	const address = "again@example.test"
	// meanwhile makes change once, after the renewal's first read of the
	// person's runs and before its locks: what it then finds under them.
	meanwhile := func(change func(e *signupEngine, fx expiredSignup)) func(*signupEngine, expiredSignup, map[string]any) {
		return func(e *signupEngine, fx expiredSignup, _ map[string]any) {
			var once sync.Once
			e.after("query recipientJourneyEnrollments", func(context.Context, string) {
				once.Do(func() { change(e, fx) })
			})
		}
	}
	// another adds a run of the membership, of the automation j2, in status.
	another := func(status string) func(*signupEngine, expiredSignup, map[string]any) {
		return func(e *signupEngine, fx expiredSignup, _ map[string]any) {
			e.enrolled = append(e.enrolled, enrollmentRow(journeyEnrollmentID("j2", fx.recipient, expiredSince), "self", "j2", fx.recipient, status, nil))
		}
	}
	for _, tc := range []struct {
		name string
		set  func(e *signupEngine, fx expiredSignup, args map[string]any)
		// locked: the renewal took its locks before it found what stops it.
		locked, renewed bool
		// sentence is what the post is told; none is the thanks.
		sentence string
	}{
		{name: "the same submission again", set: func(_ *signupEngine, _ expiredSignup, args map[string]any) { args["submissionId"] = "s-old" }},
		{name: "no submission", set: func(_ *signupEngine, _ expiredSignup, args map[string]any) { args["submissionId"] = "" }},
		{name: "a person no longer pending", set: func(_ *signupEngine, fx expiredSignup, _ map[string]any) {
			fx.person["subscriptionStatus"] = "subscribed"
		}},
		{name: "a run of the membership active", set: another("active")},
		{name: "a run of the membership waiting", set: another("waiting")},
		{name: "a run that exited for another reason", set: func(_ *signupEngine, fx expiredSignup, _ map[string]any) {
			fx.run["exitReason"] = "removed"
		}},
		{name: "a run of an earlier membership", set: func(_ *signupEngine, fx expiredSignup, _ map[string]any) {
			fx.run["id"] = "v1:campaigns:journeyEnrollment:" + journeyEnrollmentID("j1", fx.recipient, expiredSince.AddDate(0, -1, 0))
		}},
		{name: "a person with no joinedAt", set: func(_ *signupEngine, fx expiredSignup, _ map[string]any) {
			// The run is named for a membership that began at no time, so
			// only the missing joinedAt stops it.
			delete(fx.person, "joinedAt")
			fx.run["id"] = "v1:campaigns:journeyEnrollment:" + journeyEnrollmentID("j1", fx.recipient, time.Time{})
		}},
		{name: "a suppression found under the locks", locked: true, set: meanwhile(func(e *signupEngine, _ expiredSignup) {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.optOuts[organizationSuppressionID("self", EmailDigest(address))] = map[string]any{"reason": "unsubscribed", "suppressedAt": "2026-12-14T00:00:00Z"}
		})},
		{name: "another member of the mailbox found under the locks", locked: true, set: meanwhile(func(e *signupEngine, _ expiredSignup) {
			e.member("r-meanwhile", "Again@Example.test", "subscribed")
		})},
		{name: "the person confirmed under the locks", locked: true, set: meanwhile(func(e *signupEngine, fx expiredSignup) {
			e.mu.Lock()
			defer e.mu.Unlock()
			fx.person["subscriptionStatus"] = "subscribed"
		})},
		{name: "the person moved to another audience under the locks", locked: true, set: meanwhile(func(e *signupEngine, fx expiredSignup) {
			e.mu.Lock()
			defer e.mu.Unlock()
			fx.person["audienceId"] = "v1:campaigns:audience:aud-2"
		})},
		{name: "the person moved to another organization under the locks", locked: true, set: meanwhile(func(e *signupEngine, fx expiredSignup) {
			e.mu.Lock()
			defer e.mu.Unlock()
			fx.person["accountId"] = "v1:accounts:account:client-b"
		})},
		{name: "the person's address changed under the locks", locked: true, set: meanwhile(func(e *signupEngine, fx expiredSignup) {
			e.mu.Lock()
			defer e.mu.Unlock()
			fx.person["email"], fx.person["emailDigest"] = "moved@example.test", EmailDigest("moved@example.test")
		})},
		{name: "the binding saved again under the locks", locked: true, sentence: "the signup form changed; refresh it before subscribing",
			set: meanwhile(func(e *signupEngine, _ expiredSignup) {
				e.mu.Lock()
				defer e.mu.Unlock()
				e.bindings["s1"]["createdAt"] = templateStored.Add(time.Second).Format(time.RFC3339Nano)
			})},
		{name: "a run that failed", locked: true, renewed: true, set: func(_ *signupEngine, fx expiredSignup, _ map[string]any) {
			fx.run["status"], fx.run["exitReason"] = "failed", ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			fx := expiredSignupOf(e, address)
			ctx, args := storefrontPost(address)
			tc.set(e, fx, args)
			nodes, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
			if tc.sentence != "" {
				refusedAs(t, err, tc.sentence)
			} else if err != nil {
				t.Fatalf("the post: %v", err)
			} else if got := signupAnswer(t, nodes); !reflect.DeepEqual(got, map[string]any{"accepted": true}) {
				t.Errorf("the post answered %v, want {accepted: true}", got)
			}
			restarts := e.statements("mutation restartRecipientMembership")
			if writes := e.writes(); len(writes) != len(restarts) || tc.renewed != (len(restarts) == 1) || len(restarts) > 1 {
				t.Errorf("the post wrote %d times, %d of them a restart; want a restart %v and nothing else", len(writes), len(restarts), tc.renewed)
			}
			want := []string{}
			if tc.locked {
				want = []string{strings.Join(renewalKeys(fx.recipient, address), " ")}
			}
			if asked := gateAsks(g); !slices.Equal(asked, want) {
				t.Errorf("the gate was asked for %q, want %q", asked, want)
			}
			if held := g.held(); len(held) != 0 {
				t.Errorf("after the post the gate holds %v, want nothing", held)
			}
		})
	}
}

// membershipPages is an engine that answers each read of a person's runs
// (recipientJourneyEnrollments) with the next of its pages, in order -- a
// page's cursor rides on its context, not its statement, so pages are told
// apart by when they are asked -- and fails one that finds no page left. Every
// statement is first given to its signupEngine, which records it and answers
// the rest.
type membershipPages struct {
	*signupEngine
	mu    sync.Mutex
	pages []fakeAnswer
}

func (e *membershipPages) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	res, err := e.signupEngine.Execute(ctx, statement)
	if err != nil || !strings.HasPrefix(statement, "query recipientJourneyEnrollments") {
		return res, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.pages) == 0 {
		return nil, errors.New("no page is left to answer")
	}
	page := e.pages[0]
	e.pages = e.pages[1:]
	rows := make([]any, len(page.rows))
	for i, row := range page.rows {
		rows[i] = row
	}
	result := memql.NewResultWithOutput(rows)
	result.Meta = &memql.ResultMeta{HasMore: page.hasMore, Cursor: page.cursor}
	return result, nil
}

func TestAMembershipScanThatCannotFinishStartsNothing(t *testing.T) {
	const address = "again@example.test"
	// post makes the post on an engine whose reads of the person's runs
	// answer pages, the first of which holds the expired run, and answers
	// its error and the engine.
	post := func(cursors ...string) (*signupEngine, *fakeGate, error) {
		g := &fakeGate{}
		e := newSignupEngine(g)
		fx := expiredSignupOf(e, address)
		var pages []fakeAnswer
		for i, cursor := range cursors {
			page := fakeAnswer{hasMore: true, cursor: cursor}
			if i == 0 {
				page.rows = []map[string]any{fx.run}
			}
			pages = append(pages, page)
		}
		ctx, args := storefrontPost(address)
		_, err := signupWorker(&membershipPages{signupEngine: e, pages: pages}, g).handleSubscribe(ctx, args, 0)
		return e, g, err
	}

	t.Run("five pages, each naming another after it", func(t *testing.T) {
		e, g, err := post("after-1", "after-2", "after-3", "after-4", "after-5")
		refusedAs(t, err, "Too many signups at once. Try again in a moment.")
		signupTookNothing(t, e, g)
		if scans := e.statements("query recipientJourneyEnrollments"); len(scans) != 5 {
			t.Errorf("the scan read %d pages, want 5", len(scans))
		}
	})
	t.Run("a page naming a page already read", func(t *testing.T) {
		e, g, err := post("after-1", "after-1")
		if err == nil || err.Error() != "membership scan repeated a cursor" {
			t.Fatalf("error = %v, want %q", err, "membership scan repeated a cursor")
		}
		// The engine's fault, not the person's.
		if errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%q is told as a refusal, want a node's failure", err)
		}
		signupTookNothing(t, e, g)
	})
}

func TestAMembershipScanThatCannotFinishIsNamedInTheLog(t *testing.T) {
	const address, name = "sentinel-addr@example.test", "Sentinel Name"
	for _, tc := range []struct {
		name string
		// locked: the scan that cannot finish is the one under the locks.
		locked bool
	}{
		{"the scan before the locks", false},
		{"the scan under the locks", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			fx := expiredSignupOf(e, address)
			var pages []fakeAnswer
			if tc.locked {
				// The scan before the locks reads one page and finishes.
				pages = append(pages, fakeAnswer{rows: []map[string]any{fx.run}})
			}
			for i := range journeyDuePages {
				pages = append(pages, fakeAnswer{hasMore: true, cursor: fmt.Sprintf("after-%d", i+1)})
			}
			w := signupWorker(&membershipPages{signupEngine: e, pages: pages}, g)
			var logged bytes.Buffer
			w.logger = slog.New(slog.NewTextHandler(&logged, nil))
			ctx, args := storefrontPost(address)
			args["displayName"] = name
			_, err := w.handleSubscribe(ctx, args, 0)
			refusedAs(t, err, "Too many signups at once. Try again in a moment.")
			// One warning, naming the site, the audience and the page limit,
			// and saying it is not contention.
			var warned []string
			for line := range strings.Lines(logged.String()) {
				if strings.Contains(line, "not contention") {
					warned = append(warned, line)
				}
			}
			if len(warned) != 1 {
				t.Fatalf("the log holds %d lines saying it is not contention, want 1: %q", len(warned), logged.String())
			}
			for _, want := range []string{"level=WARN", "site=s1", "audience=aud-1", "pages=5"} {
				if !strings.Contains(warned[0], want) {
					t.Errorf("the warning %q does not hold %q", warned[0], want)
				}
			}
			// Nothing posted: the address in any spelling, its digest, the
			// name, the submission or the revision.
			text := strings.ToLower(logged.String())
			for _, posted := range []string{"sentinel", EmailDigest(address), str(args, "submissionId"), str(args, "consentRevision")} {
				if strings.Contains(text, strings.ToLower(posted)) {
					t.Errorf("the log holds %q, which was posted: %q", posted, logged.String())
				}
			}
			if writes := e.writes(); len(writes) != 0 {
				t.Errorf("the post wrote %s, want nothing", writes[0].name)
			}
			if held := g.held(); len(held) != 0 {
				t.Errorf("after the post, the gate holds %v", held)
			}
		})
	}
}

func TestTheMembershipScanReadsAsTheInstance(t *testing.T) {
	const address = "again@example.test"
	owner := "v1:identity:user:owner-1"
	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{
		{"as the sites node runs the post", signupContext(owner, "self")},
		{"with internal origin", auth.ContextWithInternalOrigin(signupContext(owner, "self"))},
		{"the site's account stated canonical", signupContext(owner, "v1:accounts:account:self")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			fx := expiredSignupOf(e, address)
			_, args := storefrontPost(address)
			if _, err := signupWorker(e, g).handleSubscribe(tc.ctx, args, 0); err != nil {
				t.Fatalf("the post: %v", err)
			}
			if restarts := e.statements("mutation restartRecipientMembership"); len(restarts) != 1 {
				t.Fatalf("the post started the membership again %d times, want once", len(restarts))
			}
			// Once before the locks, and once again under them.
			scans := e.statements("query recipientJourneyEnrollments")
			var held [][]string
			for _, s := range scans {
				held = append(held, s.held)
			}
			if len(scans) != 2 || len(held[0]) != 0 || !slices.Equal(held[1], slices.Sorted(slices.Values(renewalKeys(fx.recipient, address)))) {
				t.Fatalf("the person's runs were read holding %v, want once holding no key and once holding the renewal's four", held)
			}
			for _, s := range scans {
				asTheInstance(t, engineCall{ctx: s.ctx, statement: s.statement})
				if !memql.FreshReadFromContext(s.ctx) {
					t.Errorf("%.50s was not a fresh read", s.statement)
				}
			}
		})
	}
}

func TestARenewalWhoseVisitorLeavesDuringItsWriteKeepsItsLocksUntilItCommits(t *testing.T) {
	const address = "again@example.test"
	g := &fakeGate{}
	e := newSignupEngine(g)
	fx := expiredSignupOf(e, address)
	keys := slices.Sorted(slices.Values(renewalKeys(fx.recipient, address)))
	entered, release := e.block("mutation restartRecipientMembership")
	defer release()
	var heldAtCommit []string
	e.after("mutation restartRecipientMembership", func(context.Context, string) { heldAtCommit = g.held() })
	request, args := storefrontPost(address)
	ctx, leave := context.WithCancel(request)
	defer leave()
	done := signupInBackground(signupWorker(e, g), ctx, args)
	signupEntered(t, entered, "its restart")
	leave()
	time.Sleep(50 * time.Millisecond)
	if held := g.held(); !slices.Equal(held, keys) {
		t.Errorf("after the person left, while the restart runs, the gate holds %v, want %v", held, keys)
	}
	release()
	if err := <-done; err != nil {
		t.Errorf("the post answered %v, want the restart it made", err)
	}
	if !slices.Equal(heldAtCommit, keys) {
		t.Errorf("the restart committed while the gate held %v, want %v", heldAtCommit, keys)
	}
	if want := memql.VersionTimeAfter(expiredSince, signupNow).Format(time.RFC3339Nano); fx.person["joinedAt"] != want {
		t.Errorf("the person joined at %v, want %s", fx.person["joinedAt"], want)
	}
	if held := g.held(); len(held) != 0 {
		t.Errorf("after the post, the gate holds %v", held)
	}
}

func TestARenewalWhoseLocksWereEndedWritesNothing(t *testing.T) {
	const address = "again@example.test"
	g := &fakeGate{}
	e := newSignupEngine(g)
	fx := expiredSignupOf(e, address)
	// The server ends the hold's session after the renewal's last read under
	// its locks, telling it nothing.
	var scans sync.Map
	e.after("query recipientJourneyEnrollments", func(context.Context, string) {
		if _, again := scans.LoadOrStore("read", true); again {
			g.end("campaign-journey:recipient:" + fx.recipient)
		}
	})
	ctx, args := storefrontPost(address)
	_, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
	// As a sign-up whose locks were ended is told.
	refusedAs(t, err, "Too many signups at once. Try again in a moment.")
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("the post wrote %s after its locks were ended, want nothing", writes[0].name)
	}
	if fx.person["joinedAt"] != expiredSince.Format(time.RFC3339Nano) {
		t.Errorf("the person joined at %v, want the membership left as it was", fx.person["joinedAt"])
	}
	if held := g.held(); len(held) != 0 {
		t.Errorf("after the post, the gate holds %v", held)
	}
}

func TestARenewalThatRunsPastItsTimeUnderTheLocksWritesNothing(t *testing.T) {
	shortenSignupPhase(t, 50*time.Millisecond)
	const address = "again@example.test"
	g := &fakeGate{}
	e := newSignupEngine(g)
	fx := expiredSignupOf(e, address)
	// A read of the mailbox, which a repeated post makes only under the
	// renewal's locks, outlasts the phase: the phase's end ends it.
	_, release := e.block("query recipientInAudienceByDigest")
	defer release()
	ctx, args := storefrontPost(address)
	var err error
	select {
	case err = <-signupInBackground(signupWorker(e, g), ctx, args):
	case <-time.After(5 * time.Second):
		t.Fatal("the renewal was still under its locks 5s into a 50ms phase")
	}
	// As a sign-up past its time is told.
	refusedAs(t, err, "Too many signups at once. Try again in a moment.")
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("the renewal wrote %s past its time", writes[0].name)
	}
	if fx.person["joinedAt"] != expiredSince.Format(time.RFC3339Nano) {
		t.Errorf("the person joined at %v, want the membership left as it was", fx.person["joinedAt"])
	}
	if held := g.held(); len(held) != 0 {
		t.Errorf("after the renewal, the gate holds %v", held)
	}
}

func TestARenewalWhoseVisitorLeavesUnderTheLocksEndsWithTheVisit(t *testing.T) {
	const address = "again@example.test"
	g := &fakeGate{}
	e := newSignupEngine(g)
	fx := expiredSignupOf(e, address)
	entered, release := e.block("query recipientInAudienceByDigest")
	defer release()
	request, args := storefrontPost(address)
	ctx, leave := context.WithCancel(request)
	defer leave()
	done := signupInBackground(signupWorker(e, g), ctx, args)
	signupEntered(t, entered, "its look at the mailbox")
	leave()
	var err error
	select {
	case err = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the renewal was still under its locks 5s after the person left")
	}
	// The person's own end, not a busy answer: the renewal did not run out of
	// time.
	if !errors.Is(err, context.Canceled) {
		t.Errorf("the post answered %v, want the visit's end", err)
	}
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("the post wrote %s after the person left, want nothing", writes[0].name)
	}
	if fx.person["joinedAt"] != expiredSince.Format(time.RFC3339Nano) {
		t.Errorf("the person joined at %v, want the membership left as it was", fx.person["joinedAt"])
	}
	if held := g.held(); len(held) != 0 {
		t.Errorf("after the post, the gate holds %v", held)
	}
}

func TestARenewalWhoseMailboxCannotBeDecidedWritesNothing(t *testing.T) {
	const address = "again@example.test"
	g := &fakeGate{}
	e := newSignupEngine(g)
	fx := expiredSignupOf(e, address)
	// The renewal's first look at the mailbox finds the digest lookup full: an
	// opted-out row may follow it.
	var rows []map[string]any
	for i := range digestWindow {
		rows = append(rows, signupMemberRow(fmt.Sprintf("r-%d", i), "aud-1", address, "subscribed"))
	}
	e.answer("query recipientInAudienceByDigest", rows...)
	ctx, args := storefrontPost(address)
	_, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
	// As a sign-up's first look at an undecidable mailbox is told.
	refusedAs(t, err, "this newsletter cannot take new subscriptions right now; please try again later")
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("the post wrote %s, want nothing", writes[0].name)
	}
	if fx.person["joinedAt"] != expiredSince.Format(time.RFC3339Nano) {
		t.Errorf("the person joined at %v, want the membership left as it was", fx.person["joinedAt"])
	}
	if held := g.held(); len(held) != 0 {
		t.Errorf("after the post, the gate holds %v", held)
	}
}

func TestARenewalPastItsWaitGivesThePersonTheSentence(t *testing.T) {
	const address = "again@example.test"
	g := &fakeGate{wait: 50 * time.Millisecond}
	e := newSignupEngine(g)
	fx := expiredSignupOf(e, address)
	// Something else holds the person, as a confirmation or a journey's step
	// does.
	person := "campaign-journey:recipient:" + fx.recipient
	other, err := g.hold(context.Background(), person)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	ctx, args := storefrontPost(address)
	_, err = signupWorker(e, g).handleSubscribe(ctx, args, 0)
	refusedAs(t, err, "Too many signups at once. Try again in a moment.")
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("the post wrote %s, want nothing", writes[0].name)
	}
	if held := g.held(); !slices.Equal(held, []string{person}) {
		t.Errorf("after the post gave up, the gate holds %v, want only the other holder's key", held)
	}
	if fx.person["joinedAt"] != expiredSince.Format(time.RFC3339Nano) {
		t.Errorf("the person joined at %v, want the membership left as it was", fx.person["joinedAt"])
	}
}

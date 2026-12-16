package campaigns

// signup_sandbox_test.go -- a post of the form on the site's sandbox host,
// which the sites node stamps sandbox true: the sign-up joins the binding's
// testing list in place of its audience, with the same checks, consent,
// ceiling, suppression and renewal, so a test of the site never lands on the
// newsletter. With no testing list it writes nothing.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
)

// testingAud is the testing list withTestingList gives s1's binding.
const testingAud = "aud-t"

// withTestingList names aud-t, stored bare, as the testing list of s1's
// binding, and places the audience aud-t in self, which asks no confirmation.
func withTestingList(e *signupEngine) {
	e.bindings["s1"]["testingAudienceId"] = testingAud
	e.audiences[testingAud] = audienceRow(testingAud, "self", nil)
}

// sandboxPost is storefrontPost on s1's sandbox host, as the sites node stamps
// it there.
func sandboxPost(email string) (context.Context, map[string]any) {
	ctx, args := storefrontPost(email)
	args["sandbox"] = true
	return ctx, args
}

// testingSignupID is the id of address's sign-up to the testing list.
func testingSignupID(address string) string { return newsletterSignupID(testingAud, address) }

// signupsNaming is every statement e was given whose audienceId is audience.
func signupsNaming(e *signupEngine, audience string) []string {
	var named []string
	for _, s := range e.statements("") {
		if bare(str(s.args, "audienceId")) == audience {
			named = append(named, s.kind+" "+s.name)
		}
	}
	return named
}

func TestASandboxSignupJoinsTheTestingList(t *testing.T) {
	const address = "trial@example.test"
	g := &fakeGate{}
	e := newSignupEngine(g)
	withTestingList(e)
	ctx, args := sandboxPost(address)
	nodes, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
	if err != nil {
		t.Fatalf("the sandbox sign-up: %v", err)
	}
	if got := signupAnswer(t, nodes); got["accepted"] != true {
		t.Errorf("the sign-up answered %v, want {accepted: true}", got)
	}
	// The consent, the person and the sign-up are the testing list's, keyed
	// by its sign-up.
	signup := testingSignupID(address)
	recipient := sha256Hex("newsletter-recipient\x00" + signup)
	var wrote []string
	for _, s := range e.writes() {
		wrote = append(wrote, s.name)
		if s.name != "recordConsentGrant" && bare(str(s.args, "audienceId")) != testingAud {
			t.Errorf("%s wrote to the audience %v, want the testing list", s.name, s.args["audienceId"])
		}
	}
	if !slices.Equal(wrote, []string{"recordConsentGrant", "addRecipient", "recordNewsletterSignup"}) {
		t.Fatalf("the sign-up wrote %v, want the consent, the person and the sign-up", wrote)
	}
	e.mu.Lock()
	row, grant := maps.Clone(e.signups[signup]), maps.Clone(e.consents[sha256Hex("newsletter-consent\x00"+signup)])
	e.mu.Unlock()
	if row == nil || bare(str(row, "audienceId")) != testingAud || bare(str(row, "recipientId")) != recipient {
		t.Errorf("the sign-up to the testing list is %v", row)
	}
	if grant == nil {
		t.Error("the sign-up wrote no consent")
	}
	// Nothing of the newsletter's audience: no sign-up, no person, no read.
	if e.signupRow(address) != nil || len(e.roster()) != 0 {
		t.Errorf("the sandbox sign-up joined the newsletter: sign-up %v, people %v", e.signupRow(address), e.roster())
	}
	if named := signupsNaming(e, "aud-1"); len(named) != 0 {
		t.Errorf("the sandbox sign-up asked about the newsletter's audience: %v", named)
	}
	// The locks are the site's and the testing list's.
	if asked := gateAsks(g); !slices.Equal(asked, []string{"campaign-newsletter:site:s1 campaign-newsletter:audience:" + testingAud}) {
		t.Errorf("the gate was asked for %q, want the site's and the testing list's keys", asked)
	}
	if held := g.held(); len(held) != 0 {
		t.Errorf("after the sign-up, the gate holds %v", held)
	}
}

func TestALivePostIgnoresTheTestingList(t *testing.T) {
	const address = "reader@example.test"
	for name, flag := range map[string]any{"sandbox false": false, "no sandbox argument": nil} {
		t.Run(name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			withTestingList(e)
			ctx, args := storefrontPost(address)
			if flag != nil {
				args["sandbox"] = flag
			}
			if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
				t.Fatalf("the sign-up: %v", err)
			}
			if e.signupRow(address) == nil || len(e.roster()) != 1 {
				t.Errorf("the sign-up did not join the newsletter: sign-up %v, people %v", e.signupRow(address), e.roster())
			}
			e.mu.Lock()
			trial := e.signups[testingSignupID(address)]
			e.mu.Unlock()
			if trial != nil {
				t.Errorf("a live post joined the testing list: %v", trial)
			}
			if named := signupsNaming(e, testingAud); len(named) != 0 {
				t.Errorf("a live post asked about the testing list: %v", named)
			}
			if asked := gateAsks(g); !slices.Equal(asked, []string{"campaign-newsletter:site:s1 campaign-newsletter:audience:aud-1"}) {
				t.Errorf("the gate was asked for %q, want the site's and the newsletter audience's keys", asked)
			}
		})
	}
}

// The shopper surface stamps sandbox as a bool. A post stamped with anything
// else is the surface's fault, and is refused before it reads anything rather
// than taken for a post on the live host: a plain error, neither a refusal nor
// a missing permission. A post with no stamp is a live one
// (TestALivePostIgnoresTheTestingList).
func TestASandboxStampThatIsNotABoolIsRefusedBeforeAnyRead(t *testing.T) {
	for name, stamp := range map[string]any{`the text "true"`: "true", "the number 1": 1, "nil": nil} {
		t.Run(name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			withTestingList(e)
			ctx, args := storefrontPost("trial@example.test")
			args["sandbox"] = stamp
			_, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
			if !errors.Is(err, errSignupStamp) || errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("the post answered %v, want the plain error %q", err, errSignupStamp)
			}
			if ran := e.statements(""); len(ran) != 0 {
				t.Errorf("the post ran %d statements, first %s; want none", len(ran), ran[0].statement)
			}
			signupTookNothing(t, e, g)
		})
	}
}

// A sandbox post with no testing list reads the binding and the site, and
// nothing more.
func TestASandboxPostWithNoTestingListAsksNothingMore(t *testing.T) {
	for name, cleared := range map[string]any{"none ever named": nil, "one cleared": ""} {
		t.Run(name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			if cleared != nil {
				e.bindings["s1"]["testingAudienceId"] = cleared
			}
			ctx, args := sandboxPost("trial@example.test")
			_, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
			refusedAs(t, err, "newsletter signups are unavailable for this deployable")
			signupTookNothing(t, e, g)
			for _, s := range e.statements("") {
				if s.name != "newsletterForSite" && s.name != "siteById" {
					t.Errorf("the post ran %s", s.statement)
				}
			}
		})
	}
}

// Under the locks the binding must still name the list the post decided on.
// Changed there, even at the same revision, the post writes nothing.
func TestASandboxSignupWhoseTestingListChangedUnderItsLocksWritesNothing(t *testing.T) {
	g := &fakeGate{}
	e := newSignupEngine(g)
	withTestingList(e)
	e.audiences["aud-u"] = audienceRow("aud-u", "self", nil)
	// The post's last read before its locks is the testing list's; after it,
	// the binding names another.
	var once sync.Once
	e.after("query audienceById", func(context.Context, string) {
		once.Do(func() {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.bindings["s1"]["testingAudienceId"] = "aud-u"
		})
	})
	ctx, args := sandboxPost("trial@example.test")
	_, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
	refusedAs(t, err, "the signup form changed; refresh it before subscribing")
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("the post wrote %s, want nothing", writes[0].name)
	}
	if asked := gateAsks(g); len(asked) != 1 {
		t.Errorf("the gate was asked for %q, want the locks once", asked)
	}
	if held := g.held(); len(held) != 0 {
		t.Errorf("after the post, the gate holds %v", held)
	}
}

// The testing list has a ceiling of its own: a full newsletter does not stop a
// sandbox sign-up, and a full testing list does.
func TestTheTestingListHasItsOwnCeiling(t *testing.T) {
	g := &fakeGate{}
	e := newSignupEngine(g)
	withTestingList(e)
	e.member("r-1", "reader@example.test", "subscribed")
	w := signupWorker(e, g)
	w.maxAudience = 1
	ctx, args := sandboxPost("first@example.test")
	if _, err := w.handleSubscribe(ctx, args, 0); err != nil {
		t.Fatalf("a sandbox sign-up beside a full newsletter: %v", err)
	}
	ctx, args = sandboxPost("second@example.test")
	_, err := w.handleSubscribe(ctx, args, 0)
	refusedAs(t, err, "this newsletter cannot accept more subscribers right now")
	e.mu.Lock()
	second := e.signups[testingSignupID("second@example.test")]
	e.mu.Unlock()
	if second != nil {
		t.Errorf("a sign-up past the testing list's ceiling was written: %v", second)
	}
}

// A new post after a testing membership's confirmation ran out starts it
// again, as on the newsletter: the renewal decides on the testing list, takes
// its keys, and asks again under them for the same list.
func TestASandboxPostStartsAnExpiredTestingMembershipAgain(t *testing.T) {
	const address = "again@example.test"
	g := &fakeGate{}
	e := newSignupEngine(g)
	withTestingList(e)
	e.audiences[testingAud]["confirmation"] = "required"
	signup := testingSignupID(address)
	recipient := sha256Hex("newsletter-recipient\x00" + signup)
	person := signupMemberRow(recipient, testingAud, address, "pending")
	person["source"], person["joinedAt"] = "signup", expiredSince.Format(time.RFC3339Nano)
	e.members = append(e.members, person)
	e.signups[signup] = map[string]any{
		"id": "v1:campaigns:newsletterSignup:" + signup, "status": "none", "accountId": "v1:accounts:account:self",
		"audienceId": testingAud, "recipientId": "v1:campaigns:recipient:" + recipient, "email": address,
		"emailDigest": EmailDigest(address), "submissionId": "s-old", "requestedAt": expiredSince.Format(time.RFC3339Nano),
	}
	e.enrolled = append(e.enrolled, enrollmentRow(journeyEnrollmentID("j1", recipient, expiredSince), "self", "j1", recipient, "exited",
		map[string]any{"exitReason": "not confirmed", "emailDigest": EmailDigest(address)}))

	ctx, args := sandboxPost(address)
	if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
		t.Fatalf("the post: %v", err)
	}
	restarts := e.statements("mutation restartRecipientMembership")
	if len(restarts) != 1 || len(e.writes()) != 1 {
		t.Fatalf("the post started the membership again %d times and wrote %d times, want once and nothing else", len(restarts), len(e.writes()))
	}
	keys := []string{"campaign-newsletter:site:s1", "campaign-newsletter:audience:" + testingAud,
		"campaign-journey:recipient:" + recipient, "campaign-email-mailbox:" + organizationSuppressionID("self", EmailDigest(address))}
	if asked := gateAsks(g); !slices.Equal(asked, []string{strings.Join(keys, " ")}) {
		t.Errorf("the gate was asked for %q, want the site's, the testing list's, the person's and the mailbox's keys", asked)
	}
	if want := memql.VersionTimeAfter(expiredSince, signupNow).Format(time.RFC3339Nano); person["joinedAt"] != want {
		t.Errorf("the person joined at %v, want %s", person["joinedAt"], want)
	}
	if named := signupsNaming(e, "aud-1"); len(named) != 0 {
		t.Errorf("the post asked about the newsletter's audience: %v", named)
	}
}

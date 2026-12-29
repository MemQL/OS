package campaigns

// newsletter_subscribe_test.go -- a person's sign-up through a site's form
// (campaignSubscribe): what the form declares, as whom it runs and on whose
// record, what it writes and in what order, and what it refuses before any lock.

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// signupIDsOf is the ids a sign-up of address to aud-1 writes: the sign-up's,
// its consent grant's and its new recipient's.
func signupIDsOf(address string) (signup, consent, recipient string) {
	signup = sha256Hex("newsletter-signup\x00aud-1\x00" + NormalizeEmail(address))
	return signup, sha256Hex("newsletter-consent\x00" + signup), sha256Hex("newsletter-recipient\x00" + signup)
}

// The id of a sign-up's person, and the keys of the person's lock and the
// mailbox's, are each made in one place, and are the ones the app takes: the
// person by the sign-up's id, the person's lock as a journey's run takes it,
// and the mailbox's by the organization and the address's digest, in any
// spelling of the address.
func TestASignupsPersonAndItsLocksAreMadeInOnePlace(t *testing.T) {
	signup, _, recipient := signupIDsOf("subscriber@example.test")
	if got := newsletterRecipientID(signup); got != recipient {
		t.Errorf("the sign-up's person is %s, want %s", got, recipient)
	}
	if got := recipientLock("r-1"); got != "campaign-journey:recipient:r-1" {
		t.Errorf("the person's lock is %q, want campaign-journey:recipient:r-1", got)
	}
	want := "campaign-email-mailbox:" + organizationSuppressionID("self", EmailDigest("subscriber@example.test"))
	for _, address := range []string{"subscriber@example.test", " Subscriber@Example.TEST "} {
		if got := mailboxLock("self", address); got != want {
			t.Errorf("the mailbox's lock for %q is %q, want %q", address, got, want)
		}
	}
}

func TestTheSignupFormIsTheStorefrontsForm(t *testing.T) {
	form, ok := shopper.FormFor("campaigns", "subscribe")
	if !ok {
		t.Fatal("no form campaigns/subscribe is declared")
	}
	if form.App != "campaigns" || form.Name != "subscribe" || form.Construct != "campaignSubscribe" || form.Kind != shopper.KindBuiltin {
		t.Errorf("the form is %s/%s running %s %s, want campaigns/subscribe running builtin campaignSubscribe", form.App, form.Name, form.Kind, form.Construct)
	}
	if form.RedirectOK != "/newsletter/thank-you" || form.RedirectError != "/newsletter/problem" {
		t.Errorf("the form answers %q and %q, want /newsletter/thank-you and /newsletter/problem", form.RedirectOK, form.RedirectError)
	}
	if len(form.Refusals) != 0 || form.AcceptsAccount || form.Evidence || form.ExtraFields != nil {
		t.Errorf("the form declares refusals %v, account %v, evidence %v, extra fields %v; want none of them",
			form.Refusals, form.AcceptsAccount, form.Evidence, form.ExtraFields != nil)
	}
	// The host the post arrived on decides the list it joins (signupAudience).
	if !form.AcceptsSandbox {
		t.Error("the form does not ask whether it was posted on the site's sandbox host")
	}
	if strings.TrimSpace(form.Description) == "" {
		t.Error("the form has no description")
	}
	fields := slices.Clone(form.Fields)
	for i := range fields {
		if strings.TrimSpace(fields[i].Description) == "" {
			t.Errorf("the field %s has no description", fields[i].Name)
		}
		fields[i].Description = ""
	}
	want := []shopper.Field{
		{Name: "email", Required: true, MaxLength: 320},
		{Name: "displayName", MaxLength: 120},
		{Name: "consent", Required: true, MaxLength: 3, Enum: []string{"yes"}},
		{Name: "consentRevision", Required: true, MaxLength: 64},
	}
	if !reflect.DeepEqual(fields, want) {
		t.Errorf("the form declares %+v, want %+v", fields, want)
	}
}

// Nobody is signed in when a visitor signs up, and whoever set the site up may
// have left. So what a post needs read and written is the app's own work for the
// site's organization: nothing is asked in the name of the site's owner, whose
// record the rows it makes stay on.
func TestAVisitorsSignupIsTheAppsOwnWork(t *testing.T) {
	// Each of these runs an accepted sign-up of a new address to an audience
	// that asks no confirmation, so it reads and writes everything a sign-up
	// does.
	for _, tc := range []struct {
		name, owner, account string
		site                 map[string]any
	}{
		{"as the sites node runs it", "v1:identity:user:owner-1", "self", nil},
		{"the owner named bare, the site's row canonical", "owner-1", "self", nil},
		{"the owner named canonical, the site's row bare", "v1:identity:user:owner-1", "self", map[string]any{"ownerUserId": "owner-1"}},
		{"the site's account stated canonical", "v1:identity:user:owner-1", "v1:accounts:account:self", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			for k, v := range tc.site {
				e.sites["s1"][k] = v
			}
			w := signupWorker(e, g)
			// What the site's owner may do is never asked: they may be gone.
			w.capable = func(context.Context, string, string, string) bool { return false }
			_, args := storefrontPost("subscriber@example.test")
			if _, err := w.handleSubscribe(signupContext(tc.owner, tc.account), args, 0); err != nil {
				t.Fatalf("the sign-up: %v", err)
			}
			signup, consent, recipient := signupIDsOf("subscriber@example.test")
			ids := map[string]string{"recordConsentGrant": consent, "addRecipient": recipient, "recordNewsletterSignup": signup}
			for _, s := range e.statements("") {
				// The two do-not-mail lists and the state of the organization
				// are the instance's to read, and no organization's own.
				user := "system:campaigns:signups"
				switch s.name {
				case "suppressionByDigest", "suppressionForOrganization":
					user = "system:campaigns:suppression"
				case "clientAccountById":
					user = "system:campaigns:accounts"
				}
				if s.user != user || !s.synthetic || s.account != "self" {
					t.Errorf("%s ran as %q (the instance: %v) in %q, want %q in self", s.statement, s.user, s.synthetic, s.account, user)
				}
				if s.kind != "mutation" {
					continue
				}
				if s.args["ownerUserId"] != tc.owner {
					t.Errorf("%s keeps its row on the record of %v, want the site's owner, %s", s.name, s.args["ownerUserId"], tc.owner)
				}
				p, permitted := s.ctx.Value(permitKey{}).(permit)
				if !s.internal || !permitted || p != (permit{mutation: s.name, id: ids[s.name], account: "self"}) {
					t.Errorf("%s ran with internal origin %v and the permit %+v (%v), want internal origin and %s of %s in self",
						s.name, s.internal, p, permitted, s.name, ids[s.name])
				}
			}
			if writes := e.writes(); len(writes) != 3 {
				t.Errorf("the sign-up wrote %d times, want the grant, the person and the sign-up", len(writes))
			}
		})
	}

	t.Run("a site that is somebody else's by now", func(t *testing.T) {
		g := &fakeGate{}
		e := newSignupEngine(g)
		_, args := storefrontPost("subscriber@example.test")
		_, err := signupWorker(e, g).handleSubscribe(signupContext("v1:identity:user:someone-else", "self"), args, 0)
		refusedAs(t, err, "newsletter signups are unavailable for this deployable")
		signupTookNothing(t, e, g)
	})
}

// The builtin can be called without the form. A person who calls it does so as
// themself, on their own site and with their own right to send, and on their own
// record. Nobody else's call is a visitor's post, whatever it says of itself.
func TestADirectCallOfTheSignupIsNoVisitorsPost(t *testing.T) {
	discoverytest.BothWays(t, testADirectCallOfTheSignupIsNoVisitorsPost)
}

func testADirectCallOfTheSignupIsNoVisitorsPost(t *testing.T) {
	const owner = "v1:identity:user:owner-1"
	try := func(ctx context.Context, may bool) (*signupEngine, *fakeGate, error) {
		g := &fakeGate{}
		e := newSignupEngine(g)
		w := signupWorker(e, g)
		w.capable = func(context.Context, string, string, string) bool { return may }
		_, args := storefrontPost("subscriber@example.test")
		_, err := w.handleSubscribe(ctx, args, 0)
		return e, g, err
	}

	e, _, err := try(calledBy(owner, "self"), true)
	if err != nil {
		t.Fatalf("the owner's own call: %v", err)
	}
	// Where places decide the website does the rest, once they were asked for their permission.
	website := false
	for _, s := range e.statements("") {
		website = website || !discovery.NeedsDataRight() && s.synthetic && s.name != "siteById" && s.name != "newsletterForSite"
		if instance := website || s.name == "suppressionByDigest" || s.name == "suppressionForOrganization"; s.synthetic != instance || !instance && s.user != owner {
			t.Errorf("%s ran as %q (the instance: %v), want as whoever called", s.name, s.user, s.synthetic)
		}
		if _, named := s.args["ownerUserId"]; named && !website {
			t.Errorf("%s names an owner, want its row on the record of whoever called", s.name)
		}
	}
	if writes := e.writes(); len(writes) != 3 {
		t.Errorf("the owner's own call wrote %d times, want 3", len(writes))
	}

	e, g, err := try(calledBy(owner, "self"), false)
	newsletterForbiddenAs(t, err, without(errNoSendAuthority, "see").Error())
	signupTookNothing(t, e, g)

	nobody := auth.ContextWithCallAccount(auth.ContextWithAnonymousActor(auth.ContextWithClientOrigin(context.Background())), "self")
	for who, ctx := range map[string]context.Context{"another person": calledBy("v1:identity:user:someone-else", "self"), "nobody": nobody} {
		t.Run(who, func(t *testing.T) {
			e, g, err := try(ctx, true)
			refusedAs(t, err, "newsletter signups are unavailable for this deployable")
			signupTookNothing(t, e, g)
		})
	}
}

// A person can be shown what more than one organization holds, and the app's own work is not. So the
// post that the website's owner makes themself is held to the website's organization here: it takes no
// newsletter of another one, and starts nobody's membership again who is in another one by now.
func TestAPersonsOwnPostStaysInTheWebsitesOrganization(t *testing.T) {
	const address, other = "again@example.test", "v1:accounts:account:client-b"
	for name, tc := range map[string]struct {
		set      func(e *signupEngine, fx expiredSignup)
		sentence string
		restarts int
	}{
		"nothing of another one":  {func(*signupEngine, expiredSignup) {}, "", 1},
		"the newsletter's":        {func(e *signupEngine, _ expiredSignup) { e.bindings["s1"]["accountId"] = other }, errSignupUnavailable.Error(), 0},
		"the person's, meanwhile": {func(_ *signupEngine, fx expiredSignup) { fx.person["accountId"] = other }, "", 0},
	} {
		g := &fakeGate{}
		e := newSignupEngine(g)
		tc.set(e, expiredSignupOf(e, address))
		_, args := storefrontPost(address)
		_, err := signupWorker(e, g).handleSubscribe(calledBy("v1:identity:user:owner-1", "self"), args, 0)
		if tc.sentence != "" {
			refusedAs(t, err, tc.sentence)
		} else if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if restarts := e.statements("mutation restartRecipientMembership"); len(restarts) != tc.restarts || len(e.writes()) != tc.restarts {
			t.Errorf("%s: %d writes, %d of them start the membership again, want %d", name, len(e.writes()), len(restarts), tc.restarts)
		}
	}
}

func TestASignupWritesConsentRecipientAndSignupInThatOrder(t *testing.T) {
	const owner = "v1:identity:user:owner-1" // on whose record the site is
	signup, consent, recipient := signupIDsOf("subscriber@example.test")
	digest := EmailDigest("subscriber@example.test")
	for _, tc := range []struct {
		name  string
		clock time.Time
	}{
		{"on a whole second", signupNow},
		{"a fraction past it", signupNow.Add(987654321 * time.Nanosecond)},
	} {
		t.Run("an audience that asks no confirmation, the clock "+tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			w := signupWorker(e, g)
			w.now = func() time.Time { return tc.clock }
			ctx, args := storefrontPost(" Subscriber@EXAMPLE.test ")
			args["displayName"] = "  Sub Scriber "
			nodes, err := w.handleSubscribe(ctx, args, 0)
			if err != nil {
				t.Fatalf("the sign-up: %v", err)
			}
			if got := signupAnswer(t, nodes); !reflect.DeepEqual(got, map[string]any{"accepted": true}) {
				t.Errorf("the sign-up answered %v, want {accepted: true}", got)
			}
			writes := e.writes()
			var names []string
			for _, s := range writes {
				names = append(names, s.name)
			}
			if want := []string{"recordConsentGrant", "addRecipient", "recordNewsletterSignup"}; !slices.Equal(names, want) {
				t.Fatalf("the sign-up wrote %v, want %v", names, want)
			}
			// The grant names no recipient: it is written before the person,
			// and the guard reads a recipient a grant names.
			if want := map[string]any{"eventId": consent, "emailDigest": digest, "source": "signup", "occurredAt": "2026-12-15T10:00:00Z",
				"accountId": "v1:accounts:account:self", "ownerUserId": owner}; !reflect.DeepEqual(writes[0].args, want) {
				t.Errorf("the grant is %v, want %v", writes[0].args, want)
			}
			if want := map[string]any{"recipientId": recipient, "audienceId": "aud-1", "email": "subscriber@example.test", "accountId": "v1:accounts:account:self",
				"subscriptionStatus": "subscribed", "displayName": "Sub Scriber", "source": "signup", "ownerUserId": owner}; !reflect.DeepEqual(writes[1].args, want) {
				t.Errorf("the person is %v, want %v", writes[1].args, want)
			}
			want := map[string]any{
				"status": "none", "signupId": signup, "newsletterId": newsletterID("s1"), "siteId": "s1", "storeId": "store-1",
				"accountId": "v1:accounts:account:self", "audienceId": "aud-1", "recipientId": recipient,
				"emailDigest": digest, "email": "subscriber@example.test", "displayName": "Sub Scriber",
				"submissionId": args["submissionId"], "consentText": newsletterConsent,
				"consentRevision": templateStored.Format(time.RFC3339Nano), "requestedAt": "2026-12-15T10:00:00Z", "ownerUserId": owner,
			}
			if !reflect.DeepEqual(writes[2].args, want) {
				t.Errorf("the sign-up is %v, want %v", writes[2].args, want)
			}
			if !templateTime(writes[2].args["requestedAt"]).Equal(templateTime(writes[0].args["occurredAt"])) {
				t.Errorf("the sign-up was requested at %v and its consent given at %v, want one instant", writes[2].args["requestedAt"], writes[0].args["occurredAt"])
			}
		})
	}

	t.Run("an audience that asks people to confirm", func(t *testing.T) {
		g := &fakeGate{}
		e := newSignupEngine(g)
		e.audiences["aud-1"]["confirmation"] = "required"
		ctx, args := storefrontPost("subscriber@example.test")
		nodes, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
		if err != nil {
			t.Fatalf("the sign-up: %v", err)
		}
		if got := signupAnswer(t, nodes); !reflect.DeepEqual(got, map[string]any{"accepted": true}) {
			t.Errorf("the sign-up answered %v, want {accepted: true}", got)
		}
		writes := e.writes()
		if len(writes) != 2 || writes[0].name != "addRecipient" || writes[1].name != "recordNewsletterSignup" {
			t.Fatalf("the sign-up wrote %d times, want the person and the sign-up, and no grant", len(writes))
		}
		if writes[0].args["subscriptionStatus"] != "pending" || writes[0].args["recipientId"] != recipient {
			t.Errorf("the person is %v, want %s pending", writes[0].args, recipient)
		}
		if writes[1].args["requestedAt"] != "2026-12-15T10:00:00Z" || writes[1].args["recipientId"] != recipient || writes[1].args["status"] != "none" {
			t.Errorf("the sign-up is %v, want %s requested at 2026-12-15T10:00:00Z with the status none", writes[1].args, recipient)
		}
	})
}

func TestARepeatedSignupWritesNothing(t *testing.T) {
	t.Run("the sign-up written", func(t *testing.T) {
		g := &fakeGate{}
		e := newSignupEngine(g)
		w := signupWorker(e, g)
		ctx, args := storefrontPost("subscriber@example.test")
		if _, err := w.handleSubscribe(ctx, args, 0); err != nil {
			t.Fatalf("the first sign-up: %v", err)
		}
		events, writes := len(g.events()), len(e.writes())
		first := e.signupRow("subscriber@example.test")
		// The same address again, in another spelling, as a new submission
		// and as the same one.
		for _, submission := range []string{"another-submission", str(args, "submissionId")} {
			again, repeat := storefrontPost(" SUBSCRIBER@example.test")
			repeat["submissionId"] = submission
			nodes, err := w.handleSubscribe(again, repeat, 0)
			if err != nil {
				t.Fatalf("the sign-up again: %v", err)
			}
			if got := signupAnswer(t, nodes); !reflect.DeepEqual(got, map[string]any{"accepted": true}) {
				t.Errorf("the sign-up again answered %v, want {accepted: true}", got)
			}
		}
		if len(g.events()) != events || len(e.writes()) != writes {
			t.Errorf("the sign-up again asked the gate %v and wrote %d times, want no lock and no write", g.events()[events:], len(e.writes())-writes)
		}
		if got := e.signupRow("subscriber@example.test"); !reflect.DeepEqual(got, first) {
			t.Errorf("the sign-up changed from %v to %v", first, got)
		}
	})

	t.Run("the grant written, and nothing after it", func(t *testing.T) {
		g := &fakeGate{}
		e := newSignupEngine(g)
		_, consent, recipient := signupIDsOf("subscriber@example.test")
		e.consents[consent] = map[string]any{
			"id": "v1:campaigns:consentEvent:" + consent, "accountId": "v1:accounts:account:self", "kind": "grant", "source": "signup",
			"emailDigest": EmailDigest("subscriber@example.test"), "occurredAt": "2026-12-01T08:30:00Z",
		}
		ctx, args := storefrontPost("subscriber@example.test")
		if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
			t.Fatalf("the sign-up after a partial write: %v", err)
		}
		writes := e.writes()
		if len(writes) != 2 || writes[0].name != "addRecipient" || writes[1].name != "recordNewsletterSignup" {
			t.Fatalf("the sign-up wrote %d times, want the person and the sign-up, and no second grant", len(writes))
		}
		if writes[1].args["requestedAt"] != "2026-12-01T08:30:00Z" || writes[1].args["recipientId"] != recipient {
			t.Errorf("the sign-up is %v, want it requested when the consent was given, 2026-12-01T08:30:00Z, for %s", writes[1].args, recipient)
		}
	})
}

func TestASuppressedOrOptedOutAddressIsAcceptedAndWritesNothing(t *testing.T) {
	const address = "reader@example.test"
	digest := EmailDigest(address)
	for _, tc := range []struct {
		name string
		set  func(e *signupEngine)
	}{
		{"on the list every organization shares", func(e *signupEngine) {
			e.shared[digest] = map[string]any{"id": "v1:campaigns:suppression:" + digest, "reason": "bounced", "suppressedAt": "2026-11-01T00:00:00Z"}
		}},
		{"opted out of the organization", func(e *signupEngine) {
			e.optOuts[organizationSuppressionID("self", digest)] = map[string]any{"reason": "unsubscribed", "suppressedAt": "2026-11-01T00:00:00Z"}
		}},
		{"unsubscribed from the audience", func(e *signupEngine) { e.member("r-1", "Reader@Example.test", "unsubscribed") }},
		{"waiting to confirm", func(e *signupEngine) { e.member("r-1", address, "pending") }},
		{"one of two rows unsubscribed", func(e *signupEngine) {
			e.member("r-1", address, "subscribed")
			e.member("r-2", address, "unsubscribed")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			tc.set(e)
			ctx, args := storefrontPost(address)
			nodes, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
			if err != nil {
				t.Fatalf("the sign-up: %v", err)
			}
			if got := signupAnswer(t, nodes); !reflect.DeepEqual(got, map[string]any{"accepted": true}) {
				t.Errorf("the sign-up answered %v, want {accepted: true}", got)
			}
			signupTookNothing(t, e, g)
		})
	}
}

// signupCase is one post the sign-up refuses: what makes it so, and the
// sentence it is told.
type signupCase struct {
	name     string
	set      func(e *signupEngine, w *Worker, args map[string]any)
	sentence string
}

// signupInputCases are posts refused for what they say.
func signupInputCases() []signupCase {
	const sentence = "enter an email address and agree to receive the newsletter"
	address := func(v string) func(*signupEngine, *Worker, map[string]any) {
		return func(_ *signupEngine, _ *Worker, args map[string]any) { args["email"] = v }
	}
	return []signupCase{
		{"consent no", func(_ *signupEngine, _ *Worker, args map[string]any) { args["consent"] = "no" }, sentence},
		{"consent empty", func(_ *signupEngine, _ *Worker, args map[string]any) { args["consent"] = "" }, sentence},
		{"no consent", func(_ *signupEngine, _ *Worker, args map[string]any) { delete(args, "consent") }, sentence},
		{"no address", address(""), sentence},
		{"an address with no @", address("no-at-sign"), sentence},
		{"an address on a machine's own name", address("a@localhost"), sentence},
		{"an address with a space", address("a b@example.test"), sentence},
		{"an address with a second @", address("a@b@example.test"), sentence},
		{"an address with a comma", address("a,b@example.test"), sentence},
		{"an address with a semicolon", address("a;b@example.test"), sentence},
		{"an address with a less-than sign", address("a<b@example.test"), sentence},
		{"an address with a greater-than sign", address("a>b@example.test"), sentence},
		{"an address with a double quote", address(`"a"@example.test`), sentence},
		// A control character inside an address that is plausible otherwise.
		{"an address with a delete character", address("a\x7fb@example.test"), sentence},
		{"an address with an escape character", address("a\x1bb@example.test"), sentence},
		{"an address with a next-line character", address("a\u0085b@example.test"), sentence},
		{"a domain with two dots in a row", address("a@example..test"), sentence},
		{"a domain that starts with a dot", address("a@.example.test"), sentence},
		{"a domain that ends with a dot", address("a@example.test."), sentence},
		{"an address of 321 bytes", address(strings.Repeat("a", 321-len("@example.test")) + "@example.test"), sentence},
		{"a name of 121 bytes", func(_ *signupEngine, _ *Worker, args map[string]any) { args["displayName"] = strings.Repeat("n", 121) }, sentence},
		{"a name with a newline", func(_ *signupEngine, _ *Worker, args map[string]any) { args["displayName"] = "Sub\nScriber" }, sentence},
	}
}

// signupBindingCases are posts refused for what the site and its binding say.
func signupBindingCases() []signupCase {
	const unavailable = "newsletter signups are unavailable for this deployable"
	site := func(more map[string]any) func(*signupEngine, *Worker, map[string]any) {
		return func(e *signupEngine, _ *Worker, _ map[string]any) {
			for k, v := range more {
				e.sites["s1"][k] = v
			}
		}
	}
	binding := func(more map[string]any) func(*signupEngine, *Worker, map[string]any) {
		return func(e *signupEngine, _ *Worker, _ map[string]any) {
			for k, v := range more {
				e.bindings["s1"][k] = v
			}
		}
	}
	revision := func(v string) func(*signupEngine, *Worker, map[string]any) {
		return func(_ *signupEngine, _ *Worker, args map[string]any) { args["consentRevision"] = v }
	}
	archived := func(e *signupEngine, _ *Worker, _ map[string]any) { e.audiences["aud-1"]["status"] = "archived" }
	return []signupCase{
		{"no binding", func(e *signupEngine, _ *Worker, _ map[string]any) { delete(e.bindings, "s1") }, unavailable},
		{"no site", func(e *signupEngine, _ *Worker, _ map[string]any) { delete(e.sites, "s1") }, unavailable},
		{"sign-ups turned off", binding(map[string]any{"enabled": false}), unavailable},
		{"the site's forms switch off", site(map[string]any{"shopperForms": false}), unavailable},
		{"the site disabled", site(map[string]any{"status": "disabled"}), unavailable},
		{"another owner", site(map[string]any{"ownerUserId": "v1:identity:user:owner-2"}), unavailable},
		{"a binding in another organization than the site's", binding(map[string]any{"accountId": "v1:accounts:account:client-b"}), unavailable},
		// The testing address's preview store, stamped by the sites node.
		{"stamped with another store than the binding's", func(_ *signupEngine, _ *Worker, args map[string]any) { args["storeId"] = "preview-store" }, unavailable},
		{"a site bound to another store than the binding's", site(map[string]any{"binding": map[string]any{"storeId": "store-2"}}), unavailable},
		{"a form built from another revision", revision("2020-01-01T00:00:00Z"), "the signup form changed; refresh it before subscribing"},
		{"an archived audience", archived, "choose an active audience in this organization"},
		{"an organization that is not active", func(e *signupEngine, _ *Worker, _ map[string]any) { e.accounts["self"]["status"] = "archived" }, unavailable},
		{"an organization that is not there", func(e *signupEngine, _ *Worker, _ map[string]any) { delete(e.accounts, "self") }, unavailable},
		// A post on the sandbox host joins the testing list: with none, it
		// lands where a post to a binding that is off lands, and the list is
		// held to the audience's checks, refused in its own words.
		{"a sandbox post to a binding with no testing list", func(_ *signupEngine, _ *Worker, args map[string]any) { args["sandbox"] = true }, unavailable},
		{"a sandbox post to an archived testing list", func(e *signupEngine, _ *Worker, args map[string]any) {
			withTestingList(e)
			e.audiences[testingAud]["status"] = "archived"
			args["sandbox"] = true
		}, "choose an active audience in this organization for the testing list"},
		{"a sandbox post to a testing list of another organization", func(e *signupEngine, _ *Worker, args map[string]any) {
			withTestingList(e)
			e.audiences[testingAud]["accountId"] = "v1:accounts:account:client-b"
			args["sandbox"] = true
		}, "choose an active audience in this organization for the testing list"},
	}
}

func TestSignupRefusesWhatIsNotAnAffirmativeAddress(t *testing.T) {
	for _, tc := range signupInputCases() {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			w := signupWorker(e, g)
			ctx, args := storefrontPost("subscriber@example.test")
			tc.set(e, w, args)
			_, err := w.handleSubscribe(ctx, args, 0)
			refusedAs(t, err, tc.sentence)
			if ran := e.statements(""); len(ran) != 0 {
				t.Errorf("the refused post ran %d statements, first %s; want none", len(ran), ran[0].statement)
			}
			signupTookNothing(t, e, g)
		})
	}
	// The bounds themselves are taken.
	t.Run("an address of 320 bytes and a name of 120", func(t *testing.T) {
		g := &fakeGate{}
		e := newSignupEngine(g)
		ctx, args := storefrontPost(strings.Repeat("a", 320-len("@example.test")) + "@example.test")
		args["displayName"] = strings.Repeat("n", 120)
		if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
			t.Fatalf("the sign-up: %v", err)
		}
		if len(e.writes()) != 3 {
			t.Errorf("the sign-up wrote %d times, want 3", len(e.writes()))
		}
	})
}

func TestTheBindingDecidesWhetherASignupIsTaken(t *testing.T) {
	for _, tc := range signupBindingCases() {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			w := signupWorker(e, g)
			ctx, args := storefrontPost("subscriber@example.test")
			tc.set(e, w, args)
			_, err := w.handleSubscribe(ctx, args, 0)
			refusedAs(t, err, tc.sentence)
			signupTookNothing(t, e, g)
		})
	}
}

// The organization may be closed while a post waits for its locks. It is asked
// again under them, and the post writes nothing.
func TestASignupWhoseOrganizationIsClosedMeanwhileWritesNothing(t *testing.T) {
	g := &fakeGate{}
	e := newSignupEngine(g)
	w := signupWorker(e, g)
	w.hold = func(ctx context.Context, keys ...string) (gateHold, error) {
		e.mu.Lock()
		e.accounts["self"]["status"] = "archived"
		e.mu.Unlock()
		return g.hold(ctx, keys...)
	}
	ctx, args := storefrontPost("subscriber@example.test")
	_, err := w.handleSubscribe(ctx, args, 0)
	refusedAs(t, err, errSignupUnavailable.Error())
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("the post wrote %s, want nothing", writes[0].name)
	}
}

// signupFailAt is an engine that fails the statement numbered at, counted
// from zero, and gives every other to its signupEngine.
type signupFailAt struct {
	*signupEngine
	at int64
	n  atomic.Int64
}

func (f *signupFailAt) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	if f.n.Add(1)-1 == f.at {
		return nil, errors.New("the node could not answer")
	}
	return f.signupEngine.Execute(ctx, statement)
}

func TestSignupErrorsNeverCarrySubmittedValues(t *testing.T) {
	const address, name = "sentinel-addr@example.test", "Sentinel Name"
	revision := templateStored.Format(time.RFC3339Nano)
	// clean fails the test if err, or anything the sign-up logged, holds what
	// was posted.
	clean := func(t *testing.T, err error, logged *bytes.Buffer, posted map[string]any) {
		t.Helper()
		if err == nil {
			t.Fatal("the post was taken, want an error")
		}
		for _, text := range []string{err.Error(), logged.String()} {
			if strings.Contains(strings.ToLower(text), "sentinel") || strings.Contains(text, revision) ||
				str(posted, "consentRevision") != "" && strings.Contains(text, str(posted, "consentRevision")) {
				t.Errorf("an error or a log line holds what was posted: %q", text)
			}
		}
	}
	// post runs one post of the sentinel address and name on e, changed by
	// set on inner, the signupEngine e is or wraps, and answers what it
	// logged, what it posted and its error.
	post := func(e Engine, g *fakeGate, set func(*signupEngine, *Worker, map[string]any), inner *signupEngine) (*bytes.Buffer, map[string]any, error) {
		w := signupWorker(e, g)
		var logged bytes.Buffer
		w.logger = slog.New(slog.NewTextHandler(&logged, nil))
		ctx, args := storefrontPost(address)
		args["displayName"] = name
		if set != nil {
			set(inner, w, args)
		}
		// A case that changed the address or the name keeps a sentinel in
		// it, so what it refuses is still what was posted.
		if v := str(args, "email"); v != "" && !strings.Contains(v, "sentinel") {
			args["email"] = "sentinel-" + v
		}
		if v := str(args, "displayName"); !strings.Contains(v, "Sentinel") {
			args["displayName"] = name + " " + v
		}
		_, err := w.handleSubscribe(ctx, args, 0)
		return &logged, args, err
	}

	for _, tc := range append(signupInputCases(), signupBindingCases()...) {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			logged, posted, err := post(e, g, tc.set, e)
			clean(t, err, logged, posted)
		})
	}

	// A failure of each statement a whole sign-up runs, one at a time.
	g := &fakeGate{}
	whole := newSignupEngine(g)
	if _, _, err := post(whole, g, nil, whole); err != nil {
		t.Fatalf("the whole sign-up: %v", err)
	}
	ran := whole.statements("")
	if len(whole.writes()) != 3 {
		t.Fatalf("the whole sign-up wrote %d times, want 3", len(whole.writes()))
	}
	for i, s := range ran {
		t.Run("a failure of "+s.kind+" "+s.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			logged, posted, err := post(&signupFailAt{signupEngine: e, at: int64(i)}, g, nil, e)
			clean(t, err, logged, posted)
		})
	}
}

func TestMaxAudienceComesFromTheEnvironment(t *testing.T) {
	const name = "MEMQL_CAMPAIGNS_MAX_AUDIENCE"
	t.Setenv(name, "")
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
	if got := maxAudienceFromEnv(); got != 250000 {
		t.Errorf("unset, the ceiling is %d, want 250000", got)
	}
	for _, tc := range []struct {
		value string
		want  int
	}{{"0", 250000}, {"-5", 250000}, {"x", 250000}, {"1000", 1000}} {
		t.Setenv(name, tc.value)
		if got := maxAudienceFromEnv(); got != tc.want {
			t.Errorf("%s=%q gives the ceiling %d, want %d", name, tc.value, got, tc.want)
		}
	}
}

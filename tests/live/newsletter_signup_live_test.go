//go:build live

package live

// newsletter_signup_live_test.go -- a site's newsletter form on a fresh
// instance. The owner binds a live storefront to an audience of its
// organization with os-deploy newsletter, which prints the revision the form
// sends as consentRevision; the same binding again prints the same one. The
// binding leaves the site's switch alone, and no client writes a binding or a
// sign-up itself. With the switch on, the storefront's form, posted as the
// client's page posts it through two sites nodes, signs a person up once. On
// the site's testing address it signs them up to the binding's testing list,
// and with none it writes nothing.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/deployables/sites"
)

func TestNewsletterSignupLive(t *testing.T) { eachWay(t, testNewsletterSignupLive) }

func testNewsletterSignupLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "newsletter sign-up"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	bff, _, api := startSourceTestNode(t, ctx, "bff")
	// The sites node takes every post the test makes.
	t.Setenv("MEMQL_SHOPPER_FORM_RATE_PER_MINUTE", "1000")
	_, public, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	developer := helps(t, ctx, identity, owner, "campaigns/see", "deployables/see")
	developer.connect(t, ctx, api)
	mutate := func(name string, args map[string]any) {
		t.Helper()
		owner.mustRows(t, ctx, name, call(t, "mutation "+name, args))
	}
	bare := func(v any) string { return memql.BareShortId(fmt.Sprint(v)) }
	// Every check of what a post wrote, or left alone, reads as the owner
	// in the API node, fresh (newsletterLive.readFresh).
	me := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(me) != 1 {
		t.Fatalf("the owner reads itself as %v", me)
	}
	nl := newsletterLive{binary: binary, api: api, node: bff, owner: owner, ownerID: fmt.Sprint(me[0]["id"]), people: []*livePerson{owner, developer}}
	ownerCtx := nl.ownerContext(ctx)
	// instant is a time a row read there holds: a row's own times come as
	// time.Time, the times the app wrote as RFC 3339 text.
	instant := func(v any) (time.Time, error) {
		if at, ok := v.(time.Time); ok {
			return at, nil
		}
		return time.Parse(time.RFC3339Nano, fmt.Sprint(v))
	}

	// 1. A live storefront in self with a candidate for its sandbox, bound to
	// a live store, with a development store beside it. Its switch is off.
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	const siteID, host = "news-shop", "news-shop.example.test"
	const liveStore, previewStore = "news-live-store", "news-preview-store"
	live, err := sites.UploadBundle(ctx, files, siteID, map[string][]byte{"index.html": []byte("live version")})
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := sites.UploadBundle(ctx, files, siteID, map[string][]byte{"index.html": []byte("candidate")})
	if err != nil {
		t.Fatal(err)
	}
	mutate("createSite", map[string]any{"siteId": siteID, "hostname": host, "accountId": "self", "kind": "shopify_storefront", "bundleRef": live, "status": "live"})
	mutate("setSiteCandidate", map[string]any{"siteId": siteID, "candidateRef": candidate})
	mutate("createStore", map[string]any{"storeId": liveStore, "domain": liveStore + ".example.test"})
	mutate("createStore", map[string]any{"storeId": previewStore, "domain": previewStore + ".example.test", "isDevelopment": true})
	mutate("updateSiteStoreBinding", map[string]any{"siteId": siteID, "storeId": liveStore})

	// Each organization's newsletter asks people to confirm.
	audience := nl.audienceOf(t, ctx, "self", "newsletter", "required")
	elsewhere := "nobodys-audience" // where places decide there is no other organization
	if !auth.PlacesDecide() {
		owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", map[string]any{"accountId": "client-b", "name": "Second organization"}))
		elsewhere = nl.audienceOf(t, ctx, "client-b", "newsletter", "required")
	}

	const sentence = "Yes, email me news and offers. I can unsubscribe anytime."
	consent := filepath.Join(t.TempDir(), "consent.txt")
	if err := os.WriteFile(consent, []byte("  "+sentence+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Another organization's audience is refused, and so is a developer;
	// neither leaves a binding. The command prints the instance's refusal and
	// its reference.
	const refusedByTheInstance = "the instance refused or could not complete the operation; reference ERR-"
	if _, said, err := nl.bind(t, ctx, owner, siteID, elsewhere, consent); err == nil || !strings.HasPrefix(said, refusedByTheInstance) {
		t.Fatalf("newsletter with client-b's audience: %v %q, want the instance's refusal", err, said)
	}
	if _, said, err := nl.bind(t, ctx, developer, siteID, audience, consent); err == nil || !strings.HasPrefix(said, refusedByTheInstance) {
		t.Fatalf("newsletter as a developer: %v %q, want the instance's refusal", err, said)
	}
	if rows := nl.binding(t, ctx, siteID); len(rows) != 0 {
		t.Fatalf("after both refusals, newsletterForSite answers %v", rows)
	}

	// 3. The owner binds the site. The binding holds the sentence, trimmed,
	// and the live store, and the site's switch stays off.
	saved, said, err := nl.bind(t, ctx, owner, siteID, audience, consent)
	if err != nil {
		t.Fatalf("newsletter as the owner: %v: %s", err, said)
	}
	revision, _ := saved["revision"].(string)
	stamped, err := time.Parse(time.RFC3339Nano, revision)
	if err != nil || len(saved) != 5 || saved["siteId"] != siteID || saved["newsletterId"] == "" || saved["enabled"] != true || saved["testingAudienceId"] != "" {
		t.Fatalf("newsletter printed %v, want {siteId, newsletterId, revision, enabled: true, testingAudienceId: \"\"}", saved)
	}
	held := func(what string) {
		t.Helper()
		rows := nl.binding(t, ctx, siteID)
		if len(rows) != 1 || rows[0]["consentText"] != sentence || bare(rows[0]["storeId"]) != liveStore || bare(rows[0]["audienceId"]) != audience ||
			rows[0]["enabled"] != true || bare(rows[0]["id"]) != saved["newsletterId"] {
			t.Fatalf("%s, newsletterForSite answers %v", what, rows)
		}
		if at, err := instant(rows[0]["createdAt"]); err != nil || !at.Equal(stamped) {
			t.Fatalf("%s, the binding's createdAt %v is not the printed revision %s", what, rows[0]["createdAt"], revision)
		}
	}
	held("once bound")
	site := owner.mustRows(t, ctx, "siteById", call(t, "query siteById", map[string]any{"siteId": siteID}))
	if len(site) != 1 || site[0]["shopperForms"] == true {
		t.Fatalf("siteById answers %v, want the switch still off", site)
	}
	// The client's wire answers what the same post to /_memql/nothing answers:
	// a plain 404. The sign-up form is declared, so this 404 is the switch's:
	// a site whose switch is off answers its forms as a path it never had.
	form := url.Values{"email": {"reader@example.test"}, "consent": {"yes"}, "consentRevision": {revision}}.Encode()
	posted := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + host}
	signup := askSite(t, ctx, public, host, http.MethodPost, "/_memql/forms/campaigns/subscribe", form, posted)
	other := askSite(t, ctx, public, host, http.MethodPost, "/_memql/nothing", form, posted)
	signup.header.Del("Date")
	other.header.Del("Date")
	if other.code != http.StatusNotFound || signup.code != other.code || !bytes.Equal(signup.body, other.body) || !reflect.DeepEqual(signup.header, other.header) {
		t.Fatalf("POST /_memql/forms/campaigns/subscribe = %d %v %q, want what POST /_memql/nothing answers: %d %v %q",
			signup.code, signup.header, signup.body, other.code, other.header, other.body)
	}
	again, said, err := nl.bind(t, ctx, owner, siteID, audience, consent)
	if err != nil || !reflect.DeepEqual(again, saved) {
		t.Fatalf("newsletter again printed %v (%v %q), want %v", again, err, said, saved)
	}
	held("bound again")
	t.Logf("newsletter printed %v, and the same again; the switch is off and the sign-up post answers 404", saved)

	// 4. No client writes a binding or a sign-up itself: both mutations are
	// server-only. Engine alpha.6 answers a client's call of one with the
	// public code Internal and a reference, and nothing is written.
	refused := func(name string, args map[string]any) {
		t.Helper()
		_, err := owner.queries.ExecuteNamed(ctx, name, call(t, "mutation "+name, args))
		var reply *client.QueryError
		if !errors.As(err, &reply) {
			t.Fatalf("mutation %s from the owner's client: %v, want a refusal", name, err)
		}
		if reply.Code != "Internal" || !engineReference.MatchString(reply.Reference) {
			t.Fatalf("mutation %s from the owner's client answered the code %q and the reference %q, want Internal and a public reference",
				name, reply.Code, reply.Reference)
		}
	}
	newsletter := fmt.Sprint(saved["newsletterId"])
	now := time.Now().UTC().Format(time.RFC3339Nano)
	refused("configureNewsletter", map[string]any{
		"newsletterId": newsletter, "accountId": "self", "siteId": siteID, "storeId": liveStore, "audienceId": audience,
		"consentText": "A sentence nobody saved here.", "enabled": false, "versionTime": now,
	})
	refused("recordNewsletterSignup", map[string]any{
		"signupId": "forged-signup", "accountId": "self", "newsletterId": newsletter, "siteId": siteID, "storeId": liveStore,
		"audienceId": audience, "recipientId": "forged-recipient", "email": "reader@example.test", "emailDigest": strings.Repeat("0", 64),
		"submissionId": "forged-submission", "consentText": sentence, "consentRevision": revision, "requestedAt": now,
	})
	held("after the client's writes")
	if rows := nl.readFresh(t, ctx, "newsletterSignupById", map[string]any{"signupId": "forged-signup"}); len(rows) != 0 {
		t.Fatalf("the client's sign-up reads back: %v", rows)
	}

	// A second sites node, B, that takes one post a minute from one address
	// for one site. Each node keeps its own count.
	t.Setenv("MEMQL_SHOPPER_FORM_RATE_PER_MINUTE", "1")
	_, publicB := startNewsletterSitesNode(t, ctx, "source-test-sites-b")

	// The sign-up's ids, by the formulas the app derives them with, and the
	// rows the owner reads back.
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	signupOf := func(audienceID, address string) string {
		return hash("newsletter-signup\x00" + bare(audienceID) + "\x00" + address)
	}
	read := func(name, key, value string) []client.Row {
		t.Helper()
		return nl.readFresh(t, ctx, name, map[string]any{key: value})
	}
	signups := func(address string) []client.Row {
		t.Helper()
		return read("newsletterSignupById", "signupId", signupOf(audience, address))
	}
	// The client's wire: a native form post of the page at the site's own
	// address, through a sites node, answered by the 303 the page follows.
	const subscribe = "/_memql/forms/campaigns/subscribe"
	signUp := func(public string, values url.Values) shopperAnswer {
		t.Helper()
		return askSite(t, ctx, public, host, http.MethodPost, subscribe, values.Encode(), posted)
	}
	signupForm := func(address, revision string) url.Values {
		return url.Values{"email": {address}, "consent": {"yes"}, "consentRevision": {revision}}
	}
	answered := func(what string, got shopperAnswer, location string) {
		t.Helper()
		if got.code != http.StatusSeeOther || got.header.Get("Location") != location {
			t.Fatalf("%s answered %d to %q (%s), want 303 to %s", what, got.code, got.header.Get("Location"), got.header.Get("X-Memql-Shopper-Refusal"), location)
		}
	}
	none := func(what, address string) {
		t.Helper()
		if rows := signups(address); len(rows) != 0 {
			t.Fatalf("after %s, the sign-up of %s reads back: %v", what, address, rows)
		}
	}

	// 5. The switch on, a person signs up through the client's form. What a
	// page could forge beside the form's fields is dropped or stamped over:
	// the sign-up is the binding's, in the binding's organization and store, on
	// the site's owner's record. The audience asks people to confirm, so
	// the person waits for that, and no consent is recorded yet.
	if out, said, err := nl.osDeploy(t, ctx, owner, "shopper-forms", "--site", siteID, "--state", "on"); err != nil || out["shopperForms"] != true {
		t.Fatalf("shopper-forms on printed %v: %v %s", out, err, said)
	}
	forged := signupForm(" Subscriber@Example.test ", revision)
	forged.Set("audienceId", elsewhere)
	forged.Set("accountId", "client-b")
	forged.Set("storeId", "forged")
	forged.Set("siteId", "other")
	first := signUp(public, forged)
	answered("the sign-up", first, "/newsletter/thank-you")
	if first.header.Get("Cache-Control") != "no-store" {
		t.Errorf("the sign-up's answer is cached as %q, want no-store", first.header.Get("Cache-Control"))
	}
	signed := signups("subscriber@example.test")
	if len(signed) != 1 || signed[0]["status"] != "none" || bare(signed[0]["accountId"]) != "self" || bare(signed[0]["audienceId"]) != bare(audience) ||
		bare(signed[0]["storeId"]) != liveStore || bare(signed[0]["siteId"]) != siteID || signed[0]["consentText"] != sentence ||
		signed[0]["email"] != "subscriber@example.test" || bare(signed[0]["ownerUserId"]) != bare(site[0]["ownerUserId"]) {
		t.Fatalf("the sign-up reads back %v, want it none in self, for the binding's audience and store, on the record of the site's owner %v", signed, site[0]["ownerUserId"])
	}
	if at, err := instant(signed[0]["consentRevision"]); err != nil || !at.Equal(stamped) {
		t.Fatalf("the sign-up's consentRevision %v is not the printed revision %s", signed[0]["consentRevision"], revision)
	}
	subscriber := signupOf(audience, "subscriber@example.test")
	person := read("recipientById", "recipientId", hash("newsletter-recipient\x00"+subscriber))
	if len(person) != 1 || person[0]["subscriptionStatus"] != "pending" || person[0]["source"] != "signup" || person[0]["email"] != "subscriber@example.test" {
		t.Fatalf("the person reads back %v, want subscriber@example.test pending from the sign-up", person)
	}
	if rows := read("newsletterConsentById", "eventId", hash("newsletter-consent\x00"+subscriber)); len(rows) != 0 {
		t.Fatalf("a sign-up waiting to be confirmed recorded consent: %v", rows)
	}

	// 6. The same post again: the same thank-you, and nothing more is
	// written.
	answered("the sign-up again", signUp(public, forged), "/newsletter/thank-you")
	if again := signups("subscriber@example.test"); len(again) != 1 || again[0]["submissionId"] != signed[0]["submissionId"] {
		t.Fatalf("after the sign-up again, the sign-up reads back %v, want the first submission %v", again, signed[0]["submissionId"])
	}
	mailbox := func(address string) []client.Row {
		t.Helper()
		return nl.readFresh(t, ctx, "recipientInAudienceByDigest", map[string]any{"audienceId": audience, "emailDigest": campaigns.EmailDigest(address)})
	}
	if rows := mailbox("subscriber@example.test"); len(rows) != 1 {
		t.Fatalf("after the sign-up again, the audience holds %d rows for the address, want one", len(rows))
	}

	// 7. One address, posted at once through A and through B: both are
	// thanked, and the audience holds the person once.
	var raced [2]shopperAnswer
	var wg sync.WaitGroup
	for i, node := range []string{public, publicB} {
		wg.Go(func() { raced[i] = signUp(node, signupForm("race@example.test", revision)) })
	}
	wg.Wait()
	answered("the sign-up through A", raced[0], "/newsletter/thank-you")
	answered("the sign-up through B", raced[1], "/newsletter/thank-you")
	if rows := signups("race@example.test"); len(rows) != 1 {
		t.Fatalf("after the race, %d sign-ups read back, want one", len(rows))
	}
	if rows := mailbox("race@example.test"); len(rows) != 1 {
		t.Fatalf("after the race, the audience holds %d rows for the address, want one", len(rows))
	}

	// 8. B has taken its one post of the minute from this address: the next
	// is refused there before it is read.
	limited := signUp(publicB, signupForm("limit@example.test", revision))
	if limited.code != http.StatusTooManyRequests || limited.header.Get("X-Memql-Shopper-Refusal") != "rate_limited" {
		t.Fatalf("a second post through B answered %d with the refusal %q, want 429 rate_limited", limited.code, limited.header.Get("X-Memql-Shopper-Refusal"))
	}
	none("a post past B's limit", "limit@example.test")

	// 9. What the form refuses lands on the problem page with nothing
	// written: a field that breaks its rule there as invalid, a post the
	// sign-up refuses as failed.
	long := strings.Repeat("a", 321-len("@example.test")) + "@example.test"
	for _, tc := range []struct {
		name, address string
		values        url.Values
		reason        string
	}{
		{"no consent", "noconsent@example.test", url.Values{"email": {"noconsent@example.test"}, "consentRevision": {revision}}, "invalid"},
		{"consent no", "consentno@example.test", url.Values{"email": {"consentno@example.test"}, "consent": {"no"}, "consentRevision": {revision}}, "invalid"},
		{"an address of 321 bytes", long, signupForm(long, revision), "invalid"},
		{"another revision", "older@example.test", signupForm("older@example.test", "2020-01-01T00:00:00Z"), "failed"},
		{"an address with no @", "no-at-sign", signupForm("no-at-sign", revision), "failed"},
	} {
		answered(tc.name, signUp(public, tc.values), "/newsletter/problem?reason="+tc.reason)
		none(tc.name, tc.address)
	}

	// 10. An address the organization may not mail, and one that left the
	// audience, both made through the API node's Store as TestCampaignsLive
	// makes them: each is thanked as anyone is, nothing is written, and
	// nobody is subscribed again.
	front := campaigns.NewStore(bff.Engine())
	if err := front.RecordOrganizationSuppression(ctx, "self", campaigns.EmailDigest("blocked@example.test"), "unsubscribed", "example.test", ""); err != nil {
		t.Fatalf("recording self's opt-out: %v", err)
	}
	if err := front.AddRecipient(ownerCtx, "gone-one", audience, "gone@example.test", "", "manual", "self", "subscribed", nil); err != nil {
		t.Fatalf("adding gone@example.test: %v", err)
	}
	if err := front.SetRecipientSubscription(auth.ContextWithCallAccount(ownerCtx, "self"), "gone-one", "unsubscribed", time.Now()); err != nil {
		t.Fatalf("unsubscribing gone@example.test: %v", err)
	}
	for _, address := range []string{"blocked@example.test", "gone@example.test"} {
		answered("the sign-up of "+address, signUp(public, signupForm(address, revision)), "/newsletter/thank-you")
		none("the sign-up of "+address, address)
	}
	if gone, found, err := front.RecipientByID(ownerCtx, "gone-one"); err != nil || !found || gone.SubscriptionStatus != "unsubscribed" {
		t.Fatalf("after the sign-up, gone@example.test reads back %+v %v %v, want it unsubscribed", gone, found, err)
	}

	// 11. The site's testing address. With no store of its own it takes no
	// post; once it previews a store of its own, that store is not the
	// binding's, and the post lands on the problem page with nothing
	// written. A pass admits the sandbox as it was when entered, so the
	// change takes a new one.
	sandbox := sites.SandboxPrefix + host
	sandboxPost := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + sandbox}
	pass := sandboxPass(t, ctx, public, sandbox, owner)
	storeless := askSite(t, ctx, public, sandbox, http.MethodPost, subscribe, signupForm("sandbox@example.test", revision).Encode(), sandboxPost, pass...)
	if storeless.code != http.StatusNotFound || storeless.header.Get("X-Memql-Shopper-Refusal") != "not_available" {
		t.Fatalf("a post at %s with no preview store answered %d with the refusal %q, want 404 not_available", sandbox, storeless.code, storeless.header.Get("X-Memql-Shopper-Refusal"))
	}
	mutate("updateSitePreviewBinding", map[string]any{"siteId": siteID, "storeId": previewStore})
	pass = sandboxPass(t, ctx, public, sandbox, owner)
	previewed := askSite(t, ctx, public, sandbox, http.MethodPost, subscribe, signupForm("sandbox@example.test", revision).Encode(), sandboxPost, pass...)
	answered("a post at "+sandbox, previewed, "/newsletter/problem?reason=failed")
	none("a post at "+sandbox, "sandbox@example.test")

	// 12. A signed-in person who is not the site's owner calls the builtin
	// with everything the form would stamp: refused, and nothing written.
	_, err = developer.queries.ExecuteNamed(ctx, "campaignSubscribe", call(t, "builtin campaignSubscribe", map[string]any{
		"siteId": siteID, "storeId": liveStore, "submissionId": "direct-submission", "email": "direct@example.test", "consent": "yes", "consentRevision": revision,
	}))
	var direct *client.QueryError
	if !errors.As(err, &direct) || direct.Code != "InvalidArgument" || !engineReference.MatchString(direct.Reference) {
		t.Fatalf("campaignSubscribe from the developer's client: %v, want the code InvalidArgument and a public reference", err)
	}
	none("the developer's call", "direct@example.test")

	// 13. Another process holds the site's lock. A post waits the Engine's
	// six seconds for it and lands on the problem page with nothing written;
	// once the lock is given back, the same post is taken.
	gates, err := database.NewGatePool(os.Getenv("MEMQL_DATABASE_DSN"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gates.Close() })
	holder, err := memql.AcquireGateHold(ctx, gates, 0, "campaign-newsletter:site:"+siteID)
	if err != nil {
		t.Fatalf("holding the site's lock: %v", err)
	}
	began := time.Now()
	answered("a post while another holds the site's lock", signUp(public, signupForm("busy@example.test", revision)), "/newsletter/problem?reason=failed")
	waited := time.Since(began)
	if waited < 5*time.Second {
		t.Errorf("the post gave up on the site's lock after %s, want the Engine's six seconds", waited)
	}
	none("a post while another holds the site's lock", "busy@example.test")
	holder.Release()
	answered("the post once the lock is given back", signUp(public, signupForm("busy@example.test", revision)), "/newsletter/thank-you")
	if rows := signups("busy@example.test"); len(rows) != 1 {
		t.Fatalf("once the lock was given back, %d sign-ups read back, want one", len(rows))
	}

	// 14. A changed sentence is a new revision: a page built from the old one
	// lands on the problem page with nothing written, one built from the new
	// is taken. Sign-ups turned off, a post with the current revision lands
	// on the problem page, and the site's switch stays on.
	if err := os.WriteFile(consent, []byte("Yes, email me the newsletter. I can unsubscribe anytime.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, said, err := nl.bind(t, ctx, owner, siteID, audience, consent)
	if err != nil || changed["revision"] == revision {
		t.Fatalf("newsletter with a changed sentence printed %v (%v %q), want a new revision", changed, err, said)
	}
	fresh := fmt.Sprint(changed["revision"])
	answered("a page built from the old revision", signUp(public, signupForm("old-page@example.test", revision)), "/newsletter/problem?reason=failed")
	none("a page built from the old revision", "old-page@example.test")
	answered("a page built from the new revision", signUp(public, signupForm("new-page@example.test", fresh)), "/newsletter/thank-you")
	if rows := signups("new-page@example.test"); len(rows) != 1 || rows[0]["consentText"] != "Yes, email me the newsletter. I can unsubscribe anytime." {
		t.Fatalf("a page built from the new revision signed up %v, want one sign-up with the new sentence", rows)
	}
	off, said, err := nl.osDeploy(t, ctx, owner, "newsletter", "--site", siteID, "--audience", audience, "--consent-file", consent, "--state", "off")
	if err != nil || off["enabled"] != false {
		t.Fatalf("newsletter --state off printed %v (%v %q)", off, err, said)
	}
	answered("a post with sign-ups off", signUp(public, signupForm("off@example.test", fmt.Sprint(off["revision"]))), "/newsletter/problem?reason=failed")
	none("a post with sign-ups off", "off@example.test")
	if rows := read("siteById", "siteId", siteID); len(rows) != 1 || rows[0]["shopperForms"] != true {
		t.Fatalf("after sign-ups were turned off, siteById answers %v, want the switch still on", rows)
	}

	// 15. Bound to an audience that asks no confirmation, a sign-up records
	// the person's consent, which names no recipient and was given when the
	// sign-up was requested, and subscribes the person at once.
	open := nl.audienceOf(t, ctx, "self", "open", "none")
	reopened, said, err := nl.bind(t, ctx, owner, siteID, open, consent)
	if err != nil {
		t.Fatalf("newsletter with an audience that asks no confirmation: %v: %s", err, said)
	}
	answered("the sign-up to an open audience", signUp(public, signupForm("open@example.test", fmt.Sprint(reopened["revision"]))), "/newsletter/thank-you")
	opened := signupOf(open, "open@example.test")
	joined := read("newsletterSignupById", "signupId", opened)
	grant := read("newsletterConsentById", "eventId", hash("newsletter-consent\x00"+opened))
	if len(joined) != 1 || len(grant) != 1 {
		t.Fatalf("the sign-up to an open audience reads back %v with the consent %v, want one of each", joined, grant)
	}
	if grant[0]["kind"] != "grant" || grant[0]["source"] != "signup" || grant[0]["emailDigest"] != campaigns.EmailDigest("open@example.test") ||
		bare(grant[0]["accountId"]) != "self" || grant[0]["recipientId"] != nil && grant[0]["recipientId"] != "" {
		t.Fatalf("the consent reads back %v, want a grant from the sign-up in self naming no recipient", grant[0])
	}
	requested, err := instant(joined[0]["requestedAt"])
	given, err2 := instant(grant[0]["occurredAt"])
	if err != nil || err2 != nil || !requested.Equal(given) {
		t.Fatalf("the sign-up was requested at %v and the consent given at %v, want one instant", joined[0]["requestedAt"], grant[0]["occurredAt"])
	}
	if person := read("recipientById", "recipientId", hash("newsletter-recipient\x00"+opened)); len(person) != 1 || person[0]["subscriptionStatus"] != "subscribed" {
		t.Fatalf("the person reads back %v, want subscribed", person)
	}

	// 16. Sign-ups on the site's testing address join a list of their own.
	// Testing and production are one site on one store, so the preview
	// binding names the live store, as the binding does. With a testing list
	// named, a post with a pass at the testing address joins it and never the
	// newsletter, and a post at the site's own address joins the newsletter
	// and never the testing list. Run again without the testing list, the
	// newsletter clears it at a new revision, and the testing address's post
	// lands on the problem page with nothing written.
	mutate("updateSitePreviewBinding", map[string]any{"siteId": siteID, "storeId": liveStore})
	trial := nl.audienceOf(t, ctx, "self", "newsletter-testing", "required")
	tested, said, err := nl.osDeploy(t, ctx, owner, "newsletter", "--site", siteID, "--audience", audience, "--testing-audience", trial,
		"--consent-file", consent, "--state", "on")
	if err != nil || len(tested) != 5 || tested["enabled"] != true || tested["testingAudienceId"] != bare(trial) {
		t.Fatalf("newsletter --testing-audience printed %v (%v %q), want {siteId, newsletterId, revision, enabled: true, testingAudienceId: %s}", tested, err, said, bare(trial))
	}
	testRevision := fmt.Sprint(tested["revision"])
	if rows := nl.binding(t, ctx, siteID); len(rows) != 1 || rows[0]["testingAudienceId"] != bare(trial) || bare(rows[0]["audienceId"]) != bare(audience) {
		t.Fatalf("with a testing list, newsletterForSite answers %v, want the testing list %s, bare, beside the audience %s", rows, bare(trial), audience)
	}
	pass = sandboxPass(t, ctx, public, sandbox, owner)
	trialPost := func(address, revision string) shopperAnswer {
		t.Helper()
		return askSite(t, ctx, public, sandbox, http.MethodPost, subscribe, signupForm(address, revision).Encode(), sandboxPost, pass...)
	}
	tryouts := func(address string) []client.Row {
		t.Helper()
		return read("newsletterSignupById", "signupId", signupOf(trial, address))
	}
	answered("a post at "+sandbox+" with a testing list", trialPost("trial@example.test", testRevision), "/newsletter/thank-you")
	tried := tryouts("trial@example.test")
	if len(tried) != 1 || bare(tried[0]["audienceId"]) != bare(trial) || bare(tried[0]["storeId"]) != liveStore || bare(tried[0]["siteId"]) != siteID {
		t.Fatalf("the sign-up at %s reads back %v, want it in the testing list, for the live store", sandbox, tried)
	}
	tester := read("recipientById", "recipientId", hash("newsletter-recipient\x00"+signupOf(trial, "trial@example.test")))
	if len(tester) != 1 || bare(tester[0]["audienceId"]) != bare(trial) || tester[0]["subscriptionStatus"] != "pending" {
		t.Fatalf("the person signed up at %s reads back %v, want them pending in the testing list", sandbox, tester)
	}
	none("a post at "+sandbox+" with a testing list", "trial@example.test")
	answered("a post at "+host+" with a testing list", signUp(public, signupForm("visitor@example.test", testRevision)), "/newsletter/thank-you")
	if rows := signups("visitor@example.test"); len(rows) != 1 {
		t.Fatalf("a post at %s with a testing list signed up %v, want one sign-up to the newsletter", host, rows)
	}
	if rows := tryouts("visitor@example.test"); len(rows) != 0 {
		t.Fatalf("a post at %s joined the testing list: %v", host, rows)
	}

	cleared, said, err := nl.bind(t, ctx, owner, siteID, audience, consent)
	if err != nil || cleared["revision"] == tested["revision"] || cleared["testingAudienceId"] != "" {
		t.Fatalf("newsletter without --testing-audience printed %v (%v %q), want a new revision and no testing list", cleared, err, said)
	}
	if rows := nl.binding(t, ctx, siteID); len(rows) != 1 || rows[0]["testingAudienceId"] != nil && rows[0]["testingAudienceId"] != "" {
		t.Fatalf("without a testing list, newsletterForSite answers %v, want none", rows)
	}
	for _, address := range []string{"trial@example.test", "trial-again@example.test"} {
		answered("a post at "+sandbox+" with no testing list", trialPost(address, fmt.Sprint(cleared["revision"])), "/newsletter/problem?reason=failed")
		none("a post at "+sandbox+" with no testing list", address)
	}
	if again := tryouts("trial@example.test"); len(again) != 1 || again[0]["submissionId"] != tried[0]["submissionId"] {
		t.Fatalf("with no testing list, the sign-up at %s reads back %v, want the first one alone", sandbox, again)
	}
	if rows := tryouts("trial-again@example.test"); len(rows) != 0 {
		t.Fatalf("with no testing list, a post at %s joined it: %v", sandbox, rows)
	}
	t.Logf("a post at %s joined the testing list and not the newsletter; with none, it wrote nothing", sandbox)
	t.Logf("the form signed up a person once through two sites nodes; refused, opted-out, limited, locked and stale posts wrote nothing; the lock waited %s", waited)
}

// newsletterLive is what the newsletter's live checks act through, kept
// apart from TestNewsletterSignupLive so a live test that starts as it does
// uses the same ones: the deployment command and the API node it calls, the
// owner, and the people whose tokens nothing the command prints may hold.
type newsletterLive struct {
	binary  string        // the deployment command, built by make test-live
	api     string        // the API node's gRPC address, which the command calls
	node    *app.Node     // the API node, where a check reads
	owner   *livePerson   // who declares the organizations' audiences
	ownerID string        // the owner's user id, as currentUser answers it
	people  []*livePerson // whose tokens nothing the command prints may hold
}

// osDeploy runs the command as person: the one JSON object it printed, or
// what it printed to say why it failed. It never prints a token.
func (n newsletterLive) osDeploy(t *testing.T, ctx context.Context, person *livePerson, args ...string) (map[string]any, string, error) {
	t.Helper()
	cmd := exec.CommandContext(ctx, n.binary, args...)
	cmd.Env = []string{"MEMQL_ENDPOINT=" + n.api, "MEMQL_ACCESS_TOKEN=" + person.token}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	for _, someone := range n.people {
		if strings.Contains(stdout.String(), someone.token) || strings.Contains(stderr.String(), someone.token) {
			t.Fatalf("os-deploy %s printed a token", args[0])
		}
	}
	if err != nil {
		return nil, strings.TrimSpace(stderr.String()), err
	}
	var out map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("os-deploy %s printed %q: %v", args[0], stdout.String(), err)
	}
	return out, "", nil
}

// ownerContext is ctx as the owner, as a check reads in the API node.
func (n newsletterLive) ownerContext(ctx context.Context) context.Context {
	return auth.ContextWithAccess(auth.ContextWithUserActor(ctx, n.ownerID), &auth.AccessContext{UserId: n.ownerID, Role: auth.RoleOwner})
}

// readFresh answers the query name as the owner reads it in the API node,
// fresh: a sites node's write evicts the API node's cached answers only by an
// asynchronous broadcast, so a read through the owner's client could pass on
// an answer from before the post.
func (n newsletterLive) readFresh(t *testing.T, ctx context.Context, name string, args map[string]any) []client.Row {
	t.Helper()
	res, err := n.node.Engine().Execute(memql.ContextWithFreshRead(n.ownerContext(ctx)), call(t, "query "+name, args))
	if err != nil {
		t.Fatalf("query %s: %v", name, err)
	}
	return memql.MaterializeRows(res)
}

// audienceOf declares an organization's audience, as the owner, from a folder
// that holds audiences.json alone. It answers the id email-apply prints, the
// one newsletter takes.
func (n newsletterLive) audienceOf(t *testing.T, ctx context.Context, account, slug, confirmation string) string {
	t.Helper()
	dir := t.TempDir()
	declared, err := json.Marshal([]map[string]string{{"slug": slug, "name": "The " + slug + " list", "confirmation": confirmation}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "audiences.json"), declared, 0o644); err != nil {
		t.Fatal(err)
	}
	out, said, err := n.osDeploy(t, ctx, n.owner, "email-apply", "--account", account, "--dir", dir)
	if err != nil {
		t.Fatalf("email-apply --account %s: %v: %s", account, err, said)
	}
	items, _ := out["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("email-apply --account %s printed %v, want one item", account, out)
	}
	item, _ := items[0].(map[string]any)
	if item["kind"] != "audience" || item["slug"] != slug || item["result"] != "created" || fmt.Sprint(item["id"]) == "" {
		t.Fatalf("email-apply --account %s printed %v, want the audience %s created", account, out, slug)
	}
	return fmt.Sprint(item["id"])
}

// bind binds the site's newsletter form to the audience, as person, with the
// consent sentence consentFile holds, and sign-ups on.
func (n newsletterLive) bind(t *testing.T, ctx context.Context, person *livePerson, siteID, audienceID, consentFile string) (map[string]any, string, error) {
	t.Helper()
	return n.osDeploy(t, ctx, person, "newsletter", "--site", siteID, "--audience", audienceID, "--consent-file", consentFile, "--state", "on")
}

// binding is the site's newsletter binding, read fresh.
func (n newsletterLive) binding(t *testing.T, ctx context.Context, siteID string) []client.Row {
	t.Helper()
	return n.readFresh(t, ctx, "newsletterForSite", map[string]any{"siteId": siteID})
}

// startNewsletterSitesNode starts one more sites node, as startSourceTestNode
// starts the first, under the node id given: nodes in one process may not
// share one. It answers the node and its HTTP address.
func startNewsletterSitesNode(t *testing.T, ctx context.Context, id string) (*app.Node, string) {
	t.Helper()
	httpAddr := sourceAddress(t)
	for k, v := range map[string]string{"MEMQL_NODE_TYPE": "sites", "MEMQL_NODE_ID": id, "MEMQL_SERVER_ADDRESS": httpAddr,
		"MEMQL_GRPC_ADDRESS": sourceAddress(t), "MEMQL_NODE_SERVICE_ADDRESS": sourceAddress(t)} {
		t.Setenv(k, v)
	}
	f, err := os.CreateTemp(t.TempDir(), "node-*.log")
	if err != nil {
		t.Fatal(err)
	}
	recordNodeLog(t, f.Name())
	t.Cleanup(func() {
		defer f.Close()
		if !t.Failed() {
			return
		}
		_, _ = f.Seek(0, 0)
		dec := json.NewDecoder(f)
		for dec.More() {
			var record map[string]any
			if dec.Decode(&record) != nil {
				break
			}
			if record["msg"] == "public error" {
				t.Log(id, "error", record["error"])
			}
		}
	})
	n, err := app.Start(ctx, slog.New(slog.NewJSONHandler(f, nil)))
	if err != nil {
		t.Fatalf("start %s: %v", id, err)
	}
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := n.Stop(stop); err != nil {
			t.Error(err)
		}
	})
	if err := n.SeedsDone(ctx); err != nil {
		t.Fatal(err)
	}
	return n, httpAddr
}

//go:build live

package live

// newsletter_signup_live_test.go -- a site's newsletter form on a fresh
// instance. The owner binds a live storefront to an audience of its
// organization with os-deploy newsletter, which prints the revision the form
// sends as consentRevision; the same binding again prints the same one. The
// binding leaves the site's switch alone, and no client writes a binding or a
// sign-up itself.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/deployables/sites"
)

func TestNewsletterSignupLive(t *testing.T) {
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
	_, _, api := startSourceTestNode(t, ctx, "bff")
	// The sites node takes every post the test makes.
	t.Setenv("MEMQL_SHOPPER_FORM_RATE_PER_MINUTE", "1000")
	_, public, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	developer := enrol(t, ctx, identity, owner, "developer")
	developer.connect(t, ctx, api)
	mutate := func(name string, args map[string]any) {
		t.Helper()
		owner.mustRows(t, ctx, name, call(t, "mutation "+name, args))
	}
	// osDeploy runs the command as person: the one JSON object it printed, or
	// what it printed to say why it failed. It never prints a token.
	osDeploy := func(person *livePerson, args ...string) (map[string]any, string, error) {
		t.Helper()
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + person.token}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		for _, token := range []string{owner.token, developer.token} {
			if strings.Contains(stdout.String(), token) || strings.Contains(stderr.String(), token) {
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
	bare := func(v any) string { return memql.BareShortId(fmt.Sprint(v)) }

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

	// Each organization's audience, from a folder that holds audiences.json
	// alone. The id email-apply prints is the one newsletter takes.
	audienceOf := func(account string) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "audiences.json"), []byte(`[{"slug":"newsletter","name":"Newsletter","confirmation":"required"}]`), 0o644); err != nil {
			t.Fatal(err)
		}
		out, said, err := osDeploy(owner, "email-apply", "--account", account, "--dir", dir)
		if err != nil {
			t.Fatalf("email-apply --account %s: %v: %s", account, err, said)
		}
		items, _ := out["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("email-apply --account %s printed %v, want one item", account, out)
		}
		item, _ := items[0].(map[string]any)
		if item["kind"] != "audience" || item["slug"] != "newsletter" || item["result"] != "created" || fmt.Sprint(item["id"]) == "" {
			t.Fatalf("email-apply --account %s printed %v, want the audience newsletter created", account, out)
		}
		return fmt.Sprint(item["id"])
	}
	audience := audienceOf("self")
	owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", map[string]any{"accountId": "client-b", "name": "Second organization"}))
	elsewhere := audienceOf("client-b")

	const sentence = "Yes, email me news and offers. I can unsubscribe anytime."
	consent := filepath.Join(t.TempDir(), "consent.txt")
	if err := os.WriteFile(consent, []byte("  "+sentence+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bind := func(person *livePerson, audienceID string) (map[string]any, string, error) {
		t.Helper()
		return osDeploy(person, "newsletter", "--site", siteID, "--audience", audienceID, "--consent-file", consent, "--state", "on")
	}
	binding := func() []client.Row {
		t.Helper()
		return owner.mustRows(t, ctx, "newsletterForSite", call(t, "query newsletterForSite", map[string]any{"siteId": siteID}))
	}

	// 2. Another organization's audience is refused, and so is a developer;
	// neither leaves a binding. The command prints the instance's refusal and
	// its reference.
	const refusedByTheInstance = "the instance refused or could not complete the operation; reference ERR-"
	if _, said, err := bind(owner, elsewhere); err == nil || !strings.HasPrefix(said, refusedByTheInstance) {
		t.Fatalf("newsletter with client-b's audience: %v %q, want the instance's refusal", err, said)
	}
	if _, said, err := bind(developer, audience); err == nil || !strings.HasPrefix(said, refusedByTheInstance) {
		t.Fatalf("newsletter as a developer: %v %q, want the instance's refusal", err, said)
	}
	if rows := binding(); len(rows) != 0 {
		t.Fatalf("after both refusals, newsletterForSite answers %v", rows)
	}

	// 3. The owner binds the site. The binding holds the sentence, trimmed,
	// and the live store, and the site's switch stays off.
	saved, said, err := bind(owner, audience)
	if err != nil {
		t.Fatalf("newsletter as the owner: %v: %s", err, said)
	}
	revision, _ := saved["revision"].(string)
	stamped, err := time.Parse(time.RFC3339Nano, revision)
	if err != nil || len(saved) != 4 || saved["siteId"] != siteID || saved["newsletterId"] == "" || saved["enabled"] != true {
		t.Fatalf("newsletter printed %v, want {siteId, newsletterId, revision, enabled: true}", saved)
	}
	held := func(what string) {
		t.Helper()
		rows := binding()
		if len(rows) != 1 || rows[0]["consentText"] != sentence || bare(rows[0]["storeId"]) != liveStore || bare(rows[0]["audienceId"]) != audience ||
			rows[0]["enabled"] != true || bare(rows[0]["id"]) != saved["newsletterId"] {
			t.Fatalf("%s, newsletterForSite answers %v", what, rows)
		}
		if at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(rows[0]["createdAt"])); err != nil || !at.Equal(stamped) {
			t.Fatalf("%s, the binding's createdAt %v is not the printed revision %s", what, rows[0]["createdAt"], revision)
		}
	}
	held("once bound")
	site := owner.mustRows(t, ctx, "siteById", call(t, "query siteById", map[string]any{"siteId": siteID}))
	if len(site) != 1 || site[0]["shopperForms"] == true {
		t.Fatalf("siteById answers %v, want the switch still off", site)
	}
	// The client's wire answers what the same post to /_memql/nothing answers:
	// a plain 404. No sign-up form is declared yet, and the sites node answers
	// an undeclared form with this 404 before it looks at the switch, so until
	// the form is declared this holds whatever the switch says.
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
	again, said, err := bind(owner, audience)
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
	if rows := owner.mustRows(t, ctx, "newsletterSignupById", call(t, "query newsletterSignupById", map[string]any{"signupId": "forged-signup"})); len(rows) != 0 {
		t.Fatalf("the client's sign-up reads back: %v", rows)
	}
}

//go:build live

package live

// review_commands_live_test.go -- a store's reviews run by command alone. The
// Organization Owner, who does not run the instance, is given the two parts,
// names themselves as the store's approver, reads a review, decides on it,
// shows the reviews on the website, removes one, saves the record and erases a
// writer's data, with nothing but os-deploy. A developer of the instance reads
// and decides nothing. Where places decide it is a member who may decide on
// reviews. The Owner names them the approver, saves the record and erases.

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/uptrace/bun/driver/pgdriver"
)

func TestReviewCommandsLive(t *testing.T) { eachWay(t, testReviewCommandsLive) }

func testReviewCommandsLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	key, master := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(master)
	m := signInMailbox{&fakeACS{key: key, next: http.DefaultTransport}, make(chan string, 1)}
	http.DefaultTransport = m
	t.Cleanup(func() { http.DefaultTransport = m.next })
	const endpoint = "https://" + liveACSHost

	for name, value := range map[string]string{
		"MEMQL_DATABASE_DSN": dbtest.EmptyDatabase(t, "review commands"), "MEMQL_FILE_STORAGE_DIR": t.TempDir(), "MEMQL_DOMAIN": "example.test",
		"MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS": shellOrigin, secret.EnvMasterKey: hex.EncodeToString(master),
		"MEMQL_GENERATED_CHANGES": "on", "MEMQL_PRODUCT_REVIEWS": "on", "MEMQL_REVIEW_EXPORT": "on", "MEMQL_REVIEW_ERASE": "on",
	} {
		t.Setenv(name, value)
	}
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	_, public, _ := startSourceTestNode(t, ctx, "sites")
	operator := claimOwner(t, ctx, identity)
	operator.connect(t, ctx, api)
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	const site, host = "shop", "shop.example.test"
	bundle, err := sites.UploadBundle(ctx, files, site, map[string][]byte{"index.html": []byte("shop")})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind, name string
		args       map[string]any
	}{
		{"builtin", "emailSetConnection", map[string]any{"endpoint": endpoint, "accessKey": base64.StdEncoding.EncodeToString(key)}},
		{"mutation", "createSite", map[string]any{"siteId": site, "hostname": host, "accountId": "self", "kind": "shopify_storefront", "bundleRef": bundle, "status": "live"}},
		{"mutation", "createStore", map[string]any{"storeId": "alpha", "domain": "sample.myshopify.com"}},
		{"mutation", "updateSiteStoreBinding", map[string]any{"siteId": site, "storeId": "alpha"}},
		{"mutation", "updateSiteShopperForms", map[string]any{"siteId": site, "shopperForms": true}},
	} {
		operator.mustRows(t, ctx, c.name, call(t, c.kind+" "+c.name, c.args))
	}

	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	schema, err := os.ReadFile("deployables/reviews.sql")
	if err != nil {
		t.Fatal(err)
	}
	put := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	// An instance set up before the policy could be changed by command.
	put(`CREATE TABLE deployables_review_policy_changes (
 sequence_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, account_id text NOT NULL, site_id text NOT NULL, store_id text NOT NULL,
 actor text NOT NULL, action text NOT NULL CHECK (action='hideReviews'), at timestamptz NOT NULL DEFAULT now())`)
	put(string(schema))
	put(string(schema))
	const words = "Line one\nTom & Ann said <b>\"no\"</b> ¡así!"
	put(`INSERT INTO deployables_reviews(account_id,site_id,store_id,review_id,product,title,author,body,rating)
 VALUES('v1:accounts:account:self','shop','alpha','rev-1','sample-item','Not for me','Reader',$1,1)`, words)

	run := func(person *livePerson, want string, args ...string) map[string]any {
		t.Helper()
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + person.token}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if want != "" {
			if err == nil || !strings.Contains(stderr.String(), want) {
				t.Fatalf("%v: want a refusal saying %q, got %v: %s%s", args, want, err, stderr.String(), stdout.String())
			}
			return nil
		}
		if err != nil {
			t.Fatalf("%v: %v: %s", args, err, stderr.String())
		}
		t.Logf("os-deploy %s\n%s", strings.Join(args, " "), stdout.String())
		var row map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &row); err != nil {
			t.Fatalf("%v printed %q", args, stdout.String())
		}
		return row
	}
	revision := func(person *livePerson) string {
		t.Helper()
		return fmt.Sprint(run(person, "", "review", "--site", site, "--id", "rev-1")["revision"])
	}
	decide := func(person *livePerson, want, revision string, more ...string) map[string]any {
		t.Helper()
		return run(person, want, append([]string{"review-decide", "--site", site, "--id", "rev-1", "--revision", revision}, more...)...)
	}

	grant := func(person, part string) {
		t.Helper()
		if row := operator.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", map[string]any{"subjectKind": "user", "subjectId": person,
			"verb": "execute", "resourceType": "app:deployables/" + part, "effect": "allow"})); row[0]["ok"] != true {
			t.Fatal("no grant of " + part)
		}
	}

	// Whoever owns the instance is offered the decisions. A developer, who only
	// helps run it, sees no review, and with both parts reads and is offered no
	// decision and no change.
	if seen := run(operator, "", "review", "--site", site, "--id", "rev-1"); seen["review"] != words || len(seen["decisions"].(map[string]any)) == 0 {
		t.Fatalf("the Instance Owner read %v", seen)
	}
	developer := helps(t, ctx, identity, operator, "deployables/see")
	run(developer, "the instance refused", "review", "--site", site, "--id", "rev-1")
	// head decides for the store, names says who approves, and keeps saves and erases.
	var head, names, keeps *livePerson
	id, signIn := "", identity
	if auth.PlacesDecide() {
		// Whoever decides on reviews does not by that say who approves.
		mayToo(t, ctx, operator, "developer-one", "reviews/decide")
		run(developer, "not open to you", "review-settings", "--site", site, "--approver", "me")
		mayToo(t, ctx, operator, "developer-one", "deployables/see")
		head, names, keeps, id = enrol(t, ctx, identity, operator, "user"), operator, operator, "user-one"
		head.connect(t, ctx, api)
	} else {
		grant("developer-one", "reviews")
		grant("developer-one", "publish")
		if seen := run(developer, "", "review", "--site", site, "--id", "rev-1"); seen["review"] != words || len(seen["decisions"].(map[string]any)) != 0 {
			t.Fatalf("the developer read %v", seen)
		}
		decide(developer, "you can read this review but not decide on it", revision(developer), "--decision", "publish")
		run(developer, "not open to you", "review-settings", "--site", site, "--approver", "me")

		hosted := separateOwnerRoles(t, ctx, endpoint)
		head = &livePerson{passkey: newPasskey(t, liveOrigin)}
		handOver(t, ctx, hosted, operator, head, "head@example.test", "Store Owner", func() string {
			select {
			case letter := <-m.mail:
				return letter
			case <-time.After(12 * time.Second):
				return ""
			}
		})
		head.signIn(t, ctx, hosted, "owners")
		head.connect(t, ctx, api)
		operator.signIn(t, ctx, hosted, "owners")
		operator.connect(t, ctx, api)
		names, keeps, signIn = head, head, hosted
		id = strings.TrimPrefix(fmt.Sprint(head.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"]), "v1:identity:user:")
	}

	// They need the part first, also the Organization Owner. With that alone
	// they decide, and change no policy.
	run(head, "the instance refused", "reviews", "--site", site)
	if auth.PlacesDecide() {
		mayToo(t, ctx, operator, id, "reviews/decide")
	} else {
		grant(id, "reviews")
	}
	if listed := run(head, "", "reviews", "--site", site); len(listed["reviews"].([]any)) != 1 || strings.Contains(fmt.Sprint(listed), "Tom") {
		t.Fatalf("listed %v", listed)
	}
	read := revision(head)
	put(`UPDATE deployables_reviews SET body=body||' (edited)' WHERE review_id='rev-1'`)
	decide(head, "changed since you read it", read, "--decision", "publish")
	put(`UPDATE deployables_reviews SET body=$1 WHERE review_id='rev-1'`, words)
	decide(head, "is not open to you", revision(head), "--decision", "remove", "--reason", "unrelated")
	if held := decide(head, "", revision(head), "--decision", "concern"); held["status"] != "waiting" {
		t.Fatalf("a concern moved the review: %v", held)
	}
	if flagged := run(head, "", "reviews", "--site", site, "--state", "follow-up"); len(flagged["reviews"].([]any)) != 1 {
		t.Fatalf("follow-up %v", flagged)
	}
	decide(head, "", revision(head), "--decision", "resolve")
	if held := decide(head, "", revision(head), "--decision", "publish"); held["status"] != "published" || held["publicDisplay"] != "Off" {
		t.Fatalf("published %v", held)
	}
	run(head, "not open to you", "review-settings", "--site", site, "--approver", "me")

	served := func() string {
		t.Helper()
		a := askSite(t, ctx, public, host, http.MethodGet, "/_memql/reads/reviews/published?productHandle=sample-item&limit=200", "", nil)
		if a.code != http.StatusOK {
			t.Fatalf("the website's read answered %d: %s", a.code, a.body)
		}
		// The storefronts read each node's payload.
		var page struct {
			Data []struct {
				Payload struct{ Reviews []struct{ Body string } }
			}
		}
		mustJSON(t, []byte(a.body), &page)
		if len(page.Data) != 1 {
			t.Fatalf("the website's read answered %s", a.body)
		}
		if len(page.Data[0].Payload.Reviews) == 0 {
			return ""
		}
		return page.Data[0].Payload.Reviews[0].Body
	}

	// The owner names the first approver: nobody outside the organization, no
	// member without the parts, and nobody who only helps run the instance.
	others := []string{"nobody", "developer-one"}
	if !auth.PlacesDecide() {
		grant(id, "publish")
		enrol(t, ctx, signIn, operator, "user")
		others = append(others, "user-one")
	}
	for _, person := range others {
		run(names, "the approver was not named", "review-settings", "--site", site, "--approver", person)
	}
	run(head, "not open to you", "review-settings", "--site", site, "--display", "on")
	if held := run(names, "", "review-settings", "--site", site, "--approver", id); !strings.Contains(fmt.Sprint(held["policy"]), id) {
		t.Fatalf("named %v", held)
	}
	if served() != "" {
		t.Fatal("naming an approver showed the reviews")
	}
	run(operator, "not open to you", "review-settings", "--site", site, "--display", "on")
	run(head, "", "review-settings", "--site", site, "--display", "on")
	if got := served(); got != words {
		t.Fatalf("the website shows %q, want the review as it was written, %q", got, words)
	}
	run(head, "", "review-settings", "--site", site, "--display", "off")
	if served() != "" {
		t.Fatal("hidden reviews are served")
	}
	run(head, "", "review-settings", "--site", site, "--display", "on")

	// The approver removes, saves the record and erases the writer's data.
	if held := decide(head, "", revision(head), "--decision", "remove", "--reason", "reviewer_request"); held["status"] != "removed" || served() != "" {
		t.Fatalf("removed %v", held)
	}
	log := run(head, "", "review-log", "--site", site)["log"].([]any)
	if len(log) != 4 {
		t.Fatalf("the log holds %v", log)
	}
	if entry := run(head, "", "review-log", "--site", site, "--entry", fmt.Sprint(log[0].(map[string]any)["id"])); !strings.Contains(fmt.Sprint(entry["facts"]), id) {
		t.Fatalf("the log does not say who removed: %v", entry)
	}
	export := filepath.Join(t.TempDir(), "reviews.json")
	if saved := run(keeps, "", "review-export", "--site", site, "--file", export); saved["reviews"] != 1.0 || saved["decisions"] != 4.0 {
		t.Fatalf("saved %v", saved)
	}
	held, err := os.ReadFile(export)
	if err != nil || !json.Valid(held) || !strings.Contains(string(held), "setApprover") || !strings.Contains(string(held), "Tom ") {
		t.Fatalf("the export holds %s, %v", held, err)
	}
	if gone := run(keeps, "", "review-erase", "--site", site, "--id", "rev-1", "--revision", revision(keeps)); gone["applied"] != "erase" || gone["status"] != "removed" {
		t.Fatalf("erased %v", gone)
	}
	if seen := run(head, "", "review", "--site", site, "--id", "rev-1"); seen["review"] != nil || seen["author"] != nil || len(seen["decisions"].(map[string]any)) != 0 || !strings.Contains(fmt.Sprint(seen["writerData"]), "Erased") {
		t.Fatalf("an erased review shows %v", seen)
	}
	var changes string
	if err := db.QueryRowContext(ctx, `SELECT string_agg(action||':'||subject,' ' ORDER BY sequence_id) FROM deployables_review_policy_changes`).Scan(&changes); err != nil ||
		changes != "setApprover:"+id+" showReviews: hideReviews: showReviews:" {
		t.Fatalf("the policy's log holds %q, %v", changes, err)
	}

	// Whoever owns the instance names themselves too, and the one before is
	// named again.
	run(operator, "", "review-settings", "--site", site, "--approver", "me")
	run(names, "", "review-settings", "--site", site, "--approver", id)

	checkReviewInvitations(t, ctx, db, key, public, site, host, id, head, operator, run)
}

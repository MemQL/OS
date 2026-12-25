//go:build live

package live

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// Use a real sites node, live binding and merchant. Only the invitation delivery adapter is simulated.
func checkReviewLinks(t *testing.T, ctx context.Context, db *sql.DB, public, host string, person func(string, map[string]any) map[string]any) {
	t.Helper()
	const product = "review-link-item"
	const path = "/_memql/reads/reviews/"
	issue := func(line int, expired bool) string {
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			t.Fatal(err)
		}
		key := base64.RawURLEncoding.EncodeToString(raw[:])
		days := 0
		if expired {
			days = 31
		}
		_, err := db.ExecContext(ctx, `INSERT INTO deployables_review_requests
    (account_id,site_id,store_id,product,line_digest,token_digest,verified,issued_at)
    VALUES ('v1:accounts:account:self','wholesale-shop','wholesale-live-store',$1,$2,$3,true,now()-$4::int*interval '1 day')`,
			product, fmt.Sprintf("%064x", line), fmt.Sprintf("%x", sha256.Sum256([]byte(key))), days)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	draft := func(key, handle string, status int, want string) {
		t.Helper()
		a := askSite(t, ctx, public, host, "GET", path+"draft?productHandle="+handle+"&requestToken="+key, "", nil)
		body := string(a.body)
		if a.code != status || !strings.Contains(body, want) || strings.Contains(body, key) || strings.Contains(body, "@") ||
			!strings.Contains(a.header.Get("Cache-Control"), "no-store") || a.header.Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("draft %d, wanted %d with %s", a.code, status, want)
		}
	}
	post := func(key, body, want string) {
		t.Helper()
		v := url.Values{"requestToken": {key}, "productHandle": {product}, "body": {body}, "title": {"Item"}, "rating": {"3"}, "authorName": {"Buyer"}, "authorEmail": {"private@example.test"}, "state": {"published"}, "verifiedBuyer": {"true"}}
		a := askSite(t, ctx, public, host, "POST", "/_memql/forms/reviews/review", v.Encode(), map[string]string{"Origin": "https://" + host, "Content-Type": "application/x-www-form-urlencoded"})
		if a.code != 303 || a.header.Get("Location") != want {
			t.Fatalf("review post %d, wrong landing page", a.code)
		}
	}
	key := checkReviewInvitationWorker(t, ctx, db, product, person)
	expired := issue(2, true)
	draft(expired, product, 422, "link_expired")
	post(expired, "Invalid", "/reviews/problem?reason=link_expired")
	draft(key, "other", 422, "link_invalid")
	// A link whose email was never confirmed as handed over opens nothing.
	unsent := issue(3, false)
	if _, err := db.ExecContext(ctx, "UPDATE deployables_review_requests SET verified=false WHERE line_digest=$1", fmt.Sprintf("%064x", 3)); err != nil {
		t.Fatal(err)
	}
	draft(unsent, product, 422, "link_invalid")
	// An email nobody could confirm may have arrived, and only it carries the
	// code: while its invitation is pending the link works. No other state of an
	// invitation opens it.
	arrived := issue(4, false)
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	const fourth = "-review-link-arrived"
	exec("UPDATE deployables_review_requests SET verified=false,product=product||$2 WHERE line_digest=$1", fmt.Sprintf("%064x", 4), fourth)
	exec(`INSERT INTO deployables_review_invitations(account_id,site_id,store_id,line_digest,state,issued_at,retry_at)
 SELECT account_id,site_id,store_id,line_digest,'failed',issued_at,issued_at FROM deployables_review_requests WHERE line_digest=$1`, fmt.Sprintf("%064x", 4))
	invitation := func(state string) {
		exec("UPDATE deployables_review_invitations SET state=$2 WHERE line_digest=$1", fmt.Sprintf("%064x", 4), state)
	}
	for _, state := range []string{"failed", "skipped", "erased"} {
		invitation(state)
		draft(arrived, product+fourth, 422, "link_invalid")
	}
	invitation("pending")
	draft(arrived, product, 422, "link_invalid") // another product
	draft(unsent, product, 422, "link_invalid")  // another line, with no invitation
	draft(arrived, product+fourth, 200, "new")
	// The review proves that the email arrived: the invitation settles as sent,
	// the buyer counts as verified, and the writer can edit.
	a0 := askSite(t, ctx, public, host, "POST", "/_memql/forms/reviews/review",
		url.Values{"requestToken": {arrived}, "productHandle": {product + fourth}, "body": {"It arrived"}, "rating": {"4"}, "authorName": {"Buyer"}}.Encode(),
		map[string]string{"Origin": "https://" + host, "Content-Type": "application/x-www-form-urlencoded"})
	var state string
	var verified bool
	if err := db.QueryRowContext(ctx, `SELECT state,verified FROM deployables_review_invitations JOIN deployables_review_requests USING(account_id,site_id,store_id,line_digest)
 WHERE line_digest=$1`, fmt.Sprintf("%064x", 4)).Scan(&state, &verified); err != nil || a0.header.Get("Location") != "/reviews/thank-you" || state != "sent" || !verified {
		t.Fatalf("an unconfirmed link's review: %d, invitation %q, verified %v, %v", a0.code, state, verified, err)
	}
	draft(arrived, product+fourth, 200, "It arrived")
	// Kept out of the counts and lists the later checks read.
	exec("DELETE FROM deployables_review_invitations WHERE line_digest=$1", fmt.Sprintf("%064x", 4))
	exec("DELETE FROM deployables_review_requests WHERE line_digest=$1", fmt.Sprintf("%064x", 4))
	exec("DELETE FROM deployables_reviews WHERE product=$1", product+fourth)
	draft(key, product, 200, "new")
	const ok = "/reviews/thank-you"
	post(key, "First draft", ok)
	post(key, "First draft", ok)
	draft(key, product, 200, "First draft")
	var id string
	var rev int
	if err := db.QueryRowContext(ctx, "SELECT review_id, revision FROM deployables_reviews WHERE product=$1 AND state='waiting'", product).Scan(&id, &rev); err != nil || rev != 1 {
		t.Fatal("unexpected first revision")
	}
	item := map[string]any{"accountId": "self", "siteId": "wholesale-shop", "section": "reviews", "selection": id}
	moderate := func(action string) {
		panel := person("deployableSection", item)
		if !strings.Contains(fmt.Sprint(panel["facts"]), "Verified purchase request submitted") {
			t.Fatal("missing evidence")
		}
		args := map[string]any{"accountId": "self", "siteId": "wholesale-shop", "section": "reviews", "selection": id, "operation": action, "revision": panel["revision"]}
		if person("deployableChange", args)["applied"] != action {
			t.Fatal("moderation")
		}
	}
	moderate("declineReview.spam_or_advertising")
	post(key, "Second draft", ok)
	draft(key, product, 200, "Second draft")
	if err := db.QueryRowContext(ctx, "SELECT revision FROM deployables_reviews WHERE product=$1 AND state='waiting'", product).Scan(&rev); err != nil || rev != 2 {
		t.Fatal("edit failed to reopen moderation")
	}
	moderate("publishReview")
	draft(key, product, 422, "link_used")
	post(key, "Late edit", "/reviews/problem?reason=link_used")
	a := askSite(t, ctx, public, host, "GET", path+"published?productHandle="+product, "", nil)
	if a.code != 200 || !strings.Contains(string(a.body), "verifiedBuyer") || !strings.Contains(string(a.body), "Second draft") || strings.Contains(string(a.body), "@") {
		t.Fatal("published verification")
	}
	if _, err := db.ExecContext(ctx, "UPDATE deployables_reviews SET product='different' WHERE product=$1", product); err != nil {
		t.Fatal(err)
	}
	draft(key, product, 422, "link_invalid")
	if panel := person("deployableSection", item); strings.Contains(fmt.Sprint(panel["facts"]), "Verified purchase request submitted") {
		t.Fatal("buyer verification followed a product change")
	}
	if _, err := db.ExecContext(ctx, "UPDATE deployables_reviews SET product=$1 WHERE review_id=$2", product, id); err != nil {
		t.Fatal(err)
	}
	draft(key, product, 422, "link_used")

	// A published review's link stays closed for that reason past its 30 days,
	// and so does the link of a review whose writer's data was erased. A buyer
	// told that the link expired would ask for another one.
	const past = " WHERE review_id=$1 AND product=$2"
	for _, change := range []string{"issued_at=issued_at-interval '31 days', submitted_at=submitted_at-interval '31 days'", "verified=false"} {
		if _, err := db.ExecContext(ctx, "UPDATE deployables_review_requests SET "+change+past, id, product); err != nil {
			t.Fatal(err)
		}
		draft(key, product, 422, "link_used")
		post(key, "Late edit", "/reviews/problem?reason=link_used")
	}
	if a := askSite(t, ctx, public, host, "GET", path+"published?productHandle="+product, "", nil); strings.Contains(string(a.body), "verifiedBuyer") {
		t.Fatal("verified without evidence")
	}
}

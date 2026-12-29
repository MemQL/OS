//go:build live

package live

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/uptrace/bun/driver/pgdriver"
)

func TestReviewManagementLive(t *testing.T) {
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dbtest.EmptyDatabase(t, "review display policy"))))
	defer db.Close()
	schema, err := os.ReadFile("deployables/reviews.sql")
	if err != nil {
		t.Fatal(err)
	}
	hide, err := os.ReadFile("deployables/review_hide.sql")
	if err != nil {
		t.Fatal(err)
	}
	setup := func() {
		if _, err := db.Exec(string(schema)); err != nil {
			t.Fatal(err)
		}
	}
	setup()
	if _, err := db.Exec(`INSERT INTO deployables_review_policy(account_id,site_id,store_id,display,approver) VALUES
 ('self','site','shop',true,'merchant'),('other','site','shop',true,'merchant'),('self','other','shop',true,'merchant'),('self','site','other',true,'merchant')`); err != nil {
		t.Fatal(err)
	}
	setup()
	version := func() string {
		var v string
		if err := db.QueryRow("SELECT xmin::text FROM deployables_review_policy WHERE account_id='self' AND site_id='site' AND store_id='shop'").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	apply := func(approver, at string, want int64) {
		t.Helper()
		result, err := db.Exec(string(hide), "self", "site", "shop", approver, at, "whoever did it")
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != want {
			t.Fatal("change count", n, err)
		}
	}
	before := version()
	apply("other", before, 0)
	if _, err := db.Exec("UPDATE deployables_review_policy SET display=true WHERE store_id='shop'"); err != nil {
		t.Fatal(err)
	}
	apply("merchant", before, 0)
	current := version()
	apply("merchant", current, 1)
	apply("merchant", current, 0)
	setup()
	var visible, total, logged int
	if err := db.QueryRow(`SELECT count(*) FILTER (WHERE display), count(*),
 (SELECT count(*) FROM deployables_review_policy_changes WHERE actor='whoever did it' AND account_id='self' AND site_id='site' AND store_id='shop' AND action='hideReviews')
 FROM deployables_review_policy`).Scan(&visible, &total, &logged); err != nil || visible != 3 || total != 4 || logged != 1 {
		t.Fatal("policy scope or audit", visible, total, logged, err)
	}
}

// Exercise actual generated reads and decisions using the existing merchant.
func checkReviewManagement(t *testing.T, ctx context.Context, db *sql.DB, site string, member *livePerson, person func(string, map[string]any) map[string]any, operator func(string) map[string]any, refused func(string, map[string]any) bool) {
	t.Helper()
	read := func(section, id string) map[string]any {
		args := map[string]any{"accountId": "self", "siteId": site, "section": section}
		if id != "" {
			args["selection"] = id
		}
		return person("deployableSection", args)
	}
	pages := []map[string]any{read("reviewSettings", ""), operator("reviewSettings")}
	if auth.PlacesDecide() { // where whoever decides about reviews hides them, and nobody else sees the page
		if !strings.Contains(fmt.Sprint(pages[0]["records"]), "hideReviews") || strings.Contains(fmt.Sprint(pages[0]), "Example feedback") || len(pages[1]["records"].([]any)) != 0 || pages[1]["facts"] != nil {
			t.Fatal("unapproved policy access", pages)
		}
		pages = nil
	}
	for _, page := range pages {
		if len(page["records"].([]any)) != 0 || !strings.Contains(fmt.Sprint(page["facts"]), "Public display") || strings.Contains(fmt.Sprint(page), "Example feedback") {
			t.Fatal("unapproved policy access")
		}
	}
	if count := len(read("declinedReviews", "")["records"].([]any)); count != 1 {
		t.Fatal("declined queue", count)
	}
	if count := len(read("removedReviews", "")["records"].([]any)); count != 0 {
		t.Fatal("removed queue", count)
	}
	if count := len(read("reviewFollowup", "")["records"].([]any)); count != 0 {
		t.Fatal("old revision or uncommitted decision", count)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO deployables_reviews(account_id,site_id,store_id,review_id,product,title,body)
 VALUES('v1:accounts:account:self','wholesale-shop','wholesale-live-store','focus','new-item','Follow-up','private-text')`); err != nil {
		t.Fatal(err)
	}
	command := func(section, key string) map[string]any {
		v := read(section, "focus")
		if !strings.Contains(fmt.Sprint(v["facts"]), "No verified purchase evidence") {
			t.Fatal("unlinked purchase claim")
		}
		if !strings.Contains(fmt.Sprint(v["records"]), key) {
			t.Fatal("missing reviewed action", key)
		}
		checkProjection(t, ctx, member, fm{"siteId": site, "section": section, "selection": "focus"}, v["revision"], key)
		return map[string]any{"accountId": "self", "siteId": site, "section": section, "selection": "focus", "operation": key, "revision": v["revision"]}
	}
	apply := func(args map[string]any) {
		t.Helper()
		if person("deployableChange", args)["applied"] != args["operation"] {
			t.Fatal("moderation")
		}
		if !refused("deployableChange", args) {
			t.Fatal("replayed moderation")
		}
	}
	prioritized := func(label, duplicate string) {
		t.Helper()
		v := read("reviewWork", "")
		records := v["records"].([]any)
		seen := 0
		for _, row := range records {
			if row.(map[string]any)["id"] == "focus" {
				seen++
			}
		}
		if seen != 1 || records[0].(map[string]any)["id"] != "focus" ||
			!strings.Contains(fmt.Sprint(records[0]), label) || strings.Contains(fmt.Sprint(v), "private-text") {
			t.Fatal("review task order, deduplication or privacy", label)
		}
		if strings.Contains(fmt.Sprint(read("reviewWork", "focus")["records"]), duplicate) {
			t.Fatal("duplicate action", duplicate)
		}
	}
	apply(command("reviewWork", "askToFix.unrelated"))
	prioritized("Check the correction", "askToFix.")
	row := read("reviewFollowup", "")
	if len(row["records"].([]any)) != 1 || strings.Contains(fmt.Sprint(row), "private-text") || !strings.Contains(fmt.Sprint(row["records"]), "correction") {
		t.Fatal("unsafe or missing attention row")
	}
	stale := command("reviewFollowup", "resolveFollowup")
	wrong := maps.Clone(stale)
	wrong["entry"] = "extra"
	if !refused("deployableChange", wrong) {
		t.Fatal("unsupported operands accepted")
	}
	apply(command("reviewWork", "escalate"))
	prioritized("Investigate the flag", "id:escalate ")
	if !refused("deployableChange", stale) {
		t.Fatal("stale follow-up confirmation")
	}
	apply(command("reviews", "declineReview.unrelated"))
	prioritized("Investigate the flag", "id:escalate ")
	apply(command("reviewFollowup", "resolveFollowup"))
	if !refused("deployableSection", map[string]any{"accountId": "self", "siteId": site, "section": "reviewWork", "selection": "focus"}) {
		t.Fatal("completed task still offered")
	}
	if len(read("reviewFollowup", "")["records"].([]any)) != 0 {
		t.Fatal("closed follow-up still listed")
	}
	if panel := read("declinedReviews", "focus"); !strings.Contains(fmt.Sprint(panel["facts"]), "declined") || strings.Contains(fmt.Sprint(panel["records"]), "resolveFollowup") {
		t.Fatal("resolution changed state")
	}
	apply(command("reviews", "escalate"))
	if _, err := db.ExecContext(ctx, `UPDATE deployables_reviews SET title='Changed' WHERE review_id='focus'`); err != nil {
		t.Fatal(err)
	}
	if len(read("reviewFollowup", "")["records"].([]any)) != 0 {
		t.Fatal("attention carried across revisions")
	}
	if !strings.Contains(fmt.Sprint(read("reviewWork", "focus")["facts"]), "Moderate the review") {
		t.Fatal("new text did not return to moderation")
	}
}

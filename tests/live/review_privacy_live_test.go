//go:build live

package live

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
)

func checkReviewPrivacy(t *testing.T, ctx context.Context, db *sql.DB, site string, merchant, owner, operator func(string, map[string]any) map[string]any, refused func(map[string]any) bool) {
	t.Helper()
	setting := map[string]any{"accountId": "self", "siteId": site, "section": "reviewSettings"}
	target := map[string]any{"accountId": "self", "siteId": site, "section": "reviews", "selection": "focus"}
	page := func(args map[string]any) map[string]any { return merchant("deployableSection", args) }
	t.Setenv("MEMQL_REVIEW_EXPORT", "on")
	t.Setenv("MEMQL_REVIEW_ERASE", "on")
	if strings.Contains(fmt.Sprint(page(setting)["records"]), "exportReviews") || strings.Contains(fmt.Sprint(page(target)["records"]), "eraseReviewer") {
		t.Fatal("without publication grant")
	}
	if auth.PlacesDecide() { // where the Owner and the Managers do both, and no permission gives them
		merchant = owner
	} else if owner("grantSet", map[string]any{"subjectKind": "user", "subjectId": "user-one", "verb": "execute", "resourceType": "app:deployables/publish", "effect": "allow"})["ok"] != true {
		t.Fatal("fixture grant")
	}
	for _, input := range []map[string]any{target, setting} {
		if len(operator("deployableSection", input)["records"].([]any)) != 0 {
			t.Fatal("operator has merchant privileges")
		}
		if records := fmt.Sprint(owner("deployableSection", input)["records"]); !strings.Contains(records, "eraseReviewer") && !strings.Contains(records, "exportReviews") {
			t.Fatal("whoever owns the instance is offered neither")
		}
	}
	const add = `INSERT INTO deployables_review_requests(account_id,site_id,store_id,product,line_digest,token_digest,verified,issued_at,submitted_at,review_id)
 SELECT account_id,site_id,store_id,product,repeat('a',64),repeat('b',64),true,now()-interval '1 day',now(),review_id FROM deployables_reviews WHERE review_id='focus';`
	if _, err := db.ExecContext(ctx, add); err != nil {
		t.Fatal(err)
	}
	export := func() string {
		v := page(setting)
		if !strings.Contains(fmt.Sprint(v["records"]), "exportReviews") {
			t.Fatal("no authorized export")
		}
		result := merchant("deployableChange", map[string]any{"accountId": "self", "siteId": site, "section": "reviewSettings", "operation": "exportReviews", "revision": v["revision"]})
		text, _ := result["document"].(string)
		if !json.Valid([]byte(text)) || !strings.Contains(text, "memql.reviews.export/v1") || strings.Contains(text, "another") || strings.Contains(text, "digest") || strings.Contains(text, strings.Repeat("b", 64)) {
			t.Fatal("scope or private fields")
		}
		return text
	}
	if !strings.Contains(export(), "private-text") {
		t.Fatal("missing in-scope text")
	}
	erase := func() map[string]any {
		v := page(target)
		if !strings.Contains(fmt.Sprint(v["records"]), "eraseReviewer") {
			t.Fatal("no erase review")
		}
		return map[string]any{"accountId": "self", "siteId": site, "section": "reviews", "selection": "focus", "operation": "eraseReviewer", "revision": v["revision"]}
	}
	prior := erase()
	if _, err := db.ExecContext(ctx, "UPDATE deployables_reviews SET author='Updated name' WHERE review_id='focus'"); err != nil {
		t.Fatal(err)
	}
	if !refused(prior) {
		t.Fatal("stale erasure")
	}
	final := erase()
	t.Setenv("MEMQL_REVIEW_ERASE", "")
	if !refused(final) {
		t.Fatal("disabled erasure")
	}
	t.Setenv("MEMQL_REVIEW_ERASE", "on")
	if merchant("deployableChange", final)["applied"] != "eraseReviewer" || !refused(final) {
		t.Fatal("replay")
	}
	if v := page(target); len(v["records"].([]any)) != 0 || strings.Contains(fmt.Sprint(v), "private-text") {
		t.Fatal("erased record still actionable")
	}
	if data := export(); strings.Contains(data, "private-text") || strings.Contains(data, "Updated name") || !strings.Contains(data, "eraseReviewer") {
		t.Fatal("incomplete redaction")
	}
	var good bool
	if err := db.QueryRowContext(ctx, `SELECT state='removed' AND author='' AND body='' AND title='' AND rating IS NULL AND NOT EXISTS(SELECT 1 FROM deployables_review_requests WHERE review_id='focus' AND verified) FROM deployables_reviews WHERE review_id='focus'`).Scan(&good); err != nil || !good {
		t.Fatal("buyer link or writer data retained", err)
	}
}

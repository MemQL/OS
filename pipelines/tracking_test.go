package pipelines

import (
	"context"
	"testing"
)

func TestTrackingReviewsExactSource(t *testing.T) {
	source := map[string]any{
		"id": packageConcept + ":demo", "accountId": accountConcept + ":self", "ownerUserId": "operator",
		"sourceKind": "repo", "status": "active", "repoUrl": "https://github.com/example/project.git",
		"repoRef": "main", "credentialId": "key", "autoDeploy": false, "createdAt": "2026-10-01T10:00:00Z",
	}
	review, ok := ReviewSourceTracking(source, "operator")
	if !ok || review.Repository() != "example/project" || !review.Allows("archiveSource", false) || !review.Allows("checkSource", true) {
		t.Fatal("active tracking")
	}
	if review.Allows("restoreSource", false) || review.Allows("archiveSource", true) || review.Allows("deploy", false) {
		t.Fatal("invalid transition")
	}
	if _, ok := ReviewSourceTracking(source, "other"); ok {
		t.Fatal("source must belong to caller")
	}
	for _, c := range []struct {
		key   string
		value any
	}{
		{"id", packageConcept + ":new"}, {"accountId", accountConcept + ":other"}, {"ownerUserId", "other"},
		{"repoUrl", "https://github.com/other/project"}, {"repoRef", "release"}, {"credentialId", "different"},
		{"autoDeploy", true}, {"createdAt", "2026-10-01T10:00:02Z"}, {"status", "archived"},
	} {
		old := source[c.key]
		source[c.key] = c.value
		fresh, ok := ReviewSourceTracking(source, "operator")
		if ok && fresh == review {
			t.Fatal("review not invalidated", c.key)
		}
		source[c.key] = old
	}
	source["status"] = "archived"
	archived, ok := ReviewSourceTracking(source, "operator")
	if !ok || !archived.Allows("restoreSource", true) || archived.Allows("checkSource", false) || archived.Allows("archiveSource", false) {
		t.Fatal("wrong archived operation")
	}
	source["status"] = "active"
	source["autoDeploy"] = true
	auto, ok := ReviewSourceTracking(source, "operator")
	if !ok || auto.Allows("archiveSource", false) {
		t.Fatal("automatic deployment still enabled")
	}
	if err := (&Sources{}).ChangeTracking(context.Background(), review, "archiveSource"); err == nil {
		t.Fatal("no person session")
	}
}

func TestTrackingMustCheckEachDeploymentBeforeArchive(t *testing.T) {
	const pkg = packageConcept + ":web"
	const account = accountConcept + ":self"
	review := SourceTracking{registration: registrationSource{packageID: pkg, accountID: account}}
	rows := make([]map[string]any, 51)
	for i := range rows {
		rows[i] = map[string]any{"packageId": pkg, "accountId": account, "status": "succeeded"}
	}
	if busy, err := review.Busy(rows); err != nil || busy {
		t.Fatal("finished deployments block archive")
	}
	for _, state := range []string{"analyzing", "awaiting_confirm", "building", "publishing", "unknown"} {
		rows[50]["status"] = state
		if busy, err := review.Busy(rows); err != nil || !busy {
			t.Fatalf("missed %s beyond first page", state)
		}
	}
	rows[0]["status"] = "building"
	rows[50]["accountId"] = "other"
	if _, err := review.Busy(rows); err == nil {
		t.Fatal("busy attempt concealed unrelated account")
	}
}

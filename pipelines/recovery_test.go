package pipelines

import (
	"context"
	"strings"
	"testing"
)

func TestReviewPendingAnalysis(t *testing.T) {
	const pkg = packageConcept + ":sample"
	const did = deploymentConcept + ":analysis"
	const account = "v1:accounts:account:self"
	before, next := strings.Repeat("a", 40), strings.Repeat("b", 40)
	source := map[string]any{"id": pkg, "accountId": account, "sourceKind": "repo", "status": "active", "createdAt": "2026-10-08T16:00:01Z", "latestKnownVersion": next}
	snapshot, err := snapshotKey(pkg, before)
	if err != nil {
		t.Fatal(err)
	}
	run := map[string]any{"id": did, "accountId": account, "packageId": pkg, "status": "awaiting_confirm", "sourceVersion": before, "snapshotArtifactId": "blob://" + snapshot, "report": map[string]any{"sourceVersion": before, "ok": true}, "createdAt": "2026-10-08T16:00:00Z"}
	review, ok := ReviewStaleAnalysis(source, run)
	if !ok || !review.matches(source, run, next) {
		t.Fatal("legitimate stale run was not reviewable")
	}
	for _, head := range []string{before, strings.Repeat("c", 40), ""} {
		if review.matches(source, run, head) {
			t.Error("wrong actual branch revision")
		}
	}
	for _, m := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{run, "id", deploymentConcept + ":another"}, {run, "status", "building"}, {run, "status", "cancelled"}, {run, "accountId", "other"}, {run, "packageId", packageConcept + ":other"}, {run, "createdAt", "2026-10-08T16:00:00.1Z"}, {run, "snapshotArtifactId", "unexpected"}, {run, "report", map[string]any{"sourceVersion": next}}, {source, "createdAt", "2026-10-08T16:00:02Z"}, {source, "autoDeploy", true}, {source, "latestKnownVersion", before},
	} {
		old := m.row[m.key]
		m.row[m.key] = m.value
		if review.matches(source, run, next) {
			t.Error("changed", m.key)
		}
		m.row[m.key] = old
	}
	if err := (&Sources{}).DiscardAnalysis(context.Background(), review); err == nil {
		t.Fatal("missing operator")
	}
}

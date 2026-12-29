package pipelines

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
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
	if !ok || !review.matches(t.Context(), source, run, next) {
		t.Fatal("legitimate stale run was not reviewable")
	}
	for _, head := range []string{before, strings.Repeat("c", 40), ""} {
		if review.matches(t.Context(), source, run, head) {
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
		if review.matches(t.Context(), source, run, next) {
			t.Error("changed", m.key)
		}
		m.row[m.key] = old
	}
	if err := (&Sources{}).DiscardAnalysis(context.Background(), review); err == nil {
		t.Fatal("missing operator")
	}
}

func TestReviewManualAnalysis(t *testing.T) {
	discoverytest.RolesDecide(t)
	const pkg = packageConcept + ":demo"
	const account = accountConcept + ":self"
	const user = "v1:identity:user:operator"
	const at = "2026-10-08T16:00:00Z"
	const later = "2026-10-08T16:00:01Z"
	commit := strings.Repeat("a", 40)
	key, err := snapshotKey(pkg, commit)
	if err != nil {
		t.Fatal(err)
	}
	source := map[string]any{
		"id": pkg, "accountId": account, "ownerUserId": user, "sourceKind": "repo", "status": "active", "repoUrl": "https://github.com/example/sample.git",
		"repoRef": "main", "createdAt": later, "latestKnownVersion": commit, "autoDeploy": false,
	}
	run := map[string]any{
		"id": deploymentConcept + ":manual", "packageId": pkg, "accountId": account, "ownerUserId": user, "requestedBy": "operator", "automatic": false,
		"status": "awaiting_confirm", "createdAt": at, "sourceVersion": commit, "snapshotArtifactId": "blob://" + key, "report": map[string]any{"sourceVersion": commit, "ok": true},
	}
	review, ok := ReviewManualAnalysis(t.Context(), source, run, user)
	if !ok || !review.matches(t.Context(), source, run, commit) {
		t.Fatal("manual analysis not reviewable")
	}
	if _, ok := ReviewStaleAnalysis(source, run); ok {
		t.Fatal("manual current analysis is not stale")
	}
	if _, ok := ReviewManualAnalysis(t.Context(), source, run, "other"); ok && !auth.PlacesDecide() { // where the permission is all it takes
		t.Fatal("different person can cancel")
	}
	// Whoever looks after the repository cancels what waits on it, whoever began it.
	const boss = "v1:identity:user:boss"
	owner := auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: boss, Role: auth.RoleOwner})
	for _, began := range []string{user, boss, "v1:identity:user:somebody"} {
		run["ownerUserId"], run["requestedBy"] = began, began
		if theirs, ok := ReviewManualAnalysis(owner, source, run, boss); !ok || !theirs.Current() || !theirs.matches(owner, source, run, commit) || theirs.matches(t.Context(), source, run, commit) {
			t.Errorf("the Instance Owner cannot cancel what %s began", began)
		}
		if theirs, ok := ReviewManualAnalysis(t.Context(), source, run, user); !ok || theirs != review || !theirs.matches(t.Context(), source, run, commit) {
			t.Errorf("whoever added the repository cannot cancel what %s began", began)
		}
		if _, ok := ReviewManualAnalysis(t.Context(), source, run, "v1:identity:user:somebody"); ok {
			t.Errorf("somebody who does not look after the repository cancels what %s began", began)
		}
	}
	run["ownerUserId"], run["requestedBy"] = user, "operator"
	const other = "v1:identity:user:other"
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": other})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: other, Role: auth.RoleOwner})
	s := &Sources{capable: func(context.Context, string, string, string) bool { return true }}
	if err := s.DiscardAnalysis(ctx, review); err != memql.ErrCapabilityNotHeld {
		t.Fatal("changed person must be refused before taking the package lock")
	}
	run["id"] = deploymentConcept + ":auto-" + strings.Repeat("a", 64)
	if _, ok := ReviewManualAnalysis(t.Context(), source, run, user); ok {
		t.Fatal("automatic ID appeared manual")
	}
	run["id"] = review.DeploymentID
	for _, head := range []string{"", strings.Repeat("b", 40)} {
		if review.matches(t.Context(), source, run, head) {
			t.Fatal("branch mismatch accepted")
		}
	}
	for _, change := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{source, "createdAt", at}, {source, "repoRef", "release"}, {source, "autoDeploy", true}, {source, "ownerUserId", "v1:deployables:site:operator"},
		{source, "latestKnownVersion", strings.Repeat("b", 40)}, {run, "id", deploymentConcept + ":other"}, {run, "accountId", accountConcept + ":other"}, {run, "packageId", packageConcept + ":other"},
		{run, "createdAt", "2026-10-08T16:00:00.1Z"}, {run, "snapshotArtifactId", "unexpected"}, {run, "report", map[string]any{"sourceVersion": "wrong"}},
		{run, "automatic", true}, {run, "status", "publishing"}, {run, "status", "cancelled"},
	} {
		old := change.row[change.key]
		change.row[change.key] = change.value
		if review.matches(t.Context(), source, run, commit) {
			t.Error("changed", change.key)
		}
		change.row[change.key] = old
	}
	if err := (&Sources{}).DiscardAnalysis(context.Background(), review); err == nil {
		t.Fatal("no person session")
	}
}

func TestConnectionRecoveryOnlyPassesAParkedAnalysisByHand(t *testing.T) {
	discoverytest.BothWays(t, testConnectionRecoveryOnlyPassesAParkedAnalysisByHand)
}

func testConnectionRecoveryOnlyPassesAParkedAnalysisByHand(t *testing.T) {
	const pkg = packageConcept + ":sample"
	const account = accountConcept + ":self"
	const user = "v1:identity:user:operator"
	const at = "2026-10-08T16:00:01Z"
	commit := strings.Repeat("e", 40)
	key, err := snapshotKey(pkg, commit)
	if err != nil {
		t.Fatal(err)
	}
	source := map[string]any{"id": pkg, "accountId": account, "ownerUserId": user, "sourceKind": "repo", "status": "active", "repoUrl": "https://github.com/example/sample", "createdAt": at, "autoDeploy": false, "credentialId": "expired"}
	run := map[string]any{"id": deploymentConcept + ":manual", "packageId": pkg, "accountId": account, "ownerUserId": user, "requestedBy": "operator", "automatic": false, "status": "awaiting_confirm", "createdAt": at, "sourceVersion": commit, "snapshotArtifactId": "blob://" + key, "report": map[string]any{"sourceVersion": commit}}
	review, ok := ReviewSourceTracking(t.Context(), source, user)
	if !ok {
		t.Fatal("valid source")
	}
	if _, ok := review.Connection("unqualified", review.version); ok {
		t.Fatal("unqualified credential")
	}
	if _, ok := review.Connection(credentialConcept+":replacement", time.Time{}); ok {
		t.Fatal("missing connection version")
	}
	if _, ok := review.Connection("", review.version); ok {
		t.Fatal("public connection with a saved version")
	}
	candidate, ok := review.Connection(credentialConcept+":replacement", review.version)
	if !ok || candidate.Current() {
		t.Fatal("replacement refused")
	}
	if err := (&Sources{}).ChangeConnection(context.Background(), candidate); err != memql.ErrCapabilityNotHeld {
		t.Fatal("session required")
	}
	runs := []map[string]any{run}
	for _, began := range []string{"operator", "somebody"} {
		run["requestedBy"] = began
		if busy, err := review.ConnectionBusy(t.Context(), source, runs, user); busy || err != nil {
			t.Fatal("valid manual review blocks recovery", began)
		}
	}
	for key, value := range map[string]any{"automatic": true, "status": "building", "snapshotArtifactId": "invalid"} {
		prior := run[key]
		run[key] = value
		if busy, err := review.ConnectionBusy(t.Context(), source, runs, user); !busy || err != nil {
			t.Fatal("allowed replacement during active or unverifiable attempt", key)
		}
		run[key] = prior
	}
	// The Instance Owner connects it too, and nobody else as long as the connection works. Once that
	// has ended a parked analysis is no reason to keep it, even one that began by itself. A build is.
	const boss = "v1:identity:user:boss"
	owner := auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: boss, Role: auth.RoleOwner})
	developer := auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: boss, Role: auth.RoleDeveloper})
	if busy, err := review.ConnectionBusy(owner, source, runs, boss); busy || err != nil {
		t.Fatal("the Instance Owner cannot connect what somebody else added", busy, err)
	}
	if _, err := review.ConnectionBusy(developer, source, runs, boss); err != memql.ErrCapabilityNotHeld && !auth.PlacesDecide() {
		t.Fatal("anybody connects what somebody else added", err)
	}
	source["autoDeploy"], run["automatic"], run["id"] = true, true, deploymentConcept+":auto-"+strings.Repeat("a", 64)
	automatic, ok := ReviewSourceTracking(t.Context(), source, user)
	if !ok {
		t.Fatal("valid automatic source")
	}
	for _, ended := range []string{"", EndedPerson, EndedRevoked, EndedRefused} {
		source["connectionEnded"] = ended
		for who, ctx := range map[string]context.Context{user: t.Context(), boss: owner} {
			if busy, err := automatic.ConnectionBusy(ctx, source, runs, who); busy != (ended == "") || err != nil {
				t.Errorf("a parked automatic run once the connection has ended as %q keeps %s from connecting it: %v, %v", ended, who, busy, err)
			}
		}
		if busy, err := automatic.ConnectionBusy(developer, source, runs, boss); ended != "" && (busy || err != nil) {
			t.Errorf("a developer cannot connect what has ended as %q: %v, %v", ended, busy, err)
		}
		run["status"] = "building"
		if busy, err := automatic.ConnectionBusy(owner, source, runs, boss); !busy || err != nil {
			t.Errorf("connected beside a build, ended as %q: %v", ended, err)
		}
		run["status"] = "awaiting_confirm"
	}
	source["connectionEnded"], source["autoDeploy"], run["automatic"], run["id"] = "", false, false, deploymentConcept+":manual"
	run["status"] = "running"
	if _, err := review.ConnectionBusy(t.Context(), source, append(runs, map[string]any{"accountId": "other", "packageId": pkg, "status": "failed"}), user); err == nil {
		t.Fatal("active attempt concealed unrelated account")
	}
}

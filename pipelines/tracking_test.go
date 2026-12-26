package pipelines

import (
	"context"
	"testing"

	"github.com/MemQL/Engine/component/auth"
)

func TestTrackingReviewsExactSource(t *testing.T) {
	source := map[string]any{
		"id": packageConcept + ":demo", "accountId": accountConcept + ":self", "ownerUserId": "operator",
		"sourceKind": "repo", "status": "active", "repoUrl": "https://github.com/example/project.git",
		"repoRef": "main", "credentialId": "key", "autoDeploy": false, "createdAt": "2026-10-01T10:00:00Z",
	}
	review, ok := ReviewSourceTracking(t.Context(), source, "operator")
	if !ok || review.Repository() != "example/project" || !review.Allows("archiveSource", false) || !review.Allows("checkSource", true) {
		t.Fatal("active tracking")
	}
	if review.Allows("restoreSource", false) || review.Allows("archiveSource", true) || review.Allows("deploy", false) {
		t.Fatal("invalid transition")
	}
	if _, ok := ReviewSourceTracking(t.Context(), source, "other"); ok {
		t.Fatal("somebody else looks after it")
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
		fresh, ok := ReviewSourceTracking(t.Context(), source, "operator")
		if ok && fresh == review {
			t.Fatal("review not invalidated", c.key)
		}
		source[c.key] = old
	}
	source["status"] = "archived"
	archived, ok := ReviewSourceTracking(t.Context(), source, "operator")
	if !ok || !archived.Allows("restoreSource", true) || archived.Allows("checkSource", false) || archived.Allows("archiveSource", false) {
		t.Fatal("wrong archived operation")
	}
	source["status"] = "active"
	source["autoDeploy"] = true
	auto, ok := ReviewSourceTracking(t.Context(), source, "operator")
	if !ok || auto.Allows("archiveSource", false) {
		t.Fatal("automatic deployment still enabled")
	}
	if err := (&Sources{}).ChangeTracking(context.Background(), review, "archiveSource"); err == nil {
		t.Fatal("no person session")
	}
}

// Whoever added a repository looks after it. So does whoever owns the instance, for every one of
// its own organization. A repository of the platform is only for whoever added it: what may be done
// with it goes by their access at GitHub.
func TestWhoLooksAfterARepository(t *testing.T) {
	const adder, boss = "v1:identity:user:adder", "v1:identity:user:boss"
	for _, c := range []struct {
		account, repository, person string
		role                        auth.Role
		looksAfter                  bool
	}{
		{"self", "example/project", adder, auth.RoleWriter, true},
		{"client", "example/project", adder, auth.RoleWriter, true},
		{"self", "example/project", boss, auth.RoleOwner, true},
		{"client", "example/project", boss, auth.RoleOwner, false},
		{"self", "example/project", boss, auth.RoleAdmin, false},
		{"self", "example/project", boss, auth.RoleDeveloper, false},
		{"self", "MemQL/OS", adder, auth.RoleWriter, true},
		{"self", "MemQL/OS", boss, auth.RoleOwner, false},
	} {
		source := map[string]any{
			"id": packageConcept + ":demo", "accountId": accountConcept + ":" + c.account, "ownerUserId": adder, "sourceKind": "repo",
			"status": "active", "repoUrl": "https://github.com/" + c.repository, "createdAt": "2026-10-01T10:00:00Z",
		}
		ctx := auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: c.person, Role: c.role})
		review, ok := ReviewSourceTracking(ctx, source, c.person)
		if ok != c.looksAfter || review.AddedBy(c.person) != (c.person == adder) {
			t.Errorf("%s as %s and %s in %s: looks after it %v, added it %v", c.person, c.role, c.repository, c.account, ok, review.AddedBy(c.person))
		}
		if _, ok := ReviewSourceTracking(ctx, source, ""); ok {
			t.Errorf("nobody looks after %s", c.repository)
		}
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

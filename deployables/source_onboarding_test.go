package deployables

import (
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestGeneratedSourceOnboarding(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const user = "v1:identity:user:chosen"
	const account = "v1:accounts:account:self"
	const cred = "v1:pipelines:sourceCredential:mine"
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: user, Role: auth.RoleOwner})
	choice := map[string]any{
		"id": cred, "host": "github.com", "ownerUserId": user, "status": "active", "label": "Sample project",
		"createdAt": "2026-10-12T01:00:00Z", "fingerprint": "never-show", "encryptedValue": "never-show",
	}
	connections := []map[string]any{choice}
	queries, writes := 0, 0
	grant := true
	r := inventoryReader{pipelineReader: true, canRead: true, canCreate: true, can: func(part string) bool { return grant && part == "app:pipelines/repositories" },
		read: func(ctx context.Context, name string, args map[string]any) ([]map[string]any, error) {
			if name == "sitesInAccount" || name == "recentSourceRegistrations" {
				return nil, nil
			}
			queries++
			if name != "sourceRegistrationConnections" || len(args) != 0 || !auth.OriginFromContext(ctx).IsInternal() {
				t.Fatal("unsafe connection query", name)
			}
			return connections, nil
		},
	}
	register := func(ctx context.Context, input map[string]any) ([]map[string]any, error) {
		writes++
		if auth.OriginFromContext(ctx).IsInternal() {
			t.Fatal("registration elevated")
		}
		if input["accountId"] != account || input["repoUrl"] != "https://github.com/example/project" || input["packageId"] != "shop" || input["repoRef"] != "release/v2" || input["credentialId"] != cred || len(input) != 5 {
			t.Fatal("unsafe registration fields")
		}
		if !memql.HasRowVersionFence(ctx, "v1:pipelines:sourceCredential", cred) {
			t.Fatal("connection can change during registration")
		}
		return []map[string]any{{"packageId": "v1:deployables:package:shop", "status": "active", "private": "never-show"}}, nil
	}
	call := func(input map[string]any) (map[string]any, error) {
		return r.sourceOnboarding(ctx, account, input, register)
	}
	page, err := r.list(ctx, account, "")
	if err != nil || len(page.Records) != 0 || !page.CanRegister {
		t.Fatal("could not register first source")
	}
	request := map[string]any{"accountId": "self"}
	options, err := call(request)
	encoded, _ := json.Marshal(options)
	if err != nil || string(encoded) != "{\"connections\":[{\"id\":\"mine\",\"label\":\"Sample project\"}]}" {
		t.Fatal("unsafe choice projection", err)
	}
	public := map[string]any{"accountId": "self", "packageId": "shop", "repoUrl": "https://github.com/example/project"}
	pr, err := call(public)
	if err != nil || queries != 1 || pr["connectionLabel"] != "Public repository" || pr["repoRef"] != "" || len(pr) != 5 {
		t.Fatal("bad public review", err)
	}
	private := maps.Clone(public)
	private["repoRef"] = "release/v2"
	private["connection"] = "mine"
	review, err := call(private)
	if err != nil || review["connectionLabel"] != "Sample project" || len(review) != 5 || writes != 0 || review["revision"] == pr["revision"] || !regexp.MustCompile("^[0-9a-f]{64}$").MatchString(siteText(review, "revision")) {
		t.Fatal("missing read-only scoped review", err)
	}
	confirmation := maps.Clone(private)
	confirmation["revision"] = review["revision"]
	for _, item := range []struct {
		key   string
		value any
	}{
		{"packageId", "other"}, {"repoRef", "main"}, {"repoUrl", "https://github.com/other/project"},
		{"connection", ""}, {"connection", "unknown"}, {"connection", cred}, {"revision", "expired"}, {"token", "forbidden"},
	} {
		changed := maps.Clone(confirmation)
		changed[item.key] = item.value
		if _, err := call(changed); err == nil {
			t.Fatal("accepted changed review", item.key)
		}
	}
	for _, item := range []struct {
		key   string
		value any
	}{
		{"status", "revoked"}, {"host", "other.example"}, {"ownerUserId", "another"}, {"label", "Renamed"},
		{"id", "v1:other:type:mine"}, {"createdAt", ""},
	} {
		old := choice[item.key]
		choice[item.key] = item.value
		if _, err := call(confirmation); err == nil {
			t.Fatal("accepted stale connection", item.key)
		}
		choice[item.key] = old
	}
	for _, flag := range []*bool{&grant, &r.pipelineReader, &r.canRead, &r.canCreate} {
		*flag = false
		page, err = r.list(ctx, account, "")
		if err != nil || page.CanRegister {
			t.Fatal("advertised ungranted registration")
		}
		before := queries
		if _, err = call(confirmation); err == nil || queries != before {
			t.Fatal("queried or registered without grants")
		}
		*flag = true
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	page, _ = r.list(ctx, account, "")
	if _, err = call(confirmation); err == nil || page.CanRegister {
		t.Fatal("ignored generated changes switch")
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	if writes != 0 {
		t.Fatal("unexpected registration")
	}
	result, err := call(confirmation)
	if err != nil || result["packageId"] != "shop" || result["status"] != "active" || len(result) != 2 || writes != 1 {
		t.Fatal("registration result", err)
	}
	connections = nil
	options, err = call(request)
	encoded, _ = json.Marshal(options)
	if err != nil || string(encoded) != "{\"connections\":[]}" {
		t.Fatal("empty choices must be an array")
	}
	if _, err = call(confirmation); err == nil {
		t.Fatal("selected connection disappeared")
	}
}

func TestSourceInputAndReviewBinding(t *testing.T) {
	for _, bad := range []string{"", "https://github.com/example/repo.git", "http://github.com/example/repo", "https://www.github.com/example/repo", "https://github.com/a--b/repo", "https://github.com/name/repo/", "https://github.com/user@github.com/example", "https://github.com/sample/path?query", "https://github.com/example/%2e", "https://github.com/example/.."} {
		if validSourceInput("app", bad, "main") {
			t.Fatal("invalid remote accepted")
		}
	}
	const repo = "https://github.com/example/.github"
	for _, bad := range []string{"", strings.Repeat("p", 65), "id:other", "wrong/name", "with space"} {
		if validSourceInput(bad, repo, "main") {
			t.Fatal("invalid package id")
		}
	}
	for _, bad := range []string{"-option", "main..next", "a//b", "a/.b", "a/b.LOCK/next", "a/", "a.", "a b", strings.Repeat("z", 101)} {
		if validSourceInput("app", repo, bad) {
			t.Fatal("invalid ref", bad)
		}
	}
	for _, good := range []string{"", "main", "feature-v1/a_b.2"} {
		if !validSourceInput("A_1-B", repo, good) {
			t.Fatal("valid input rejected", good)
		}
	}
	rev := sourceRevision("one", "acct", "app", repo, "main", "first", "Project")
	for _, other := range []string{
		sourceRevision("two", "acct", "app", repo, "main", "first", "Project"),
		sourceRevision("one", "other", "app", repo, "main", "first", "Project"),
		sourceRevision("one", "acct", "app", repo, "main", "second", "Project"),
	} {
		if other == rev {
			t.Fatal("review can be reused across actor, account or connection")
		}
	}
}

func TestSourceChoiceLabelsAndBounds(t *testing.T) {
	const user = "v1:identity:user:operator"
	var rows []map[string]any
	for i, label := range []string{"Project 4", "project 4", "Public repository", "GitHub  connection 2", "abc\nlabel", "example...abcd", "password", "opaque-0123456789abcdef0123456789"} {
		rows = append(rows, map[string]any{
			"id": registrationCredential + ":" + string(rune('a'+i)), "host": "github.com", "ownerUserId": user, "label": label,
			"status": "active", "createdAt": "2026-10-10T00:00:00Z",
		})
	}
	r := inventoryReader{read: func(context.Context, string, map[string]any) ([]map[string]any, error) {
		return rows, nil
	}}
	choices, err := r.registrationConnections(context.Background(), user)
	if err != nil || len(choices) != len(rows) || choices[0].Label != "Project 4" {
		t.Fatal("expected only bounded choices", err)
	}
	seen := map[string]bool{}
	for i, c := range choices {
		if seen[c.Label] || i > 0 && !strings.HasPrefix(c.Label, "GitHub connection ") {
			t.Fatalf("unsafe or duplicate label at %d", i)
		}
		seen[c.Label] = true
	}
	rows = append(rows, rows[0])
	if _, err := r.registrationConnections(context.Background(), user); err == nil {
		t.Fatal("accepted duplicate connection ID")
	}
	rows = make([]map[string]any, 51)
	for i := range rows {
		rows[i] = map[string]any{
			"id": registrationCredential + ":" + strings.Repeat("x", i+1), "host": "github.com", "ownerUserId": user,
			"label": "Project", "status": "active", "createdAt": "2026-10-10T00:00:00Z",
		}
	}
	if _, err := r.registrationConnections(context.Background(), user); err == nil {
		t.Fatal("accepted an overfull result")
	}
	rows = rows[:50]
	if choices, err := r.registrationConnections(context.Background(), user); err != nil || len(choices) != 50 {
		t.Fatal("rejected valid bounded result", err)
	}
}

func TestPublicSourceConfirmation(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const user, account = "v1:identity:user:caller", "v1:accounts:account:self"
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: user, Role: auth.RoleOwner})
	r := inventoryReader{pipelineReader: true, canRead: true, canCreate: true, can: func(string) bool { return true }}
	input := map[string]any{"accountId": "self", "packageId": "one", "repoUrl": "https://github.com/example/project"}
	rev, err := r.sourceOnboarding(ctx, account, input, nil)
	if err != nil {
		t.Fatal(err)
	}
	input["revision"] = rev["revision"]
	reply := map[string]any{"packageId": "v1:deployables:package:one", "status": "active"}
	writes := 0
	apply := func(_ context.Context, fields map[string]any) ([]map[string]any, error) {
		writes++
		if len(fields) != 3 || fields["accountId"] != account || fields["repoUrl"] != input["repoUrl"] || fields["packageId"] != "one" {
			t.Fatal("unexpected public arguments")
		}
		return []map[string]any{reply}, nil
	}
	for _, change := range []map[string]any{{"connection": ""}, {"connection": nil}, {"revision": ""}, {"accountId": "another"}, {"credentialId": "injected"}} {
		changed := maps.Clone(input)
		maps.Copy(changed, change)
		if _, err := r.sourceOnboarding(ctx, account, changed, apply); err == nil || writes != 0 {
			t.Fatal("malformed confirmation reached registration")
		}
	}
	if _, err := r.sourceOnboarding(ctx, account, input, apply); err != nil || writes != 1 {
		t.Fatal("public confirmation failed", err)
	}
	reply["status"] = "archived"
	if _, err := r.sourceOnboarding(ctx, account, input, apply); err == nil {
		t.Fatal("accepted inactive registration")
	}
	reply["status"] = "active"
	reply["packageId"] = "v1:deployables:package:other"
	if _, err := r.sourceOnboarding(ctx, account, input, apply); err == nil {
		t.Fatal("accepted registration of another package")
	}
}

func TestRegistrationReadback(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const actor = "v1:identity:user:chosen"
	const account = "v1:accounts:account:self"
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": actor})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: actor, Role: auth.RoleOwner})
	record := map[string]any{"id": "v1:deployables:package:docs", "ownerUserId": actor, "accountId": account, "status": "active", "sourceKind": "repo", "autoDeploy": false, "repoUrl": "never-return", "credentialId": "private"}
	rows := []map[string]any{record}
	r := inventoryReader{pipelineReader: true, canRead: true, canCreate: true, can: func(part string) bool { return part == "app:pipelines/repositories" }, read: func(ctx context.Context, key string, args map[string]any) ([]map[string]any, error) {
		if key == "sourceRegistrationConnections" {
			return nil, nil
		}
		if key != "recentSourceRegistrations" || len(args) != 1 || args["accountId"] != account || !auth.OriginFromContext(ctx).IsInternal() {
			t.Fatal("wrong read scope")
		}
		return rows, nil
	}}
	read := func() (map[string]any, error) {
		return r.sourceOnboarding(ctx, account, map[string]any{"accountId": "self"}, nil)
	}
	page, err := read()
	data, _ := json.Marshal(page["recent"])
	if err != nil || string(data) != `[{"automatic":false,"id":"docs"}]` {
		t.Fatal("expected only the active package ID and automation setting")
	}
	for key, value := range map[string]any{"accountId": "another", "ownerUserId": "another", "sourceKind": "other", "status": "archived", "autoDeploy": nil, "id": "wrong:id"} {
		row := maps.Clone(record)
		row[key] = value
		rows = []map[string]any{row}
		if _, err := read(); err == nil {
			t.Fatal("accepted inconsistent recent source", key)
		}
	}
}

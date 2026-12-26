package deployables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery"
)

func TestGeneratedRepositoryTracking(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const pkg = "v1:deployables:package:demo"
	const acct = "v1:accounts:account:self"
	const user = "v1:identity:user:source-owner"
	const at = "2026-12-08T09:00:00Z"
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: user, Role: auth.RoleDeveloper})
	site := map[string]any{
		"id": "v1:deployables:site:web", "kind": "static", "status": "live", "hostname": "web.example",
		"packageId": pkg, "accountId": acct, "createdAt": at,
	}
	source := map[string]any{
		"id": pkg, "sourceKind": "repo", "status": "active", "ownerUserId": user, "accountId": acct, "createdAt": at,
		"repoUrl": "https://github.com/example/sample.git", "repoRef": "main", "credentialId": "hidden", "autoDeploy": false,
	}
	run := map[string]any{
		"id": "v1:deployables:packageDeployment:a", "accountId": acct, "packageId": pkg, "createdAt": at, "status": "succeeded",
		"report": map[string]any{"manifest": map[string]any{"pipeline": map[string]any{"stages": []any{map[string]any{"name": "static", "steps": []any{map[string]any{"run": "never display this"}}}}}}},
	}
	runs := []map[string]any{run}
	grants := map[string]bool{partPrefix + "deploy": true, "app:pipelines/repositories": true}
	r := inventoryReader{pipelineReader: true, can: func(key string) bool { return grants[key] }, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "packageById":
			return []map[string]any{source}, nil
		case "packageDeployments":
			return runs, nil
		case "customDomainsForSite":
			return nil, nil
		}
		t.Fatal("unexpected read", name)
		return nil, nil
	}}
	read := func(section string) (*operationPage, error) {
		return r.section(ctx, acct, map[string]any{"siteId": "web", "section": section})
	}
	details, err := r.one(ctx, acct, "web", "")
	if err != nil || !strings.Contains(strings.Join(details["sections"].([]string), " "), "tracking") {
		t.Fatal("missing tracking section", err)
	}
	r.pipelineReader = false
	if _, err := read("tracking"); err == nil {
		t.Fatal("missing Pipelines read grant")
	}
	r.pipelineReader = true
	v, err := read("tracking")
	if err != nil {
		t.Fatal("missing authorized source tracking", err)
	}
	available := func(v *operationPage, name string) bool { _, ok := v.changes[name]; return ok }
	if !available(v, "checkSource") || !available(v, "archiveSource") || available(v, "automation") {
		t.Fatal("wrong tracking actions")
	}
	raw, _ := json.Marshal(v)
	for _, private := range []string{"hidden", "never display this", user, "https://"} {
		if strings.Contains(string(raw), private) {
			t.Fatal("unsafe tracking detail")
		}
	}
	for _, required := range []string{"example/sample", "main", "all websites", "1 stage", "1 step"} {
		if !strings.Contains(string(raw), required) {
			t.Fatal("missing review detail", required)
		}
	}
	apply := map[string]any{"operation": "archiveSource", "revision": v.Revision}
	for _, tc := range []struct {
		key   string
		value any
	}{
		{"repoUrl", "https://github.com/example/changed"}, {"repoRef", "other"}, {"createdAt", "2026-12-08T09:00:01Z"}, {"autoDeploy", true},
	} {
		old := source[tc.key]
		source[tc.key] = tc.value
		changed, err := read("tracking")
		if err != nil || changed.Revision == v.Revision {
			t.Fatal("stale tracking approval", tc.key)
		}
		if _, err := changed.apply(ctx, apply, nil); err == nil {
			t.Fatal("changed source accepted")
		}
		if tc.key == "autoDeploy" && available(changed, "archiveSource") {
			t.Fatal("automatic package archivable")
		}
		source[tc.key] = old
	}
	run["status"] = "awaiting_confirm"
	if waiting, err := read("tracking"); err != nil || available(waiting, "archiveSource") || !available(waiting, "checkSource") {
		t.Fatal("pending run could be stranded")
	}
	run["status"] = "succeeded"
	source["status"] = "archived"
	if paused, err := read("tracking"); err != nil || len(paused.Records) != 1 || !available(paused, "restoreSource") {
		t.Fatal("expected explicit resume only")
	}
	if paused, err := read("source"); err != nil || len(paused.Records) != 0 {
		t.Fatal("paused package offers analysis or automation")
	}
	source["status"] = "active"
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	if readonly, err := read("tracking"); err != nil || len(readonly.Records) > 0 || !strings.Contains(fmt.Sprint(readonly.Facts), "Stage 1") {
		t.Fatal("read-only tracking must keep the inspection and hide actions")
	}
	runs = nil
	if empty, err := read("tracking"); err != nil || !strings.Contains(fmt.Sprint(empty.Facts), "No package analysis yet") {
		t.Fatal("missing analysis guidance")
	}
	runs = []map[string]any{run}
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	for key := range grants {
		grants[key] = false
		if _, err := read("tracking"); err == nil {
			t.Fatal("missing grant", key)
		}
		grants[key] = true
	}
	for _, tc := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{source, "ownerUserId", "other"}, {source, "accountId", "other"}, {source, "repoUrl", "https://invalid.example"}, {run, "accountId", "other"}, {site, "status", "archived"},
	} {
		old := tc.row[tc.key]
		tc.row[tc.key] = tc.value
		if _, err := read("tracking"); err == nil {
			t.Fatal("unsafe tracking access", tc.key)
		}
		tc.row[tc.key] = old
	}
}

// Whoever added a repository looks after it, and so does whoever owns the instance, for every one
// of its own organization: they check, archive and restore it, place what it holds and stop its
// automatic builds. Its connection stays with whoever added it. A repository of the platform goes
// by their access at GitHub, so nobody else is offered to analyze it or to change its builds.
func TestWhoLooksAfterARepository(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const pkg, at, adder, boss = "v1:deployables:package:demo", "2026-12-08T09:00:00Z", "v1:identity:user:adder", "v1:identity:user:boss"
	for _, c := range []struct {
		who                               string
		role                              auth.Role
		in, repository                    string
		tracks, connects, stops, analyzes bool
	}{
		{adder, auth.RoleDeveloper, "self", "example/sample", true, true, true, true},
		{adder, auth.RoleDeveloper, "self", "MemQL/OS", true, true, true, true},
		{boss, auth.RoleOwner, "self", "example/sample", true, false, true, true},
		{boss, auth.RoleOwner, "self", "MemQL/OS", false, false, false, false},
		{boss, auth.RoleOwner, "client", "example/sample", false, false, true, true},
		{boss, auth.RoleDeveloper, "self", "example/sample", false, false, false, true},
		{boss, auth.RoleDeveloper, "self", "MemQL/OS", false, false, false, false},
	} {
		account := "v1:accounts:account:" + c.in
		what := fmt.Sprintf("%s as %s and %s in %s", c.who, c.role, c.repository, c.in)
		site := map[string]any{"id": "v1:deployables:site:web", "kind": "static", "status": "live", "hostname": "web.example", "packageId": pkg, "accountId": account, "createdAt": at}
		source := map[string]any{"id": pkg, "sourceKind": "repo", "status": "active", "ownerUserId": adder, "accountId": account, "createdAt": at,
			"repoUrl": "https://github.com/" + c.repository, "repoRef": "main", "credentialId": registrationCredential + ":one", "autoDeploy": false}
		connection := map[string]any{"id": registrationCredential + ":one", "host": "github.com", "ownerUserId": adder, "status": "active", "label": "One", "createdAt": at}
		ctx := auth.ContextWithClaims(t.Context(), map[string]any{"sub": c.who})
		ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: c.who, Role: c.role})
		r := inventoryReader{pipelineReader: true, canRead: true, canCreate: true, preview: true, sourceWriter: true, can: func(string) bool { return true },
			ownerMayDeploy: func(context.Context, map[string]any) (bool, error) { return false, nil },
			read: func(_ context.Context, name string, _ map[string]any) ([]map[string]any, error) {
				return map[string][]map[string]any{"siteById": {site}, "packageById": {source}, "placementSources": {source}, "sourceRegistrationConnections": {connection}}[name], nil
			}}
		offers := func(section string) (string, bool) {
			t.Helper()
			page, err := r.section(ctx, account, map[string]any{"siteId": "web", "section": section})
			if errors.Is(err, inventoryDenied) {
				return "", false
			} else if err != nil {
				t.Fatal(err)
			}
			return strings.Join(slices.Sorted(maps.Keys(page.changes)), " "), true
		}
		details, err := r.one(ctx, account, "web", "")
		if err != nil {
			t.Fatal(err)
		}
		sections, _ := details["sections"].([]string)
		if slices.Contains(sections, "tracking") != c.tracks || slices.Contains(sections, "sourceConnection") != c.connects {
			t.Errorf("%s: the sections are %v", what, sections)
		}
		if got, ok := offers("tracking"); ok != c.tracks || ok && got != "archiveSource checkSource" {
			t.Errorf("%s: the repository offers %q, %v", what, got, ok)
		}
		if got, ok := offers("sourceConnection"); ok != c.connects || ok && !strings.Contains(got, "checkConnection") {
			t.Errorf("%s: the connection offers %q, %v", what, got, ok)
		}
		list, err := r.placement(ctx, account, map[string]any{})
		if err != nil || (len(list.Records) == 1) != c.tracks {
			t.Errorf("%s: %v to place, %v", what, list, err)
		}
		if page, err := r.placement(ctx, account, map[string]any{"selection": "demo"}); (err == nil) != c.tracks {
			t.Errorf("%s: placing it answered %v", what, err)
		} else if err == nil {
			if _, connects := page.changes["checkConnection"]; page.changes["analyze"].name == "" || connects != c.connects {
				t.Errorf("%s: to place it is offered %v", what, slices.Sorted(maps.Keys(page.changes)))
			}
		}
		source["autoDeploy"] = true
		if got, _ := offers("source"); strings.Contains(got, "automation") != c.stops || strings.Contains(got, "analyze") != c.analyzes {
			t.Errorf("%s: the source offers %q", what, got)
		}
		page, err := r.section(ctx, account, map[string]any{"siteId": "web", "section": "source"})
		if err != nil {
			t.Fatal(err)
		}
		if facts := fmt.Sprint(page.Facts); !strings.Contains(facts, "Automatic builds wait") || strings.Contains(facts, "anybody who may deploy") != (c.repository != "MemQL/OS") {
			t.Errorf("%s: while its person may not deploy the source says %s", what, facts)
		}
		source["status"] = "archived"
		if got, _ := offers("source"); (got == "automation") != c.stops {
			t.Errorf("%s: archived, the source offers %q", what, got)
		}
		source["autoDeploy"] = false
		if got, ok := offers("tracking"); ok != c.tracks || ok && got != "restoreSource" {
			t.Errorf("%s: archived, the repository offers %q, %v", what, got, ok)
		}
	}
}

// Automatic builds run in the name of whoever added the repository. While they may not deploy
// none starts, and the page says so to everybody who reads it.
func TestTheSourcePageSaysThatAutomaticBuildsWaitForTheirPerson(t *testing.T) {
	const pkg, acct, at = "v1:deployables:package:demo", "v1:accounts:account:self", "2026-12-08T09:00:00Z"
	site := map[string]any{"id": "v1:deployables:site:web", "kind": "static", "status": "live", "hostname": "web.example", "packageId": pkg, "accountId": acct, "createdAt": at}
	source := map[string]any{"id": pkg, "sourceKind": "repo", "status": "active", "ownerUserId": "v1:identity:user:somebody", "accountId": acct, "createdAt": at, "autoDeploy": true}
	may, unread, asked := true, error(nil), 0
	r := inventoryReader{
		read: func(_ context.Context, name string, _ map[string]any) ([]map[string]any, error) {
			return map[string][]map[string]any{"siteById": {site}, "packageById": {source}}[name], nil
		},
		ownerMayDeploy: func(_ context.Context, row map[string]any) (bool, error) {
			asked++
			if row["id"] != pkg {
				t.Errorf("asked about %v", row["id"])
			}
			return may, unread
		},
	}
	says := func() bool {
		t.Helper()
		v, err := r.section(t.Context(), acct, map[string]any{"siteId": "web", "section": "source"})
		if err != nil {
			t.Fatal(err)
		}
		facts := fmt.Sprint(v.Facts)
		if strings.Contains(facts, "somebody") {
			t.Errorf("the page names the person: %s", facts)
		}
		return strings.Contains(facts, "Automatic builds wait") && strings.Contains(facts, "may not deploy")
	}
	if says() {
		t.Error("it says so of somebody who may deploy")
	}
	may = false
	if !says() {
		t.Error("it says nothing of somebody who may not")
	}
	asked = 0
	for key, value := range map[string]any{"autoDeploy": false, "status": "archived"} {
		before := source[key]
		source[key] = value
		if says() || asked != 0 {
			t.Errorf("with %s %v it was asked %d times", key, value, asked)
		}
		source[key] = before
	}
	r.planning = true
	if says() || asked != 0 {
		t.Errorf("the plan of what can be done asked %d times", asked)
	}
	r.planning = false
	ctx, missing := discovery.Missing(t.Context())
	unread = errors.New("no such table")
	if _, err := r.section(ctx, acct, map[string]any{"siteId": "web", "section": "source"}); !errors.Is(err, unread) || !errors.Is(missing.Err(), unread) {
		t.Errorf("not read: %v, and kept as such: %v", err, missing.Err())
	}
}

func TestPipelineDeclarationInspection(t *testing.T) {
	revision := strings.Repeat("a", 40)
	first := map[string]any{"name": "private-first", "steps": []any{
		map[string]any{"name": "private-check", "run": "private-command", "timeout": "2m", "image": "private-image", "secrets": []any{"private-key"}},
		map[string]any{"name": "private-upload", "artifacts": []any{"private-path"}},
	}}
	second := map[string]any{"name": "private-second", "needs": []any{"private-first"}, "channel": "private-channel", "steps": []any{map[string]any{"timeout": "90s"}}}
	manifest := map[string]any{"pipeline": map[string]any{"stages": []any{first, second}}}
	report := map[string]any{"manifest": manifest, "sourceVersion": revision}
	run := map[string]any{"sourceVersion": revision, "report": report, "status": "failed", "error": map[string]any{"code": "deployment_failed", "scope": "publish", "message": "private-issue"}, "buildLogTail": "private-log"}
	view := func() string {
		t.Helper()
		v := &operationPage{}
		v.pipelineDeclaration(run)
		if len(v.Records)+len(v.Links)+len(v.changes) != 0 || v.Watch {
			t.Fatal("inspection offered an action")
		}
		raw, _ := json.Marshal(v.Facts)
		if strings.Contains(string(raw), "private-") {
			t.Fatal("private metadata escaped")
		}
		return string(raw)
	}
	facts := view()
	for _, text := range []string{"2 stages and 3 steps", "Stage 1", "Stage 2", "Requires stage 1", "Step 1 timeout 2m", "Step 1 timeout 1m30s", revision, "Package failure", "Build and stage", "Job results"} {
		if !strings.Contains(facts, text) {
			t.Errorf("missing %s", text)
		}
	}
	run["error"] = map[string]any{"code": "deployment_interrupted", "scope": "confirm"}
	if facts = view(); !strings.Contains(facts, "Confirm and check permissions") {
		t.Error("the phase of an interrupted build is missing")
	}
	run["error"] = map[string]any{"code": "private-code", "scope": "private-scope"}
	if facts = view(); !strings.Contains(facts, "Phase unavailable") {
		t.Fatal("unknown failure phase is not safe to display")
	}
	run["status"] = "succeeded"
	if facts = view(); strings.Contains(facts, "Package failure") || strings.Contains(facts, "Build and stage") {
		t.Fatal("stale failure projected")
	}
	run["sourceVersion"] = "private-revision"
	if facts = view(); strings.Contains(facts, "Stage 1") || !strings.Contains(facts, "unavailable") {
		t.Fatal("mismatched revision")
	}
	run["sourceVersion"] = revision
	manifest["pipeline"] = false
	if facts = view(); !strings.Contains(facts, "unavailable") || strings.Contains(facts, "No pipeline declared") {
		t.Fatal("malformed declaration shown as missing")
	}
	delete(manifest, "pipeline")
	if !strings.Contains(view(), "No pipeline declared") {
		t.Fatal("missing declaration")
	}
	delete(report, "manifest")
	if !strings.Contains(view(), "No saved manifest") {
		t.Fatal("missing report")
	}
}

func TestTrackingInspectionBounded(t *testing.T) {
	makeRun := func(n, count int) map[string]any {
		stages := make([]any, n)
		for i := range stages {
			steps := make([]any, count)
			for j := range steps {
				steps[j] = map[string]any{"timeout": "6h"}
			}
			needs := make([]any, i)
			for j := range needs {
				needs[j] = fmt.Sprintf("stage-%d", j)
			}
			stages[i] = map[string]any{"name": fmt.Sprintf("stage-%d", i), "steps": steps, "needs": needs}
		}
		return map[string]any{"report": map[string]any{"manifest": map[string]any{"pipeline": map[string]any{"stages": stages}}}}
	}
	for _, size := range [][2]int{{64, 1}, {1, 64}, {65, 1}, {1, 65}, {7, 10}} {
		v := &operationPage{}
		v.pipelineDeclaration(makeRun(size[0], size[1]))
		if len(v.Facts) > 80 {
			t.Fatal("tracking facts exceed the generated section budget")
		}
		for _, fact := range v.Facts {
			if len(fact.Note) > 240 {
				t.Fatal("unbounded note")
			}
		}
		text := fmt.Sprint(v.Facts)
		if size[0]*size[1] > 64 {
			if strings.Contains(text, "Stage 1") || !strings.Contains(text, "unavailable") {
				t.Fatal("oversized report shown as complete")
			}
		} else if !strings.Contains(text, "64 steps") {
			t.Fatal("missing bounded inspection")
		}
	}
}

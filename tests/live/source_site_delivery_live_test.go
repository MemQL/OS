//go:build live

package live

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/pipelines"
)

// The repository is the sole upstream fixture. The credential, runs, build
// worker, immutable bundles, candidate promotions and public listener are real.
func TestPackagePublicationLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "source through serving"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	queue := hostedTestQueue(t)
	fixture := sourceFixture(t)
	const hostname = "delivery.example.test"
	manifest := "formatVersion: 1\nname: sample\ndeployables:\n  - name: web\n    path: web\n    kind: static\n    deployment: {slug: delivery}\n    build: {command: sh build.sh, output: dist}\n"
	manifest += fmt.Sprintf("    assets:\n      - path: release/sample.txt\n        source: https://github.com/example/sample/releases/download/v1/sample.txt\n        sha256: %x\n        size: %d\n", sha256.Sum256([]byte(sampleReleaseAsset)), len(sampleReleaseAsset))
	manifest += `pipeline:
  stages:
    - name: hidden-first
      steps:
        - name: hidden-check
          run: echo hidden-output
          timeout: 2m
    - name: hidden-next
      needs: [hidden-first]
      steps:
        - name: hidden-verify
          run: echo hidden-command
`
	advance := func(c string) string {
		t.Helper()
		version := strings.Repeat(c, 40)
		fixture.advance(t, version, map[string]string{
			"memql-package.yaml": manifest, "web/source.txt": "revision " + c,
			"web/build.sh": "set -eu\nmkdir -p dist\ncat source.txt > dist/index.html\n",
		})
		return version
	}
	a := advance("a")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	worker, workAddr, _ := startSourceTestNode(t, ctx, "workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+workAddr)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	_, public, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	one := func(name string, args map[string]any) map[string]any {
		t.Helper()
		parts := strings.Fields(name)
		r, err := owner.queries.ExecuteNamed(ctx, parts[1], call(t, name, args))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(r.Rows()) != 1 {
			t.Fatalf("%s returned %d rows", name, len(r.Rows()))
		}
		return r.Rows()[0]
	}
	credential := one("builtin sourceCredentialCreate", map[string]any{"host": "github.com", "token": fixture.token, "label": "sample repository"})
	const pid = "delivery-source"
	one("mutation createPackage", map[string]any{"packageId": pid, "accountId": "self", "name": "sample", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": credential["credentialId"], "autoDeploy": false})
	analysis := one("builtin packageDeploy", map[string]any{"packageId": pid})
	if analysis["status"] != "awaiting_confirm" {
		t.Fatalf("first deployment did not park: %v", analysis["status"])
	}
	confirm := one("builtin packageDeploy", map[string]any{"packageId": pid, "deploymentId": analysis["deploymentId"], "confirm": true})
	if confirm["status"] != "succeeded" {
		t.Fatalf("first confirmation status %v", confirm["status"])
	}
	site := func() map[string]any { return one("query sitesForPackage", map[string]any{"packageId": pid}) }
	current := site()
	siteID := current["id"]
	if current["hostname"] != hostname {
		t.Fatalf("hostname = %v", current["hostname"])
	}
	served := func(path string, wantStatus int, want string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+public+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = hostname
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != wantStatus || (want != "" && string(body) != want) {
			t.Fatalf("GET %s = HTTP %d %q; want %d %q", hostname, response.StatusCode, body, wantStatus, want)
		}
	}
	// Promotion journals a site change; its asynchronous reconciler must
	// eventually report the serving revision on the package itself.
	waitVersion := func(want string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for {
			row := one("query packageById", map[string]any{"packageId": pid})
			if row["deployedVersion"] == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("package serving version = %v, want %s", row["deployedVersion"], want)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	refA, _ := current["candidateRef"].(string)
	if refA == "" || current["bundleRef"] != "" && current["bundleRef"] != nil {
		t.Fatalf("first build was not staged as a candidate: %v", current)
	}
	served("/", http.StatusNotFound, "")
	promote := func(ref string) {
		one("mutation promoteSiteCandidate", map[string]any{"siteId": siteID, "candidateRef": ref})
	}
	promote(refA)
	one("mutation updateSiteStatus", map[string]any{"siteId": siteID, "status": "live"})
	served("/", http.StatusOK, "revision a")
	waitVersion(a)
	one("builtin packageSetAutoDeploy", map[string]any{"packageId": pid, "autoDeploy": true})
	b := advance("b")
	actor, err := memql.ContextAsInstance(ctx, "system:pipelines:poll")
	if err != nil {
		t.Fatal(err)
	}
	poll, err := worker.Engine().Execute(auth.ContextWithInternalOrigin(actor), "builtin packagePollUpstream()")
	if err != nil {
		t.Fatal(err)
	}
	rows := memql.MaterializeRows(poll.OutputPayload())
	if len(rows) != 1 || fmt.Sprint(rows[0]["failed"]) != "0" {
		t.Fatalf("workbench poll: %v", rows)
	}
	current = site()
	refB, _ := current["candidateRef"].(string)
	if current["id"] != siteID || current["hostname"] != hostname || current["bundleRef"] != refA || refB == "" || refB == refA {
		t.Fatalf("second version did not stage on the existing site: %v", current)
	}
	served("/", http.StatusOK, "revision a")
	waitVersion(a)
	runs, err := owner.queries.ExecuteNamed(ctx, "packageDeployments", call(t, "query packageDeployments", map[string]any{"packageId": pid}))
	if err != nil {
		t.Fatal(err)
	}
	history := runs.Rows()
	if len(history) != 2 || history[0]["sourceVersion"] != b || history[0]["automatic"] != true || history[0]["status"] != "succeeded" || history[1]["sourceVersion"] != a {
		t.Fatalf("unexpected two-version history: %d rows", len(history))
	}
	for _, h := range history {
		if !strings.HasSuffix(fmt.Sprint(h["buildLogTail"]), "build\nbuilt\nuploaded\nstaged") {
			t.Fatal("missing deploy sequence")
		}
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	bare := func(v any) string { return memql.BareShortId(fmt.Sprint(v)) }
	change := func(section, selection, operation string) {
		t.Helper()
		args := map[string]any{"accountId": "self", "siteId": bare(siteID), "section": section}
		if selection != "" {
			args["selection"] = selection
		}
		view := one("builtin deployableSection", args)
		checkProjection(t, ctx, owner, args, view["revision"], operation)
		if !strings.Contains(fmt.Sprint(view["records"]), operation) {
			t.Fatalf("missing action %s on %s", operation, section)
		}
		args["operation"] = operation
		args["revision"] = view["revision"]
		if one("builtin deployableChange", args)["applied"] != operation {
			t.Fatal("wrong operation")
		}
	}
	releasePage := func() map[string]any {
		return one("builtin deployableSection", map[string]any{"accountId": "self", "siteId": bare(siteID), "section": "release"})
	}
	review := releasePage()
	for _, text := range []string{hostname, "immediately", "sandbox", "Versions and builds"} {
		if !strings.Contains(fmt.Sprint(review["records"]), text) {
			t.Fatal("missing approval detail", text)
		}
	}
	if site()["bundleRef"] != refA || site()["candidateRef"] != refB {
		t.Fatal("review changed the placements")
	}
	change("release", "", "promote")
	if strings.Contains(fmt.Sprint(releasePage()["records"]), "Publish staged version") {
		t.Fatal("promotion offered after the candidate was cleared")
	}

	served("/", http.StatusOK, "revision b")
	waitVersion(b)
	served("/release/sample.txt", http.StatusOK, sampleReleaseAsset)

	t.Run("private recovery keeps the public version", func(t *testing.T) {
		change("release", "", "recoverSandbox")
		if got := site(); got["candidateRef"] != refB || got["bundleRef"] != refB || got["status"] != "live" {
			t.Fatal("failed to restore sandbox from production")
		}
		change("history", bare(analysis["deploymentId"]), "recoverBuild")
		if got := site(); got["candidateRef"] != refA || got["bundleRef"] != refB || got["status"] != "live" {
			t.Fatal("old build did not remain private")
		}
		// The sandbox candidate must go through a publish review. Restoring
		// from history cannot bypass that review by pointing to the same build.
		selected := one("builtin deployableSection", map[string]any{"accountId": "self", "siteId": bare(siteID), "section": "history", "selection": bare(analysis["deploymentId"])})
		for _, record := range selected["records"].([]any) {
			if record.(map[string]any)["id"] == "restore" {
				t.Fatal("rollback bypasses staged candidate review")
			}
		}
		if !strings.Contains(fmt.Sprint(releasePage()["records"]), "Publish staged version") {
			t.Fatal("missing publish review after recovery")
		}
		change("release", "", "recoverSandbox")
		if got := site(); got["candidateRef"] != refB || got["bundleRef"] != refB {
			t.Fatal("recovery did not reset the sandbox independently")
		}
		served("/", http.StatusOK, "revision b")
	})
	change("source", "", "automation")
	if one("query packageById", map[string]any{"packageId": pid})["autoDeploy"] != false {
		t.Fatal("automation still on")
	}
	t.Run("review verify and recover a saved repository connection", func(t *testing.T) {
		before := site()
		page := func() map[string]any {
			view := one("builtin deployableSection", map[string]any{"accountId": "self", "siteId": bare(siteID), "section": "sourceConnection"})
			for _, private := range []string{fixture.token, bare(credential["credentialId"]), "fingerprint", "encryptedValue"} {
				if strings.Contains(fmt.Sprint(view), private) {
					t.Fatal("private connection detail escaped")
				}
			}
			return view
		}
		assertCurrent := func(id any) {
			t.Helper()
			current := one("query packageById", map[string]any{"packageId": pid})
			if current["credentialId"] != id || current["autoDeploy"] != false || current["repoRef"] != "main" || current["status"] != "active" || !reflect.DeepEqual(site(), before) {
				t.Fatal("connection change altered scope or placements")
			}
		}
		attempt := func(op string, rev any) {
			t.Helper()
			args := map[string]any{"accountId": "self", "siteId": bare(siteID), "section": "sourceConnection", "operation": op, "revision": rev}
			if _, err := owner.queries.ExecuteNamed(ctx, "deployableChange", call(t, "builtin deployableChange", args)); err == nil || strings.Contains(err.Error(), fixture.token) {
				t.Fatal("unsafe connection confirmation")
			}
			assertCurrent(credential["credentialId"])
		}
		change("sourceConnection", "", "checkConnection")
		// The private fixture rejects anonymous reads.
		attempt("setConnection.0", page()["revision"])
		save := func() any {
			return one("builtin sourceCredentialCreate", map[string]any{"host": "github.com", "token": fixture.token, "label": "zz replacement"})["credentialId"]
		}
		revoke := func(id any) { one("builtin sourceCredentialRevoke", map[string]any{"credentialId": id}) }
		replacement := save()
		stale := page()["revision"]
		revoke(replacement)
		replacement = save()
		attempt("setConnection.2", stale)
		change("sourceConnection", "", "setConnection.2")
		assertCurrent(replacement)
		revoke(replacement)
		if restored := page(); strings.Contains(fmt.Sprint(restored["records"]), "checkConnection") || !strings.Contains(fmt.Sprint(restored["facts"]), "Unavailable") {
			t.Fatal("revoked connection still offered")
		}
		change("sourceConnection", "", "setConnection.1")
		assertCurrent(credential["credentialId"])
	})
	t.Run("verify archive and restore the package source", func(t *testing.T) {
		before := site()
		current := func() map[string]any { return one("query packageById", map[string]any{"packageId": pid}) }
		review := map[string]any{"accountId": "self", "siteId": bare(siteID), "section": "tracking"}
		tracking := one("builtin deployableSection", review)
		for _, text := range []string{"2 stages and 2 steps", "Stage 1", "Step 1 timeout 2m", "Stage 2", "Requires stage 1", "Job results", b} {
			if !strings.Contains(fmt.Sprint(tracking["facts"]), text) {
				t.Fatal("missing saved declaration detail", text)
			}
		}
		if strings.Contains(fmt.Sprint(tracking), "hidden-") {
			t.Fatal("repository content exposed by tracking")
		}
		if !strings.Contains(fmt.Sprint(tracking["records"]), "archiveSource") {
			t.Fatal("no source lifecycle review")
		}
		t.Run("hosted pipeline review", func(t *testing.T) {
			q := queue
			t.Setenv("MEMQL_HOSTED_PIPELINE_IMAGE", "local.example/worker@sha256:"+strings.Repeat("2", 64))
			page := func() map[string]any { return one("builtin deployableSection", review) }
			shows := func(key string) bool { return strings.Contains(fmt.Sprint(page()["records"]), key) }
			if !shows("runPipeline") {
				t.Fatal("hosted review missing")
			}
			stale := map[string]any{"accountId": "self", "siteId": bare(siteID), "section": "tracking", "operation": "runPipeline", "revision": page()["revision"]}
			change("tracking", "", "runPipeline")
			if _, err := owner.queries.ExecuteNamed(ctx, "deployableChange", call(t, "builtin deployableChange", stale)); err == nil {
				t.Fatal("duplicate accepted")
			}
			if !shows("cancelPipeline") || shows("archiveSource") || shows("runPipeline") {
				t.Fatal("active lifecycle")
			}
			if _, err := owner.queries.ExecuteNamed(ctx, "packageDeploy", call(t, "builtin packageDeploy", map[string]any{"packageId": pid})); err == nil {
				t.Fatal("package advanced while busy")
			}
			var version int64
			if err := q.DB.QueryRow("SELECT version FROM public.hosted_pipeline_attempts WHERE state='queued'").Scan(&version); err != nil {
				t.Fatal(err)
			}
			target, status, err := q.Queued(ctx, "v1:deployables:package:"+pid, version)
			if err != nil || target.Steps != 2 || target.Revision != b {
				t.Fatal("operator scope")
			}
			if _, err = q.Claim(ctx, target, status); err != nil {
				t.Fatal(err)
			}
			change("tracking", "", "cancelPipeline")
			pending, err := q.Latest(ctx, target)
			if err != nil || pending.State != "cancelling" || shows("rerunPipeline") {
				t.Fatal("cancel acknowledged early")
			}
			if _, err = q.Report(ctx, target, pending, "cancelled", 0); err != nil {
				t.Fatal(err)
			}
			change("tracking", "", "rerunPipeline")
			change("tracking", "", "cancelPipeline")
			if !shows("archiveSource") || !shows("rerunPipeline") {
				t.Fatal("source still blocked")
			}
			t.Setenv("MEMQL_HOSTED_PIPELINE_IMAGE", "local.example/worker@sha256:"+strings.Repeat("8", 64))
			if shows("rerunPipeline") || shows("runPipeline") || !shows("archiveSource") || !strings.Contains(fmt.Sprint(page()["facts"]), "previous worker image") {
				t.Fatal("a drained, replaced image must preserve history and permit archive without replay")
			}
			for _, secret := range []string{target.Image, target.Archive, "hidden-"} {
				if strings.Contains(fmt.Sprint(page()), secret) {
					t.Fatal("private details escaped")
				}
			}
		})
		t.Run("hosted notifications", func(t *testing.T) {
			hostedInboxReview(t, auth.ContextWithInternalOrigin(actor), worker.Engine().IntegrationByName("pipelines").(*pipelines.Sources), queue, func() map[string]any { return one("builtin deployableSection", review) }, change)
		})
		head := advance("9")
		change("tracking", "", "checkSource")
		if current()["latestKnownVersion"] != head {
			t.Fatal("source check did not record the current revision")
		}
		change("tracking", "", "archiveSource")
		if current()["status"] != "archived" || current()["autoDeploy"] != false {
			t.Fatal("source still tracked")
		}
		if _, err := owner.queries.ExecuteNamed(ctx, "packageDeploy", call(t, "builtin packageDeploy", map[string]any{"packageId": pid})); err == nil {
			t.Fatal("archived source accepted a deployment")
		}
		advance("0")
		if _, err := worker.Engine().Execute(auth.ContextWithInternalOrigin(actor), "builtin packagePollUpstream()"); err != nil {
			t.Fatal(err)
		}
		if current()["latestKnownVersion"] != head {
			t.Fatal("archived source still polled")
		}
		change("tracking", "", "restoreSource")
		if current()["status"] != "active" || current()["autoDeploy"] != false {
			t.Fatal("restore changed build policy or left source archived")
		}
		after := site()
		if before["candidateRef"] != after["candidateRef"] || before["bundleRef"] != after["bundleRef"] {
			t.Fatal("source controls changed a placement")
		}
		served("/", http.StatusOK, "revision b")
	})
	change("history", bare(history[1]["id"]), "restore")
	served("/", http.StatusOK, "revision a")
	waitVersion(a)
	c := advance("c")
	change("source", "", "analyze")
	latest := func(state string) string {
		t.Helper()
		for limit := time.Now().Add(25 * time.Second); time.Now().Before(limit); {
			res, err := owner.queries.ExecuteNamed(ctx, "packageDeployments", call(t, "query packageDeployments", map[string]any{"packageId": pid}))
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Rows()) > 0 {
				latest := res.Rows()[0]
				if latest["sourceVersion"] == c && latest["status"] == state {
					return bare(latest["id"])
				}
				if latest["status"] == "failed" {
					t.Fatal("build failed")
				}
			}
			time.Sleep(150 * time.Millisecond)
		}
		t.Fatalf("never reached %s", state)
		return ""
	}
	parked := latest("awaiting_confirm")
	change("history", parked, "build")
	if latest("succeeded") != parked {
		t.Fatal("wrong run")
	}
	if site()["candidateRef"] == "" {
		t.Fatal("missing staged revision")
	}
	served("/", http.StatusOK, "revision a")
	t.Run("cancel only a reviewed current manual analysis", func(t *testing.T) {
		before := site()
		change("source", "", "analyze")
		selected := latest("awaiting_confirm")
		run := func() map[string]any {
			return one("query packageDeploymentById", map[string]any{"deploymentId": "v1:deployables:packageDeployment:" + selected})
		}
		pending := run()
		change("tracking", "", "checkSource")
		args := map[string]any{"accountId": "self", "siteId": bare(siteID), "section": "history", "selection": selected}
		review := one("builtin deployableSection", args)
		if !strings.Contains(fmt.Sprint(review["records"]), "cancelAnalysis") || !strings.Contains(fmt.Sprint(review["records"]), "Build and stage") {
			t.Fatal("current manual analysis should offer both cancellation and staging")
		}
		args["operation"] = "cancelAnalysis"
		args["revision"] = review["revision"]
		refused := func() {
			t.Helper()
			if _, err := owner.queries.ExecuteNamed(ctx, "deployableChange", call(t, "builtin deployableChange", args)); err == nil {
				t.Fatal("changed or replayed review accepted")
			}
		}
		t.Run("a hosted attempt keeps older analysis history stable", func(t *testing.T) {
			image := "local.example/worker@sha256:" + strings.Repeat("2", 64)
			t.Setenv("MEMQL_HOSTED_PIPELINE_IMAGE", image)
			job := pipelines.HostedTarget{Account: "v1:accounts:account:self", Owner: "v1:identity:user:sample", Package: "v1:deployables:package:" + pid, Deployment: "v1:deployables:packageDeployment:active", Image: image, Archive: "sha256:" + strings.Repeat("3", 64), Revision: b, Steps: 2}
			queued, err := queue.Request(ctx, job, pipelines.HostedStatus{}, "runPipeline")
			if err != nil {
				t.Fatal(err)
			}
			refused()
			if run()["status"] != "awaiting_confirm" {
				t.Fatal("active job lost its place in history")
			}
			if _, err := queue.Request(ctx, job, queued, "cancelPipeline"); err != nil {
				t.Fatal(err)
			}
		})
		advance("d")
		refused()
		if run()["status"] != "awaiting_confirm" {
			t.Fatal("branch change consumed analysis")
		}
		advance("c")
		if one("builtin deployableChange", args)["applied"] != "cancelAnalysis" {
			t.Fatal("wrong change")
		}
		refused()
		args["operation"] = "build"
		refused()
		finished := run()
		if finished["status"] != "cancelled" || finished["snapshotArtifactId"] != pending["snapshotArtifactId"] || !reflect.DeepEqual(finished["report"], pending["report"]) {
			t.Fatal("cancellation must preserve report and snapshot")
		}
		after := site()
		if before["candidateRef"] != after["candidateRef"] || before["bundleRef"] != after["bundleRef"] {
			t.Fatal("cancellation changed a placement")
		}
		source := one("builtin deployableSection", map[string]any{"accountId": "self", "siteId": bare(siteID), "section": "source"})
		if !strings.Contains(fmt.Sprint(source["records"]), "Retry analysis from latest source") {
			t.Fatal("retry must require a separate analysis")
		}
		served("/", http.StatusOK, "revision a")
	})
	t.Run("discard just the stale analysis and resume scheduled checks", func(t *testing.T) {
		original := manifest
		defer func() { manifest = original }()
		before := site()
		manifest = strings.Replace(manifest, "sh build.sh", "sh ./build.sh", 1)
		change("source", "", "automation")
		pollAgain := func() {
			t.Helper()
			result, err := worker.Engine().Execute(auth.ContextWithInternalOrigin(actor), "builtin packagePollUpstream()")
			if err != nil {
				t.Fatal(err)
			}
			data := memql.MaterializeRows(result.OutputPayload())
			if len(data) != 1 || fmt.Sprint(data[0]["failed"]) != "0" {
				t.Fatal("poll failed")
			}
		}
		firstRun := func() map[string]any {
			t.Helper()
			rows, err := owner.queries.ExecuteNamed(ctx, "packageDeployments", call(t, "query packageDeployments", map[string]any{"packageId": pid}))
			if err != nil || len(rows.Rows()) == 0 {
				t.Fatal("missing run")
			}
			return rows.Rows()[0]
		}
		old := advance("6")
		pollAgain()
		pending := firstRun()
		if pending["status"] != "awaiting_confirm" || pending["sourceVersion"] != old {
			t.Fatal("changed plan did not park")
		}
		args := map[string]any{"accountId": "self", "siteId": bare(siteID), "section": "history", "selection": bare(pending["id"])}
		section := func() map[string]any { return one("builtin deployableSection", args) }
		if records := fmt.Sprint(section()["records"]); strings.Contains(records, "discardAnalysis") || strings.Contains(records, "cancelAnalysis") {
			t.Fatal("current revision is discardable")
		}
		next := advance("7")
		pollAgain()
		review := section()
		if !strings.Contains(fmt.Sprint(review["records"]), "discardAnalysis") || strings.Contains(fmt.Sprint(review["records"]), "Build and stage") {
			t.Fatal("expected a recovery action only")
		}
		args["operation"] = "discardAnalysis"
		args["revision"] = review["revision"]
		refused := func() {
			t.Helper()
			if _, err := owner.queries.ExecuteNamed(ctx, "deployableChange", call(t, "builtin deployableChange", args)); err == nil {
				t.Fatal("stale or replayed discard accepted")
			}
		}
		advance("8")
		refused()
		if firstRun()["status"] != "awaiting_confirm" {
			t.Fatal("failed confirmation consumed analysis")
		}
		advance("7")
		if one("builtin deployableChange", args)["applied"] != "discardAnalysis" {
			t.Fatal("wrong change")
		}
		refused()
		finished := firstRun()
		if finished["id"] != pending["id"] || finished["status"] != "cancelled" || finished["snapshotArtifactId"] != pending["snapshotArtifactId"] || finished["sourceVersion"] != old {
			t.Fatal("discard must retain the exact old analysis")
		}
		after := site()
		if before["candidateRef"] != after["candidateRef"] || before["bundleRef"] != after["bundleRef"] {
			t.Fatal("discard changed a placement")
		}
		served("/", http.StatusOK, "revision a")
		pollAgain()
		if run := firstRun(); run["sourceVersion"] != next || run["status"] != "awaiting_confirm" || run["automatic"] != true {
			t.Fatal("scheduled analysis still blocked")
		}
		change("source", "", "automation")
	})
	// The duplicate-domain case below deliberately disables all store
	// edits for this account. Exercise registration while it is unambiguous.
	t.Run("reviewed registration creates only missing sandbox metadata", func(t *testing.T) {
		const project = "staged-shop"
		const domain = "staged-sample.myshopify.com"
		one("mutation createStore", map[string]any{"storeId": "already-listed", "domain": "already-listed.myshopify.com", "isDevelopment": true})
		const manifest = "formatVersion: 1\nname: sample\ndeployables:\n  - name: staging\n    path: web\n    kind: shopify_storefront\n    deployment: {slug: staging}\n    binding: {store: unused-example.myshopify.com}\n    testing:\n      binding: {store: " + domain + "}\n"
		fixture.advance(t, strings.Repeat("5", 40), map[string]string{"memql-package.yaml": manifest, "web/dist/index.html": "staged"})
		one("mutation createPackage", map[string]any{"packageId": project, "accountId": "self", "name": "sample", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": credential["credentialId"], "autoDeploy": false})
		for _, operation := range []string{"analyze", "build"} {
			v := one("builtin deployablePlacement", map[string]any{"accountId": "self", "selection": project})
			one("builtin deployablePlacement", map[string]any{"accountId": "self", "selection": project, "operation": operation, "revision": v["revision"]})
		}
		site := func() map[string]any { return one("query sitesForPackage", map[string]any{"packageId": project}) }
		before := site()
		view := func() map[string]any {
			return one("builtin deployableSection", map[string]any{"accountId": "self", "siteId": bare(before["id"]), "section": "stores"})
		}
		first := view()
		if !strings.Contains(fmt.Sprint(first["choices"]), "already-listed.myshopify.com") || !strings.Contains(fmt.Sprint(first["records"]), "registerTestStore") || !strings.Contains(fmt.Sprint(first["records"]), domain) || strings.Contains(fmt.Sprint(first), "unused-example") {
			t.Fatal("missing testing declaration or unexpected production disclosure")
		}
		stores := fm{"accountId": "self", "siteId": bare(before["id"]), "section": "stores"}
		checkProjection(t, ctx, owner, stores, first["revision"], "registerTestStore")
		if strings.Contains(discoveryRead(t, ctx, owner, "appForMe", fm{"app": "deployables", "recordId": stores["siteId"], "section": "stores"}), domain) {
			t.Fatal("sandbox domain in discovery")
		}
		args := map[string]any{"accountId": "self", "siteId": bare(before["id"]), "section": "stores", "operation": "registerTestStore", "revision": first["revision"]}
		if one("builtin deployableChange", args)["applied"] != "registerTestStore" {
			t.Fatal("registration refused")
		}
		if _, err := owner.queries.ExecuteNamed(ctx, "deployableChange", call(t, "builtin deployableChange", args)); err == nil {
			t.Fatal("registration replay accepted")
		}
		registered := one("query storeById", map[string]any{"storeId": "staged-sample"})
		if registered["domain"] != domain || registered["storefrontTokenRef"] != nil && registered["storefrontTokenRef"] != "" || bare(registered["accountId"]) != "self" {
			t.Fatal("unexpected store registration")
		}
		after := site()
		for _, key := range []string{"candidateRef", "status", "bundleRef", "binding", "previewBinding", "settings", "sandboxSettings"} {
			if !reflect.DeepEqual(before[key], after[key]) {
				t.Fatal("registration changed", key)
			}
		}
		fresh := view()
		if strings.Contains(fmt.Sprint(fresh["records"]), "registerTestStore") || !strings.Contains(fmt.Sprint(fresh["choices"]), domain) {
			t.Fatal("registration not reflected in store selector")
		}
	})
	t.Run("ambiguous storefront binding", func(t *testing.T) {
		const domain = "repeated.myshopify.com"
		for _, id := range []string{"store-first", "store-second"} {
			one("mutation createStore", map[string]any{"storeId": id, "domain": domain})
		}
		q := call(t, "query storeByDomain", map[string]any{"domain": domain})
		page, err := owner.queries.ExecutePaginated(ctx, q, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Rows) != 1 || page.NextCursor == "" {
			t.Fatalf("first store page had %d rows, cursor present=%t", len(page.Rows), page.NextCursor != "")
		}
		next, err := owner.queries.ExecutePaginated(ctx, q, page.NextCursor)
		if err != nil {
			t.Fatal(err)
		}
		if len(next.Rows) != 1 || next.Rows[0]["id"] == page.Rows[0]["id"] {
			t.Fatal("second store page must contain the other matching row")
		}
		const manifest = "formatVersion: 1\nname: storefront\ndeployables:\n  - name: store\n    path: web\n    kind: shopify_storefront\n    deployment: {slug: shop}\n    binding: {store: repeated.myshopify.com}\n"
		fixture.advance(t, strings.Repeat("c", 40), map[string]string{"memql-package.yaml": manifest, "web/dist/index.html": "storefront design"})
		const packageID = "storefront-source"
		one("mutation createPackage", map[string]any{"packageId": packageID, "accountId": "self", "name": "storefront", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": credential["credentialId"]})
		analysis := one("builtin packageDeploy", map[string]any{"packageId": packageID})
		run := one("builtin packageDeploy", map[string]any{"packageId": packageID, "deploymentId": analysis["deploymentId"], "confirm": true})
		outcomes, _ := run["deployables"].([]any)
		if len(outcomes) != 1 {
			t.Fatalf("expected one storefront outcome, got %d", len(outcomes))
		}
		out, _ := outcomes[0].(map[string]any)
		note, _ := out["refusal"].(map[string]any)
		if run["status"] != "succeeded" || note["code"] != "deployable_store_unknown" || note["fatal"] != false {
			t.Fatal("ambiguous store must be reported without preventing the candidate")
		}
		row := one("query sitesForPackage", map[string]any{"packageId": packageID})
		binding, _ := row["binding"].(map[string]any)
		if len(binding) != 0 || row["status"] != "draft" || row["candidateRef"] == nil || row["candidateRef"] == "" {
			t.Fatal("storefront was not an unbound draft candidate")
		}
		view := one("builtin deployableSection", map[string]any{"accountId": "self", "siteId": bare(row["id"]), "section": "stores"})
		if !strings.Contains(fmt.Sprint(view["facts"]), "same domain") || len(view["records"].([]any)) != 0 || view["choices"] != nil {
			t.Fatal("ambiguous store catalog must remain read-only")
		}

	})
	t.Run("generated selective private placements", func(t *testing.T) {
		const project = "private-placements"
		const manifest = "formatVersion: 1\nname: pair\ndeployables:\n  - name: guide\n    path: guide\n    kind: static\n    deployment: {slug: guide}\n  - name: catalog\n    path: catalog\n    kind: shopify_storefront\n    binding: {store: placement.myshopify.com}\n    testing:\n      binding: {store: placement.myshopify.com}\n"
		one("mutation createStore", map[string]any{"storeId": "placement", "domain": "placement.myshopify.com", "isDevelopment": true})
		fixture.advance(t, strings.Repeat("8", 40), map[string]string{"memql-package.yaml": manifest, "guide/dist/index.html": "Guide", "catalog/dist/index.html": "Catalog"})
		one("mutation createPackage", map[string]any{"packageId": project, "accountId": "self", "name": "pair", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": credential["credentialId"], "autoDeploy": false})
		const op = "builtin deployablePlacement"
		if !strings.Contains(fmt.Sprint(one(op, map[string]any{"accountId": "self"})["records"]), project) {
			t.Fatal("unplaced source missing")
		}
		review := func(name string) map[string]any {
			v := one(op, map[string]any{"accountId": "self", "selection": project})
			if !strings.Contains(fmt.Sprint(v["records"]), name) {
				t.Fatal("missing reviewed action", name)
			}
			return map[string]any{"accountId": "self", "selection": project, "operation": name, "revision": v["revision"]}
		}
		apply := func(name string) {
			if one(op, review(name))["applied"] != name {
				t.Fatal("missing acknowledgement", name)
			}
		}
		apply("analyze")
		prior := review("build")
		apply("place.1")
		if _, err := owner.queries.ExecuteNamed(ctx, "deployablePlacement", call(t, op, prior)); err == nil {
			t.Fatal("stale all-placements review accepted")
		}
		initial := one("query sitesForPackage", map[string]any{"packageId": project})
		if initial["status"] != "draft" || initial["hostname"] != "guide.example.test" || initial["candidateRef"] == nil || initial["candidateRef"] == "" {
			t.Fatal("first draft missing")
		}
		fixture.advance(t, strings.Repeat("9", 40), map[string]string{"memql-package.yaml": manifest, "guide/dist/index.html": "Revised", "catalog/dist/index.html": "Catalog"})
		apply("analyze")
		apply("build")
		result := owner.mustRows(t, ctx, "sitesForPackage", call(t, "query sitesForPackage", map[string]any{"packageId": project}))
		if len(result) != 2 {
			t.Fatal("missing new private placement")
		}
		for _, row := range result {
			if row["status"] != "draft" || row["candidateRef"] == nil || row["candidateRef"] == "" || row["bundleRef"] != nil && row["bundleRef"] != "" {
				t.Fatal("public placement changed")
			}
			if row["id"] == initial["id"] && row["candidateRef"] != initial["candidateRef"] {
				t.Fatal("sibling was replaced")
			}
			for _, field := range []string{"binding", "previewBinding"} {
				if b, _ := row[field].(map[string]any); len(b) > 0 {
					t.Fatal("connection applied from manifest", field)
				}
			}
		}
	})
	t.Run("generated package placement review", func(t *testing.T) {
		const doc = "formatVersion: 1\nname: pair\ndeployables:\n  - name: docs\n    path: docs\n    kind: static\n    deployment: {slug: docs}\n  - name: help\n    path: help\n    kind: static\n    deployment: {slug: help}\n"
		const project = "paired-source"
		advance := func(c string) {
			fixture.advance(t, strings.Repeat(c, 40), map[string]string{"memql-package.yaml": doc, "docs/dist/index.html": "Docs " + c, "help/dist/index.html": "Help " + c})
		}
		advance("d")
		one("mutation createPackage", map[string]any{"packageId": project, "accountId": "self", "name": "pair", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": credential["credentialId"], "autoDeploy": false})
		run := one("builtin packageDeploy", map[string]any{"packageId": project})
		one("builtin packageDeploy", map[string]any{"packageId": project, "deploymentId": run["deploymentId"], "confirm": true})
		current := func() []map[string]any {
			return owner.mustRows(t, ctx, "sitesForPackage", call(t, "query sitesForPackage", map[string]any{"packageId": project}))
		}
		initial := current()
		if len(initial) != 2 {
			t.Fatal("missing setup sites")
		}
		for _, s := range initial {
			if s["candidateRef"] == nil || s["candidateRef"] == "" {
				t.Fatal("missing initial private candidate")
			}
			one("mutation promoteSiteCandidate", map[string]any{"siteId": s["id"], "candidateRef": s["candidateRef"]})
		}
		before := current()
		advance("e")
		next := one("builtin packageDeploy", map[string]any{"packageId": project})
		args := map[string]any{"accountId": "self", "siteId": bare(before[0]["id"]), "section": "history", "selection": bare(next["deploymentId"])}
		v := one("builtin deployableSection", args)
		for _, label := range []string{"Build and stage all candidates", "docs.example.test", "help.example.test"} {
			if !strings.Contains(fmt.Sprint(v["records"]), label) {
				t.Fatal("missing complete placement review")
			}
		}
		args["operation"] = "build"
		args["revision"] = v["revision"]
		if one("builtin deployableChange", args)["applied"] != "build" {
			t.Fatal("not staged")
		}
		delete(args, "operation")
		delete(args, "revision")
		afterView := one("builtin deployableSection", args)
		for _, part := range []string{"2 of 2", "docs.example.test", "help.example.test", "Sandbox matches"} {
			if !strings.Contains(fmt.Sprint(afterView["facts"]), part) {
				t.Fatal("missing verified private staging result", part)
			}
		}
		after := current()
		if len(after) != len(before) {
			t.Fatal("unexpected site creation")
		}
		for i, s := range after {
			if s["id"] != before[i]["id"] || s["bundleRef"] != before[i]["bundleRef"] || s["status"] != before[i]["status"] || s["candidateRef"] == nil || s["candidateRef"] == "" || s["candidateRef"] == s["bundleRef"] {
				t.Fatal("unexpected placement change")
			}
		}
	})
	t.Run("stage only after separate sandbox store review", func(t *testing.T) {
		const project = "shop-preview"
		const domain = "sample-preview.myshopify.com"
		const manifest = "formatVersion: 1\nname: retail\ndeployables:\n  - name: retail\n    path: web\n    kind: shopify_storefront\n    deployment: {slug: retail}\n"
		one("mutation createStore", map[string]any{"storeId": "sample-preview", "domain": domain, "isDevelopment": true})
		fixture.advance(t, strings.Repeat("f", 40), map[string]string{"memql-package.yaml": manifest, "web/dist/index.html": "first"})
		one("mutation createPackage", map[string]any{"packageId": project, "accountId": "self", "name": "retail", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": credential["credentialId"], "autoDeploy": false})
		initial := one("builtin packageDeploy", map[string]any{"packageId": project})
		one("builtin packageDeploy", map[string]any{"packageId": project, "deploymentId": initial["deploymentId"], "confirm": true})
		current := func() map[string]any { return one("query sitesForPackage", map[string]any{"packageId": project}) }
		before := current()
		nextManifest := manifest + "    testing:\n      binding: {store: " + domain + "}\n"
		fixture.advance(t, strings.Repeat("1", 40), map[string]string{"memql-package.yaml": nextManifest, "web/dist/index.html": "second"})
		parked := one("builtin packageDeploy", map[string]any{"packageId": project})
		review := map[string]any{"accountId": "self", "siteId": bare(before["id"]), "section": "history", "selection": bare(parked["deploymentId"])}
		blocked := one("builtin deployableSection", review)
		if !strings.Contains(fmt.Sprint(blocked["facts"]), "Store connections") || strings.Contains(fmt.Sprint(blocked["records"]), "Build and stage") || current()["candidateRef"] != before["candidateRef"] {
			t.Fatal("unreviewed sandbox store was not withheld")
		}
		one("mutation updateSitePreviewBinding", map[string]any{"siteId": before["id"], "storeId": "sample-preview"})
		allowed := one("builtin deployableSection", review)
		if !strings.Contains(fmt.Sprint(allowed["records"]), "Store bindings stay unchanged") {
			t.Fatal("no staging option after explicit store selection")
		}
		review["revision"] = allowed["revision"]
		review["operation"] = "build"
		one("builtin deployableChange", review)
		after := current()
		binding, _ := after["previewBinding"].(map[string]any)
		if after["bundleRef"] != before["bundleRef"] || after["candidateRef"] == before["candidateRef"] || bare(binding["storeId"]) != "sample-preview" {
			t.Fatal("stage changed more than the candidate")
		}
	})
}

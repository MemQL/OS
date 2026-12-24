package deploycmd

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

type requestStep struct {
	op   string
	args map[string]any // required arguments
	rows []map[string]any
}

func steps(t *testing.T, expected ...requestStep) Call {
	t.Helper()
	i := 0
	t.Cleanup(func() {
		if i != len(expected) {
			t.Errorf("received %d of %d calls", i, len(expected))
		}
	})
	return func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
		t.Helper()
		if i >= len(expected) {
			t.Fatalf("unexpected call %s", op)
		}
		step := expected[i]
		i++
		if op != step.op {
			t.Fatalf("call %d = %s, want %s", i, op, step.op)
		}
		for k, v := range step.args {
			if !reflect.DeepEqual(args[k], v) {
				t.Fatalf("call %d: argument %s differs", i, k)
			}
		}
		return step.rows, nil
	}
}
func reply(op string, row map[string]any) requestStep {
	s := requestStep{op: op}
	if row != nil {
		s.rows = []map[string]any{row}
	}
	return s
}

const (
	pkgID    = "v1:deployables:package:source"
	runID    = "v1:deployables:packageDeployment:run"
	siteID   = "v1:deployables:site:docs"
	refA     = "blob://sites/docs/va/"
	refB     = "blob://sites/docs/vb/"
	repo     = "https://github.com/example/sample"
	versionA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func parked() map[string]any {
	return map[string]any{"id": runID, "packageId": pkgID, "sourceVersion": versionA, "status": "awaiting_confirm", "report": map[string]any{
		"ok": true, "sourceVersion": versionA, "private": "unprintable-fixture",
		"deployables": []any{map[string]any{"name": "docs", "kind": "static", "path": "web", "output": "dist", "command": "sh build.sh", "deployment": map[string]any{"slug": "sample"}}},
	}}
}
func successful() map[string]any {
	r := parked()
	r["status"] = "succeeded"
	r["deployables"] = []any{map[string]any{"name": "docs", "siteId": siteID, "hostname": "sample.example.test", "candidateRef": refA, "other": "unprintable-fixture"}}
	return r
}
func site(status, serving, candidate string) map[string]any {
	return map[string]any{"id": siteID, "packageId": pkgID, "packageDeployableName": "docs", "hostname": "sample.example.test", "bundleRef": serving, "candidateRef": candidate, "status": status, "settings": map[string]any{"value": "unprintable-fixture"}}
}
func hasNoPrivateFields(t *testing.T, data map[string]any) {
	t.Helper()
	b, err := json.Marshal(data)
	if err != nil || strings.Contains(string(b), "unprintable-fixture") {
		t.Fatal("private fields in command output")
	}
}

func TestCredentialAndRegistrationNeverEchoTokenOrRetargetAnExistingPackage(t *testing.T) {
	ctx := t.Context()
	c := steps(t, requestStep{"builtin sourceCredentialCreate", map[string]any{"token": "test-only-input", "host": "github.com"}, []map[string]any{{"credentialId": "cred", "fingerprint": "unprintable-fixture"}}})
	result, err := Credential(ctx, c, "source", "test-only-input")
	if err != nil || result["credentialId"] != "cred" || len(result) != 1 {
		t.Fatal("credential result")
	}
	c = steps(t)
	if _, err = Register(ctx, c, "source", "self", "https://token@example.com/owner/repo", "main", "cred"); err == nil {
		t.Fatal("credential-bearing URL accepted")
	}
	row := map[string]any{"packageId": pkgID, "status": "active", "secret": "unprintable-fixture"}
	c = steps(t, requestStep{"builtin packageRegisterSource", map[string]any{"packageId": pkgID, "repoRef": "main", "repoUrl": repo}, []map[string]any{row}})
	result, err = Register(ctx, c, "source", "self", repo, "main", "cred")
	if err != nil || result["packageId"] != pkgID || len(result) != 2 {
		t.Fatal("registration result", err)
	}
	c = steps(t, reply("builtin packageRegisterSource", map[string]any{"packageId": "other", "status": "active"}))
	if _, err = Register(ctx, c, "source", "self", repo, "different", "cred"); err == nil {
		t.Fatal("reported success for a different package")
	}
}

// A source credential can be revoked by the id credential printed, and the
// command reports success only when the instance names that credential as
// revoked.
func TestCredentialRevokeConfirmsTheExactCredential(t *testing.T) {
	ctx := t.Context()
	const id = "v1:pipelines:sourceCredential:CRED"
	// The instance may name the credential in its answer by the bare id.
	for _, given := range []string{id, "CRED"} {
		for _, answered := range []string{id, "CRED"} {
			c := steps(t, requestStep{"builtin sourceCredentialRevoke", map[string]any{"credentialId": id}, []map[string]any{{"credentialId": answered, "status": "revoked"}}})
			result, err := CredentialRevoke(ctx, c, given)
			if err != nil || result["credentialId"] != id || result["status"] != "revoked" || len(result) != 2 {
				t.Fatalf("revoking %q answered as %q: %v %v", given, answered, result, err)
			}
		}
	}
	for _, given := range []string{"", " CRED", "v1:pipelines:package:CRED", "a/b", "v1:pipelines:sourceCredential:"} {
		if _, err := CredentialRevoke(ctx, steps(t), given); err == nil {
			t.Errorf("accepted %q", given)
		}
	}
	for _, row := range []map[string]any{
		{"credentialId": "v1:pipelines:sourceCredential:OTHER", "status": "revoked"},
		{"credentialId": "OTHER", "status": "revoked"},
		{"credentialId": "", "status": "revoked"},
		{"credentialId": id, "status": "active"},
		{"credentialId": id},
	} {
		if _, err := CredentialRevoke(ctx, steps(t, reply("builtin sourceCredentialRevoke", row)), id); err == nil {
			t.Errorf("reported success for %v", row)
		}
	}
}

func TestAnalyzeParksAndReviewsTheExactSnapshot(t *testing.T) {
	ctx := t.Context()
	c := steps(t, reply("query packageDeployments", nil), requestStep{"builtin packageDeploy", map[string]any{"packageId": pkgID}, []map[string]any{{"deploymentId": runID, "status": "awaiting_confirm"}}}, reply("query packageDeploymentById", parked()), reply("query sitesForPackage", site("live", refA, "")))
	result, err := Analyze(ctx, c, pkgID)
	if err != nil || result["sourceVersion"] != versionA || result["deploymentId"] != runID {
		t.Fatalf("plan: %v %v", result, err)
	}
	b, _ := json.Marshal(result)
	for _, want := range []string{"sh build.sh", "sample.example.test", "static", "dist"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("missing %s in %s", want, b)
		}
	}
	hasNoPrivateFields(t, result)
	row := parked()
	row["report"].(map[string]any)["deployables"].([]any)[0].(map[string]any)["command"] = "export TOKEN=unprintable-fixture && sh build.sh"
	c = steps(t, reply("query packageDeployments", row), reply("query sitesForPackage", nil))
	result, err = Analyze(ctx, c, pkgID)
	if err != nil {
		t.Fatal(err)
	}
	hasNoPrivateFields(t, result)
}

func TestConfirmOnlyTheNamedRunOfThisPackageAndReplaySuccess(t *testing.T) {
	ctx := t.Context()
	c := steps(t, reply("query packageDeploymentById", parked()), requestStep{"builtin packageDeploy", map[string]any{"packageId": pkgID, "deploymentId": runID, "confirm": true}, []map[string]any{{"deploymentId": runID, "status": "succeeded"}}}, reply("query packageDeploymentById", successful()))
	out, err := Confirm(ctx, c, pkgID, runID, nil)
	if err != nil || out["status"] != "succeeded" {
		t.Fatalf("confirmation: %v", err)
	}
	hasNoPrivateFields(t, out)
	c = steps(t, reply("query packageDeploymentById", successful()))
	if _, err = Confirm(ctx, c, pkgID, runID, nil); err != nil {
		t.Fatal(err)
	}
	other := parked()
	other["packageId"] = "v1:deployables:package:other"
	if _, err = Confirm(ctx, steps(t, reply("query packageDeploymentById", other)), pkgID, runID, nil); err == nil {
		t.Fatal("confirmed an unrelated run")
	}
}

func TestPublishPinsTheRunsCandidateAndResumesAfterPromotion(t *testing.T) {
	ctx := t.Context()
	queryRun := reply("query packageDeploymentById", successful())
	get := func(s string, b string, c string) requestStep { return reply("query siteById", site(s, b, c)) }
	c := steps(t, queryRun, get("draft", "", refA), requestStep{"builtin packagePublishSiteVersion", map[string]any{"siteId": siteID, "candidateRef": refA, "action": "promote"}, nil}, get("draft", refA, ""), requestStep{"builtin packagePublishSiteVersion", map[string]any{"siteId": siteID, "candidateRef": refA, "action": "activate"}, nil}, get("live", refA, ""))
	out, err := Publish(ctx, c, pkgID, runID, "docs")
	if err != nil || out["status"] != "live" || out["bundleRef"] != refA {
		t.Fatalf("published: %v %v", out, err)
	}
	hasNoPrivateFields(t, out)
	c = steps(t, queryRun, get("draft", refA, ""), reply("builtin packagePublishSiteVersion", nil), get("live", refA, ""))
	if _, err = Publish(ctx, c, pkgID, runID, "docs"); err != nil {
		t.Fatal(err)
	}
	c = steps(t, queryRun, get("live", refA, refB))
	if _, err = Publish(ctx, c, pkgID, runID, "docs"); err != nil {
		t.Fatal(err)
	}
	c = steps(t, queryRun, get("draft", "", refB))
	if _, err = Publish(ctx, c, pkgID, runID, "docs"); err == nil {
		t.Fatal("promoted a different candidate")
	}
	c = steps(t, queryRun, get("draft", "", refA), reply("builtin packagePublishSiteVersion", nil), get("draft", refB, ""))
	if _, err = Publish(ctx, c, pkgID, runID, "docs"); err == nil {
		t.Fatal("activated a changed serving version")
	}
}

func TestStatusReadsTheRunAndVerifiedSite(t *testing.T) {
	pkg := map[string]any{"id": pkgID, "status": "active", "repoUrl": "unprintable-fixture", "deployedVersion": versionA}
	c := steps(t, reply("query packageById", pkg), reply("query packageDeploymentById", successful()), reply("query siteById", site("live", refA, refB)))
	out, err := Status(t.Context(), c, pkgID, runID, "docs")
	if err != nil || out["runStatus"] != "succeeded" || out["hostname"] != "sample.example.test" || out["candidateRef"] != refB || out["siteStatus"] != "live" {
		t.Fatal("wrong status", err)
	}
	hasNoPrivateFields(t, out)
}

func TestConfirmPlacesOnlyReviewedTargetAndChecksReplayedHostname(t *testing.T) {
	p := &Placement{Deployable: "docs", Hostname: "sample.example.test"}
	start := reply("query packageDeploymentById", parked())
	confirm := requestStep{"builtin packageDeploy", map[string]any{"placements": map[string]any{"docs": map[string]any{"hostname": p.Hostname}}}, []map[string]any{{"deploymentId": runID, "status": "succeeded"}}}
	end := reply("query packageDeploymentById", successful())
	if _, err := Confirm(t.Context(), steps(t, start, confirm, end), pkgID, runID, p); err != nil {
		t.Fatal(err)
	}
	if _, err := Confirm(t.Context(), steps(t, end), pkgID, runID, &Placement{"docs", "other.example.test"}); err == nil {
		t.Fatal("reported success for an unrecorded hostname")
	}
	if _, err := Confirm(t.Context(), steps(t, start), pkgID, runID, &Placement{"missing", "sample.example.test"}); err == nil {
		t.Fatal("placed an unreviewed target")
	}
}

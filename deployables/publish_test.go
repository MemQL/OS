package deployables

import (
	"context"
	"errors"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/deployables/packages"
)

func TestPrepareSiteStagesPreservesServingVersionAndAccount(t *testing.T) {
	const account = "v1:accounts:account:self"
	const pkg = "v1:deployables:package:sample"
	existing := map[string]any{"id": "v1:deployables:site:one", "packageId": pkg, "packageDeployableName": "shop", "accountId": account, "hostname": "shop.example.test", "kind": "shopify_storefront", "bundleRef": "served", "candidateRef": "old", "binding": map[string]any{"storeId": "serving"}}
	report := []packages.DeployableReport{{Name: "shop", Kind: packages.KindStorefront}, {Name: "docs", Kind: packages.KindStatic, Deployment: &packages.ManifestDeployment{Slug: "docs"}}}
	allow := func(acct, part string) bool { return acct == account }
	stages, err := prepareStages(pkg, account, "example.test", false, report, nil, []map[string]any{existing}, allow)
	if err != nil {
		t.Fatal(err)
	}
	if len(stages) != 2 || stages[0].siteID != existing["id"] || stages[0].prior["bundleRef"] != "served" || stages[1].hostname != "docs.example.test" || stages[1].account != account || stages[1].siteID == "" {
		t.Fatalf("unexpected stages %+v", stages)
	}
	for _, change := range []map[string]any{
		{"shop": map[string]any{"accountId": "other"}},
		{"shop": map[string]any{"hostname": "other.example.test"}},
		{"docs": map[string]any{"accountId": "other"}},
		{"docs": map[string]any{"hostname": "foreign.test"}},
		{"missing": map[string]any{"skip": true}},
		{"docs": map[string]any{"target": "serving"}},
		{"docs": map[string]any{"skip": "yes"}},
	} {
		if stages, err := prepareStages(pkg, account, "example.test", false, report, change, []map[string]any{existing}, allow); err == nil || len(stages) != 0 {
			t.Errorf("accepted invalid placement %+v: %+v", change, stages)
		}
	}
	if _, err := prepareStages(pkg, account, "example.test", true, report, nil, []map[string]any{existing}, allow); err != nil {
		t.Fatalf("a confirmed automatic plan can stage a first draft in an authorized account: %v", err)
	}
	if _, err := prepareStages(pkg, account, "example.test", true, report[:1], nil, []map[string]any{existing}, allow); err != nil {
		t.Fatal(err)
	}
}

func TestStagingChecksTheRowAgainAtTheWrite(t *testing.T) {
	prior := map[string]any{"packageId": "v1:deployables:package:pkg", "packageDeployableName": "docs", "hostname": "docs.example.test", "accountId": "a", "bundleRef": "a", "candidateRef": "b"}
	ctx := withStageExpectation(t.Context(), prior)
	if err := checkStageExpectation(ctx, prior); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"packageId", "packageDeployableName", "hostname", "accountId", "bundleRef", "candidateRef"} {
		changed := map[string]any{}
		for k, v := range prior {
			changed[k] = v
		}
		changed[field] = "new"
		if err := checkStageExpectation(ctx, changed); err == nil {
			t.Errorf("accepted a stale %s", field)
		}
	}
	if err := checkStageExpectation(withStageExpectation(context.Background(), nil), prior); err == nil {
		t.Fatal("create overwrote an existing site")
	}
	if err := checkStageExpectation(context.Background(), prior); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseAssetNeverOverwritesABuiltFile(t *testing.T) {
	files := map[string][]byte{"index.html": []byte("ok"), "media/img": []byte("old")}
	for _, path := range []string{"index.html", "media", "media/img/deep"} {
		if err := addReleaseAsset(files, path, []byte("asset")); !errors.Is(err, packages.ErrUnbuildable) {
			t.Errorf("build path %q: %v", path, err)
		}
	}
	if err := addReleaseAsset(files, "media/new", []byte("new")); err != nil {
		t.Fatal(err)
	}
}

func TestDecideDeployedVersionRequiresPromotion(t *testing.T) {
	pkg := map[string]any{"latestKnownVersion": "B"}
	run := func(ver, ref string) map[string]any {
		return map[string]any{"id": ver, "startedAt": "2026-01-01T00:00:00Z", "status": "succeeded", "sourceVersion": ver, "deployables": []any{map[string]any{"siteId": "v1:deployables:site:one", "candidateRef": ref}}}
	}
	runs := []map[string]any{run("A", "ref-a"), run("B", "ref-b")}
	site := map[string]any{"id": "one", "bundleRef": "ref-a", "candidateRef": "ref-b"}
	v, available, ok := deployedVersion(pkg, runs, []map[string]any{site})
	if !ok || v != "A" || !available {
		t.Fatalf("before promotion %s %t %t", v, available, ok)
	}
	site["bundleRef"] = "ref-b"
	v, available, ok = deployedVersion(pkg, runs, []map[string]any{site})
	if !ok || v != "B" || available {
		t.Fatalf("after promotion %s %t %t", v, available, ok)
	}
	runs = append(runs, map[string]any{"status": "publishing"})
	if _, _, ok := deployedVersion(pkg, runs, []map[string]any{site}); ok {
		t.Fatal("recorded version mid publication")
	}
}

func TestPackageOriginCanOnlyBeRecordedByThePipeline(t *testing.T) {
	pkg := map[string]any{"packageId": "v1:deployables:package:one", "packageDeployableName": "docs"}
	internal := auth.ContextWithInternalOrigin(t.Context())
	for _, tc := range []struct {
		ctx        context.Context
		mutation   string
		prior, row map[string]any
		ok         bool
	}{
		{t.Context(), "", nil, pkg, false},
		{t.Context(), "stagePackageSite", nil, pkg, false},
		{internal, "", nil, pkg, false},
		{internal, "stagePackageSite", nil, pkg, true},
		{internal, "recordSitePackageOrigin", nil, pkg, true},
		{t.Context(), "", pkg, pkg, true},
		{t.Context(), "", pkg, map[string]any{}, false},
	} {
		if err := checkPackageOrigin(tc.ctx, tc.mutation, tc.prior, tc.row); (err == nil) != tc.ok {
			t.Errorf("%q prior=%v row=%v err=%v", tc.mutation, tc.prior, tc.row, err)
		}
	}
}

func TestSamePackageNameCannotAcquireAnotherSiteOnRetry(t *testing.T) {
	plan := []packages.DeployableReport{{Name: "docs", Kind: packages.KindStatic, Deployment: &packages.ManifestDeployment{Slug: "docs"}}}
	allow := func(string, string) bool { return true }
	sitesFor := func(pkg, account string) string {
		t.Helper()
		stages, err := prepareStages(pkg, account, "example.test", false, plan, nil, nil, allow)
		if err != nil {
			t.Fatal(err)
		}
		return stages[0].siteID
	}
	id := sitesFor("v1:deployables:package:one", "a")
	if id != sitesFor("v1:deployables:package:one", "b") {
		t.Fatal("an unseen or partially staged package site could be duplicated in a second account")
	}
	if id == sitesFor("v1:deployables:package:two", "a") {
		t.Fatal("different packages share a site")
	}
}

func TestReviewedCandidateRequiresTheSameSite(t *testing.T) {
	const stamp = "2026-12-18T23:00:00Z"
	const id = "v1:deployables:site:shop"
	row := map[string]any{"packageId": "pkg", "packageDeployableName": "shop", "kind": "static", "hostname": "shop.example.test", "accountId": "self", "id": id, "createdAt": stamp}
	plans := []packages.DeployableReport{{Kind: "static", Name: "shop"}}
	placement := map[string]any{"shop": map[string]any{"hostname": "shop.example.test", "target": "candidate", "accountId": "self", "reviewedSite": id + "@" + stamp}}
	check := func(want bool, rows ...map[string]any) {
		t.Helper()
		_, err := prepareStages("pkg", "self", "example.test", false, plans, placement, rows, func(string, string) bool { return true })
		if (err == nil) != want {
			t.Fatalf("wanted accepted=%v, got %v", want, err)
		}
	}
	check(true, row)
	check(false)
	row["id"] = id + "2"
	check(false, row)
	row["id"] = id
	row["createdAt"] = "2026-12-18T23:00:01Z"
	check(false, row)
}

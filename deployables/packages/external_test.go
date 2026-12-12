package packages_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/OS/deployables/packages"
)

// This is the analysis entry point used with a fetched repository tree. No build
// command is run, including the overrides declared in the manifest.
func TestAnalyzeRepositoryBuildPlan(t *testing.T) {
	const manifest = `formatVersion: 1
name: sample
deployables:
  - name: docs
    path: docs
    kind: static
  - name: portal
    path: portal
    kind: spa
    build: {command: make site, output: public}
  - name: shop
    path: shop
    kind: shopify_storefront
    displayName: Sandbox shop
    binding: {store: primary.example.test}
    testing:
      binding: {store: sandbox.example.test}
    resolutionTail: not_found
`
	dir := t.TempDir()
	for name, data := range map[string]string{
		"memql-package.yaml":       manifest,
		"docs/dist/style.css":      "",
		"portal/public/index.html": "",
		"shop/src/site.txt":        "",
	} {
		filename := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(filename), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}

	report, err := packages.Analyze(os.DirFS(dir), packages.Options{SourceVersion: "sample-version"})
	if err != nil {
		t.Fatalf("packages.Analyze: %v", err)
	}
	if report == nil || !report.OK || report.Problems == nil || len(report.Problems) != 0 || report.FirstFatal() != nil ||
		report.Manifest == nil || report.SourceVersion != "sample-version" || report.Name != "sample" || report.FormatVersion != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
	want := []packages.DeployableReport{
		{Name: "docs", Path: "docs", Kind: "static", Command: "npm ci && npm run build", Output: "dist", BuildPlan: "npm ci && npm run build (output: dist)"},
		{Name: "portal", Path: "portal", Kind: "spa", Command: "make site", Output: "public", Prebuilt: true, BuildPlan: "prebuilt output found -- build skipped"},
		{Name: "shop", Path: "shop", Kind: "shopify_storefront", Command: "npm ci && npm run build", Output: "dist",
			BuildPlan: "npm ci && npm run build (output: dist)", DisplayName: "Sandbox shop", ResolutionTail: "not_found",
			Binding: &packages.ManifestBinding{Store: "primary.example.test"}, Testing: &packages.ManifestTesting{Binding: &packages.ManifestBinding{Store: "sandbox.example.test"}}},
	}
	if !reflect.DeepEqual(report.Deployables, want) {
		t.Fatalf("build plan\n got: %+v\nwant: %+v", report.Deployables, want)
	}

	typo := strings.Replace(manifest, "deployables:", "deployabels:", 1)
	if err := os.WriteFile(filepath.Join(dir, "memql-package.yaml"), []byte(typo), 0644); err != nil {
		t.Fatal(err)
	}
	report, err = packages.Analyze(os.DirFS(dir), packages.Options{SourceVersion: "sample-version"})
	const detail = "memql-package.yaml is not valid: yaml: unmarshal errors:\n  line 3: field deployabels not found in type packages.Manifest"
	if err == nil || err.Error() != "package_manifest_invalid: "+detail {
		t.Fatalf("unknown field refusal: %v", err)
	}
	if report == nil || report.OK || report.SourceVersion != "sample-version" || report.Manifest != nil || report.Deployables == nil || len(report.Deployables) != 0 || len(report.Problems) != 1 {
		t.Fatalf("refused report: %+v", report)
	}
	p := report.Problems[0]
	if !p.Fatal || p.Code != "package_manifest_invalid" || p.Message != detail {
		t.Errorf("reported problem: %+v", p)
	}
}

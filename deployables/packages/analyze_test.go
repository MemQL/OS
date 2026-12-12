package packages

import (
	"errors"
	"reflect"
	"testing"
	"testing/fstest"
)

func TestAnalyzeReportsEachBadDeployableAndReturnsTheFirstFatal(t *testing.T) {
	tree := fstest.MapFS{
		"memql-package.yaml": {Data: []byte(`formatVersion: 1
name: sample
deployables:
  - {name: bad-kind, path: published, kind: unknown}
  - {name: missing, path: elsewhere, kind: static}
  - {name: file, path: published/index.html, kind: spa}
  - {name: ok, path: published, kind: static, build: {command: make website, output: out}}
`)},
		"published/index.html": {Data: []byte("sample")},
	}
	report, err := Analyze(tree, Options{})
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Scope != "bad-kind" || refusal.Code != "deployable_kind_unknown" {
		t.Fatalf("unexpected first refusal: %v", err)
	}
	if report.OK || len(report.Problems) != 3 || len(report.Deployables) != 4 || !reflect.DeepEqual(report.FirstFatal(), &report.Problems[0]) {
		t.Fatalf("unexpected failures: %+v", report)
	}
	for i, want := range []struct{ scope, code string }{
		{"bad-kind", "deployable_kind_unknown"}, {"missing", "deployable_path_missing"}, {"file", "deployable_path_missing"},
	} {
		problem := report.Problems[i]
		entry := report.Deployables[i]
		if !problem.Fatal || problem.Scope != want.scope || problem.Code != want.code ||
			entry.BuildPlan != "not analyzed -- see the problem on this deployable" || !reflect.DeepEqual(entry.Problem, &problem) {
			t.Errorf("wrong problem for %q: %+v, %+v", want.scope, problem, entry)
		}
	}
	last := report.Deployables[3]
	if last.Problem != nil || last.BuildPlan != "make website (output: out)" || last.Prebuilt {
		t.Fatalf("unexpected valid deployable: %+v", last)
	}
}

func TestAnalyzeAssetDeclarationsWithoutFetching(t *testing.T) {
	const manifest = `formatVersion: 1
name: sample
deployables:
  - name: docs
    path: .
    kind: static
    assets:
      - path: media/icon.svg
        source: https://github.com/example/sample/releases/download/v1/icon.svg
        sha256: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
        size: 128
`
	tree := fstest.MapFS{"memql-package.yaml": {Data: []byte(manifest)}}
	report, err := Analyze(tree, Options{Limits: Limits{MaxFileBytes: 128, MaxSourceBytes: 128, MaxFileCount: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Deployables[0]; got.BuildPlan != "npm ci && npm run build (output: dist); imports 1 external asset after build" ||
		len(got.Assets) != 1 || got.Assets[0].Path != "media/icon.svg" {
		t.Fatalf("unexpected asset plan: %+v", got)
	}
	report, err = Analyze(tree, Options{Limits: Limits{MaxFileBytes: 127}})
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Code != "source_too_large" || refusal.Scope != "docs" ||
		report.OK || report.Deployables[0].Problem == nil || report.Deployables[0].Problem.Code != refusal.Code {
		t.Fatalf("expected a scoped asset limit refusal, got %+v, %v", report, err)
	}
}

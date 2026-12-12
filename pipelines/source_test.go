package pipelines

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/OS/deployables/packages"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func repositoryArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for name, contents := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(contents))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, contents); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestSourceHeadAndSnapshotUseOnlyThePinnedCommit(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	archive := repositoryArchive(t, map[string]string{"sample-sha/memql-package.yaml": "formatVersion: 1\nname: sample\ndeployables: [{name: site, kind: static, path: .}]", "sample-sha/index.html": "version A"})
	var paths []string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.EscapedPath())
		if r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Host != "api.github.com" {
			return nil, fmt.Errorf("wrong credential or target")
		}
		body := archive
		if len(paths) == 1 {
			body = []byte(`{"sha":"` + hash + `"}`)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: http.Header{}}, nil
	})}
	repo, err := githubRepository("https://github.com/example/source.git")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	version, err := repo.head(ctx, client, "feature/docs", "fixture")
	if err != nil || version != hash {
		t.Fatalf("head %q %v", version, err)
	}
	raw, err := repo.archive(ctx, client, version, "fixture", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := snapshotTree(raw, packages.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tree.Close() })
	got, err := fs.ReadFile(tree, "index.html")
	if err != nil || string(got) != "version A" {
		t.Fatalf("snapshot contents %q %v", got, err)
	}
	want := []string{"/repos/example/source/commits/feature%2Fdocs", "/repos/example/source/tarball/" + hash}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths %v, want %v", paths, want)
	}
}
func TestSnapshotBoundsAndInvalidSourceNeverYieldATree(t *testing.T) {
	for _, test := range []struct {
		name   string
		files  map[string]string
		limits packages.Limits
	}{
		{"count", map[string]string{"r/a": "1", "r/b": "2"}, packages.Limits{MaxFileCount: 1}},
		{"size", map[string]string{"r/a": "12345"}, packages.Limits{MaxFileBytes: 4}},
		{"total", map[string]string{"r/a": "123", "r/b": "123"}, packages.Limits{MaxSourceBytes: 5}},
		{"outside", map[string]string{"../file": "x"}, packages.Limits{}},
		{"duplicate root file shape", map[string]string{"r/file": "x", "r/file/child": "x"}, packages.Limits{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if tree, err := snapshotTree(repositoryArchive(t, test.files), test.limits); err == nil || tree != nil {
				t.Fatalf("got tree=%v err=%v", tree, err)
			}
		})
	}
	for _, url := range []string{"https://example.test/other/source", "https://me@github.com/example/source", "https://github.com/example/source/path", "https://github.com/example/source?token=ignored"} {
		if _, err := githubRepository(url); err == nil {
			t.Errorf("accepted URL %s", url)
		}
	}
}
func TestOnlyAConfirmedEquivalentPlanCanRunAutomatically(t *testing.T) {
	previous := &packages.Report{OK: true, SourceVersion: "first", Deployables: []packages.DeployableReport{{Name: "site", Kind: "static", Path: ".", Command: "make build", Output: "dist"}}}
	next := *previous
	next.SourceVersion = "second"
	if !CanAutoConfirm(previous, &next) {
		t.Fatal("an unchanged plan must run")
	}
	if CanAutoConfirm(nil, &next) {
		t.Fatal("first plan confirmed itself")
	}
	next.Deployables = append([]packages.DeployableReport(nil), previous.Deployables...)
	next.Deployables[0].Command = "make changed"
	if CanAutoConfirm(previous, &next) {
		t.Fatal("a changed command did not park")
	}
	next.Deployables[0] = previous.Deployables[0]
	next.Deployables[0].ResolutionTail = "fallback"
	if CanAutoConfirm(previous, &next) {
		t.Fatal("a changed route policy did not park")
	}
	next.Deployables[0] = previous.Deployables[0]
	next.OK = false
	if CanAutoConfirm(previous, &next) {
		t.Fatal("an invalid plan confirmed itself")
	}
}
func TestSourceHTTPFailureKeepsResponseBodyPrivate(t *testing.T) {
	repo, _ := githubRepository("https://github.com/example/source")
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("private response body"))}, nil
	})}
	if _, err := repo.head(context.Background(), client, "main", "fixture"); err == nil || strings.Contains(err.Error(), "private response body") || strings.Contains(err.Error(), "fixture") {
		t.Fatalf("error text %v", err)
	}
}

func TestAutomaticDeploymentParksWhenTheManifestBuildPipelineChanges(t *testing.T) {
	const manifest = "formatVersion: 1\nname: sample\ndeployables: [{name: site, kind: static, path: .}]\npipeline:\n  stages:\n    - name: build\n      steps:\n        - name: verify\n          run: "
	report := func(command string) *packages.Report {
		t.Helper()
		m, err := packages.ParseManifest([]byte(manifest + command + "\n"))
		if err != nil {
			t.Fatal(err)
		}
		return &packages.Report{OK: true, Manifest: m, Deployables: []packages.DeployableReport{{Name: "site", Kind: "static", Path: "."}}}
	}
	if CanAutoConfirm(report("make test"), report("make changed")) {
		t.Fatal("new pipeline command inherited an older approval")
	}
}

func TestSourceRecognizesCaseInsensitiveGitSuffix(t *testing.T) {
	repo, err := githubRepository("https://github.com/MemQL/Engine.GiT")
	if err != nil || repo.name != "Engine" {
		t.Fatalf("normalized repository = %v, error %v", repo, err)
	}
}

package build

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/OS/deployables/packages"
)

func fixture(t *testing.T, prebuilt bool) (fstest.MapFS, packages.DeployableReport) {
	t.Helper()
	tree := fstest.MapFS{"memql-package.yaml": {Data: []byte("formatVersion: 1\nname: sample\ndeployables:\n  - {name: web, path: web, kind: static, build: {command: sh build.sh}}\n")}, "web/build.sh": {Data: []byte("set -eu\ntest \"$(id -u)\" -ne 0\ntest -z \"${MEMQL_DATABASE_DSN:-}\"\nmkdir -p dist\nprintf 'built on worker' > dist/index.html\n")}}
	if prebuilt {
		tree["web/dist/index.html"] = &fstest.MapFile{Data: []byte("prebuilt")}
	}
	rep, err := packages.Analyze(tree, packages.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return tree, rep.Deployables[0]
}
func TestBuildPrebuiltAndMissingWorker(t *testing.T) {
	t.Setenv(workerEnv, "")
	source, plan := fixture(t, true)
	files, err := Build(t.Context(), "run-1", source, plan)
	if err != nil || string(files["index.html"]) != "prebuilt" {
		t.Fatalf("prebuilt = %v, %v", files, err)
	}
	source, plan = fixture(t, false)
	if _, err = Build(t.Context(), "run-1", source, plan); !errors.Is(err, ErrNoWorker) {
		t.Fatalf("missing worker = %v", err)
	}
}
func TestWorkerRequiresVerifiedAPINode(t *testing.T) {
	for _, claims := range []*verifier.VerifiedClaims{nil, {Source: verifier.SourcePAT, Class: "node", NodeId: "fake", NodeType: "bff"}, {Class: "user", UserId: "bff"}, {Class: "node", NodeId: "worker", NodeType: "workbench"}, {Class: "node", NodeType: "bff"}} {
		r := httptest.NewRequest(http.MethodPost, workerPath, nil)
		if claims != nil {
			r = r.WithContext(verifier.AttachToContext(r.Context(), claims))
		}
		w := httptest.NewRecorder()
		newWorker().ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "workbench") {
			t.Fatalf("refusal = %d, %s", w.Code, w.Body.String())
		}
	}
}
func TestBuildEndpointCannotForwardCredentialToUntrustedDestination(t *testing.T) {
	for _, raw := range []string{"http://worker.example.test", "https://a:b@worker.example.test", "https://worker.example.test/?q=x", "file:///tmp/worker", "https://worker.example.test/other"} {
		if _, err := workerURL(raw); err == nil {
			t.Errorf("accepted worker URL %q", raw)
		}
	}
}
func TestForwardBuildReturnsOnlyWorkerFiles(t *testing.T) {
	src, plan := fixture(t, false)
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sample" || r.URL.Path != workerPath {
			t.Errorf("incorrect request")
		}
		calling := verifier.AttachToContext(r.Context(), &verifier.VerifiedClaims{Source: verifier.SourceJWT, Class: "node", NodeId: "api", NodeType: "bff"})
		worker := newWorker()
		worker.run = func(ctx context.Context, tree fs.FS, dep packages.DeployableReport) (map[string][]byte, error) {
			called = true
			if dep.Command != plan.Command || dep.Path != "web" {
				t.Errorf("wrong plan %+v", dep)
			}
			if _, err := fs.ReadFile(tree, "web/build.sh"); err != nil {
				t.Error(err)
			}
			return map[string][]byte{"index.html": []byte("from worker")}, nil
		}
		worker.ServeHTTP(w, r.WithContext(calling))
	}))
	defer srv.Close()
	out, err := forward(t.Context(), srv.URL, "sample", "run-1", src, plan)
	if err != nil || !called || string(out["index.html"]) != "from worker" {
		t.Fatalf("worker output=%q, called=%v, err=%v", out, called, err)
	}
}
func TestArchivesRejectLinksDuplicatesAndOversizeContent(t *testing.T) {
	for _, tc := range []struct {
		name      string
		headers   []*tar.Header
		fileLimit int64
	}{
		{"link", []*tar.Header{{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "outside"}}, 10},
		{"repeated", []*tar.Header{{Name: "one"}, {Name: "one"}}, 10},
		{"traversal", []*tar.Header{{Name: "../sibling"}}, 10},
		{"oversize", []*tar.Header{{Name: "one", Size: 3}}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			for _, h := range tc.headers {
				if err := tw.WriteHeader(h); err != nil {
					t.Fatal(err)
				}
				if h.Size > 0 {
					if _, err := io.WriteString(tw, strings.Repeat("a", int(h.Size))); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := unpack(&buf, packages.Limits{MaxFileCount: 10, MaxFileBytes: tc.fileLimit, MaxSourceBytes: 10}); err == nil {
				t.Fatal("invalid archive accepted")
			}
		})
	}
}

func TestPrebuiltOnlyReadsDirectoriesInTheSubmittedTree(t *testing.T) {
	tree := fstest.MapFS{
		"web/dist":             {Mode: fs.ModeSymlink, Data: []byte("../elsewhere")},
		"elsewhere/index.html": {Data: []byte("separate output")},
	}
	plan := packages.DeployableReport{Name: "web", Path: "web", Output: "dist", Prebuilt: true}
	if _, err := Build(t.Context(), "run", tree, plan); !errors.Is(err, packages.ErrUnbuildable) {
		t.Fatalf("prebuilt accepted a linked output directory: %v", err)
	}
}

func TestWorkerRefusalReferenceReachesTheDeployment(t *testing.T) {
	source, plan := fixture(t, false)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-MemQL-Build-Events", "private,compile,unknown")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"error_id":"ERR-abcdabcdabcdabcdabcdabcdabcdabcd","message":"private worker detail"}`)
	}))
	defer srv.Close()
	ctx, trace := packages.WithTrace(t.Context())
	_, err := forward(ctx, srv.URL, "sample", "run", source, plan)
	if trace.Text() != "compile" {
		t.Fatal("worker messages not filtered")
	}
	if err == nil || !strings.Contains(err.Error(), "ERR-abcdabcdabcdabcdabcdabcdabcdabcd") || strings.Contains(err.Error(), "private worker detail") {
		t.Fatalf("wrong build refusal: %v", err)
	}
}

func TestForwardRefusesIncompleteWorkerOutput(t *testing.T) {
	source, plan := fixture(t, false)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/gzip")
		if err := pack(r.Context(), w, fstest.MapFS{"asset": {Data: []byte("output")}}); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	if _, err := forward(t.Context(), srv.URL, "sample", "run", source, plan); err == nil {
		t.Fatal("accepted output without index.html")
	}
}

func TestScheduledAndForwardedBuildsShareTheWorkbenchSlot(t *testing.T) {
	source, plan := fixture(t, false)
	w := newWorker()
	w.run = func(ctx context.Context, tree fs.FS, dep packages.DeployableReport) (map[string][]byte, error) {
		return map[string][]byte{"index.html": []byte(dep.Name)}, nil
	}
	run := w.localBuild
	if w.taken() {
		t.Fatal("the slot is taken before anybody builds")
	}
	out, err := run(t.Context(), "automatic", source, plan)
	if err != nil || string(out["index.html"]) != "web" {
		t.Fatalf("scheduled build: %s, %v", out["index.html"], err)
	}
	if w.taken() {
		t.Fatal("the slot is taken after the build")
	}
	w.active <- struct{}{}
	if !w.taken() {
		t.Fatal("the slot is free during a build")
	}
	if _, err := run(t.Context(), "automatic", source, plan); !errors.Is(err, ErrWorkerBusy) {
		t.Fatalf("second build accepted while the worker is busy: %v", err)
	}
	<-w.active
}

// A build says whether it is the version itself that cannot be built. A Docker that fails, or a
// build that is cut off, says nothing of the version.
func TestOnlyABuildThatFailsItselfIsTheVersionsFault(t *testing.T) {
	// The stand-in runs the script here instead of in a container, or fails as Docker does. The tar of
	// a Mac pads what it compresses, so gzip does that.
	bin, workspace := t.TempDir(), t.TempDir()
	docker := `#!/bin/sh
test "$1" = run || exit 0
eval "$DOCKER_FAILS"
while [ "$1" != -c ]; do shift; done
script=$(printf %s "$2" | sed "s#/workspace#$WORKSPACE#; s#/tmp/home#$WORKSPACE/home#; s#tar -czf - .#tar -cf - . | gzip#")
shift 2
exec /bin/sh -c "$script" "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(docker), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, c := range []struct {
		name, command, dockerFails string
		built, unbuildable         bool
	}{
		{"a build", "mkdir dist && echo page > dist/index.html", "", true, false},
		{"a build whose command fails", "exit 1", "", false, true},
		{"a build whose command is not there", "no-such-command", "", false, true},
		{"a build that leaves no output", "true", "", false, true},
		{"a build that leaves no page", "mkdir dist", "", false, true},
		{"a build that leaves a link", "mkdir dist && echo page > dist/index.html && ln -s index.html dist/link", "", false, true},
		{"no answer from Docker", "", "exit 1", false, false},
		{"no image", "", "exit 125", false, false},
		{"a build that is cut off", "", "kill -9 $$", false, false},
		{"a build that does not end", "", "exec sleep 60", false, true},
	} {
		if c.name == "a build that does not end" {
			defer func(limit time.Duration) { buildTimeout = limit }(buildTimeout)
			buildTimeout = time.Second
		}
		t.Setenv("WORKSPACE", filepath.Join(workspace, strings.ReplaceAll(c.name, " ", "-")))
		t.Setenv("DOCKER_FAILS", c.dockerFails)
		files, err := runIsolated(t.Context(), fstest.MapFS{"web/source": {Data: []byte("source")}}, packages.DeployableReport{Name: "web", Path: "web", Command: c.command, Output: "dist"})
		if (err == nil) != c.built || errors.Is(err, packages.ErrUnbuildable) != c.unbuildable || c.built && string(files["index.html"]) != "page\n" {
			t.Errorf("%s: %v, %v", c.name, files, err)
		}
	}
}

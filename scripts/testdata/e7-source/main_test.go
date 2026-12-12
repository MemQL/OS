package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Both branches can be downloaded successfully. Only the main tree contains
// the deployable named in the otherwise identical manifest.
func TestUnqualifiedBranchIsReachableButMissingItsDeployable(t *testing.T) {
	handler, err := sourceRoutes()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, branch := range []string{"main", "incomplete"} {
		get := func(path string) *httptest.ResponseRecorder {
			t.Helper()
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/repos/example/sample/"+path, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s: %d", path, w.Code)
			}
			return w
		}
		var head struct{ SHA string }
		if err := json.Unmarshal(get("commits/"+branch).Body.Bytes(), &head); err != nil || len(head.SHA) != 40 || seen[head.SHA] {
			t.Fatalf("unexpected %s revision: %q, %v", branch, head.SHA, err)
		}
		seen[head.SHA] = true
		z, err := gzip.NewReader(get("tarball/" + head.SHA).Body)
		if err != nil {
			t.Fatal(err)
		}
		tr := tar.NewReader(z)
		var hasManifest, hasDeployable bool
		for {
			entry, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			_, name, _ := strings.Cut(entry.Name, "/")
			switch name {
			case "memql-package.yaml":
				data, err := io.ReadAll(tr)
				if err != nil || string(data) != manifest {
					t.Fatalf("unexpected manifest on %s", branch)
				}
				hasManifest = true
			case "web/dist/index.html":
				hasDeployable = true
			}
		}
		z.Close()
		if !hasManifest || hasDeployable != (branch == "main") {
			t.Fatalf("%s contains manifest: %t, deployable: %t", branch, hasManifest, hasDeployable)
		}
	}
}

func TestSamplePageFromEachInstance(t *testing.T) {
	seen := map[string]bool{}
	for _, marker := range []string{"", "sample-a", "sample-b"} {
		want := marker
		if want == "" {
			want = "published on the local cluster"
		}
		t.Setenv("I1_SITE_MARKER", marker)
		revision, data, err := sampleArchive("web/dist/index.html")
		if err != nil {
			t.Fatal(err)
		}
		r, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		tr := tar.NewReader(r)
		for {
			h, err := tr.Next()
			if err != nil {
				t.Fatal("sample archive missing web output", err)
			}
			if strings.HasSuffix(h.Name, "/web/dist/index.html") {
				root, _, _ := strings.Cut(h.Name, "/")
				if root != "sample-"+revision {
					t.Fatalf("source root does not match its commit")
				}
				if seen[root] {
					t.Fatalf("different fixture contents reused snapshot %q", root)
				}
				seen[root] = true
				body, err := io.ReadAll(tr)
				if err != nil {
					t.Fatal(err)
				}
				if string(body) != want {
					t.Fatalf("source returned %q, want %q", body, want)
				}
				break
			}
		}
		r.Close()
	}
}

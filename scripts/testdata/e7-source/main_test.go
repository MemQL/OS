package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"testing"
)

func TestSamplePageFromEachInstance(t *testing.T) {
	seen := map[string]bool{}
	for _, marker := range []string{"", "sample-a", "sample-b"} {
		want := marker
		if want == "" {
			want = "published on the local cluster"
		}
		t.Setenv("I1_SITE_MARKER", marker)
		revision, data, err := sampleArchive()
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

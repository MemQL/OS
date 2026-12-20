package pipelineworker

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const image = "registry.example.test/check@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const run = "run-1234567890abcdef1234567890abcdef"
const job = run + "-00"

func TestBoundControl(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	var requests int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if !strings.Contains(r.URL.Path, "/namespaces/test-jobs/") || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("unscoped request")
		}
		switch r.Method {
		case "POST":
			var j map[string]any
			if json.NewDecoder(r.Body).Decode(&j) != nil {
				t.Error("input")
				return
			}
			raw, _ := json.Marshal(j)
			for _, text := range []string{"IfNotPresent", "memql.io/pipeline-pool", "builds", "NoSchedule"} {
				if !strings.Contains(string(raw), text) {
					t.Error("placement missing", text)
				}
			}
			io.WriteString(w, `{"metadata":{"uid":"one"}}`)
		case "DELETE":
			io.WriteString(w, "{}")
		case "GET":
			if strings.HasSuffix(r.URL.Path, "/secrets") && !strings.Contains(r.Header.Get("Accept"), "PartialObjectMetadataList") {
				t.Error("requested secret data")
			}
			io.WriteString(w, `{"kind":"PartialObjectMetadataList","items":null}`)
		}
	}))
	defer srv.Close()
	c := &control{host: srv.URL, namespace: "test-jobs", token: token, client: srv.Client(), image: image, pool: "builds"}
	ctx := t.Context()
	args := []string{"create", "-f", "-", "-o", "jsonpath={.metadata.uid}"}
	body := []byte(`{"kind":"Job","apiVersion":"batch/v1","metadata":{"namespace":"test-jobs","name":"` + job + `","labels":{"memql.io/pipeline-run":"` + run + `"}},"spec":{"template":{"spec":{"automountServiceAccountToken":false,"containers":[{"image":"` + image + `","imagePullPolicy":"Never"}]}}}}`)
	uid, err := c.call(ctx, body, args...)
	if err != nil || string(uid) != "one" {
		t.Fatal("create", err)
	}
	_, err = c.call(ctx, nil, "get", "jobs,secrets", "-l", "memql.io/pipeline-run="+run, "-o", "name")
	if err != nil {
		t.Fatal(err)
	}
	n := requests
	for _, bad := range []string{"test-jobs", image, run} {
		if _, err := c.call(ctx, []byte(strings.ReplaceAll(string(body), bad, "../other")), args...); err == nil {
			t.Error("bad job")
		}
	}
	for _, a := range [][]string{{"get", "secrets"}, {"delete", "--raw=/api/v1/secrets", "-f", "-"}, {"get", "job", "../../other", "-o", "json"}, {"get", "jobs,secrets", "-l", "other", "-o", "name"}} {
		if _, err := c.call(context.Background(), nil, a...); err == nil {
			t.Error("unbounded request")
		}
	}
	if requests != n {
		t.Fatal("untrusted input reached transport")
	}
}

func TestSnapshotRead(t *testing.T) {
	dir := t.TempDir()
	rev := strings.Repeat("a", 40)
	if os.WriteFile(filepath.Join(dir, rev+".tar.gz"), []byte("sample"), 0600) != nil {
		t.Fatal("write")
	}
	if got, err := readArchive(dir, rev); err != nil || string(got) != "sample" {
		t.Fatal("valid read")
	}
	for _, bad := range []string{"../test", rev + "/..", ""} {
		if _, err := readArchive(dir, bad); err == nil {
			t.Fatal("invalid snapshot")
		}
	}
}

func TestCleanupRequiresCompleteScopedLists(t *testing.T) {
	for _, raw := range []string{`{}`, `{"kind":"PartialObjectMetadataList"}`, `{"kind":"Status","items":[]}`, `{"kind":"PartialObjectMetadataList","items":[],"metadata":{"continue":"more"}}`, `{"kind":"PartialObjectMetadataList","items":[{}]}`} {
		token := filepath.Join(t.TempDir(), "token")
		if os.WriteFile(token, []byte("fixture"), 0600) != nil {
			t.Fatal("fixture")
		}
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, raw) }))
		c := &control{host: srv.URL, namespace: "test-jobs", token: token, client: srv.Client(), image: image, pool: "builds"}
		got, err := c.call(t.Context(), nil, "get", "jobs,secrets", "-l", "memql.io/pipeline-run="+run, "-o", "name")
		srv.Close()
		if err == nil && len(got) == 0 {
			t.Fatal("unproven absence accepted")
		}
	}
}

//go:build live

package main

// interface_shell_live_test.go -- the page people see, as the script's own
// sites node serves it at the instance's address for it, os.<the sign-in
// node's domain>; and the API node, which does not serve it.

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/generate"
	webapp "github.com/MemQL/OS/interface/web/app"
	"github.com/MemQL/OS/interface/web/app/build"
)

type shellAnswer struct {
	status int
	header http.Header
	body   []byte
}

// askNode sends a request to the node at the address, for the host os.test,
// as the instance's ingress does.
func askNode(t *testing.T, ctx context.Context, address, method, path string, header map[string]string) shellAnswer {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, "http://"+address+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "os.test"
	req.Header.Set("X-Forwarded-Proto", "https")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return shellAnswer{res.StatusCode, res.Header, body}
}

func gzippedSize(t *testing.T, b []byte) int {
	t.Helper()
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Len()
}

func TestInterfaceShellLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	sites, api := os.Getenv("LIVE_SITES_HTTP"), os.Getenv("LIVE_API_HTTP")
	if sites == "" || api == "" {
		t.Fatal("LIVE_SITES_HTTP and LIVE_API_HTTP name the script's sites and API nodes; run this through make test-live")
	}
	page := webapp.Page()
	pagePaths := []string{"/", "/identity/enroll", "/signed-out", "/screens", "/sandbox"}

	// The page, on each of its addresses.
	policy := build.Policy("https://identity.test", "https://api.example.test")
	for _, path := range pagePaths {
		a := askNode(t, ctx, sites, http.MethodGet, path, nil)
		if a.status != http.StatusOK || !bytes.Equal(a.body, page) {
			t.Fatalf("GET %s: status %d, body %.120q", path, a.status, a.body)
		}
		for key, want := range map[string]string{
			"Content-Type":            "text/html; charset=utf-8",
			"Cache-Control":           "no-store",
			"Referrer-Policy":         "no-referrer",
			"Content-Security-Policy": policy,
		} {
			if got := a.header.Values(key); len(got) != 1 || got[0] != want {
				t.Errorf("GET %s: %s %q, want %q", path, key, got, want)
			}
		}
	}
	if a := askNode(t, ctx, sites, http.MethodHead, "/", nil); a.status != http.StatusOK || len(a.body) != 0 || a.header.Get("Content-Security-Policy") != policy {
		t.Errorf("HEAD /: status %d, %d bytes", a.status, len(a.body))
	}

	// Its code, with a tag, and 304 when the tag matches.
	size := 0
	for path, contentType := range map[string]string{"/app.js": "text/javascript; charset=utf-8", "/app.css": "text/css; charset=utf-8"} {
		a := askNode(t, ctx, sites, http.MethodGet, path, nil)
		tag := a.header.Get("ETag")
		if a.status != http.StatusOK || len(a.body) == 0 || tag == "" {
			t.Fatalf("GET %s: status %d, %d bytes, ETag %q", path, a.status, len(a.body), tag)
		}
		if a.header.Get("Content-Type") != contentType || a.header.Get("Cache-Control") != "no-cache" {
			t.Errorf("GET %s: Content-Type %q, Cache-Control %q", path, a.header.Get("Content-Type"), a.header.Get("Cache-Control"))
		}
		size += gzippedSize(t, a.body)
		again := askNode(t, ctx, sites, http.MethodGet, path, map[string]string{"If-None-Match": tag})
		if again.status != http.StatusNotModified || len(again.body) != 0 {
			t.Errorf("GET %s with its tag: status %d, %d bytes", path, again.status, len(again.body))
		}
	}
	t.Logf("the page's code as the sites node serves it: app.js and app.css, %d bytes after gzip, of a budget of 51200", size)
	if size > 51200 {
		t.Errorf("the page's code is %d bytes after gzip, over 51200", size)
	}

	// Its settings.
	settings := askNode(t, ctx, sites, http.MethodGet, "/_interface/settings.json", nil)
	if want := `{"identity":"https://identity.test","api":"https://api.example.test"}`; settings.status != http.StatusOK || string(settings.body) != want {
		t.Errorf("the settings: status %d, %s", settings.status, settings.body)
	}

	// The view of the sign-in screen: the first starter, under the node's
	// brand name. The script's other tests choose no version and no brand
	// for the primary account.
	a := askNode(t, ctx, sites, http.MethodGet, "/_interface/view?screen=identity/sign-in", nil)
	if a.status != http.StatusOK || a.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("the view of identity/sign-in: status %d, %s", a.status, a.body)
	}
	var v struct {
		Screen  string `json:"screen"`
		Version string `json:"version"`
		Brand   struct {
			Name string `json:"name"`
		} `json:"brand"`
	}
	if err := json.Unmarshal(a.body, &v); err != nil {
		t.Fatal(err)
	}
	entry, _ := catalogue.Screen("identity/sign-in")
	first := generate.Starters(entry.Contents.Shape())[0].ID
	if v.Screen != "identity/sign-in" || v.Version != first || v.Brand.Name != "Example Organization" {
		t.Errorf("the view: screen %q, version %q (want the first starter %q), brand %q", v.Screen, v.Version, first, v.Brand.Name)
	}
	for path, status := range map[string]int{
		"/_interface/view?screen=os/home": http.StatusNotFound,
		"/_interface/view":                http.StatusBadRequest,
		"/x":                              http.StatusNotFound,
	} {
		if a := askNode(t, ctx, sites, http.MethodGet, path, nil); a.status != status {
			t.Errorf("GET %s: status %d, want %d", path, a.status, status)
		}
	}

	// The API node does not serve the page.
	for _, path := range append(pagePaths, "/app.js", "/_interface/settings.json", "/_interface/view?screen=identity/sign-in") {
		a := askNode(t, ctx, api, http.MethodGet, path, nil)
		if a.status == http.StatusOK || bytes.Equal(a.body, page) || bytes.Equal(a.body, settings.body) {
			t.Errorf("the API node answers GET %s with status %d, %.80q", path, a.status, a.body)
		}
	}
}

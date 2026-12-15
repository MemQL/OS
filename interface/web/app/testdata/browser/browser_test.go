package browser_test

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/standin"
	"github.com/MemQL/OS/interface/web/app/build"
)

//go:embed page.html
var page []byte

// result is one browser test's outcome, as the page posts it.
type result struct {
	Name  string `json:"name"`
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

// TestApp bundles the interface app's browser tests, runs them in headless
// Chromium under the page's own policy, and reports each as a subtest. Beside
// the page it starts two stand-ins for the sign-in node, each on an address of
// its own: one with no limit, which knows the passkey c1, and one that takes a
// single passkey call an hour. It serves each look's skin where an instance
// does.
func TestApp(t *testing.T) {
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	bundle, err := build.Bundle("test/all.test.ts", false)
	if err != nil {
		t.Fatal(err)
	}
	browser := chromium(t)
	dir := t.TempDir()

	// The page's address, the stand-ins' and an address nothing listens on are
	// known once the servers start, before the browser asks for any of them.
	var policy string
	var config []byte
	done := make(chan struct{})

	results := make(chan []result, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", policy)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("GET /test.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(bundle.JS)
	})
	mux.HandleFunc("GET /test.css", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write(bundle.CSS)
	})
	mux.HandleFunc("GET /skin/{file}", skins(t))
	mux.HandleFunc("POST /result", func(w http.ResponseWriter, r *http.Request) {
		var got struct {
			Results []result `json:"results"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		select {
		case results <- got.Results:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /config.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(config)
	})
	// A call under /_slow/ is held open until the test ends.
	mux.HandleFunc("/_slow/", func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	open := standin.New(standin.Options{AllowedOrigins: []string{server.URL}, RelyingParty: "localhost"})
	open.AddCredential("c1")
	openServer := httptest.NewServer(open)
	t.Cleanup(openServer.Close)
	limitedServer := httptest.NewServer(standin.New(standin.Options{
		AllowedOrigins: []string{server.URL}, RelyingParty: "localhost", Limit: 1,
	}))
	t.Cleanup(limitedServer.Close)
	closed := closedAddress(t)
	t.Cleanup(func() { close(done) })

	policy = build.Policy(openServer.URL, limitedServer.URL, closed)
	config, err = json.Marshal(map[string]string{
		"standin": openServer.URL,
		"limited": limitedServer.URL,
		"closed":  closed,
		"code":    open.IssueEnrolment("valid"),
	})
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(ctx, browser, "--headless", "--no-first-run", "--disable-background-networking",
		"--disable-component-update", "--user-data-dir="+filepath.Join(dir, "profile"), server.URL)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	if err := cmd.Start(); err != nil {
		t.Fatalf("start browser: %v", err)
	}
	exited := make(chan struct{})
	var exitErr error
	go func() {
		exitErr = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() { cancel(); <-exited })

	var got []result
	select {
	case got = <-results:
	case <-exited:
		t.Fatalf("browser exited before reporting: %v\n%s", exitErr, &diagnostic)
	case <-ctx.Done():
		t.Fatalf("browser did not report: %v", ctx.Err())
	}
	if len(got) == 0 {
		t.Fatal("the page reported no test")
	}
	for _, r := range got {
		t.Run(r.Name, func(t *testing.T) {
			if !r.OK {
				t.Error(r.Error)
			}
		})
	}
}

// skins serves each look's skin where an instance does, at /skin/<id>.css,
// built and minified once from this checkout.
func skins(t *testing.T) http.HandlerFunc {
	t.Helper()
	built := map[string][]byte{}
	for _, l := range look.Looks() {
		if l.Skin {
			css, err := build.Skin(os.DirFS(build.Dir()), l.ID, true)
			if err != nil {
				t.Fatal(err)
			}
			built[l.ID] = css
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := strings.CutSuffix(r.PathValue("file"), ".css")
		css, found := built[id]
		if !ok || !found {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write(css)
	}
}

// closedAddress is a local address nothing listens on.
func closedAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := "http://" + l.Addr().String()
	l.Close()
	return address
}

// chromium finds the browser the way interface/web/testdata/browser does.
func chromium(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("BROWSER"); path != "" {
		return path
	}
	for _, name := range []string{"chromium", "chromium-browser", "chrome"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	matches, _ := filepath.Glob("/Applications/*Chrome.app/Contents/MacOS/*Chrome")
	if len(matches) > 0 {
		return matches[0]
	}
	t.Fatal("set BROWSER to a Chromium executable")
	return ""
}

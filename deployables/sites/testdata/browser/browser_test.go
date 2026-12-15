package browser_test

// The page that takes a sandbox ticket, run in headless Chromium: the real
// enter.js, on a page that sends no referrer, as the sandbox's own address
// serves it.

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"io"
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
)

// page is the sandbox's page, with the real script and, after it, one that
// tells the test where the browser is.
//
//go:embed page.html
var page []byte

// where tells the test the address the browser shows.
const where = `fetch("/where", { method: "POST", body: location.href, keepalive: true });`

// home is the page at / that the browser goes to once it holds a pass.
const home = `<!doctype html><meta charset="utf-8"><title>The site</title><script src="/where.js"></script>`

// policy is the sandbox page's own, as the sites node sends it.
const policy = "default-src 'self'; connect-src 'self'; img-src 'self' data: blob:; style-src 'self'; script-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; worker-src 'none'"

// exchange is the POST the page made with the ticket.
type exchange struct {
	origin, contentType, referer string
	body                         []byte
}

// short is what a message may show of a secret.
func short(secret string) string {
	if len(secret) > 6 {
		return secret[:6] + "…"
	}
	return secret
}

// pastPath is what a message may show of an address: all of it up to the end
// of its path, and at most 6 characters more.
func pastPath(address string) string {
	end := strings.IndexAny(address, "?#")
	if end < 0 {
		return address
	}
	return address[:end] + short(address[end:])
}

func TestTheEnterPageExchangesItsTicket(t *testing.T) {
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	script, err := os.ReadFile(filepath.Join("..", "..", "enter.js"))
	if err != nil {
		t.Fatal(err)
	}
	secret := make([]byte, 32)
	rand.Read(secret)
	ticket := hex.EncodeToString(secret)

	places := make(chan string, 4)
	exchanges := make(chan exchange, 4)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_memql/sandbox/enter", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", policy)
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(page)
	})
	mux.HandleFunc("GET /_memql/sandbox/enter.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(script)
	})
	mux.HandleFunc("GET /where.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write([]byte(where))
	})
	mux.HandleFunc("POST /where", func(w http.ResponseWriter, r *http.Request) {
		href, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		places <- string(href)
		w.WriteHeader(http.StatusNoContent)
	})
	// The exchange answers once the page has said where it is, so that the
	// browser is still on the page when it says so.
	mux.HandleFunc("POST /_memql/sandbox/enter", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		exchanges <- exchange{r.Header.Get("Origin"), r.Header.Get("Content-Type"), r.Header.Get("Referer"), body}
		select {
		case place := <-places:
			places <- place
		case <-r.Context().Done():
			return
		case <-time.After(10 * time.Second):
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(home))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	cmd := exec.CommandContext(ctx, chromium(t), "--headless", "--no-first-run", "--disable-background-networking",
		"--disable-component-update", "--user-data-dir="+filepath.Join(t.TempDir(), "profile"),
		server.URL+"/_memql/sandbox/enter#ticket="+ticket)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	if err := cmd.Start(); err != nil {
		t.Fatalf("start browser: %v", err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cancel(); <-exited })

	var sent exchange
	select {
	case sent = <-exchanges:
	case <-exited:
		t.Fatalf("the browser exited before the page posted its ticket\n%s", strings.ReplaceAll(diagnostic.String(), ticket, short(ticket)))
	case <-ctx.Done():
		t.Fatalf("the page posted no ticket: %v", ctx.Err())
	}
	if sent.origin != server.URL {
		t.Errorf("the POST's Origin is %q, want the page's own %q", sent.origin, server.URL)
	}
	if sent.contentType != "application/json" {
		t.Errorf("the POST's Content-Type is %q", sent.contentType)
	}
	// The page itself sends no referrer; the POST names the page, with no
	// fragment, so the sites node can tell it came from its own page.
	if want := server.URL + "/_memql/sandbox/enter"; sent.referer != want {
		t.Errorf("the POST's Referer is %q, want the page's own address %q", pastPath(sent.referer), want)
	}
	var fields map[string]string
	if err := json.Unmarshal(sent.body, &fields); err != nil || len(fields) != 1 || fields["ticket"] != ticket || string(sent.body) != `{"ticket":"`+ticket+`"}` {
		t.Fatalf("the POST's body is not {\"ticket\": %q}: %d bytes", short(ticket), len(sent.body))
	}
	if t.Failed() {
		t.FailNow()
	}
	t.Logf("the page posted {\"ticket\": %q} as application/json with Origin %s", short(ticket), sent.origin)

	read := func(what string) string {
		t.Helper()
		select {
		case place := <-places:
			return place
		case <-exited:
			t.Fatalf("the browser exited before %s", what)
		case <-ctx.Done():
			t.Fatalf("no %s: %v", what, ctx.Err())
		}
		return ""
	}
	if on := read("the page said where it is"); on != server.URL+"/_memql/sandbox/enter" {
		t.Errorf("while the ticket is exchanged the address bar shows %q", strings.ReplaceAll(on, ticket, short(ticket)))
	} else {
		t.Log("while the ticket is exchanged the address bar shows /_memql/sandbox/enter, with no fragment")
	}
	if at := read("the browser was at /"); at != server.URL+"/" {
		t.Errorf("after the 204 the browser is at %q, want /", strings.ReplaceAll(at, ticket, short(ticket)))
	} else {
		t.Log("on 204 the browser went to /")
	}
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

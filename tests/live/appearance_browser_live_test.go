//go:build live

package live

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	webapp "github.com/MemQL/OS/interface/web/app"
	"github.com/MemQL/OS/interface/web/app/build"
)

// Serve the actual generated page assets under one ephemeral origin.
// Only this test proxy has the temporary owner's API session.
func appearanceBrowser(t *testing.T, ctx context.Context, sites, api, token string, mode string) {
	t.Helper()
	if os.Getenv("LIVE_FLEET_UI") != "on" {
		return
	}
	interfaceBrowser(t, ctx, sites, api, token, mode, "test/appearance.live.ts")
}

func interfaceBrowser(t *testing.T, ctx context.Context, sites, api, token, mode, entry string) {
	t.Helper()
	exerciseBrowser(t, ctx, sites, api, token, mode, entry, nil, false)
}

func runInterfaceBrowser(t *testing.T, ctx context.Context, sites, api, token, mode, entry string, revoke func()) {
	t.Helper()
	exerciseBrowser(t, ctx, sites, api, token, mode, entry, revoke, true)
}

// exerciseBrowser returns the API's replies to the page, for checks on what
// the page was given.
func exerciseBrowser(t *testing.T, ctx context.Context, sites, api, token, mode, entry string, revoke func(), requireInterruptions bool) []byte {
	t.Helper()
	bundle, err := build.Bundle(entry, false)
	if err != nil {
		t.Fatal(err)
	}
	siteURL, _ := url.Parse("http://" + sites)
	apiURL, _ := url.Parse("http://" + api)
	transport := &http.Transport{DisableKeepAlives: true}
	proxy := &httputil.ReverseProxy{Transport: transport, Rewrite: func(r *httputil.ProxyRequest) {
		r.Out.Header.Del("Authorization")
		if r.In.URL.Path == "/memql/query" {
			// Plain replies, so the record below reads them as the page does.
			r.Out.Header.Del("Accept-Encoding")
			r.SetURL(apiURL)
			r.Out.Header.Del("Origin")
			r.Out.Header.Set("Authorization", "Bearer "+token)
		} else {
			r.SetURL(siteURL)
			r.Out.Host = "os.test"
			r.Out.Header.Set("X-Forwarded-Proto", "https")
		}
	}}
	var replies bytes.Buffer
	var recorded sync.Mutex
	proxy.ModifyResponse = func(resp *http.Response) error {
		if resp.Request.URL.Path != "/memql/query" {
			return nil
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return err
		}
		recorded.Lock()
		replies.Write(data)
		replies.WriteByte('\n')
		recorded.Unlock()
		resp.Body = io.NopCloser(bytes.NewReader(data))
		resp.ContentLength = int64(len(data))
		resp.Header.Set("Content-Length", strconv.Itoa(len(data)))
		return nil
	}
	done := make(chan string, 1)
	mux := http.NewServeMux()
	withdraw := make(chan chan struct{})
	var lostRead, lostSave atomic.Bool
	if revoke != nil {
		mux.HandleFunc("POST /revoke", func(w http.ResponseWriter, r *http.Request) {
			ready := make(chan struct{})
			select {
			case withdraw <- ready:
			case <-r.Context().Done():
				return
			case <-t.Context().Done():
				return
			}
			select {
			case <-ready:
				w.WriteHeader(204)
			case <-r.Context().Done():
			case <-t.Context().Done():
			}
		})
	}
	proof := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><link rel="stylesheet" href="/proof.css"><div id="app"></div><script type="module" src="/proof.js"></script>`)
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if revoke != nil && !r.URL.Query().Has("frame") {
			w.Header().Set("Content-Type", "text/html")
			size := "1160"
			if mode == "phone" {
				size = "390"
			}
			io.WriteString(w, `<!doctype html><style>body{margin:0}iframe{border:0}</style><iframe width="`+size+`" height="844" src="/?frame=`+mode+`"></iframe>`)
			return
		}
		proof(w)
	})
	// A reload at a workspace address, in the same frame: the sites node must
	// answer that address with the page, and the proof goes on in its place.
	mux.HandleFunc("GET /apps/", func(w http.ResponseWriter, r *http.Request) {
		ask := r.Clone(r.Context())
		ask.Header.Del("Accept-Encoding")
		answer := httptest.NewRecorder()
		proxy.ServeHTTP(answer, ask)
		if answer.Code != http.StatusOK || !bytes.Equal(answer.Body.Bytes(), webapp.Page()) {
			select {
			case done <- "address":
			default:
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		proof(w)
	})
	mux.HandleFunc("GET /proof.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Write(bundle.JS)
	})
	mux.HandleFunc("GET /proof.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		w.Write(bundle.CSS)
	})
	// What a proof wrote to its addresses and history entries, as written and
	// decoded, one report from each document it ran in.
	var written bytes.Buffer
	var reports atomic.Int32
	mux.HandleFunc("POST /written", func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		recorded.Lock()
		written.Write(data)
		written.WriteByte('\n')
		recorded.Unlock()
		reports.Add(1)
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /proof", func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(io.LimitReader(r.Body, 64))
		select {
		case done <- string(data):
		default:
		}
		w.WriteHeader(204)
	})
	var held, cancelled atomic.Bool
	mux.HandleFunc("POST /memql/query", func(w http.ResponseWriter, r *http.Request) {
		if fault := r.Header.Get("X-Test-Interrupt"); revoke != nil && fault != "" {
			r.Header.Del("X-Test-Interrupt")
			switch fault {
			case "read":
				lostRead.Store(true)
			case "response":
				// Complete the write upstream, then break the client connection
				// before any response bytes reach the browser.
				reply := httptest.NewRecorder()
				proxy.ServeHTTP(reply, r)
				lostSave.Store(reply.Code == http.StatusOK)
			}
			panic(http.ErrAbortHandler)
		}
		if mode == "slow" {
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
			if err != nil {
				w.WriteHeader(413)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(data))
			if bytes.Contains(data, []byte("interfaceLookPreview")) {
				if bytes.Contains(data, []byte("cancel")) {
					cancelled.Store(true)
				}
				if bytes.Contains(data, []byte("poll")) {
					held.Store(true)
					time.Sleep(time.Second)
				}
			}
		}
		proxy.ServeHTTP(w, r)
	})
	mux.Handle("GET /", proxy)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != r.Context().Value(http.LocalAddrContextKey).(net.Addr).String() || r.Method == "POST" && r.Header.Get("Origin") != "http://"+r.Host {
			w.WriteHeader(403)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	server.Start()
	defer server.Close()
	ctx, stop := context.WithTimeout(ctx, 75*time.Second)
	defer stop()
	page := server.URL + "/?" + mode
	cmd := exec.CommandContext(ctx, os.Getenv("BROWSER"), "--headless", "--no-first-run", "--disable-background-networking", "--disable-component-update", "--user-data-dir="+t.TempDir(), "--window-size=1360,960", page)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal("cannot start browser")
	}
	defer func() { stop(); _ = cmd.Wait() }()
	for {
		select {
		case ready := <-withdraw:
			if revoke != nil {
				revoke()
			}
			close(ready)
			continue
		case result := <-done:
			if result != "pass" {
				if !slices.Contains([]string{"Fleet", "Explore the app", "Compare layouts", "Check settings", "guide ready", "Use for this visit", "suggestion", "Restore original order", "restore", "task label", "private values", "measurement", "Usage measurement", "Turn on for this visit", "Turn off and erase", "counts", "appearance", "Preferences", "Account", "Switch", "actions", "saved", "Pipelines", "Repository", "List the linked platform repositories", "Email", "Protected workflows", "Manage the delivery connection", "Identity", "Profile", "View profile", "Branding", "Brand kit", "List active kits and the account default", "Review sample", "Pending change", "View brand kit", "Default", "home", "workflow", "Commerce", "Choose website", "inventory", "details", "Store statistics", "report", "Buyer breakdown", "reportbuyers", "Back to store statistics", "View product", "reportdetail", "Refresh", "problem", "Home", "Deployables", "layout", "first", "forward", "duplicates", "last", "reverse", "selected", "history", "search", "offline", "resume", "stale", "recovery", "keyboard", "discard", "permission", "after revoke", "save result", "retry", "event", "fourth", "scope", "page order", "load", "late", "open", "examples", "editor", "suggest", "pending", "fallback", "proposal", "selection", "save", "Campaigns", "Audience", "Create", "edit", "review", "record", "Review", "Confirm", "Edit", "Back", "Cancel", "List audiences", "Updated sample",
					"Pair a machine with a one-use code", "pair", "Get a code", "code", "Done", "workflows", "code kept", "Fleet settings", "View fleet settings", "settings",
					"Machine", "List machines visible", "test worker", "Changes with consequences", "Pause", "paused", "Resume", "resumed", "Revoke", "records", "revoked",
					"Journey", "List email journeys", "Welcome sequence", "Activate", "activated", "Count", "count",
					"address", "reload", "parent", "typed values"}, result) {
					result = "unknown"
				}
				t.Fatal("browser proof stopped at", result)
			}
		case <-ctx.Done():
			t.Fatal("browser proof timed out")
		}
		break
	}
	if requireInterruptions && (!lostRead.Load() || !lostSave.Load()) {
		t.Fatal("connection cuts not exercised")
	}
	// Only this proxy holds the session's token: no address or history entry
	// may hold it. The acceptance walk, the one that cuts connections, reports
	// what it wrote from both its documents, before and after its reload.
	recorded.Lock()
	entries := bytes.Clone(written.Bytes())
	recorded.Unlock()
	for _, form := range []string{token, url.PathEscape(token), url.QueryEscape(token)} {
		if token != "" && bytes.Contains(entries, []byte(form)) {
			t.Fatal("an address or history entry held the session's token")
		}
	}
	if requireInterruptions && (reports.Load() != 2 || !bytes.Contains(entries, []byte("/apps/"))) {
		t.Fatal("the walk reported the addresses and history entries of", reports.Load(), "documents, where it has 2")
	}
	if mode == "slow" && (!held.Load() || !cancelled.Load()) {
		t.Fatal("did not cancel delayed preview")
	}
	t.Logf("browser flow passed (%s)", mode)
	recorded.Lock()
	defer recorded.Unlock()
	return bytes.Clone(replies.Bytes())
}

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
	"sync/atomic"
	"syscall"
	"testing"
	"time"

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
			r.SetURL(apiURL)
			r.Out.Header.Del("Origin")
			r.Out.Header.Set("Authorization", "Bearer "+token)
		} else {
			r.SetURL(siteURL)
			r.Out.Host = "os.test"
			r.Out.Header.Set("X-Forwarded-Proto", "https")
		}
	}}
	done := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, `<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="/proof.css"><div id="app"></div><script type="module" src="/proof.js"></script>`)
	})
	mux.HandleFunc("GET /proof.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Write(bundle.JS)
	})
	mux.HandleFunc("GET /proof.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		w.Write(bundle.CSS)
	})
	mux.HandleFunc("POST /proof", func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(io.LimitReader(r.Body, 32))
		select {
		case done <- string(data):
		default:
		}
		w.WriteHeader(204)
	})
	var held, cancelled atomic.Bool
	mux.HandleFunc("POST /memql/query", func(w http.ResponseWriter, r *http.Request) {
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
	select {
	case result := <-done:
		if result != "pass" {
			if !slices.Contains([]string{"open", "examples", "editor", "suggest", "pending", "fallback", "proposal", "selection", "save", "Campaigns", "Audience", "Create", "edit", "review", "record", "Review", "Confirm", "Edit", "Back", "Cancel", "List audiences", "Updated sample"}, result) {
				result = "unknown"
			}
			t.Fatal("browser proof stopped at", result)
		}
	case <-ctx.Done():
		t.Fatal("browser proof timed out")
	}
	if mode == "slow" && (!held.Load() || !cancelled.Load()) {
		t.Fatal("did not cancel delayed preview")
	}
	t.Logf("browser flow passed (%s)", mode)
}

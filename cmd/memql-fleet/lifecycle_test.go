package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
)

// Exercise the same command parser, setup, supervisor, key store and
// cleanup as the standalone program. Neither peer is a real machine.
func TestForegroundLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	dir := filepath.Join(t.TempDir(), "device")
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			fmt.Fprintf(w, `{"models":[{"name":"local:4b","details":{"format":"gguf"},"digest":"%s","size":3000000000}]}`, strings.Repeat("a", 64))
		case "/api/ps":
			io.WriteString(w, `{"models":[]}`)
		case "/api/chat":
			io.WriteString(w, `{"model":"local:4b","message":{"content":"{\"ready\":\"yes\"}"},"done":true,"done_reason":"stop","eval_count":7}`+"\n")
		default:
			t.Error("unexpected runtime request")
			w.WriteHeader(404)
		}
	}))
	defer runtime.Close()
	key := "flm_" + strings.Repeat("b", 43)
	code := "ABCDEFG3"
	var pair, bye atomic.Int32
	work := make(chan struct{}, 4)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/fleet/v1/pair" && r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("missing key")
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/fleet/v1/pair":
			if !bytes.Contains(body, []byte(code)) {
				t.Error("missing invitation")
			}
			pair.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": strings.Repeat("a", 24), "key": key})
		case "/fleet/v1/work":
			work <- struct{}{}
			<-r.Context().Done()
		case "/fleet/v1/bye":
			bye.Add(1)
			io.WriteString(w, `{"ok":true}`)
		default:
			t.Error("unexpected instance request")
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	env := environment{
		runtime: runtime.URL, roots: server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
		inspect: func() (host.Info, error) {
			return host.Info{Chip: "Apple M2", System: "macOS 15", MemoryGB: 16, FreeBytes: 9 << 30, DiskBytes: 20 << 30}, nil
		},
		prompt: func(string) (string, error) { return code, nil },
	}
	for _, args := range [][]string{{"setup", "--dir", dir, "--file-key", "--models", "local:4b", server.URL}, {"run", "--dir", dir}} {
		active, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- env.command(active, args) }()
		select {
		case <-work:
		case e := <-done:
			stop()
			t.Fatal("worker stopped", e)
		case <-ctx.Done():
			stop()
			t.Fatal("worker timed out")
		}
		if err := env.command(ctx, []string{"status", "--dir", dir}); err != nil {
			stop()
			t.Fatal(err)
		}
		stop()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"settings.json", "state"} {
			b, e := local.Read(dir, name)
			if e != nil || bytes.Contains(b, []byte(key)) || bytes.Contains(b, []byte(code)) {
				t.Fatal("missing state or secret persisted")
			}
		}
	}
	if err := env.command(ctx, []string{"remove", "--dir", dir}); err != nil {
		t.Fatal(err)
	}
	if pair.Load() != 1 || bye.Load() != 3 {
		t.Fatal("wrong pairing or offline count")
	}
	if _, err := os.Stat(filepath.Join(dir, "key")); !os.IsNotExist(err) {
		t.Fatal("key retained")
	}
}

package main

import (
	"context"
	"encoding/json"
	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/local"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestControlLoopAndRemoval(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scratch")
	if err := local.PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fleet/v1/bye" {
			t.Error("unexpected request")
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	c, err := machine.New(server.URL, machine.DefaultRuntime, server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s := local.Config{Settings: machine.Settings{Instance: server.URL, ID: strings.Repeat("c", 24), Models: []machine.Model{{Name: "local:4b"}}}, FileKey: true}
	b, _ := json.Marshal(s)
	if local.Write(dir, "settings.json", b, false) != nil || storage(s, dir).Put(s.Account(), "flm_"+strings.Repeat("m", 43)) != nil {
		t.Fatal("store")
	}
	if local.Write(dir, "unrelated", []byte("retain"), false) != nil {
		t.Fatal("fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	states := make(chan string, 8)
	done := make(chan error, 1)
	go func() {
		lock, e := local.TryLock(dir)
		if e != nil {
			done <- e
			return
		}
		e = local.Supervise(ctx, dir, func(ctx context.Context) error { states <- "started"; <-ctx.Done(); states <- "stopped"; return nil })
		lock.Close()
		done <- e
	}()
	wait := func(want string) {
		t.Helper()
		select {
		case got := <-states:
			if got != want {
				t.Fatal("bad state")
			}
		case <-ctx.Done():
			t.Fatal("timeout")
		}
	}
	wait("started")
	for _, cmd := range []string{"pause", "resume"} {
		if err := command(ctx, []string{cmd, "--dir", dir}); err != nil {
			t.Fatal(err)
		}
		if cmd == "pause" {
			wait("stopped")
		} else {
			wait("started")
		}
	}
	if err := remove(ctx, local.Pairing{Dir: dir, Config: s, Client: c, Keys: storage(s, dir)}); err != nil {
		t.Fatal(err)
	}
	wait("stopped")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"key", "settings.json", "state", "paused", "removing"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatal("state left after removal")
		}
	}
	if _, err := local.Read(dir, "unrelated"); err != nil {
		t.Fatal("unrelated file removed")
	}
}

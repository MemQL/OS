package main

import (
	"context"
	"encoding/json"
	"github.com/MemQL/OS/fleet/machine"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStateDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fleet")
	if err := privateDir(dir); err != nil {
		t.Fatal(err)
	}
	lock, err := tryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := tryLock(dir); err == nil {
		t.Fatal("second client")
	}
	vault := fileVault{dir}
	value := strings.Repeat("x", 47)
	if err := vault.Put("id", value); err != nil {
		t.Fatal(err)
	}
	if v, err := vault.Get("id"); err != nil || v != value {
		t.Fatal("read")
	}
	if err := vault.Put("id", "other"); err == nil {
		t.Fatal("overwrote device")
	}
	if err := os.Chmod(filepath.Join(dir, "key"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Get("id"); err == nil {
		t.Fatal("read exposed key")
	}
	if err := vault.Delete("id"); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Get("id"); err == nil {
		t.Fatal("retained key")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if privateDir(dir) == nil {
		t.Fatal("accepted public directory")
	}
}
func TestScopedVaultAndState(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	v := fileVault{dir}
	if err := v.Put("origin-a", "sentinel"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get("origin-b"); err == nil {
		t.Fatal("changed origin")
	}
	if v.Delete("origin-b") == nil {
		t.Fatal("removed other pairing")
	}
	if err := pause(dir); err != nil || !paused(dir) {
		t.Fatal("pause should persist")
	}
	if err := resume(dir); err != nil || paused(dir) {
		t.Fatal("resume")
	}
	if err := v.Delete("origin-a"); err != nil {
		t.Fatal(err)
	}
}

func TestControlLoopAndRemoval(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scratch")
	if err := privateDir(dir); err != nil {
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
	s := config{Settings: machine.Settings{Instance: server.URL, ID: strings.Repeat("c", 24), Models: []machine.Model{{Name: "local:4b"}}}, FileKey: true}
	b, _ := json.Marshal(s)
	if write(dir, "settings.json", b, false) != nil || storage(s, dir).Put(s.account(), "flm_"+strings.Repeat("m", 43)) != nil {
		t.Fatal("store")
	}
	if write(dir, "unrelated", []byte("retain"), false) != nil {
		t.Fatal("fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	states := make(chan string, 8)
	done := make(chan error, 1)
	go func() {
		lock, e := tryLock(dir)
		if e != nil {
			done <- e
			return
		}
		e = supervise(ctx, dir, func(ctx context.Context) error { states <- "started"; <-ctx.Done(); states <- "stopped"; return nil })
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
	if err := remove(ctx, dir, s, c); err != nil {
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
	if _, err := read(dir, "unrelated"); err != nil {
		t.Fatal("unrelated file removed")
	}
}

func TestRejectReplacedStorage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fleet")
	if err := privateDir(dir); err != nil {
		t.Fatal(err)
	}
	v := fileVault{dir}
	if err := v.Put("id", "private"); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "key")
	copy := filepath.Join(dir, "extra")
	if err := os.Link(key, copy); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get("id"); err == nil {
		t.Fatal("read hard-linked key")
	}
	if err := v.Delete("id"); err == nil {
		t.Fatal("partial cleanup")
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(copy, key); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get("id"); err == nil {
		t.Fatal("followed link")
	}
}

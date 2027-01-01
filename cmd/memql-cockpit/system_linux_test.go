package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// What opens the page may become the browser itself. Then nobody waits for it, and it
// stays when the window closes.
func TestAPageThatOpens(t *testing.T) {
	was := patience
	patience = 300 * time.Millisecond
	t.Cleanup(func() { patience = was })
	tools := t.TempDir()
	path := tools + ":" + os.Getenv("PATH")
	t.Setenv("DISPLAY", ":0")
	for what, c := range map[string]struct {
		does string
		ok   bool
	}{
		"it opens":           {"exit 0", true},
		"it cannot":          {"exit 3", false},
		"it is the browser":  {`echo $$ > "$TOLD"; exec sleep 60`, true},
		"it takes a moment":  {"sleep 0.1; exit 3", false},
		"nobody has made it": {"", false},
	} {
		told := filepath.Join(t.TempDir(), "told")
		t.Setenv("TOLD", told)
		t.Setenv("PATH", path)
		tool := filepath.Join(tools, "xdg-open")
		if c.does == "" {
			t.Setenv("PATH", t.TempDir())
		} else if err := os.WriteFile(tool, []byte("#!/bin/sh\n"+c.does+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		begin := time.Now()
		if err := openPage("https://identity.example.test"); (err == nil) != c.ok || time.Since(begin) > 5*time.Second {
			t.Errorf("%s: %v after %s", what, err, time.Since(begin))
		}
		b, err := os.ReadFile(told)
		if err != nil {
			continue
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if group, err := syscall.Getpgid(pid); err != nil || group != pid {
			t.Error("Control-C would end it too:", pid, group, err)
		}
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	t.Setenv("PATH", path)
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	if openPage("https://identity.example.test") == nil {
		t.Error("there is no screen to open it on")
	}
}

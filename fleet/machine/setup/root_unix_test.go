//go:build unix

package setup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// onASystem runs the administrator's part with other programs than the system's: Docker's
// installer, which sh is there, and what it asks after that. It ends before it changes
// anything.
func onASystem(t *testing.T, installer, docker string, env ...string) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("this would change the machine")
	}
	tools := t.TempDir()
	for name, does := range map[string]string{"sh": installer, "docker": docker, "systemctl": `echo "$*" >>"$DID"`,
		"apt-get": "exit 0", "dnf": "exit 0", "rm": "exit 0", "grep": "exit 1", "touch": "exit 1"} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\n"+does+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", forRoot, "memql-cockpit", "jo", "docker", "get-docker.sh", filepath.Join(tools, "note"))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // no other program of the test may be stopped
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Env = append(env, "PATH="+tools+":/usr/bin:/bin", "NOTE="+filepath.Join(tools, "note"))
	if said, err := cmd.CombinedOutput(); err == nil || err.Error() != "exit status 70" {
		t.Errorf("%v %s", err, said)
	}
}

// Before Docker's installer runs, there is a note that says so. What it starts for the
// whole system is switched off, unless that holds something: then it is somebody's.
func TestTheSystemsOwnDocker(t *testing.T) {
	for holds, off := range map[string]bool{"nothing": true, "ps": false, "images": false, "volume": false} {
		did := filepath.Join(t.TempDir(), "did")
		onASystem(t, `[ ! -e "$NOTE" ] || echo noted >>"$DID"`, `[ "$1" != "$HOLDS" ] || echo 0123456789ab`, "DID="+did, "HOLDS="+holds)
		want := "noted\n"
		if off {
			want += "disable --now docker.service docker.socket\n"
		}
		if got, _ := os.ReadFile(did); string(got) != want {
			t.Errorf("one with %s: %q, want %q", holds, got, want)
		}
	}
}

// The sudo of Ubuntu 26.04 stops an installer that uses the terminal, and wakes only the
// script that has started it.
func TestAnInstallerThatUsesTheTerminal(t *testing.T) {
	did := filepath.Join(t.TempDir(), "did")
	onASystem(t, `kill -TTOU $$ && kill -TTIN $$ && echo went on >>"$DID"`, "exit 0", "DID="+did)
	if got, _ := os.ReadFile(did); !strings.HasPrefix(string(got), "went on\n") {
		t.Errorf("it was stopped: %q", got)
	}
}

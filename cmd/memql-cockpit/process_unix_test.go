//go:build unix

package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/local"
)

// runs is whether a program that a test started is still there, and end ends it.
func runs(pid int) bool { return syscall.Kill(pid, 0) == nil }

func end(pid int, now bool) {
	signal := syscall.SIGTERM
	if now {
		signal = syscall.SIGKILL
	}
	_ = syscall.Kill(pid, signal)
}

// logout ends it as a logout does.
func logout(pid int) { end(pid, false) }

// Whoever closes the window while it waits has stopped it, as with Control-C.
func TestAWindowThatIsClosed(t *testing.T) {
	m := aMac(t)
	m.approve = func(int) string { return `{"state":"waiting"}` }
	cmd := exec.Command(os.Args[0], "connect", m.URL)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it waits", func() bool { return m.count(func(i *instance) int { return i.claims }) > 0 })
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if left := m.left(); !cmd.ProcessState.Exited() || !slices.Equal(left, []string{folder, folder + "/instances", folder + "/lock"}) {
		t.Errorf("%v left %q", cmd.ProcessState, left)
	}
}

// Control-C while a connection is taken away reaches every program of the window. What has
// begun is finished, and by the program that may use the key: half of it would be a
// connection that is paused, and never starts.
func TestControlCWhileItDisconnects(t *testing.T) {
	m := aMac(t)
	for what, disconnects := range map[string]func(out *bytes.Buffer) (controlC func(), end func() error){
		"every program of the window": func(out *bytes.Buffer) (func(), func() error) {
			cmd := exec.Command(os.Args[0], "disconnect", m.URL)
			cmd.Stdout, cmd.Stderr, cmd.SysProcAttr = out, out, &syscall.SysProcAttr{Setpgid: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			return func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGINT) }, cmd.Wait
		},
		"the one that was typed": func(out *bytes.Buffer) (func(), func() error) {
			with := standIn(m.home, out)
			with.keys = func(string) local.Vault { return noKeys{} }
			ctx, cancel := context.WithCancel(t.Context())
			ended := make(chan error, 1)
			go func() { ended <- with.command(ctx, []string{"disconnect", m.URL}) }()
			return cancel, func() error { return <-ended }
		},
	} {
		m.must("connect", m.URL)
		m.turnedOff()
		works, err := local.TryLock(m.dir()) // its program takes its time to end
		if err != nil {
			t.Fatal(err)
		}
		var said bytes.Buffer
		controlC, end := disconnects(&said)
		eventually(t, "it waits for that", func() bool { _, err := os.Lstat(filepath.Join(m.dir(), "removing")); return err == nil })
		controlC()
		time.Sleep(300 * time.Millisecond)
		works.Close()
		if err := end(); err != nil || !strings.Contains(said.String(), "Disconnected from "+m.URL) {
			t.Errorf("%s: %v\n%s", what, err, &said)
		}
		if _, err := os.Lstat(m.dir()); !os.IsNotExist(err) {
			t.Errorf("%s: it left %q", what, m.left())
		}
	}
	m.must("remove")
}

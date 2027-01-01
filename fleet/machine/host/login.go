package host

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
)

// Names are what one program goes by on a machine: how its login jobs' names
// begin, and the service its keys are stored under. Programs with names of their
// own never find or remove each other's.
type Names struct{ Job, Keys string }

var (
	Fleet   = Names{Job: "io.memql.fleet", Keys: "io.memql.fleet"}
	Cockpit = Names{Job: "io.memql.machine", Keys: "io.memql.machine"}
)

var (
	ErrLogin    = errors.New("cannot manage the Fleet login job")
	ErrConflict = errors.New("existing login job differs from this Fleet configuration")
)

// login is what starts a program when the person logs in: launchd on a Mac,
// systemd on Linux, and the person's own list of programs on Windows.
type login interface {
	install(executable, dir string) error
	uninstall(dir string) error
}

// Install has the program started for this folder whenever the person logs in,
// and now.
func (n Names) Install(executable, dir string) error {
	l, err := platformLogin(n.Job)
	if err != nil {
		return err
	}
	return l.install(executable, dir)
}

// Uninstall takes it back, and stops what it started. On Windows the program
// stops by itself once its folder says so (package local).
func (n Names) Uninstall(dir string) error {
	l, err := platformLogin(n.Job)
	if err != nil {
		return err
	}
	return l.uninstall(dir)
}

// Stay is what an administrator would have to run, so that this person's programs go
// on once they have logged out, where the system lets nobody else say so. It is ""
// where they do, or where nobody can.
func (n Names) Stay() string { return platformStay() }

// mark tells the jobs of two folders apart.
func mark(dir string) string {
	digest := sha256.Sum256([]byte(filepath.Clean(dir)))
	return fmt.Sprintf("%x", digest[:12])
}

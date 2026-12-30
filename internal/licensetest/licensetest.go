// Package licensetest gives a test a license of its own: what this instance has besides its core
// apps, for as long as the test runs.
package licensetest

import (
	"slices"
	"sync"
	"testing"

	"github.com/MemQL/Engine/component/auth"
)

// License is what the instance goes by.
type License struct {
	mu        sync.Mutex
	bundles   []string
	had       []string // everything that it ever named
	undecided bool
}

// Names installs a license that names these bundles.
func Names(t testing.TB, bundles ...string) *License {
	t.Helper()
	l := &License{bundles: bundles, had: bundles}
	t.Cleanup(auth.SetInstanceLicense(l, false))
	return l
}

// Change has it name these bundles from now on.
func (l *License) Change(bundles ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.bundles, l.had, l.undecided = bundles, slices.Concat(l.had, bundles), false
}

// Undecided is an instance whose first license had no time to come yet.
func (l *License) Undecided() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.bundles, l.undecided = nil, true
}

func (l *License) Names(bundle string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.bundles, bundle)
}

// NamedBefore is asked whether the instance has had an app (auth.AppEnded).
func (l *License) NamedBefore(bundle string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.had, bundle)
}

func (l *License) Settled() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.undecided
}

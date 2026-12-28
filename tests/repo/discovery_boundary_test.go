package repo

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The discovery reads tell any interface what each person may do. So nothing
// under discovery/ is built from a package of the current interface, directly
// or through another package.
const readsImport = "github.com/MemQL/OS/discovery/reads"

// TestDiscoveryIndependentOfInterface asks the Go tool for everything the
// packages under discovery/ are built from.
func TestDiscoveryIndependentOfInterface(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "./discovery/...")
	cmd.Dir = "../.."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("what discovery/ is built from: %v: %s", err, out)
	}
	built := strings.Fields(string(out))
	if !slices.Contains(built, readsImport) {
		t.Fatalf("%s is not built from discovery/: the rule has nothing to keep", readsImport)
	}
	for _, path := range interfacePackages(built) {
		t.Errorf("discovery/ is built from %s", path)
	}
}

// TestTheInterfaceBringsTheReads: the rights to use the apps are given and
// declared with the discovery reads, so that a program without an interface has
// them. The interface's store asks for them too, so it is built from the reads.
func TestTheInterfaceBringsTheReads(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "./interface/store")
	cmd.Dir = "../.."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("what interface/store is built from: %v: %s", err, out)
	}
	if !slices.Contains(strings.Fields(string(out)), readsImport) {
		t.Errorf("interface/store is not built from %s", readsImport)
	}
}

// TestTheDiscoveryRuleCatchesWhatItIsFor runs the check on lists of packages
// that keep the rule and on lists that break it.
func TestTheDiscoveryRuleCatchesWhatItIsFor(t *testing.T) {
	for _, tc := range []struct {
		name  string
		built []string
		want  []string
	}{
		{"discovery and the engine", []string{"github.com/MemQL/OS/discovery", readsImport, "github.com/MemQL/Engine/component/memql"}, nil},
		{"the interface's root", []string{readsImport, "github.com/MemQL/OS/interface"}, []string{"github.com/MemQL/OS/interface"}},
		{"a package of the interface", []string{readsImport, "github.com/MemQL/OS/interface/store"}, []string{"github.com/MemQL/OS/interface/store"}},
		{"a folder whose name only begins the same", []string{readsImport, "github.com/MemQL/OS/interfaces"}, nil},
		{"a package of that name elsewhere", []string{readsImport, "github.com/MemQL/Engine/interface/store"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := interfacePackages(tc.built); !slices.Equal(got, tc.want) {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
		})
	}
}

// interfacePackages returns the packages of the current interface among
// paths, in their order.
func interfacePackages(paths []string) []string {
	const root = "github.com/MemQL/OS/interface"
	var found []string
	for _, path := range paths {
		if path == root || strings.HasPrefix(path, root+"/") {
			found = append(found, path)
		}
	}
	return found
}

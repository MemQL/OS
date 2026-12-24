package repo

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The door for assistants is mounted by the node program and used by nothing
// else. It reaches an app's data by calls, as any caller does, so it is built
// from no app but Work; and of the interface it takes only how a result is
// answered.
const doorImport = thisRepository + "/assistantdoor"

// recordImport is Work, which the door may be built from, for its recorder
// (work.From) and the types that takes. The record of what an assistant did is
// made at the door, before anything runs, and no call can make it: only Work's
// own Go writes one. No other app gives a reason like it.
const recordImport = thisRepository + "/work"

// builtFrom asks the Go tool for everything the packages are built from.
func builtFrom(t *testing.T, patterns ...string) []string {
	t.Helper()
	cmd := exec.Command("go", append([]string{"list", "-deps"}, patterns...)...)
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		var said []byte
		if exit, ok := err.(*exec.ExitError); ok {
			said = exit.Stderr
		}
		t.Fatalf("what %v are built from: %v: %s", patterns, err, said)
	}
	return strings.Fields(string(out))
}

func TestNothingDependsOnTheAssistantDoor(t *testing.T) {
	built := builtFrom(t, append(appPatterns(), "./discovery/...")...)
	if !slices.Contains(built, thisRepository+"/fleet") {
		t.Fatal("the apps were not listed: the rule has nothing to keep")
	}
	for _, path := range built {
		if path == doorImport || strings.HasPrefix(path, doorImport+"/") {
			t.Errorf("an app or discovery/ is built from %s", path)
		}
	}
}

func TestTheAssistantDoorDependsOnNoAppButWork(t *testing.T) {
	built := builtFrom(t, "./assistantdoor/...")
	answering := builtFrom(t, "./interface/response")
	for _, needed := range []string{doorImport, recordImport, thisRepository + "/interface/response"} {
		if !slices.Contains(built, needed) {
			t.Fatalf("%s is not built from assistantdoor/: the rule has nothing to keep", needed)
		}
	}
	for _, path := range notForTheDoor(built, answering) {
		t.Errorf("assistantdoor/ is built from %s", path)
	}
}

func TestTheAssistantDoorRuleCatchesWhatItIsFor(t *testing.T) {
	answering := []string{thisRepository + "/interface/access", thisRepository + "/interface/response"}
	built := append([]string{
		doorImport,
		thisRepository + "/discovery",
		thisRepository + "/internal/publicerror",
		thisRepository + "/fleet",
		thisRepository + "/deployables/sites",
		thisRepository + "/work",
		thisRepository + "/work/reports",
		thisRepository + "/interface",
		thisRepository + "/interface/store",
		"github.com/MemQL/Engine/app",
	}, answering...)
	want := []string{
		thisRepository + "/fleet",
		thisRepository + "/deployables/sites",
		thisRepository + "/work/reports",
		thisRepository + "/interface",
		thisRepository + "/interface/store",
	}
	if got := notForTheDoor(built, answering); !slices.Equal(got, want) {
		t.Fatalf("want %q, got %q", want, got)
	}
	// A second app let through is one too many.
	for _, folder := range appFolders {
		let := len(notForTheDoor([]string{thisRepository + "/" + folder}, nil)) == 0
		if let != (folder == "work") {
			t.Errorf("%s: let through %v", folder, let)
		}
	}
}

// notForTheDoor returns, in their order, the packages among built that are an
// app's other than recordImport, or the interface's and not among answering.
func notForTheDoor(built, answering []string) []string {
	var found []string
	for _, path := range built {
		folder, ours := strings.CutPrefix(path, thisRepository+"/")
		if !ours || path == recordImport {
			continue
		}
		top, _, _ := strings.Cut(folder, "/")
		if slices.Contains(appFolders, top) || top == "interface" && !slices.Contains(answering, path) {
			found = append(found, path)
		}
	}
	return found
}

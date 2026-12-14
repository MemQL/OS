package screen_test

import (
	"bytes"
	"encoding/json"
	"regexp"
	"testing"

	"github.com/MemQL/OS/interface/screen"
)

// pinnedA is A's id. It changes only if the arrangement format or the shape
// hash of add-passkey changes, and then every saved id changes with it.
const pinnedA = "586f7c2fb7cdc407e806e201054e279476fd55def0c3ee2ab0a03893b9b1648b"

func TestIDIsStableAndDistinct(t *testing.T) {
	a := baseA(t)
	id := a.ID()
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(id) {
		t.Fatalf("ID = %q, want 64 lower-case hex characters", id)
	}
	if id != pinnedA {
		t.Fatalf("ID = %s, want the pinned %s", id, pinnedA)
	}
	denser := with(a, func(a *screen.Arrangement) { a.Options.Density = "compact" })
	if denser.ID() == id {
		t.Fatal("changing density kept the id")
	}
	first, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(with(a, func(*screen.Arrangement) {}))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("two marshals differ:\n%s\n%s", first, second)
	}
}

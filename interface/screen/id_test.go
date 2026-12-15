package screen_test

import (
	"bytes"
	"encoding/json"
	"regexp"
	"testing"

	"github.com/MemQL/OS/interface/screen"
)

// pinnedA is A's id. It changes only if the arrangement format, its set of
// options or the shape hash of add-passkey changes, and then every saved id
// changes with it. It changed last, on purpose, when the six pieces' options
// joined the set.
const pinnedA = "cbecdce5b4d3624cdf4624ced28a5cb89fd33b6a7c455083f7adb6cb5f1f69ad"

func TestIDIsStableAndDistinct(t *testing.T) {
	a := baseA(t)
	id := a.ID()
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(id) {
		t.Fatalf("ID = %q, want 64 lower-case hex characters", id)
	}
	if id != pinnedA {
		t.Fatalf("ID = %s, want the pinned %s", id, pinnedA)
	}
	wider := with(a, func(a *screen.Arrangement) { a.Options.Width = "wide" })
	if wider.ID() == id {
		t.Fatal("changing width kept the id")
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

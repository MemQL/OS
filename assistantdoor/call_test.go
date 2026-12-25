package assistantdoor

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MemQL/OS/discovery"
)

func TestTheListIsTheDoorsReadsAndWhatIsMarked(t *testing.T) {
	touched := discovery.Offered{Action: &discovery.OfferedAction{Touch: "demoShareSays"}}
	got := operations([]discovery.Mark{{Operation: "demoThings"}, {Operation: "demoRename"}, {Operation: "demoThings"}, {Operation: "demoShare", Offered: touched}})
	if want := []string{"appForMe", "demoRename", "demoShare", "demoShareSays", "demoThings", "myApps"}; !slices.Equal(got, want) {
		t.Errorf("the list is %q, want %q", got, want)
	}
}

// The Engine looks at each name while the node starts. One it would not run for
// an assistant keeps the node from starting, whoever put it on the list, and
// the error says which it is.
func TestAnOperationTheEngineWouldNotRunStopsTheNode(t *testing.T) {
	registerThings()
	for _, operation := range []string{"thingList", "myApps"} {
		w := &fakeWiring{path: "/mcp", on: true, refused: operation}
		if err := mount(w); err == nil || !strings.Contains(err.Error(), strconv.Quote(operation)) || len(w.routes) != 0 {
			t.Errorf("%s: error %v, routes %v", operation, err, w.routes)
		}
	}
}

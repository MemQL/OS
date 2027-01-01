package machine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
)

// Two of the models that a machine gets by itself, and two that a person has besides.
const small, large, theirs, huge = "qwen3.5:4b-q4_K_M", "qwen3.5:9b-q4_K_M", "theirs:4b", "huge:70b"

var weighs = map[string]uint64{small: 3_500_000_000, large: 6_500_000_000, theirs: 3_500_000_000, huge: 40_000_000_000}

// takes is the memory of a model that is loaded. A real runtime says less of it.
func takes(name string) uint64 { return weighs[name] + 1_000_000_000 }

// memory is a Mac with a runtime that has two models, of which only one fits at a
// time. free is what other programs leave, and holds what the runtime has loaded.
type memory struct {
	mu      sync.Mutex
	has     []string // the models that are installed
	free    uint64
	holds   map[string]bool
	did     []string // what it was asked to do
	slow    int      // how often it still lists a model that it was told to let go of
	late    int      // how often the memory of that is not free yet
	leaves  uint64   // that memory
	refuses bool     // it lets go of none
	mute    []string // models that are for something else than an answer
	battery bool
	loads   time.Duration // how long it is silent while it loads a model
	thinks  time.Duration // and before any other answer
}

func (m *memory) inspect() (host.Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, err := goodHost()
	h.FreeBytes, h.OnBattery = m.free, m.battery
	for name := range m.holds {
		h.FreeBytes -= min(h.FreeBytes, takes(name))
	}
	if m.late > 0 {
		m.late--
		h.FreeBytes -= min(h.FreeBytes, m.leaves)
	}
	return h, err
}

func (m *memory) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := func(names []string, quarters uint64) {
		var models []string
		for _, name := range names {
			models = append(models, fmt.Sprintf(`{"name":"%s","digest":"%s","size":%d,"details":{"format":"gguf"}}`, name, digestOf(name), weighs[name]/4*quarters))
		}
		fmt.Fprintf(w, `{"models":[%s]}`, strings.Join(models, ","))
	}
	var asks struct {
		Model string
		Keep  *int `json:"keep_alive"`
	}
	_ = json.NewDecoder(r.Body).Decode(&asks)
	switch r.URL.Path {
	case "/api/tags":
		list(m.has, 4)
	case "/api/ps":
		var held []string
		for name, stays := range m.holds {
			if !stays && m.slow == 0 {
				delete(m.holds, name)
				continue
			}
			held = append(held, name)
		}
		m.slow = max(0, m.slow-1)
		list(held, 3)
	case "/api/chat":
		if slices.Contains(m.mute, asks.Model) {
			m.did = append(m.did, "fails with "+asks.Model)
			http.Error(w, `{"error":"it does not support chat"}`, 400)
			return
		}
		if m.holds[asks.Model] {
			time.Sleep(m.thinks)
		} else {
			time.Sleep(m.loads)
		}
		m.did, m.holds[asks.Model] = append(m.did, "runs "+asks.Model), true
		fmt.Fprintf(w, `{"model":"%s","message":{"content":"{\"ready\":\"yes\"}"},"done":true,"done_reason":"stop","eval_count":7,"prompt_eval_count":11}`+"\n", asks.Model)
	case "/api/generate":
		if m.refuses || asks.Keep == nil || *asks.Keep != 0 {
			w.WriteHeader(500)
			return
		}
		m.did, m.holds[asks.Model], m.slow = append(m.did, "lets go of "+asks.Model), false, 1
		m.late, m.leaves = 2, takes(asks.Model)
		fmt.Fprintf(w, `{"model":"%s","done":true,"done_reason":"unload"}`, asks.Model)
	default:
		w.WriteHeader(404)
	}
}

// change is what happens on the Mac meanwhile.
func (m *memory) change(what func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	what()
}

// work is what the machine did since the last time.
func (m *memory) work() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	did := strings.Join(m.did, ", ")
	m.did = nil
	return did
}

func aSmallMac(t *testing.T) (*memory, *able, *Settings, func() string) {
	t.Helper()
	m := &memory{free: 10_000_000_000, holds: map[string]bool{}, has: []string{small, large}}
	runtime := httptest.NewServer(m)
	t.Cleanup(runtime.Close)
	a := anAbleMachine(t, ready(contract.Mac), host.Info{})
	a.c.runtime, a.c.inspect, a.c.At = runtime.URL, m.inspect, nil
	s := &Settings{Instance: a.c.origin, ID: "abcdefghijklmnopqrstuvwx", AnyModel: true}
	return m, a, s, func() string {
		t.Helper()
		said := ""
		if err := a.c.once(t.Context(), s, testKey, func(state string) {
			if state != "working" {
				said = state
			}
		}); err != nil {
			t.Fatal(err)
		}
		return said
	}
}

// offered are the models that the machine last said it can run.
func (a *able) offered() (names []string) {
	offers, _ := a.told[len(a.told)-1]["models"].([]any)
	for _, o := range offers {
		names = append(names, o.(map[string]any)["name"].(string))
	}
	return names
}

// A runtime keeps a model for some minutes after its last work. One that is there
// for this program's work makes room for the next.
func TestAModelMakesRoomForAnother(t *testing.T) {
	m, a, _, once := aSmallMac(t)
	for round, want := range []struct {
		gives, did string
		offers     []string
	}{
		{"", "runs " + small, []string{small}},
		{"", "lets go of " + small + ", runs " + large, []string{small, large}},
		{"", "", []string{small, large}},
		{small, "lets go of " + large + ", runs " + small, []string{small, large}},
		{small, "runs " + small, []string{small, large}},
		{large, "lets go of " + small + ", runs " + large, []string{small, large}},
	} {
		a.gives = want.gives
		if said := once(); said != Offering {
			t.Errorf("round %d: %q", round, said)
		}
		if did := m.work(); did != want.did || !slices.Equal(a.offers, want.offers) {
			t.Errorf("round %d: it %q with %q", round, did, a.offers)
		}
	}
}

// What another program had the runtime load stays, also when this one used it.
func TestAModelOfAnotherProgramStays(t *testing.T) {
	m, a, _, once := aSmallMac(t)
	m.holds[small] = true
	once()
	for range 2 {
		if said := once(); said != Tight || !slices.Equal(a.offered(), []string{small}) {
			t.Error(said, a.offered())
		}
	}
	if did := m.work(); did != "runs "+small {
		t.Error("it", did)
	}
	// Once that is over, there is room, and the next load is this program's own.
	m.change(func() { clear(m.holds) })
	once()
	m.work()
	m.change(func() { m.free = 6_000_000_000 })
	a.gives = small
	if once(); m.work() != "lets go of "+large+", runs "+small {
		t.Error("it did not make room")
	}
}

// Other programs come first: when they need the memory, or the Mac is on battery,
// it holds no model. Nor does it after the program has ended.
func TestItHoldsNoModelThatIsInTheWay(t *testing.T) {
	const gone = "lets go of " + small
	for what, c := range map[string]struct {
		meanwhile func(*memory)
		said, did string
	}{
		"others need it":        {func(m *memory) { m.free = 5_000_000_000 }, ErrMemory.Error(), gone},
		"on battery":            {func(m *memory) { m.battery = true }, errPower.Error(), gone},
		"there is enough of it": {func(m *memory) { m.free = 6_000_000_000 }, Tight, ""},
	} {
		m, _, _, once := aSmallMac(t)
		m.free = 8_000_000_000
		once()
		m.work()
		m.change(func() { c.meanwhile(m) })
		if said := once(); said != c.said {
			t.Errorf("%s: %q", what, said)
		}
		if did := m.work(); did != c.did {
			t.Errorf("%s: it %q", what, did)
		}
	}

	m, a, s, _ := aSmallMac(t)
	ctx, stop := context.WithCancel(t.Context())
	at := a.c.runtime
	a.c.At = func() string {
		if ctx.Err() != nil {
			return "" // what gets the machine ready ends as soon as the program does
		}
		return at
	}
	ended := make(chan error, 1)
	go func() { ended <- a.c.Run(ctx, *s, testKey, nil) }()
	for until := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		m.mu.Lock()
		both := slices.Contains(m.did, "runs "+large)
		m.mu.Unlock()
		if both || time.Now().After(until) {
			break
		}
	}
	stop()
	if err := <-ended; err != nil || !strings.HasSuffix(m.work(), "runs "+large+", lets go of "+large) {
		t.Error("it ended and left a model in the memory", err)
	}
}

// A runtime that lets go of nothing leaves no room. No work is begun, and none is
// offered any more that needs it.
func TestAModelThatFindsNoRoom(t *testing.T) {
	m, a, s, once := aSmallMac(t)
	once()
	once()
	m.work()
	m.change(func() { m.refuses = true })
	a.gives = small
	if err := a.c.once(t.Context(), s, testKey, nil); err != ErrMemory {
		t.Error(err)
	}
	a.gives = ""
	if said := once(); said != Tight || !slices.Equal(a.offers, []string{large}) {
		t.Error(said, a.offers)
	}
	if did := m.work(); did != "" {
		t.Error("it", did)
	}
}

// Models that are for something else fail the test. That is no trouble as long as
// another one may pass.
func TestAModelForSomethingElse(t *testing.T) {
	m, a, _, once := aSmallMac(t)
	m.mute = []string{small}
	reports := 0
	a.c.Report = func(string, error) string { reports++; return aReference }
	once()
	if got := a.models(t); got["state"] != contract.Getting || reports != 0 {
		t.Error("after the first:", got, reports)
	}
	if said := once(); said != Offering || !slices.Equal(a.offers, []string{large}) || reports != 0 {
		t.Error("after the second:", said, a.offers, reports)
	}

	m, a, _, once = aSmallMac(t)
	m.mute = []string{small, large}
	a.c.Report = func(string, error) string { reports++; return aReference }
	once()
	for range 3 {
		if said := once(); said != Failing+aReference || a.models(t)["state"] != contract.Trouble || reports != 1 {
			t.Error("once none is left:", said, a.models(t), reports)
		}
	}
}

// A model can fail because its runtime ended in the middle of the test, so it is
// tested again: soon at first, and then less and less often.
func TestAModelThatFailedIsTestedAgain(t *testing.T) {
	m, a, _, once := aSmallMac(t)
	m.mute = []string{small, large}
	reports := 0
	a.c.Report = func(string, error) string { reports++; return aReference }
	later := func(by time.Duration) {
		for digest, f := range a.c.failed {
			f.next = f.next.Add(-by)
			a.c.failed[digest] = f
		}
	}
	const both = "fails with " + small + ", fails with " + large
	if once(); a.models(t)["state"] != contract.Getting {
		t.Error("the second is still to be tested", a.models(t))
	}
	for _, c := range []struct {
		after time.Duration
		did   string
	}{{0, both}, {4 * time.Minute, ""}, {time.Minute, both}, {50 * time.Minute, ""}, {10 * time.Minute, both}, {11 * time.Hour, ""}, {time.Hour, both}, {23 * time.Hour, ""}, {time.Hour, both}, {23 * time.Hour, ""}} {
		later(c.after)
		for range 3 {
			if said := once(); said != Failing+aReference || a.models(t)["state"] != contract.Trouble || reports != 1 {
				t.Error("after another", c.after, "it says", said, a.models(t), reports)
			}
		}
		if did := m.work(); did != c.did {
			t.Errorf("after another %s it %q", c.after, did)
		}
	}
	m.change(func() { m.mute = nil })
	later(time.Hour)
	if said := once(); said != Offering || m.work() != "runs "+small || a.models(t)["state"] != contract.Ready || a.c.reference != "" {
		t.Error("it answers again:", said, a.models(t))
	}

	// Whoever runs the command again waits for none of that.
	m, a, _, once = aSmallMac(t)
	m.mute = []string{small, large}
	once()
	once()
	m.change(func() { m.mute = nil })
	m.work()
	a.c.Again()
	if said := once(); said != Offering || m.work() != "runs "+small {
		t.Error("run again:", said)
	}
}

// Whoever keeps none of our models, and has nothing else that answers, wants none.
// That is no trouble, and nothing is on its way.
func TestNoModelThatIsForThis(t *testing.T) {
	for what, c := range map[string]struct {
		has, mute []string
		free      uint64
		state     string
	}{
		"none at all":                  {nil, nil, 10_000_000_000, contract.Declined},
		"one for something else":       {[]string{theirs}, []string{theirs}, 10_000_000_000, contract.Declined},
		"one that is too large":        {[]string{huge}, nil, 10_000_000_000, contract.Declined},
		"one that waits for memory":    {[]string{theirs}, nil, 5_000_000_000, contract.Waiting},
		"one that answers":             {[]string{huge, theirs}, nil, 10_000_000_000, contract.Ready},
		"one of ours that fails":       {[]string{small, theirs}, []string{small, theirs}, 10_000_000_000, contract.Trouble},
		"one of ours that fails alone": {[]string{small, theirs}, []string{small}, 10_000_000_000, contract.Ready},
	} {
		m, a, _, once := aSmallMac(t)
		m.has, m.mute, m.free = c.has, c.mute, c.free
		a.c.Report = func(string, error) string { return aReference }
		for range 3 {
			once()
		}
		if got := a.models(t); got["state"] != c.state {
			t.Errorf("%s: %v", what, got)
		}
	}
	// A model that failed is no trouble any more once it is gone.
	m, a, _, once := aSmallMac(t)
	m.has, m.mute = []string{small}, []string{small}
	once()
	m.change(func() { m.has = nil })
	if once(); a.models(t)["state"] != contract.Declined {
		t.Error("it is gone:", a.models(t))
	}
}

// A runtime says nothing while it loads a model, and that can take minutes from a slow
// disk. It is only later that the silence means something.
func TestLoadingIsNoSilence(t *testing.T) {
	was := silence
	silence = 100 * time.Millisecond
	t.Cleanup(func() { silence = was })
	m, a, _, once := aSmallMac(t)
	m.has, m.loads = []string{small}, 400*time.Millisecond
	if said := once(); said != Offering {
		t.Fatal("it did not wait for the model:", said)
	}
	m.change(func() { m.thinks = 400 * time.Millisecond })
	a.gives = small
	once()
	if answer := a.told[len(a.told)-1]; answer["failure"] != "model_failed" {
		t.Error("it waited for ever:", answer)
	}
}

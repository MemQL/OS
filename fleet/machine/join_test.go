package machine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
)

// studio is a Mac whose runtime holds the models of a test, and an instance that
// keeps what it is sent.
type studio struct {
	c *Client

	mu      sync.Mutex
	models  map[string]string // name and digest
	sizes   map[string]uint64
	broken  map[string]bool // models that do not answer as asked
	battery bool
	free    uint64
	tested  []string // each test of a model, by its name
	sent    []sentRequest
	answer  func(path string, body map[string]any) (int, string)
}
type sentRequest struct {
	path, key string
	body      map[string]any
}

func (s *studio) locked(fn func()) { s.mu.Lock(); defer s.mu.Unlock(); fn() }
func (s *studio) requests(path string) (found []sentRequest) {
	s.locked(func() {
		for _, r := range s.sent {
			if r.path == path {
				found = append(found, r)
			}
		}
	})
	return found
}

func aStudio(t *testing.T) *studio {
	t.Helper()
	s := &studio{models: map[string]string{}, sizes: map[string]uint64{}, broken: map[string]bool{}, free: 40 << 30}
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch r.URL.Path {
		case "/api/tags":
			list := []map[string]any{}
			for name, digest := range s.models {
				size := s.sizes[name]
				if size == 0 {
					size = 3 << 30
				}
				list = append(list, map[string]any{"name": name, "digest": digest, "size": size, "details": map[string]string{"format": "gguf"}})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"models": list})
		case "/api/ps":
			io.WriteString(w, `{"models":[]}`)
		case "/api/chat":
			var ask struct{ Model string }
			_ = json.NewDecoder(r.Body).Decode(&ask)
			s.tested = append(s.tested, ask.Model)
			content := `{\"ready\":\"yes\"}`
			if s.broken[ask.Model] {
				content = "no"
			}
			fmt.Fprintf(w, `{"model":"%s","message":{"content":"%s"},"done":true,"done_reason":"stop","eval_count":7,"prompt_eval_count":11}`+"\n", ask.Model, content)
		default:
			t.Error("unexpected runtime path", r.URL.Path)
		}
	}))
	t.Cleanup(runtime.Close)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/fleet/v1/")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.locked(func() { s.sent = append(s.sent, sentRequest{path, r.Header.Get("Authorization"), body}) })
		code, answer := s.answer(path, body)
		w.WriteHeader(code)
		io.WriteString(w, answer)
	}))
	t.Cleanup(server.Close)
	c, err := New(server.URL, runtime.URL, server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, func() (host.Info, error) {
		h, _ := goodHost()
		s.locked(func() { h.OnBattery, h.FreeBytes = s.battery, s.free })
		return h, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	s.c = c
	return s
}

func digestOf(text string) string { d := sha256.Sum256([]byte(text)); return hex.EncodeToString(d[:]) }

const approveAt = "https://identity.example.test/approve?request=abc"

func asksWell(string, map[string]any) (int, string) {
	return 200, `{"request":"abc","url":"` + approveAt + `","number":"012345","asked":"2026-01-02T02:54:05.000001Z","expires":"2026-01-02T03:04:05Z"}`
}

// The machine keeps its secret until it fetches its key. What it sends first is
// only the proof of it.
func TestAMachineAsksAndIsAdded(t *testing.T) {
	s := aStudio(t)
	s.answer = asksWell
	r, err := s.c.Ask(t.Context(), "Studio Mac")
	if err != nil || r.URL != approveAt || r.Number != "012345" || r.Expires.IsZero() {
		t.Fatal(r, err)
	}
	asked := s.requests("join")
	if len(asked) != 1 || asked[0].key != "" {
		t.Fatal(asked)
	}
	facts := map[string]any{"name": "Studio Mac", "chip": "Apple M2", "memory": 16.0, "system": "macOS 14.1", "version": Version}
	for name, value := range facts {
		if asked[0].body[name] != value {
			t.Errorf("%s is %v, want %v", name, asked[0].body[name], value)
		}
	}
	if len(asked[0].body) != 6 || strings.Contains(fmt.Sprint(asked), r.secret) || asked[0].body["proof"] != digestOf(r.secret) || len(r.secret) != 43 {
		t.Error("the first request", asked[0].body)
	}
	if again, _ := s.c.Ask(t.Context(), "Studio Mac"); again == nil || again.secret == r.secret {
		t.Error("one secret for two requests")
	}

	s.answer = func(string, map[string]any) (int, string) { return 200, `{"state":"waiting"}` }
	if j, err := s.c.Joined(t.Context(), r); err != nil || j.State != Waiting {
		t.Fatal(j, err)
	}
	claim := s.requests("joined")[0]
	if claim.key != "" || claim.body["secret"] != r.secret || claim.body["request"] != "abc" || claim.body["asked"] != "2026-01-02T02:54:05.000001Z" || len(claim.body) != 8 {
		t.Error("the claim", claim)
	}
	for name, value := range facts {
		if claim.body[name] != value {
			t.Errorf("the claim's %s is %v, want %v", name, claim.body[name], value)
		}
	}
	s.answer = func(string, map[string]any) (int, string) {
		return 200, `{"state":"added","id":"abcdefghijklmnopqrstuvwx","key":"` + testKey + `","name":"Front\ndesk","company":"Example Bakery","owner":"Jo\u001b[2J Baker"}`
	}
	j, err := s.c.Joined(t.Context(), r)
	if err != nil || j.State != Added || j.Key != testKey || j.ID != "abcdefghijklmnopqrstuvwx" || j.Name != "Front desk" || j.Company != "Example Bakery" || j.Owner != "Jo 2J Baker" {
		t.Fatal(j, err)
	}
}

// What an instance sends is not taken for what it should be.
func TestOddAnswersToAMachineThatAsks(t *testing.T) {
	s := aStudio(t)
	for what, answer := range map[string]string{
		"no address":           `{"request":"abc","url":"","number":"012345","asked":"2026-01-02T02:54:05.000001Z","expires":"2026-01-02T03:04:05Z"}`,
		"an address in clear":  `{"request":"abc","url":"http://identity.example.test/approve","number":"012345","asked":"2026-01-02T02:54:05.000001Z","expires":"2026-01-02T03:04:05Z"}`,
		"a file":               `{"request":"abc","url":"file:///etc/hosts","number":"012345","asked":"2026-01-02T02:54:05.000001Z","expires":"2026-01-02T03:04:05Z"}`,
		"an option":            `{"request":"abc","url":"-a Calculator","number":"012345","asked":"2026-01-02T02:54:05.000001Z","expires":"2026-01-02T03:04:05Z"}`,
		"an address that acts": `{"request":"abc","url":"https://identity.example.test/\u001b[2J","number":"012345","asked":"2026-01-02T02:54:05.000001Z","expires":"2026-01-02T03:04:05Z"}`,
		"no number":            `{"request":"abc","url":"` + approveAt + `","number":"12345","asked":"2026-01-02T02:54:05.000001Z","expires":"2026-01-02T03:04:05Z"}`,
		"no time":              `{"request":"abc","url":"` + approveAt + `","number":"012345","expires":"2026-01-02T03:04:05Z"}`,
		"no request":           `{"request":"","url":"` + approveAt + `","number":"012345","asked":"2026-01-02T02:54:05.000001Z","expires":"2026-01-02T03:04:05Z"}`,
	} {
		s.answer = func(string, map[string]any) (int, string) { return 200, answer }
		if r, err := s.c.Ask(t.Context(), "Studio Mac"); err == nil {
			t.Errorf("%s: %+v", what, r)
		}
	}
	s.answer = asksWell
	r, err := s.c.Ask(t.Context(), "Studio Mac")
	if err != nil {
		t.Fatal(err)
	}
	for what, answer := range map[string]string{
		"an unknown state": `{"state":"fine"}`,
		"no key":           `{"state":"added","id":"abcdefghijklmnopqrstuvwx"}`,
		"another key":      `{"state":"added","id":"abcdefghijklmnopqrstuvwx","key":"flm_short"}`,
		"another id":       `{"state":"added","id":"../other","key":"` + testKey + `"}`,
	} {
		s.answer = func(string, map[string]any) (int, string) { return 200, answer }
		if j, err := s.c.Joined(t.Context(), r); err == nil {
			t.Errorf("%s: %+v", what, j)
		}
	}
	// Too many requests, and an instance that is away, are worth another try.
	for _, code := range []int{429, 503} {
		s.answer = func(string, map[string]any) (int, string) { return code, "" }
		if _, err := s.c.Joined(t.Context(), r); !errors.Is(err, ErrOffline) {
			t.Error(code, err)
		}
	}
	s.answer = func(string, map[string]any) (int, string) { return 501, "" }
	if _, err := s.c.Ask(t.Context(), "Studio Mac"); err != ErrNotHere {
		t.Error("where nobody can approve", err)
	}
	// An instance that does not know the request is older than this.
	for _, code := range []int{400, 404, 405} {
		s.answer = func(string, map[string]any) (int, string) { return code, "" }
		if _, err := s.c.Ask(t.Context(), "Studio Mac"); err == nil || errors.Is(err, ErrOffline) {
			t.Error(code, err)
		}
	}
	if _, err := s.c.Ask(t.Context(), "Studio\nMac"); err == nil {
		t.Error("a name on two lines was sent")
	}
}

// anyModel is a connection that offers whatever the runtime has.
func (s *studio) anyModel() Settings {
	return Settings{Instance: s.c.origin, ID: "abcdefghijklmnopqrstuvwx", AnyModel: true}
}

// offers are the names in the last request for work.
func (s *studio) offers() []string {
	work := s.requests("work")
	if len(work) == 0 {
		return nil
	}
	names := []string{}
	for _, m := range work[len(work)-1].body["models"].([]any) {
		offer := m.(map[string]any)
		if offer["tested"] != true {
			names = append(names, "untested")
		}
		names = append(names, offer["name"].(string))
	}
	slices.Sort(names)
	return names
}

// A model that the person adds later is offered without another pairing, once
// it has passed the test, and one that they take away is not offered any more.
func TestModelsCanChangeAfterTheMachineWasAdded(t *testing.T) {
	s := aStudio(t)
	s.answer = func(string, map[string]any) (int, string) { return 200, `{"nothing":true}` }
	var kept []Model
	s.c.Keep = func(m []Model) { kept = slices.Clone(m) }
	settings := s.anyModel()
	var said []string
	poll := func(want ...string) {
		t.Helper()
		if err := s.c.once(t.Context(), &settings, testKey, func(v string) { said = append(said, v) }); err != nil {
			t.Fatal(err)
		}
		if got := s.offers(); !slices.Equal(got, want) {
			t.Fatalf("it offers %q, want %q", got, want)
		}
	}
	// With none it is in touch all the same, so the page can say what is missing.
	poll()
	if !slices.Equal(said, []string{NoModel}) {
		t.Error("it says", said)
	}
	s.locked(func() { s.models["small:4b"] = digestOf("small") })
	poll("small:4b")
	if len(kept) != 1 || kept[0].Name != "small:4b" || kept[0].Speed <= 0 {
		t.Error("the test is not kept", kept)
	}
	poll("small:4b")
	if len(s.tested) != 1 {
		t.Error("tested again", s.tested)
	}
	// One is tested at a time, so that work never waits for more than one test.
	s.locked(func() {
		s.models["big:70b"], s.sizes["big:70b"] = digestOf("big"), 30<<30
		s.models["mid:12b"], s.sizes["mid:12b"] = digestOf("mid"), 8<<30
	})
	poll("mid:12b", "small:4b")
	poll("big:70b", "mid:12b", "small:4b")
	// One that was replaced under its name is another model.
	s.locked(func() { s.models["small:4b"], s.broken["small:4b"] = digestOf("replaced"), true })
	poll("big:70b", "mid:12b")
	tests := len(s.tested)
	poll("big:70b", "mid:12b")
	if len(s.tested) != tests {
		t.Error("one that failed is tested again at once", s.tested)
	}
	s.locked(func() { delete(s.models, "mid:12b") })
	poll("big:70b")
	if len(kept) != 1 || kept[0].Name != "big:70b" {
		t.Error("one that is gone is kept", kept)
	}
	// One that does not fit into the memory that is free now waits its turn.
	s.locked(func() { s.free = 5 << 30 })
	poll()
	if said[len(said)-1] != ErrMemory.Error() {
		t.Error("it says", said[len(said)-1])
	}
	s.locked(func() { s.free = 40 << 30 })
	poll("big:70b")
}

// On battery nothing is tested and nothing is offered, unless the person allows
// it.
func TestAnyModelKeepsTheMachinesLimits(t *testing.T) {
	s := aStudio(t)
	s.answer = func(string, map[string]any) (int, string) { return 200, `{"nothing":true}` }
	s.models["small:4b"], s.battery = digestOf("small"), true
	settings := s.anyModel()
	if err := s.c.once(t.Context(), &settings, testKey, nil); err != errPower || len(s.requests("work")) != 0 || len(s.tested) != 0 {
		t.Error("on battery", err, s.tested)
	}
	settings.AllowBattery = true
	if err := s.c.once(t.Context(), &settings, testKey, nil); err != nil || !slices.Equal(s.offers(), []string{"small:4b"}) {
		t.Error("on battery, allowed", err)
	}
	// A pairing by code names its models, and gets no other.
	s.locked(func() { s.models["other:4b"], s.battery = digestOf("other"), false })
	chosen := Settings{Instance: s.c.origin, ID: settings.ID, Models: slices.Clone(settings.Models)}
	if err := s.c.once(t.Context(), &chosen, testKey, nil); err != nil || !slices.Equal(s.offers(), []string{"small:4b"}) || len(s.tested) != 1 {
		t.Error("a pairing with chosen models", err, s.offers())
	}
	if err := s.c.Run(t.Context(), Settings{Instance: s.c.origin, ID: settings.ID}, testKey, nil); err == nil {
		t.Error("a pairing with no models at all ran")
	}
}

// TryModel is the one test a person waits for while they add a machine.
func TestTheFirstModel(t *testing.T) {
	s := aStudio(t)
	if m, err := s.c.TryModel(t.Context(), false); m != nil || err != nil {
		t.Error("with none", m, err)
	}
	s.models["zz:4b"], s.sizes["zz:4b"] = digestOf("a"), 2<<30
	s.models["aa:4b"], s.sizes["aa:4b"] = digestOf("b"), 9<<30
	if m, err := s.c.TryModel(t.Context(), false); err != nil || m == nil || m.Name != "zz:4b" {
		t.Error("the smallest", m, err)
	}
	s.models[Recommended], s.sizes[Recommended] = digestOf("c"), 3<<30
	if m, err := s.c.TryModel(t.Context(), false); err != nil || m == nil || m.Name != Recommended || m.Speed <= 0 {
		t.Error("the recommended one", m, err)
	}
	s.broken[Recommended] = true
	if m, err := s.c.TryModel(t.Context(), false); err != nil || m == nil || m.Name != "zz:4b" {
		t.Error("the next one when it fails", m, err)
	}
	s.broken["zz:4b"], s.broken["aa:4b"] = true, true
	if m, err := s.c.TryModel(t.Context(), false); err != ErrTest || m != nil {
		t.Error("when all fail", m, err)
	}
	s.battery = true
	if _, err := s.c.TryModel(t.Context(), false); err != errPower {
		t.Error("on battery", err)
	}
}

func TestFactsOfThisMachine(t *testing.T) {
	s := aStudio(t)
	if f, err := s.c.Facts("Studio Mac"); err != nil || f != (contract.Facts{Name: "Studio Mac", Chip: "Apple M2", Memory: 16, System: "macOS 14.1", Version: Version}) {
		t.Error(f, err)
	}
}

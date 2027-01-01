package machine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
)

const aReference = "ERR-0123456789abcdef0123456789abcdef"

// able is an instance that writes down what a machine tells it. older is how it
// answers when it does not know what a machine can do besides running models.
type able struct {
	c       *Client
	older   int
	told    []map[string]any
	paths   []string
	headers []http.Header
	refuses bool
	gives   string   // the model it has work for
	offers  []string // what the machine offered with its last question for work
}

func anAbleMachine(t *testing.T, ability contract.Ability, info host.Info) *able {
	t.Helper()
	a := &able{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var says map[string]any
		_ = json.Unmarshal(b, &says)
		a.paths, a.told = append(a.paths, r.URL.Path+" "+r.Header.Get("Authorization")), append(a.told, says)
		a.headers = append(a.headers, r.Header.Clone())
		switch {
		case r.URL.Path == "/fleet/v1/trouble":
			io.WriteString(w, `{"reference":"`+aReference+`"}`)
		case a.refuses:
			w.WriteHeader(401)
		case a.older != 0 && says["can"] != nil:
			w.WriteHeader(a.older)
		case r.URL.Path == "/fleet/v1/bye":
			io.WriteString(w, `{"ok":true}`)
		case r.URL.Path == "/fleet/v1/calls/12/answer":
			io.WriteString(w, `{"accepted":true}`)
		case r.URL.Path == "/fleet/v1/work" && a.gives != "":
			a.offers = a.offered()
			fmt.Fprintf(w, `{"ticket":"12","attempt":1,"model":"%s","messages":[{"role":"user","text":"Are you ready?"}],"schema":%s,"deadline":"%s","maxAnswerBytes":16384,"heartbeat":60}`, a.gives, exampleSchema, time.Now().Add(time.Minute).UTC().Format(time.RFC3339))
		default:
			a.offers = a.offered()
			io.WriteString(w, `{"nothing":true}`)
		}
	}))
	t.Cleanup(server.Close)
	c, err := New(server.URL, "http://127.0.0.1:1", server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, func() (host.Info, error) { return info, nil })
	if err != nil {
		t.Fatal(err)
	}
	c.Can = func() *contract.Ability { now := ability; return &now }
	c.At = func() string { return "" }
	a.c = c
	return a
}

// models is what the machine last said of its models.
func (a *able) models(t *testing.T) map[string]any {
	t.Helper()
	can, _ := a.told[len(a.told)-1]["can"].(map[string]any)
	models, _ := can["models"].(map[string]any)
	return models
}

func ready(system string) contract.Ability {
	return contract.Ability{System: system, Models: contract.Part{State: contract.Ready}, Workbench: contract.Part{State: contract.Ready}}
}

func TestCockpitVersionOnlyOnAuthenticatedPolls(t *testing.T) {
	const header = "X-MemQL-Cockpit-Version"
	if contract.CockpitVersionHeader != header || contract.CockpitVersion == "" || Version != "2" {
		t.Fatal("unexpected version contract")
	}
	for _, system := range contract.Systems {
		t.Run(system, func(t *testing.T) {
			a := anAbleMachine(t, ready(system), host.Info{})
			defer a.c.Close()
			ctx := t.Context()
			if err := a.c.idle(ctx, "", nil); err != ErrRefused || len(a.headers) != 0 {
				t.Fatal("unauthenticated poll", err)
			}
			// The regular client has the same protocol and no product identification.
			if err := a.c.idle(ctx, testKey, nil); err != nil {
				t.Fatal(err)
			}
			a.c.Cockpit = true
			for _, can := range []*contract.Ability{nil, a.c.Can()} {
				if err := a.c.idle(ctx, testKey, can); err != nil {
					t.Fatal(err)
				}
			}
			// An old instance refuses the extended body. The fallback is still a poll.
			a.older = http.StatusBadRequest
			if err := a.c.once(ctx, &Settings{AnyModel: true}, testKey, nil); err != nil {
				t.Fatal(err)
			}
			if err := a.c.Bye(ctx, testKey); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"", testKey} {
				if _, err := a.c.Tell(ctx, key, contract.Report{}); err != nil {
					t.Fatal(err)
				}
			}
			if len(a.headers) != 8 || !reflect.DeepEqual(a.told[0], a.told[1]) || a.told[3]["can"] == nil || a.told[4]["can"] != nil {
				t.Fatal("changed poll body or fallback", a.told)
			}
			for i, h := range a.headers {
				versions := h.Values(header)
				if i >= 1 && i <= 4 {
					if len(versions) != 1 || versions[0] != contract.CockpitVersion || h.Get("Authorization") != "Bearer "+testKey ||
						h.Get("User-Agent") != "memql-fleet/2" || a.told[i]["version"] != "2" {
						t.Errorf("wrong Cockpit poll %d", i)
					}
				} else if len(versions) != 0 {
					t.Errorf("unexpected Cockpit version on request %d", i)
				}
			}
		})
	}
}

// A machine that is only a workbench stays in touch, and says what it is.
func TestAWorkbenchIsInTouch(t *testing.T) {
	ability := ready(contract.Windows)
	ability.Models = contract.Part{State: contract.Unable, Why: contract.WhyCard}
	a := anAbleMachine(t, ability, host.Info{Kind: contract.Windows, Chip: "AMD Ryzen 9 7950X", System: "Windows 11 24H2", Build: 26100, MemoryGB: 32, FreeBytes: 20 << 30})
	s, said := Settings{AnyModel: true}, ""
	if err := a.c.once(t.Context(), &s, testKey, func(state string) { said = state }); err != nil || said != InTouch {
		t.Fatal(said, err)
	}
	if got := a.models(t); got["state"] != contract.Unable || got["why"] != contract.WhyCard || len(a.told[0]["models"].([]any)) != 0 {
		t.Error("it told", a.told)
	}
	// Its person learns of nothing that is still to come.
	here := Words{Site: "os.example.org", Here: "this computer"}
	if said := here.Explain(said); said != "Connected." {
		t.Error(said)
	}
	// In the first moment nobody knows yet that it is one.
	a.c.Can = func() *contract.Ability { return nil }
	if err := a.c.once(t.Context(), &s, testKey, nil); err == nil || here.Explain(err.Error()) != "Looking at this computer. That takes a moment." {
		t.Error(err)
	}
}

// An instance that does not know this yet is told what it knows, for some minutes. It
// may be one node of it that is still an older one.
func TestAnOlderInstance(t *testing.T) {
	for _, status := range []int{401, 400} {
		a := anAbleMachine(t, ready(contract.Mac), host.Info{})
		a.older = status
		s := Settings{AnyModel: true}
		for range 2 {
			if err := a.c.once(t.Context(), &s, testKey, nil); err != nil {
				t.Fatal(status, err)
			}
		}
		if len(a.told) != 3 || a.told[0]["can"] == nil || a.told[1]["can"] != nil || a.told[2]["can"] != nil {
			t.Error(status, "it told", a.told)
		}
		a.older, a.c.older = 0, a.c.older.Add(-5*time.Minute)
		if err := a.c.once(t.Context(), &s, testKey, nil); err != nil || len(a.told) != 4 || a.told[3]["can"] == nil {
			t.Error(status, err, "it told", a.told)
		}
	}
}

// A machine that is refused hears it, and says everything again the next time.
func TestARefusalIsNotAnOlderInstance(t *testing.T) {
	a := anAbleMachine(t, ready(contract.Mac), host.Info{})
	s := Settings{AnyModel: true}
	a.refuses = true
	if err := a.c.once(t.Context(), &s, testKey, nil); err != ErrRefused || len(a.told) != 2 {
		t.Error(err, a.told)
	}
	a.refuses = false
	if err := a.c.once(t.Context(), &s, testKey, nil); err != nil || len(a.told) != 3 || a.told[2]["can"] == nil {
		t.Error(err, a.told)
	}
}

// Why a machine that has models offers none right now.
func TestWhyThereIsNoOffer(t *testing.T) {
	here := Words{Site: "os.example.org", Here: "this Mac"}
	for what, c := range map[string]struct {
		change  func(*rig)
		states  string
		why     any
		reports int
		says    string
	}{
		"on battery":    {func(f *rig) { f.battery.Store(true) }, contract.Waiting, contract.WhyPower, 0, "Waiting until this Mac is plugged in."},
		"memory in use": {func(f *rig) { f.low.Store(true) }, contract.Waiting, contract.WhyBusy, 0, "Waiting for free memory."},
		"no right answers": {func(f *rig) { f.ours.Store(true); f.wrong.Store(true) }, contract.Trouble, nil, 1,
			"Connected, but no model answers as it should on this Mac. If it stays so, contact an administrator with this reference: " + aReference},
		"nothing for this": {func(f *rig) { f.wrong.Store(true) }, contract.Declined, nil, 0, "Connected, without a model that can be used for this."},
		"no runtime":       {func(f *rig) { f.c.At = func() string { return "" } }, contract.Getting, nil, 0, "Connected."},
	} {
		f := standIns(t)
		f.unexpected.Store(true)
		c.change(f)
		a := anAbleMachine(t, ready(contract.Mac), host.Info{})
		a.c.runtime, a.c.local, a.c.inspect, a.c.At = f.c.runtime, f.c.local, f.c.inspect, f.c.At
		reports := 0
		a.c.Report = func(step string, err error) string {
			if step != contract.StepTest || err != ErrTest {
				t.Error(step, err)
			}
			reports++
			return aReference
		}
		s, said := Settings{AnyModel: true}, ""
		for range 3 {
			if err := a.c.once(t.Context(), &s, testKey, func(state string) { said = here.Explain(state) }); err != nil {
				t.Fatal(what, err)
			}
		}
		if said != c.says {
			t.Errorf("%s: a person reads %q", what, said)
		}
		got := a.models(t)
		if got["state"] != c.states || got["why"] != c.why || reports != c.reports || c.reports > 0 && got["reference"] != aReference {
			t.Errorf("%s: %v, %d reports", what, got, reports)
		}
	}
}

// A machine that works with its smaller model says that a larger one waits for
// memory, whether that one had its test already or not.
func TestALargerModelWaits(t *testing.T) {
	larger := Model{Name: "larger:12b", Digest: strings.Repeat("c", 64), Bytes: 9_000_000_000, Speed: 20}
	for what, c := range map[string]struct {
		has  []Model
		can  contract.Part
		free uint64
		why  any
		says string
	}{
		"before its test": {nil, contract.Part{State: contract.Ready}, 10 << 30, contract.WhyTight,
			"Connected, and waiting for work. Other programs use much of the memory right now, so the larger models wait until enough of it is free."},
		"after its test": {[]Model{larger}, contract.Part{State: contract.Ready}, 10 << 30, contract.WhyTight,
			"Connected, and waiting for work. Other programs use much of the memory right now, so the larger models wait until enough of it is free."},
		"while another is on its way": {nil, contract.Part{State: contract.Getting, Percent: 60}, 10 << 30, nil, "Connected, and waiting for work."},
	} {
		f := standIns(t)
		f.large.Store(true)
		f.unexpected.Store(true)
		a := anAbleMachine(t, contract.Ability{System: contract.Mac, Models: c.can, Workbench: contract.Part{State: contract.Ready}}, host.Info{})
		a.c.runtime, a.c.local, a.c.At = f.c.runtime, f.c.local, f.c.At
		a.c.inspect = func() (host.Info, error) {
			h, err := goodHost()
			h.FreeBytes = c.free
			return h, err
		}
		s, said := Settings{AnyModel: true, Models: c.has}, ""
		for range 2 {
			if err := a.c.once(t.Context(), &s, testKey, func(state string) { said = (Words{Here: "this Mac"}).Explain(state) }); err != nil {
				t.Fatal(what, err)
			}
		}
		got, offers := a.models(t), a.told[len(a.told)-1]["models"].([]any)
		if got["state"] != c.can.State || got["why"] != c.why || said != c.says || len(offers) != 1 || offers[0].(map[string]any)["name"] != testModel {
			t.Errorf("%s: %v, offers %v, a person reads %q", what, got, offers, said)
		}
	}
}

// Trouble can be told without a key, as one that has none yet has the most of it.
func TestTellingOfTrouble(t *testing.T) {
	a := anAbleMachine(t, ready(contract.Linux), host.Info{})
	report := contract.Report{Step: contract.StepDocker, System: contract.Linux, Version: Version, Detail: "it broke"}
	for _, key := range []string{"", testKey} {
		if reference, err := a.c.Tell(t.Context(), key, report); err != nil || reference != aReference {
			t.Error(reference, err)
		}
	}
	if got := strings.Join(a.paths, ","); got != "/fleet/v1/trouble ,/fleet/v1/trouble Bearer "+testKey {
		t.Error(got)
	}
}

// quickly has the times of a machine pass a hundred times as fast.
func quickly(t *testing.T) {
	wasBeat, wasCalm := beat, calm
	beat, calm = 20*time.Millisecond, 0
	t.Cleanup(func() { beat, calm = wasBeat, wasCalm })
}

// Testing a model takes minutes. The instance hears meanwhile how far the machine is,
// and a machine that it pauses in the middle of that stops at once.
func TestItIsInTouchWhileItTestsAModel(t *testing.T) {
	quickly(t)
	f := standIns(t)
	f.hold.Store(true) // the model does not answer
	var percent atomic.Int32
	var status atomic.Int32
	status.Store(200)
	heard := make(chan string, 100)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		select {
		case heard <- string(b):
		default:
		}
		w.WriteHeader(int(status.Load()))
		io.WriteString(w, `{"nothing":true}`)
	}))
	t.Cleanup(server.Close)
	f.c.origin, f.c.remote = server.URL, server.Client()
	getting := func() *contract.Ability {
		a := ready(contract.Mac)
		a.Models = contract.Part{State: contract.Getting, Percent: int(percent.Add(1))}
		return &a
	}
	f.c.Can, f.c.Glance = getting, getting
	s, ended := Settings{AnyModel: true}, make(chan error, 1)
	go func() { ended <- f.c.once(t.Context(), &s, testKey, nil) }()
	first, second := <-heard, <-heard
	if first == second || !strings.Contains(first, `"state":"getting"`) || !strings.Contains(first, `"models":[],`) || !strings.Contains(first, `"wait":0`) {
		t.Errorf("it told %s and %s", first, second)
	}
	status.Store(http.StatusLocked)
	select {
	case err := <-ended:
		if err != ErrPaused {
			t.Error("it ended with", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it goes on testing while it is paused")
	}
}

// What goes on beside the work stops while the machine is paused on the page, and goes on
// within moments. One that was removed stops too.
func TestWhatIsPausedOnThePageGoesOnSoon(t *testing.T) {
	quickly(t)
	for _, c := range []struct {
		status int
		says   string
		back   bool
	}{{http.StatusLocked, ErrPaused.Error(), true}, {http.StatusGone, ErrGone.Error(), false}} {
		f := standIns(t)
		s := f.setup(t)
		var status, asked atomic.Int32
		status.Store(int32(c.status))
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/work") {
				asked.Add(1)
			}
			w.WriteHeader(int(status.Load()))
			io.WriteString(w, `{"nothing":true}`)
		}))
		t.Cleanup(server.Close)
		f.c.origin, f.c.remote, s.Instance = server.URL, server.Client(), server.URL
		rests := make(chan bool, 10)
		f.c.Rest = func(resting bool) { rests <- resting }
		says := make(chan string, 1000)
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- f.c.Run(ctx, s, testKey, func(v string) { says <- v }) }()
		if !<-rests {
			t.Error(c.says, "it does not stop")
		}
		for v := range says {
			if v == c.says {
				break
			}
		}
		time.Sleep(200 * time.Millisecond)
		if many := asked.Load() > 2; many != c.back {
			t.Errorf("%s: it asked %d times", c.says, asked.Load())
		}
		if c.back {
			status.Store(200)
			select {
			case resting := <-rests:
				if resting {
					t.Error("it stops again")
				}
			case <-time.After(5 * time.Second):
				t.Error("it does not go on")
			}
		}
		stop()
		<-done
	}
}

package machine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
)

// jobs is an instance that has one job for a machine, and writes down what it hears.
type jobs struct {
	sync.Mutex
	c      *Client
	files  []byte
	job    contract.Job
	knows  bool // what a job is
	reject bool // asks again without jobs, then sends one anyway
	stops  bool // whether somebody has cancelled it
	down   int  // how often it does not take the end
	within time.Duration
	asked  []map[string]any
	beats  []float64
	end    map[string]any
}

func withAJob(t *testing.T, files string, steps ...contract.Step) *jobs {
	t.Helper()
	i := &jobs{files: []byte(files), knows: true, within: time.Minute, job: contract.Job{Steps: steps}}
	if files != "" {
		sum := sha256.Sum256(i.files)
		i.job.Files, i.job.Sum = int64(len(files)), hex.EncodeToString(sum[:])
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i.Lock()
		defer i.Unlock()
		b, _ := io.ReadAll(r.Body)
		var says map[string]any
		_ = json.Unmarshal(b, &says)
		switch r.URL.Path {
		case "/fleet/v1/work":
			i.asked = append(i.asked, says)
			if (!i.knows || i.reject) && says["jobs"] != nil {
				w.WriteHeader(401)
				return
			}
			if !i.knows {
				io.WriteString(w, `{"nothing":true}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ticket": "7", "attempt": 1, "job": i.job, "deadline": time.Now().Add(i.within), "heartbeat": 1})
		case "/fleet/v1/jobs/7/files":
			_, _ = w.Write(i.files)
		case "/fleet/v1/jobs/7/alive":
			i.beats = append(i.beats, says["step"].(float64))
			if i.stops {
				w.WriteHeader(409)
				return
			}
			io.WriteString(w, `{"continue":true}`)
		case "/fleet/v1/jobs/7/done":
			if i.down--; i.down >= 0 {
				w.WriteHeader(503)
				return
			}
			i.end = says
			io.WriteString(w, `{"accepted":true}`)
		default:
			t.Error("it asked for", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	c, err := New(server.URL, "http://127.0.0.1:1", server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, func() (host.Info, error) { return host.Info{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	c.At = func() string { return "" }
	c.Can = func() *contract.Ability {
		return &contract.Ability{System: contract.Mac, Models: contract.Part{State: contract.Declined}, Workbench: contract.Part{State: contract.Ready}}
	}
	i.c = c
	return i
}

func (i *jobs) once(t *testing.T) error {
	t.Helper()
	return i.c.once(t.Context(), &Settings{AnyModel: true}, testKey, nil)
}

var one, two, three = contract.Step{Name: "one", Run: []string{"a"}}, contract.Step{Name: "two", Run: []string{"b", "c"}, Seconds: 5}, contract.Step{Name: "three", Run: []string{"d"}}

// Each command gets the files and its time, and the first that fails is the last.
func TestAMachineDoesAJob(t *testing.T) {
	i := withAJob(t, "the files", one, two, three)
	i.down = 1
	var ran []contract.Step
	i.c.Bench = func(_ context.Context, files []byte, step contract.Step, limit time.Duration) (contract.Done, error) {
		ran = append(ran, step)
		if string(files) != "the files" || step.Seconds == 5 && limit != 5*time.Second || step.Seconds == 0 && (limit > 50*time.Second || limit < 40*time.Second) {
			t.Errorf("%s got %q for %v", step.Name, files, limit)
		}
		if step.Name == "two" {
			return contract.Done{State: contract.Failed, Exit: 2, Output: "no\n"}, nil
		}
		return contract.Done{State: contract.Passed}, nil
	}
	if err := i.once(t); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ran, []contract.Step{one, two}) {
		t.Error("it ran", ran)
	}
	if want := map[string]any{"attempt": 1.0, "done": []any{map[string]any{"state": "passed"}, map[string]any{"state": "failed", "exit": 2.0, "output": "no\n"}}}; !reflect.DeepEqual(i.end, want) {
		t.Error("the instance heard", i.end)
	}
	if i.asked[0]["jobs"] != 1.0 {
		t.Error("it did not say that it takes jobs", i.asked[0])
	}
}

func TestAJobThatDoesNotEnd(t *testing.T) {
	i := withAJob(t, "", one, two)
	i.c.Bench = func(context.Context, []byte, contract.Step, time.Duration) (contract.Done, error) {
		return contract.Done{}, errors.New("no Docker")
	}
	told := ""
	i.c.Report = func(step string, err error) string { told = step + ": " + err.Error(); return "" }
	if err := i.once(t); err != nil || i.end["failure"] != "workbench_failed" || i.end["done"] != nil || told != "workbench: no Docker" {
		t.Error("a workbench that fails:", err, i.end, told)
	}

	// Somebody has cancelled it. What runs is ended, and nothing is told.
	i = withAJob(t, "", one, two)
	i.stops = true
	ended := false
	i.c.Bench = func(ctx context.Context, _ []byte, _ contract.Step, _ time.Duration) (contract.Done, error) {
		<-ctx.Done()
		ended = true
		return contract.Done{}, ctx.Err()
	}
	if err := i.once(t); err != errStale || !ended || i.end != nil {
		t.Error("one that was cancelled:", err, ended, i.end)
	}

	// The time is up before the second command.
	i = withAJob(t, "", one, two)
	i.within = 11*time.Second + 500*time.Millisecond
	i.c.Bench = func(context.Context, []byte, contract.Step, time.Duration) (contract.Done, error) {
		time.Sleep(time.Second)
		return contract.Done{State: contract.Passed}, nil
	}
	if err := i.once(t); err != nil || len(i.end["done"].([]any)) != 2 || i.end["done"].([]any)[1].(map[string]any)["state"] != contract.TimedOut {
		t.Error("without time for all:", err, i.end)
	}
}

// What an instance sends is no job unless it is exactly one, and files that are not those of
// the job are not unpacked.
func TestAJobThatIsNone(t *testing.T) {
	never := func(context.Context, []byte, contract.Step, time.Duration) (contract.Done, error) {
		t.Error("it ran")
		return contract.Done{State: contract.Passed}, nil
	}
	for name, change := range map[string]func(*jobs){
		"no commands":     func(i *jobs) { i.job.Steps = nil },
		"without an end":  func(i *jobs) { i.within = time.Hour },
		"already too old": func(i *jobs) { i.within = -time.Second },
		"for nobody here": func(i *jobs) { i.c.Bench = nil },
	} {
		i := withAJob(t, "", one)
		i.c.Bench = never
		change(i)
		if err := i.once(t); err != errProtocol || i.end != nil {
			t.Errorf("%s: %v %v", name, err, i.end)
		}
	}
	for name, files := range map[string]string{"others": "the wrong", "more": "the files and more", "fewer": "the"} {
		i := withAJob(t, "the files", one)
		i.c.Bench, i.files = never, []byte(files)
		if err := i.once(t); err != nil || i.end["failure"] != "workbench_failed" {
			t.Errorf("%s: %v %v", name, err, i.end)
		}
	}
}

// A command requires a ready workbench that this machine offered on the very
// poll the instance answered. A retry can withdraw an earlier offer.
func TestAJobRequiresAWorkbenchOffer(t *testing.T) {
	for _, state := range []string{contract.Declined, contract.Getting, contract.Waiting, contract.Trouble, contract.Unable, contract.Ready} {
		t.Run(state, func(t *testing.T) {
			i := withAJob(t, "", one)
			can := i.c.Can()
			can.Workbench.State = state
			switch state {
			case contract.Waiting:
				can.Workbench.Why = contract.WhyStopped
			case contract.Unable:
				can.Workbench.Why = contract.WhySystem
			case contract.Ready:
				i.reject = true
			}
			i.c.Can = func() *contract.Ability { return can }
			i.c.Bench = func(context.Context, []byte, contract.Step, time.Duration) (contract.Done, error) {
				t.Error("ran a job without an offer")
				return contract.Done{}, nil
			}
			if err := i.once(t); err != errProtocol || i.end != nil {
				t.Errorf("unexpected job result: %v %v", err, i.end)
			}
			if i.reject && (len(i.asked) != 2 || i.asked[0]["jobs"] != 1.0) {
				t.Fatal("expected the original offer and a retry", i.asked)
			}
			if len(i.asked) == 0 || i.asked[len(i.asked)-1]["jobs"] != nil {
				t.Error("unexpected workbench offer", i.asked)
			}
		})
	}
}

// An instance from before there were jobs is asked again without that word, and stays in
// touch with all the rest of it.
func TestAnInstanceThatKnowsNoJobs(t *testing.T) {
	i := withAJob(t, "", one)
	i.knows = false
	i.c.Bench = func(context.Context, []byte, contract.Step, time.Duration) (contract.Done, error) {
		return contract.Done{}, nil
	}
	for range 2 {
		if err := i.once(t); err != nil {
			t.Fatal(err)
		}
	}
	if len(i.asked) != 3 || i.asked[1]["jobs"] != nil || i.asked[1]["can"] == nil || i.asked[2]["jobs"] != nil || i.asked[2]["can"] == nil {
		t.Error("it asked", i.asked)
	}
}

func TestTheEndOfAJobMayBeLong(t *testing.T) {
	i := withAJob(t, "", one)
	long := strings.Repeat("\x01", contract.MaxOutputBytes)
	i.c.Bench = func(context.Context, []byte, contract.Step, time.Duration) (contract.Done, error) {
		return contract.Done{State: contract.Failed, Exit: 1, Output: long}, nil
	}
	if err := i.once(t); err != nil || i.end["done"].([]any)[0].(map[string]any)["output"] != long {
		t.Error(err)
	}
}

package live

// interface_trial_model_test.go -- which model the usability trial's Fleet
// machine answers from. It is no live test, so make test runs its check.

import (
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/MemQL/OS/fleet/machine/host"
)

// trialRuntime is where the trial's machine reaches its model: the stand-in,
// when runtime is empty, or a local runtime.
type trialRuntime struct {
	runtime string
	battery bool
	inspect func() (host.Info, error)
}

// trialModel reads the trial's model from LIVE_TRIAL_MODEL. Left empty, the
// machine answers from the stand-in model on a described Mac. With local, it
// answers from this Mac's isolated runtime on loopback port 21434, as
// TestLocalMacInference does, and only with that test's approval,
// LIVE_FLEET_LOCAL_MAC=approved; LIVE_FLEET_TEST_BATTERY=allow lets it run on
// battery.
func trialModel() (trialRuntime, error) {
	switch os.Getenv("LIVE_TRIAL_MODEL") {
	case "":
		return trialRuntime{inspect: func() (host.Info, error) {
			return host.Info{Chip: "Apple M2", System: "macOS 14.1", MemoryGB: 16, FreeBytes: 11 << 30, DiskBytes: 20 << 30}, nil
		}}, nil
	case "local":
		if os.Getenv("LIVE_FLEET_LOCAL_MAC") != "approved" {
			return trialRuntime{}, errors.New("LIVE_TRIAL_MODEL=local pairs this Mac: it needs LIVE_FLEET_LOCAL_MAC=approved")
		}
		return trialRuntime{runtime: "http://127.0.0.1:21434", battery: os.Getenv("LIVE_FLEET_TEST_BATTERY") == "allow", inspect: host.Inspect}, nil
	}
	return trialRuntime{}, errors.New("LIVE_TRIAL_MODEL is local, or empty for the stand-in model")
}

func TestTrialModelChoice(t *testing.T) {
	inspector := func(f func() (host.Info, error)) uintptr { return reflect.ValueOf(f).Pointer() }
	for _, c := range []struct {
		model, approval, battery, runtime string
		real, onBattery, refused          bool
	}{
		{},
		{battery: "allow"},
		{model: "local", refused: true},
		{model: "local", approval: "yes", refused: true},
		{model: "local", approval: "approved", runtime: "http://127.0.0.1:21434", real: true},
		{model: "local", approval: "approved", battery: "allow", runtime: "http://127.0.0.1:21434", real: true, onBattery: true},
		{model: "Local", approval: "approved", refused: true},
		{model: "stand-in", refused: true},
	} {
		t.Setenv("LIVE_TRIAL_MODEL", c.model)
		t.Setenv("LIVE_FLEET_LOCAL_MAC", c.approval)
		t.Setenv("LIVE_FLEET_TEST_BATTERY", c.battery)
		r, err := trialModel()
		if (err != nil) != c.refused {
			t.Fatalf("%+v: %v", c, err)
		}
		if c.refused {
			continue
		}
		if r.runtime != c.runtime || r.battery != c.onBattery || r.inspect == nil || (inspector(r.inspect) == inspector(host.Inspect)) != c.real {
			t.Fatalf("%+v: runtime %q, battery %v", c, r.runtime, r.battery)
		}
	}
}

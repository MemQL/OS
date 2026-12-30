package goeson

import (
	"context"
	"reflect"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/internal/licensetest"
)

// Of an app that is off nothing goes on, and none of its records is named: only that something is kept.
func TestWhatIsSaidOfAnAppThatIsOff(t *testing.T) {
	auth.RegisterPermissions("stall", auth.Licensed)
	auth.RegisterBundle("trade", "stall")
	t.Cleanup(func() { auth.UnregisterBundle("trade"); auth.UnregisterPermissions("stall") })
	first, second := memql.GoesOn{Kind: "automation", ID: "one", Name: "One"}, memql.GoesOn{Kind: "automation", ID: "two", Name: "Two"}
	said := func() map[string][]memql.GoesOn {
		all, err := ofApp(context.Background(), "stall", nil, []string{"mo", "lee"}, func(_ context.Context, _ Reader, _ []string, add func(string, memql.GoesOn)) error {
			add("mo", first)
			add("mo", second)
			add("somebody else", first)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	license := licensetest.Names(t, "trade")
	if got, want := said(), (map[string][]memql.GoesOn{"mo": {first, second}}); !reflect.DeepEqual(got, want) {
		t.Errorf("with the app: %v", got)
	}
	license.Change()
	if got, want := said(), (map[string][]memql.GoesOn{"mo": {Off}}); !reflect.DeepEqual(got, want) {
		t.Errorf("without it: %v", got)
	}
	license.Undecided()
	if got := said(); len(got["mo"]) != 2 {
		t.Errorf("before the first license came: %v", got)
	}
}

// What stands still of an app that is off is nobody's to connect again, and nobody can read its records.
func TestNothingIsSaidToStandStillOfAnAppThatIsOff(t *testing.T) {
	auth.RegisterPermissions("stall", auth.Licensed)
	auth.RegisterBundle("trade", "stall")
	RegisterStill("stall", func(context.Context, Reader, []string) ([]Still, error) { return []Still{{Person: "mo"}}, nil })
	t.Cleanup(func() {
		delete(stands, "stall")
		auth.UnregisterBundle("trade")
		auth.UnregisterPermissions("stall")
	})
	license := licensetest.Names(t, "trade")
	for want, has := range [][]string{{}, {"trade"}} {
		license.Change(has...)
		if all, err := StandsStill(context.Background(), nil, nil); err != nil || len(all) != want {
			t.Errorf("with %v: %v, %v", has, all, err)
		}
	}
}

package fleet

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"testing"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/queue"
)

// choosing has the storage answer with these choices.
func choosing(t *testing.T, store *oneMachine, models map[queue.Size][]string) {
	t.Helper()
	settings := queue.DefaultSettings()
	settings.PerPerson = 7
	settings.Models = models
	kept, err := json.Marshal(map[string]queue.Settings{"self": settings})
	if err != nil {
		t.Fatal(err)
	}
	store.reads = map[string]any{"SELECT next_ticket,settings FROM fleet_account": []driver.Value{int64(0), kept}}
	store.settings = ""
}

// chosen are the choices after the last change that was stored, or nil when
// nothing was. The limits stay as they were.
func chosen(t *testing.T, store *oneMachine) map[queue.Size][]string {
	t.Helper()
	if store.settings == "" {
		return nil
	}
	var kept map[string]queue.Settings
	if err := json.Unmarshal([]byte(store.settings), &kept); err != nil || kept["self"].PerPerson != 7 {
		t.Fatalf("the settings are %s (%v)", store.settings, err)
	}
	return kept["self"].Models
}

// Every size has a row, with what is chosen for it, in order, and what else the
// machines have.
func TestTheModelsOfEachSize(t *testing.T) { discoverytest.BothWays(t, testTheModelsOfEachSize) }

func testTheModelsOfEachSize(t *testing.T) {
	p, store := withOneMachine(t)
	choosing(t, store, map[queue.Size][]string{queue.Medium: {"small-model", "gone:9b"}})
	var got map[string][]modelsRow
	payload(t, p, ownersCall(nil), "models", nil, &got)
	want := map[string][]modelsRow{"sizes": {{"small", []string{}, []string{"small-model"}}, {"medium", []string{"small-model", "gone:9b"}, []string{}}, {"large", []string{}, []string{"small-model"}}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the models are %+v, want %+v", got, want)
	}
}

// A model that a machine has can be chosen for a size. It has one size, so it
// leaves the one it had. One that no machine has can only be let go. A second
// time changes nothing.
func TestChoosingAModel(t *testing.T) { discoverytest.BothWays(t, testChoosingAModel) }

func testChoosingAModel(t *testing.T) {
	const has, gone = "small-model", "gone:9b"
	type sizes = map[queue.Size][]string
	hundred := []string{}
	for i := range 100 {
		hundred = append(hundred, "m"+strconv.Itoa(i))
	}
	for _, c := range []struct {
		what        string
		before      sizes
		size, model any
		chosen      any
		want        sizes // nil when nothing is stored
		err         error
	}{
		{"the first", nil, "small", has, true, sizes{queue.Small: {has}}, nil},
		{"after the others", sizes{queue.Small: {gone}}, "small", has, true, sizes{queue.Small: {gone, has}}, nil},
		{"for another size", sizes{queue.Small: {has, gone}}, "large", has, true, sizes{queue.Small: {gone}, queue.Large: {has}}, nil},
		{"again", sizes{queue.Small: {has}}, "small", has, true, nil, nil},
		{"again, when no machine has it any more", sizes{queue.Small: {gone}}, "small", gone, true, nil, nil},
		{"one that no machine has", nil, "small", gone, true, nil, memql.ErrInvalidArgument},
		{"one that no machine has, from another size", sizes{queue.Small: {gone}}, "large", gone, true, nil, memql.ErrInvalidArgument},
		{"the last that fits", sizes{queue.Small: hundred}, "small", has, true, nil, memql.ErrInvalidArgument},
		{"no more", sizes{queue.Small: {has, gone}}, "small", has, false, sizes{queue.Small: {gone}}, nil},
		{"no more, when no machine has it", sizes{queue.Small: {has, gone}}, "small", gone, false, sizes{queue.Small: {has}}, nil},
		{"no more for a size it does not have", sizes{queue.Small: {has}}, "large", has, false, nil, nil},
		{"for no size", nil, "", has, true, nil, memql.ErrInvalidArgument},
		{"for a size there is not", nil, "huge", has, true, nil, memql.ErrInvalidArgument},
		{"no model", nil, "small", nil, true, nil, memql.ErrInvalidArgument},
		{"neither", nil, "small", has, nil, nil, memql.ErrInvalidArgument},
	} {
		p, store := withOneMachine(t)
		choosing(t, store, c.before)
		args := map[string]any{"size": c.size, "model": c.model, "chosen": c.chosen}
		if _, err := p.run(ownersCall(nil), "modelUse", args); !errors.Is(err, c.err) {
			t.Errorf("%s: %v", c.what, err)
		}
		if got := chosen(t, store); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.what, got, c.want)
		}
	}
}

// The choices are the whole account's, and so are those of whoever manages the
// fleet.
func TestOnlyAManagerChoosesModels(t *testing.T) {
	discoverytest.BothWays(t, testOnlyAManagerChoosesModels)
}

func testOnlyAManagerChoosesModels(t *testing.T) {
	for _, role := range []string{"developer", "admin", "user", "viewer"} {
		p, store := withOneMachine(t)
		choosing(t, store, nil)
		p.resolve = func(context.Context, queue.Actor) (queue.Access, error) { return queue.Access{Role: role}, nil }
		for _, method := range []string{"models", "modelUse"} {
			if rows, err := p.run(ownersCall(nil), method, asked[method]); rows != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) || store.settings != "" {
				t.Errorf("%s of a %s: %v %v", method, role, rows, err)
			}
		}
	}
}

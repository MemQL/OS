package campaigns

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/discovery"
)

func objectKind(t *testing.T, id string) discovery.Kind {
	t.Helper()
	for _, k := range objectKinds {
		if k.ID == id {
			return k
		}
	}
	t.Fatalf("Campaigns declares no %s", id)
	return discovery.Kind{}
}

// The journey kind names every change the state handler makes to a journey,
// each change leaves a state the kind declares, and the change the kind calls
// final leaves the journey where no action moves it again. The handler takes
// these three actions and refuses any other.
func TestTheJourneyKindFollowsItsLifecycle(t *testing.T) {
	journey := objectKind(t, "journey")
	if len(journey.States) != 1 {
		t.Fatal("a journey has no declared state")
	}
	var states []string
	for _, v := range journey.States[0].Values {
		states = append(states, v.Value.(string))
	}
	const change = "campaignSetJourneyState."
	actions := []string{"activate", "pause", "archive"}
	made := map[string]bool{}
	for _, from := range states {
		for _, action := range actions {
			sw := newSaveWorld(t)
			sw.journeyResourcesIn("self")
			sw.engine.setRow(storedJourneyRow("j1", "self", from, nil))
			receipt, err := sw.setJourneyState("j1", action, templateStored.Format(time.RFC3339Nano))
			if err != nil {
				if journeyTransitionAllowed(from, action) {
					t.Errorf("%s of a %s journey was refused: %v", action, from, err)
				}
				continue
			}
			made[change+action] = true
			if !slices.Contains(journey.Changes, change+action) {
				t.Errorf("%s changes a %s journey, and the kind does not name it", action, from)
			}
			if !slices.Contains(states, receipt.Status) {
				t.Errorf("%s left a %s journey %s, which the kind does not declare", action, from, receipt.Status)
			}
			if slices.Contains(journey.Final, change+action) {
				for _, next := range actions {
					if journeyTransitionAllowed(receipt.Status, next) {
						t.Errorf("%s is final, yet %s is allowed after it", action, next)
					}
				}
			}
		}
	}
	for _, id := range journey.Changes {
		if !made[id] || !strings.HasPrefix(id, change) {
			t.Errorf("the kind names %s, which changes no journey", id)
		}
	}
	for _, from := range states {
		sw := newSaveWorld(t)
		sw.journeyResourcesIn("self")
		sw.engine.setRow(storedJourneyRow("j1", "self", from, nil))
		if _, err := sw.setJourneyState("j1", "restore", templateStored.Format(time.RFC3339Nano)); err == nil {
			t.Errorf("the handler restored a %s journey, which the kind does not name", from)
		}
	}
}

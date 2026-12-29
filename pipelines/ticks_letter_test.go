package pipelines

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// teamOfSources is an instance where places decide, with what is ticked for each person.
type teamOfSources struct {
	*technicalPeople
	standings map[string]auth.Standing
	lost      bool // the ticks cannot be read
}

func (e *teamOfSources) StandingOf(_ context.Context, person string) (auth.Standing, error) {
	if e.lost {
		return auth.Standing{}, errors.New("the database does not answer")
	}
	return e.standings[memql.BareShortId(person)], nil
}

func (e *teamOfSources) HoldersOf(ctx context.Context, app, permission string) ([]string, error) {
	if ac, _ := auth.AccessFromContext(ctx); ac == nil || !ac.Synthetic {
		return nil, errors.New("asked in the name of a person")
	}
	if e.lost {
		return nil, errors.New("the database does not answer")
	}
	var holders []string
	for person, standing := range e.standings {
		if standing.HoldsPermission(app, permission) {
			holders = append(holders, person)
		}
	}
	slices.Sort(holders)
	return holders, nil
}

// Everybody who can connect a repository is told once that its connection has ended, and
// nobody else is, whatever role is stored for them. No repository has to be shown to them
// besides.
func TestWhoeverConnectsRepositoriesIsToldOfEndedConnections(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	people, s, p, instance := endedSources(t)
	connect := []string{"pipelines/see", "pipelines/connect"}
	e := &teamOfSources{technicalPeople: people, standings: map[string]auth.Standing{
		"owner": {Place: auth.PlaceOwner}, "manager": {Place: auth.PlaceManager}, "connects": {Place: auth.PlaceMember, Ticks: connect}, "sees": {Place: auth.PlaceMember, Ticks: append([]string{"deployables/see"}, connect...)},
		"dev": {Place: auth.PlaceMember, Ticks: []string{"pipelines/see", "deployables/see", "deployables/build"}}, "gone": {Ticks: connect},
	}}
	for _, id := range []string{"manager", "connects", "sees", "gone"} {
		people.people = append(people.people, map[string]any{"id": userConcept + ":" + id, "role": "viewer", "active": id != "gone", "primaryEmail": id + "@example.test"})
	}
	for _, source := range people.sources {
		source["hiddenFrom"] = "connects"
	}
	s.engine = e
	s.capable = func(ctx context.Context, _, verb, part string) bool {
		ac, _ := auth.AccessFromContext(ctx)
		return ac != nil && !ac.Synthetic && e.standings[memql.BareShortId(ac.UserId)].Holds(verb, part)
	}
	e.lost = true
	if err := s.tellOfEnded(instance); err == nil || p.handed != 0 || people.told("shop") {
		t.Errorf("nobody's permissions can be read: %v, and %d letters", err, p.handed)
	}
	e.lost = false
	for range 2 {
		if err := s.tellOfEnded(instance); err != nil {
			t.Fatal(err)
		}
	}
	if to := p.to(); !slices.Equal(to, []string{"connects@example.test", "manager@example.test", "owner@example.test", "sees@example.test"}) || p.handed != 4 {
		t.Errorf("the letters went to %q", to)
	}
	for _, msg := range p.taken {
		// Whoever sees no websites opens none. Every repository is under Repositories.
		if strings.Contains(msg.TextBody, "choose the website") == (msg.To == "connects@example.test") || !strings.Contains(msg.TextBody, "Package placements") {
			t.Errorf("the letter to %s says: %s", msg.To, msg.TextBody)
		}
		if !strings.Contains(msg.TextBody, "example/shop: whoever connected it may no longer connect repositories in its organization.") || strings.Contains(msg.TextBody, "technical") {
			t.Errorf("the letter says: %s", msg.TextBody)
		}
	}
}

// A connection ends when its person may no longer connect repositories, and never because that
// could not be read.
func TestAConnectionDoesNotEndForWhatWasNotRead(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	people, s, _, instance := endedSources(t)
	e := &teamOfSources{technicalPeople: people, standings: map[string]auth.Standing{"reader": {}}, lost: true}
	s.engine = e
	source := people.sources[3]
	for _, lost := range []bool{true, false} {
		e.lost = lost
		err := s.connectionStands(instance, source)
		if _, over := errors.AsType[endedConnection](err); err == nil || over == lost {
			t.Errorf("not read %v: %v", lost, err)
		}
		if noted := s.noteEnded(instance, source, err, time.Now()); lost && noted != err {
			t.Errorf("it is noted: %v", noted)
		}
	}
}

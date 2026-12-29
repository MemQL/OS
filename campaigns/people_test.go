package campaigns

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// people_test.go -- campaignPeople: an audience's people and where each
// stands, over a send's world.

// peopleWorld is a send's world whose audience letters holds a person in
// every state, r1 to r9 by when each joined.
func peopleWorld(t *testing.T) *sendWorld {
	t.Helper()
	sw := newSendWorld(t)
	sw.e.setRow("audience", audienceRow("letters", "self", nil))
	add := func(id, address, status string, confirmed bool) {
		row := sendRecipientRow(id, "self", address, status)
		row["joinedAt"], row["source"] = stepJoined.Format(time.RFC3339Nano), "signup"
		if confirmed {
			row["confirmedAt"] = stepJoined.Add(time.Hour).Format(time.RFC3339Nano)
		}
		sw.e.setRow("recipient", row)
	}
	add("r1", "ada@example.test", "subscribed", true)
	add("r2", "ben@example.test", "subscribed", false)
	add("r3", "cam@example.test", "pending", false)
	add("r4", "dee@example.test", "unsubscribed", true)
	add("r5", "eli@example.test", "bounced", true)
	add("r6", "fay@example.test", "complained", true)
	add("r7", "gus@example.test", "subscribed", true) // bounced since, by a delivery report
	add("r8", "hal@example.test", "subscribed", true) // on the list every organization shares
	add("r9", "ivy@example.test", "subscribed", true) // left, and subscribed again
	sw.e.setShared(EmailDigest("hal@example.test"), "complaint")
	sw.optOut("gus@example.test", "hard_bounce", "")
	sw.optOut("ivy@example.test", "unsubscribed", stepJoined.Format(time.RFC3339Nano))
	return sw
}

// optOut puts self's opt-out of address on the list, lifted when lifted is
// not empty.
func (sw *sendWorld) optOut(address, reason, lifted string) {
	digest := EmailDigest(address)
	sw.e.setRow("suppression", map[string]any{
		"id": "v1:campaigns:suppression:" + organizationSuppressionID("self", digest), "accountId": "v1:accounts:account:self",
		"emailDigest": digest, "reason": reason, "suppressedAt": templateStored.Format(time.RFC3339Nano), "liftedAt": lifted,
	})
}

// people runs campaignPeople as the owner.
func (sw *sendWorld) people(args map[string]any) (map[string]any, error) {
	sw.t.Helper()
	nodes, err := sw.w.handlePeople(ownerCall(), args, 0)
	if err != nil {
		return nil, err
	}
	return commandAnswer(sw.t, nodes), nil
}

func TestPeopleSaysWhereEachPersonStands(t *testing.T) {
	sw := peopleWorld(t)
	var logged bytes.Buffer
	sw.w.logger = slog.New(slog.NewTextHandler(&logged, nil))
	got, err := sw.people(map[string]any{"audienceId": "letters"})
	if err != nil {
		t.Fatal(err)
	}
	people, _ := got["people"].([]any)
	stands := map[string]string{}
	for _, p := range people {
		person := p.(map[string]any)
		stands[str(person, "recipientId")] = strings.TrimSpace(str(person, "stands") + " " + str(person, "why"))
	}
	if want := map[string]string{
		"r1": "confirmed", "r2": "unconfirmed", "r3": "pending", "r4": "unsubscribed", "r5": "bounced", "r6": "complained",
		"r7": "blocked hard_bounce", "r8": "blocked complaint", "r9": "confirmed",
	}; !reflect.DeepEqual(stands, want) {
		t.Errorf("they stand %v, want %v", stands, want)
	}
	first := people[0].(map[string]any)
	if first["email"] != "ada@example.test" || first["source"] != "signup" || first["joinedAt"] != "2028-06-01T08:00:00Z" || first["confirmedAt"] != "2028-06-01T09:00:00Z" {
		t.Errorf("the first person reads %v", first)
	}
	if got["audienceId"] != "letters" || got["name"] != "Letters" || got["next"] != "" {
		t.Errorf("answered %v", got)
	}
	if logged.Len() != 0 {
		t.Errorf("logged %q", logged.String())
	}
	if writes := sw.e.writes(); len(writes) != 0 {
		t.Errorf("a list wrote %v", writes)
	}

	one, err := sw.people(map[string]any{"audienceId": "letters", "stands": "blocked"})
	if err != nil {
		t.Fatal(err)
	}
	if people, _ := one["people"].([]any); len(people) != 2 {
		t.Errorf("the blocked are %v, want r7 and r8", people)
	}
}

func TestPeopleCountsWithoutAnAddress(t *testing.T) {
	sw := peopleWorld(t)
	got, err := sw.people(map[string]any{"audienceId": "letters", "countOnly": true})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"reason": "ok", "audienceId": "letters", "name": "Letters", "total": 9.0, "counts": map[string]any{
		"confirmed": 2.0, "unconfirmed": 1.0, "pending": 1.0, "unsubscribed": 1.0, "bounced": 1.0, "complained": 1.0, "blocked": 2.0,
	}}; !reflect.DeepEqual(got, want) {
		t.Errorf("counted %v, want %v", got, want)
	}
}

// A page is one read of the list, and the next starts where its answer says.
func TestPeopleComeAPageAtATime(t *testing.T) {
	sw := peopleWorld(t)
	page := func(cursor string, ids ...string) fakeAnswer {
		a := fakeAnswer{hasMore: cursor != "", cursor: cursor}
		for _, id := range ids {
			a.rows = append(a.rows, sw.e.row("recipient", id))
		}
		return a
	}
	roster := func(s sendStatement) bool { return s.name == "audienceRosterForSend" }
	sw.e.answerPages(roster, page("two", "r1", "r3"), page("three", "r4"), page("", "r2"))
	got, err := sw.people(map[string]any{"audienceId": "letters"})
	if err != nil || got["next"] != "two" || len(got["people"].([]any)) != 2 {
		t.Fatalf("the first page: %v, %v", got, err)
	}
	// A page nobody asked for stands on is passed over, so an answer with
	// nobody in it is the end of the list.
	got, err = sw.people(map[string]any{"audienceId": "letters", "after": "two", "stands": "unconfirmed"})
	if err != nil || got["next"] != "" || len(got["people"].([]any)) != 1 {
		t.Fatalf("the rest: %v, %v", got, err)
	}
	if asked := sw.e.statements("query audienceRosterForSend"); len(asked) != 3 {
		t.Errorf("%d pages were read, want 3", len(asked))
	}
}

func TestPeopleAreForWhoeverMayReadThem(t *testing.T) {
	discoverytest.BothWays(t, testPeopleAreForWhoeverMayReadThem)
}

func testPeopleAreForWhoeverMayReadThem(t *testing.T) {
	sw := peopleWorld(t)
	stranger := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "stranger", Role: "viewer"})
	nodes, err := sw.w.handlePeople(stranger, map[string]any{"audienceId": "letters"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := commandAnswer(t, nodes); got["reason"] != "refused" || got["people"] != nil {
		t.Errorf("a stranger was answered %v", got)
	}
	if asked := sw.e.statements("query audienceRosterForSend"); len(asked) != 0 {
		t.Errorf("a stranger's call read %v", asked)
	}

	// An opt-out list that cannot be read never reads as nobody is blocked.
	failed := errors.New("the list is away")
	sw.e.failOnce("query suppressionsByIds", failed)
	if _, err := sw.people(map[string]any{"audienceId": "letters"}); !errors.Is(err, failed) {
		t.Errorf("error = %v, want the failed read", err)
	}
	if got, err := sw.people(map[string]any{"audienceId": "letters", "stands": "happy"}); err != nil || got["reason"] != "refused" {
		t.Errorf("a state nobody stands in: %v, %v", got, err)
	}
}

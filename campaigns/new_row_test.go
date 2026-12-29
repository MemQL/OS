package campaigns

// new_row_test.go -- a record is only made where none is stored, whatever the
// caller was shown under its id, and only by somebody who may read the app there.

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

const notNew = "This cannot be saved under this id."

// makes are the four calls that make a record under an id of the caller's, each
// with the query that reads it, its lock and a stored record to lose.
var makes = map[string]struct {
	query, lock, id string
	save            func(*saveWorld) error
	stored          map[string]any
}{
	"a list": {"audienceById", "campaign-audience:letters", "v1:campaigns:audience:letters",
		func(sw *saveWorld) error { _, err := sw.saveAudience(saveAudienceArgs()); return err },
		map[string]any{"name": "Members", "confirmation": "required", "status": "archived"}},
	"a template": {"templateById", "campaign-template:t1", "v1:campaigns:template:t1",
		func(sw *saveWorld) error { _, err := sw.save(saveTemplateArgs(readyContent())); return err },
		storedTemplateRow("t1", "ready", nil)},
	"a series": {"journeyById", journeyLock("j1"), "v1:campaigns:journey:j1",
		func(sw *saveWorld) error { _, err := sw.saveJourney(journeyArgs()); return err },
		storedJourneyRow("j1", "self", "active", nil)},
	"a sender": {"senderIdentityById", "campaign-sender:news", "v1:campaigns:senderIdentity:news",
		func(sw *saveWorld) error { _, err := sw.saveSender(saveSenderArgs()); return err },
		senderRow("news", "self", "old@example.test", "Old", "disabled")},
}

func TestARecordIsOnlyMadeWhereNoneIsStored(t *testing.T) {
	discoverytest.BothWays(t, testARecordIsOnlyMadeWhereNoneIsStored)
}

func testARecordIsOnlyMadeWhereNoneIsStored(t *testing.T) {
	needsRead := without(forbidden("campaign read permission is required in this organization"), "see").Error()
	lost := errors.New("the database is unreachable")
	noRead := func(_, verb, resource string) bool { return verb != auth.VerbRead || resource != appResource }
	for what, m := range makes {
		for name, c := range map[string]struct {
			account string // of the stored record, "" for none
			world   func(*saveWorld)
			want    string // "" makes the record
		}{
			"none is stored":                  {},
			"one of the organization":         {account: "self", want: notNew},
			"one of another organization":     {account: "client-b", want: notNew},
			"one, and they may not read":      {account: "self", world: func(sw *saveWorld) { sw.capable = noRead }, want: needsRead},
			"none, and they may not read":     {world: func(sw *saveWorld) { sw.capable = noRead }, want: needsRead},
			"one, and nobody can tell":        {account: "self", world: func(sw *saveWorld) { sw.engine.unreadAsInstance = map[string]error{m.query: lost} }, want: lost.Error()},
			"none, and nobody can tell of it": {world: func(sw *saveWorld) { sw.engine.unreadAsInstance = map[string]error{m.query: lost} }, want: lost.Error()},
		} {
			t.Run(what+", "+name, func(t *testing.T) {
				sw := newSaveWorld(t)
				sw.journeyResourcesIn("self")
				delete(sw.engine.rows, m.id)
				var before map[string]any
				if c.account != "" {
					row := maps.Clone(m.stored)
					row["id"], row["accountId"] = m.id, "v1:accounts:account:"+c.account
					sw.engine.setRow(row)
					sw.engine.hidden = map[string]bool{m.id: true}
					before = maps.Clone(row)
				}
				if c.world != nil {
					c.world(sw)
				}
				err := m.save(sw)
				if c.want == "" {
					if err != nil || len(sw.engine.writes()) != 1 {
						t.Fatalf("answered %v after %d writes, want it made", err, len(sw.engine.writes()))
					}
				} else {
					if err == nil || !strings.Contains(err.Error(), c.want) {
						t.Errorf("answered %v, want %q", err, c.want)
					}
					if writes := sw.engine.writes(); len(writes) != 0 {
						t.Errorf("wrote %v", writes)
					}
					if c.want == needsRead && !errors.Is(err, memql.ErrCapabilityNotHeld) || c.want == notNew && !errors.Is(err, memql.ErrInvalidArgument) {
						t.Errorf("%v is told as something else", err)
					}
				}
				if before != nil && !reflect.DeepEqual(sw.engine.rows[m.id], before) {
					t.Errorf("the stored record is now %v, want %v", sw.engine.rows[m.id], before)
				}
				locks := []string{m.lock}
				if auth.PlacesDecide() && c.want == needsRead && m.lock != "campaign-template:t1" {
					locks = nil // refused before it
				}
				if keys, held := sw.gate.snapshot(); held != 0 || !reflect.DeepEqual(keys, locks) {
					t.Errorf("took the locks %v, %d still held", keys, held)
				}
			})
		}
	}
}

// The same holds for what the app makes under an id of its own: the binding of a
// site, a newsletter, and a person added by hand.
func TestWhatTheAppNamesItselfIsOnlyMadeWhereNoneIsStored(t *testing.T) {
	discoverytest.BothWays(t, testWhatTheAppNamesItselfIsOnlyMadeWhereNoneIsStored)
}

func testWhatTheAppNamesItselfIsOnlyMadeWhereNoneIsStored(t *testing.T) {
	const other = "v1:identity:user:somebody-else"
	t.Run("a binding", func(t *testing.T) {
		nw := newNewsletterWorld(t)
		nw.setBinding(newsletterBindingRow(nil))
		nw.hidden = "query newsletterForSite"
		if _, err := nw.configure(newsletterArgs(func(map[string]any) {})); err == nil || err.Error() != notNew {
			t.Errorf("answered %v, want %q", err, notNew)
		}
		if writes := nw.writes(); len(writes) != 0 {
			t.Errorf("wrote %v", writes)
		}
	})
	t.Run("a newsletter", func(t *testing.T) {
		sg := newSendingWorld(t)
		confirm := str(sg.ask(""), "confirm")
		sg.e.setRow("journey", storedJourneyRow(newsletterJourneyID("self", "t1"), "self", "active", map[string]any{"ownerUserId": other}))
		if got := sg.ask(confirm); got["reason"] != "refused" || got["message"] != notNew {
			t.Errorf("answered %v, want refused as %q", got, notNew)
		}
		if writes := sg.e.writes(); len(writes) != 0 {
			t.Errorf("wrote %v", writes)
		}
	})
	t.Run("a person", func(t *testing.T) {
		sw := addingWorld(t)
		id := newsletterRecipientID(newsletterSignupID("letters", "new.person@example.test"))
		row := sendRecipientRow(id, "self", "new.person@example.test", "unsubscribed")
		row["ownerUserId"], row["audienceId"] = other, "letters"
		sw.e.setRow("recipient", row)
		says := notNew
		if auth.PlacesDecide() { // whoever adds people may read all of them
			says = addOptedOut
		}
		if got, err := sw.add(nil); err != nil || got["reason"] != "refused" || got["message"] != says {
			t.Errorf("answered %v, %v, want refused as %q", got, err, says)
		}
		if wrote := sw.written(); len(wrote) != 0 {
			t.Errorf("wrote %v", wrote)
		}
	})
}

// runsAsInstance reports whether ctx is the instance's own work.
func runsAsInstance(ctx context.Context) bool {
	ac, _ := auth.AccessFromContext(ctx)
	return ac != nil && ac.Synthetic
}

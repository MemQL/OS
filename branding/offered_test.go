package branding

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// offer creates a kit named name, offered or not, through the catalog's own
// operation.
func (c *catalog) offer(t *testing.T, name string, offered bool) kit {
	t.Helper()
	made, err := c.create(map[string]any{"accountId": c.starter.AccountID, "name": name, "light": harborLight, "dark": harborDark, "offered": offered})
	if err != nil {
		t.Fatal(err)
	}
	return made[0]
}

// setOffered sets whether k is offered, through the catalog's own update.
func (c *catalog) setOffered(t *testing.T, k kit, offered bool) kit {
	t.Helper()
	got, err := c.update(map[string]any{"accountId": c.starter.AccountID, "kitId": k.ID, "expectedRevision": k.Revision, "name": k.Name, "light": k.Light, "dark": k.Dark, "offered": offered})
	if err != nil {
		t.Fatal(err)
	}
	return got[0]
}

func storedOffered(t *testing.T, rows *memoryRows, id string) any {
	t.Helper()
	rows.mu.Lock()
	defer rows.mu.Unlock()
	return rows.rows[kitConcept][id]["offered"]
}

func TestAKitIsNotOfferedUnlessMarked(t *testing.T) {
	c, rows, _ := newTestCatalog(t, testAccount)
	k := c.newKit(t, "Harbor")
	if k.Offered || storedOffered(t, rows, k.ID) != false {
		t.Fatalf("a new kit is offered: %v, stored %v", k.Offered, storedOffered(t, rows, k.ID))
	}
	if row := c.row(k); row["offered"] != false {
		t.Fatalf("the kit's answer says offered %v", row["offered"])
	}
}

func TestTheOwnerMarksAndUnmarksAKit(t *testing.T) {
	c, rows, _ := newTestCatalog(t, testAccount)
	k := c.offer(t, "Harbor", true)
	if !k.Offered || storedOffered(t, rows, k.ID) != true || c.row(k)["offered"] != true {
		t.Fatalf("created offered, got %v, stored %v", k.Offered, storedOffered(t, rows, k.ID))
	}
	k = c.setOffered(t, k, false)
	if k.Offered || storedOffered(t, rows, k.ID) != false {
		t.Fatalf("unmarked, got %v, stored %v", k.Offered, storedOffered(t, rows, k.ID))
	}
	k = c.setOffered(t, k, true)
	if !k.Offered || storedOffered(t, rows, k.ID) != true {
		t.Fatalf("marked again, got %v, stored %v", k.Offered, storedOffered(t, rows, k.ID))
	}
	// An update that does not say keeps what was set.
	got, err := c.update(map[string]any{"accountId": testAccount, "kitId": k.ID, "expectedRevision": k.Revision, "name": "Harbor Night", "light": harborLight, "dark": harborDark})
	if err != nil {
		t.Fatal(err)
	}
	if !got[0].Offered || storedOffered(t, rows, k.ID) != true {
		t.Fatalf("an update without offered unmarked the kit")
	}
	// The revision keeps it too.
	back, err := c.readRevision(k.ID, got[0].Revision)
	if err != nil || !back.Offered {
		t.Fatalf("the revision lost offered: %v, %v", back.Offered, err)
	}
}

func TestOfferedMustBeTrueOrFalse(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	for _, bad := range []any{"true", 1, map[string]any{}} {
		_, err := c.create(map[string]any{"accountId": testAccount, "name": "Harbor", "light": harborLight, "dark": harborDark, "offered": bad})
		if !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("offered %#v: %v", bad, err)
		}
	}
}

func TestOnlyWhoMayChangeAKitMarksIt(t *testing.T) {
	discoverytest.BothWays(t, testOnlyWhoMayChangeAKitMarksIt)
}

func testOnlyWhoMayChangeAKitMarksIt(t *testing.T) {
	for _, op := range operations {
		if (op.name == "create" || op.name == "update") && !op.write {
			t.Errorf("%s is not a change, so anyone who may read could mark a kit", op.name)
		}
	}
	accounts := []memql.PersonAccount{{AccountID: "self", Primary: true, Role: "developer"}}
	if _, err := memberAccount(accounts, testAccount, auth.RoleDeveloper, true); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatalf("a developer may change a kit: %v", err)
	}
}

func TestAKitOfAnotherAccountOrArchivedCannotBeMarked(t *testing.T) {
	const other = "v1:accounts:account:other"
	mine, rows, files := newTestCatalog(t, testAccount)
	theirs := &catalog{ctx: t.Context(), rows: rows, files: files, hold: &testGate{}, starter: starterKit(other, "Example")}
	if err := theirs.loadDefault(); err != nil {
		t.Fatal(err)
	}
	k := theirs.newKit(t, "Harbor")
	if _, err := mine.update(map[string]any{"accountId": testAccount, "kitId": k.ID, "expectedRevision": k.Revision, "name": k.Name, "light": k.Light, "dark": k.Dark, "offered": true}); !errors.Is(err, unavailable) {
		t.Fatalf("marked a kit of another account: %v", err)
	}
	if storedOffered(t, rows, k.ID) != false {
		t.Fatal("the other account's kit changed")
	}
	gone := mine.newKit(t, "Cove")
	if _, err := mine.remove(map[string]any{"accountId": testAccount, "kitId": gone.ID, "expectedRevision": gone.Revision}); err != nil {
		t.Fatal(err)
	}
	rows.mu.Lock()
	archived := text(rows.rows[kitConcept][gone.ID], "revision")
	rows.mu.Unlock()
	if _, err := mine.update(map[string]any{"accountId": testAccount, "kitId": gone.ID, "expectedRevision": archived, "name": "Cove", "light": harborLight, "dark": harborDark, "offered": true}); !errors.Is(err, unavailable) {
		t.Fatalf("marked an archived kit: %v", err)
	}
}

func TestAnAccountOffersAtMostElevenKitsBesideOne(t *testing.T) {
	c, rows, _ := newTestCatalog(t, testAccount)
	for i := range 11 {
		c.offer(t, fmt.Sprintf("Kit %02d", i), true)
	}
	plain := c.newKit(t, "Plain")
	before := rows.written()
	_, err := c.create(map[string]any{"accountId": testAccount, "name": "Twelfth", "light": harborLight, "dark": harborDark, "offered": true})
	if !errors.Is(err, memql.ErrInvalidArgument) || !strings.Contains(err.Error(), "11") {
		t.Fatalf("a twelfth offered kit: %v", err)
	}
	_, err = c.update(map[string]any{"accountId": testAccount, "kitId": plain.ID, "expectedRevision": plain.Revision, "name": "Plain", "light": harborLight, "dark": harborDark, "offered": true})
	if !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("marking a twelfth kit: %v", err)
	}
	if after := rows.written(); !slices.Equal(after, before) {
		t.Fatalf("a refused mark wrote %v", after[len(before):])
	}
	// A kit not offered is still made and changed.
	c.newKit(t, "Another")
}

func TestOfferedToIsKeptOutOfAnswers(t *testing.T) {
	c, rows, _ := newTestCatalog(t, testAccount)
	k := c.offer(t, "Harbor", true)
	if got := text(rows.rows[kitConcept][k.ID], "offeredTo"); got != testAccount {
		t.Fatalf("stored offeredTo %q", got)
	}
	if _, ok := c.row(k)["offeredTo"]; ok {
		t.Fatal("a kit's answer carries offeredTo")
	}
	made, err := c.create(map[string]any{"accountId": testAccount, "name": "Cove", "light": harborLight, "dark": harborDark, "offeredTo": testAccount})
	if err != nil || text(rows.rows[kitConcept][made[0].ID], "offeredTo") != "" {
		t.Fatalf("offeredTo was taken as an argument: %v", err)
	}
}

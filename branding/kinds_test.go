package branding

import (
	"testing"
)

// A kit as Branding answers with it carries the kind's title and holds a
// boolean in its state field: true for the account's default alone.
// Selecting another default moves that state, and an archived kit, whose
// archiving the kind calls final, is neither listed, read nor changed again.
func TestTheKitKindFollowsItsRows(t *testing.T) {
	if len(objectKinds) != 1 || len(objectKinds[0].States) != 1 {
		t.Fatal("Branding declares no kit with a state")
	}
	k := objectKinds[0]
	c, _, _ := newTestCatalog(t, testAccount)
	light, dark := starterModes()
	var made []kit
	for _, name := range []string{"Ocean", "Forest"} {
		kits, err := c.create(map[string]any{"accountId": testAccount, "name": name, "light": light, "dark": dark})
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, kits[0])
	}
	ocean, forest := made[0], made[1]
	isDefault := func(id string) bool {
		t.Helper()
		kits, err := c.resolve(map[string]any{"accountId": testAccount, "kitId": id})
		if err != nil || len(kits) != 1 {
			t.Fatalf("read %s: %v", id, err)
		}
		row := c.row(kits[0])
		if name, _ := row[k.Title].(string); name == "" {
			t.Fatalf("a kit's row has no %s: %v", k.Title, row)
		}
		state, ok := row[k.States[0].Field].(bool)
		if !ok {
			t.Fatalf("a kit's %s is %T", k.States[0].Field, row[k.States[0].Field])
		}
		return state
	}
	if !isDefault(c.starter.ID) || isDefault(ocean.ID) || isDefault(forest.ID) {
		t.Fatal("the starter is not the only default")
	}
	c.choose(t, ocean)
	if isDefault(c.starter.ID) || !isDefault(ocean.ID) {
		t.Fatal("selecting the default did not move it")
	}

	archived, err := c.remove(map[string]any{"accountId": testAccount, "kitId": forest.ID, "expectedRevision": forest.Revision})
	if err != nil || len(archived) != 1 {
		t.Fatal(err)
	}
	latest := archived[0].Revision
	listed, err := c.list(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, listedKit := range listed {
		if listedKit.ID == forest.ID {
			t.Error("an archived kit is listed")
		}
	}
	if _, err := c.resolve(map[string]any{"accountId": testAccount, "kitId": forest.ID}); err == nil {
		t.Error("an archived kit is read")
	}
	if _, err := c.selectDefault(map[string]any{"accountId": testAccount, "kitId": forest.ID, "expectedDefaultId": c.selected}); err == nil {
		t.Error("an archived kit became the default")
	}
	if _, err := c.update(map[string]any{"accountId": testAccount, "kitId": forest.ID, "expectedRevision": latest, "name": "Forest", "light": light, "dark": dark}); err == nil {
		t.Error("an archived kit was edited")
	}
	if _, err := c.remove(map[string]any{"accountId": testAccount, "kitId": forest.ID, "expectedRevision": latest}); err == nil {
		t.Error("an archived kit was archived again")
	}
}

package wholesale

// settings_test.go -- setting a store up: who may, which row it writes, whose
// the row is, and what it is fenced on.

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/wholesale/fields"
)

// asAnOperator is one of the cluster's operators, signed in.
func asAnOperator() context.Context {
	return auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "v1:identity:user:operator-1", Role: auth.RoleAdmin})
}

// asAWriter is a signed-in writer: not one of the cluster's operators.
func asAWriter() context.Context {
	return auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "v1:identity:user:writer-1", Role: auth.RoleWriter})
}

// asInternalCode is trusted server code.
func asInternalCode() context.Context {
	return auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(context.Background(), "wholesale-test"))
}

// setUp is a call of the settings builtin.
func setUp(store, site string, open bool) map[string]any {
	return map[string]any{"storeId": store, "siteId": site, "applicationsOpen": open}
}

// siteRow is a site serving one store.
func siteRow(id, owner, account, store string) map[string]any {
	return map[string]any{"id": "v1:deployables:site:" + id, "ownerUserId": owner, "accountId": account,
		"binding": map[string]any{"storeId": store}}
}

// One row per store, at the bare store id: a second set-up of a store is a
// new version of its one row, and two stores never share one.
func TestSettingsAreOneRowPerStore(t *testing.T) {
	f := newEngine()
	f.answer(t, "siteById", siteArgs(theSite), aSite())
	f.answer(t, "siteById", siteArgs("site-dev"), siteRow("site-dev", theOwner, theAccount, "store-dev"))
	p := providerOn(f)
	for _, c := range []map[string]any{setUp(theStore, theSite, true), setUp(theStore, theSite, false), setUp("store-dev", "site-dev", true)} {
		if _, err := p.setSettings(asAnOperator(), c, 0); err != nil {
			t.Fatal(err)
		}
	}
	writes := f.writes(t)
	if len(writes) != 3 {
		t.Fatalf("%d writes, want 3", len(writes))
	}
	first, second, dev := writes[0].args, writes[1].args, writes[2].args
	if first["settingsId"] != theStore || second["settingsId"] != theStore || dev["settingsId"] != "store-dev" {
		t.Fatalf("written at %v, %v and %v, want the bare store ids", first["settingsId"], second["settingsId"], dev["settingsId"])
	}
	if first["applicationsOpen"] != true || second["applicationsOpen"] != false || dev["storeId"] != "store-dev" {
		t.Fatalf("wrote %v, %v and %v", first, second, dev)
	}
}

// Only the cluster's operators and trusted server code set a store up. Anyone
// else is refused before anything is read, and an existing row keeps its
// owner, never moved to whoever wrote.
func TestSettingsAreSetByAnOperatorOrInternalOriginOnly(t *testing.T) {
	refused := newEngine()
	_, err := providerOn(refused).setSettings(asAWriter(), setUp(theStore, theSite, true), 0)
	if err == nil || err.Error() != "wholesale: a store's wholesale settings are set by the cluster's operators" {
		t.Fatalf("a writer setting a store up: %v", err)
	}
	if len(refused.calls) != 0 {
		t.Fatalf("a refused call ran %d statements, want none", len(refused.calls))
	}
	for name, ctx := range map[string]context.Context{"an operator": asAnOperator(), "internal code": asInternalCode()} {
		f := newEngine()
		f.answer(t, "siteById", siteArgs(theSite), aSite())
		existing := openSettings()
		existing["ownerUserId"] = "owner-1"
		f.answer(t, "wholesaleSettingsById", settingsOf(theStore), existing)
		if _, err := providerOn(f).setSettings(ctx, setUp(theStore, theSite, false), 0); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := f.only(t, "setWholesaleSettingsRow").args["ownerUserId"]; got != theOwner {
			t.Fatalf("%s moved the settings to %v; the existing owner stays", name, got)
		}
	}
}

// The set-up's own refusals, before anything is written.
func TestOnlyAnOperatorOrInternalOriginSetsUpAStore(t *testing.T) {
	f := newEngine()
	f.answer(t, "siteById", siteArgs("site-2"), siteRow("site-2", "v1:identity:user:owner-2", "v1:accounts:account:client-b", theStore))
	f.answer(t, "siteById", siteArgs("site-x"), siteRow("site-x", theOwner, theAccount, "store-other"))
	p := providerOn(f)
	if _, err := p.setSettings(asAWriter(), setUp(theStore, "site-2", true), 0); err == nil {
		t.Fatal("a writer set a store up")
	}
	f.noWrite(t, "a writer")

	kind, receipt := receiptOf(t)(p.setSettings(asAnOperator(), setUp(theStore, "site-2", false), 0))
	wrote := f.only(t, "setWholesaleSettingsRow").args
	want := map[string]any{"settingsId": theStore, "ownerUserId": "v1:identity:user:owner-2", "storeId": theStore,
		"siteId": "site-2", "accountId": "v1:accounts:account:client-b", "applicationsOpen": false}
	if !reflect.DeepEqual(wrote, want) {
		t.Fatalf("the set-up through site-2 wrote %v, want %v", wrote, want)
	}
	if kind != "wholesale:settings:written" || !reflect.DeepEqual(receipt, map[string]any{"settingsId": theStore, "storeId": theStore,
		"siteId": "site-2", "accountId": "v1:accounts:account:client-b", "applicationsOpen": false}) {
		t.Fatalf("the receipt is %s %v", kind, receipt)
	}

	f = newEngine()
	f.answer(t, "siteById", siteArgs("site-x"), siteRow("site-x", theOwner, theAccount, "store-other"))
	_, err := providerOn(f).setSettings(asAnOperator(), setUp(theStore, "site-x", true), 0)
	if err == nil || !strings.Contains(err.Error(), `site "site-x" is not bound to store "store-live"`) {
		t.Fatalf("a set-up through a site that does not serve the store: %v", err)
	}
	f.noWrite(t, "a site that does not serve the store")
}

// A new store's settings are its site's: the site's owner and account, in
// canonical form, and the site's id. A site that cannot own them is refused.
func TestANewStoresSettingsAreOwnedByItsSitesOwner(t *testing.T) {
	for _, c := range []struct {
		name    string
		site    map[string]any
		args    map[string]any
		refusal string
	}{
		{"the named site", siteRow(theSite, "owner-2", "client-b", theStore), setUp(theStore, theSite, true), ""},
		{"no site named", aSite(), map[string]any{"storeId": theStore, "applicationsOpen": true}, "siteId is required"},
		{"no store named", aSite(), map[string]any{"siteId": theSite, "applicationsOpen": true}, "storeId is required; settings are per store"},
		{"no switch", aSite(), map[string]any{"storeId": theStore, "siteId": theSite, "applicationsOpen": "yes"}, "applicationsOpen must be a bool"},
		{"a site the caller cannot read", nil, setUp(theStore, theSite, true), `site "site-1" is not readable by this caller`},
		{"a site that names no owner", siteRow(theSite, "", theAccount, theStore), setUp(theStore, theSite, true), "names no owner"},
		{"a site of no account", siteRow(theSite, theOwner, "", theStore), setUp(theStore, theSite, true), "belongs to no organization"},
	} {
		f := newEngine()
		if c.site != nil {
			f.answer(t, "siteById", siteArgs(theSite), c.site)
		}
		_, err := providerOn(f).setSettings(asAnOperator(), c.args, 0)
		if c.refusal != "" {
			if err == nil || !strings.Contains(err.Error(), c.refusal) {
				t.Fatalf("%s: %v, want %q", c.name, err, c.refusal)
			}
			f.noWrite(t, c.name)
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		row := f.only(t, "setWholesaleSettingsRow").args
		if row["ownerUserId"] != "v1:identity:user:owner-2" || row["accountId"] != "v1:accounts:account:client-b" || row["siteId"] != theSite {
			t.Fatalf("%s: the row is %v", c.name, row)
		}
	}
}

// An owner copied from another row is stored in the form the read predicate
// matches: a new row's from its site, and an existing row's own, whatever
// form they were held in.
func TestACopiedOwnerIsStoredInTheFormTheReadPredicateMatches(t *testing.T) {
	f := newEngine()
	f.answer(t, "siteById", siteArgs("site-new"), siteRow("site-new", "owner-2", theAccount, "store-new"))
	if _, err := providerOn(f).setSettings(asAnOperator(), setUp("store-new", "site-new", true), 0); err != nil {
		t.Fatal(err)
	}
	if got := f.only(t, "setWholesaleSettingsRow").args["ownerUserId"]; got != "v1:identity:user:owner-2" {
		t.Fatalf("the new row's owner = %v, want v1:identity:user:owner-2", got)
	}

	f = newEngine()
	f.answer(t, "siteById", siteArgs(theSite), aSite())
	existing := openSettings()
	existing["ownerUserId"] = " owner-1 "
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), existing)
	if _, err := providerOn(f).setSettings(asAnOperator(), setUp(theStore, theSite, true), 0); err != nil {
		t.Fatal(err)
	}
	if got := f.only(t, "setWholesaleSettingsRow").args["ownerUserId"]; got != theOwner {
		t.Fatalf("the kept owner = %v, want %s", got, theOwner)
	}
}

// The row that decides whose the settings are is read, as the system, at the
// id the write then goes to, whichever form the store was named in.
func TestTheSettingsOwnerIsReadAtTheIdTheWriteGoesTo(t *testing.T) {
	f := newEngine()
	f.answer(t, "siteById", siteArgs(theSite), aSite())
	existing := openSettings()
	existing["ownerUserId"] = "owner-1"
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), existing)
	if _, err := providerOn(f).setSettings(asAnOperator(), setUp("v1:deployables:store:"+theStore, theSite, false), 0); err != nil {
		t.Fatal(err)
	}
	reads := f.reads("wholesaleSettingsById")
	if len(reads) != 1 || reads[0].stmt != rendered(t, "query wholesaleSettingsById", settingsOf(theStore)) ||
		actorOf(reads[0].ctx) != "system:wholesale:checks" {
		t.Fatalf("the settings were read as %+v, want once, at %s, as the system", reads, theStore)
	}
	w := f.only(t, "setWholesaleSettingsRow")
	if w.args["settingsId"] != theStore || w.args["ownerUserId"] != theOwner {
		t.Fatalf("written %v, want the row read and its owner", w.args)
	}
	if got, _ := w.ctx.Value(permitKey{}).(permit); got != (permit{mutation: "setWholesaleSettingsRow", concept: settingsConcept, id: theStore}) {
		t.Fatalf("written under the permit %+v", got)
	}
}

// A site of another account than the one the store's settings are tied to is
// refused, whichever form the store is named in. Nothing but the site and the
// store's settings is read to refuse it.
func TestASiteOfAnotherOrganizationIsRefusedOnTheStoresSettings(t *testing.T) {
	for _, store := range []string{theStore, "v1:deployables:store:" + theStore} {
		f := newEngine()
		f.answer(t, "siteById", siteArgs("site-s"), siteRow("site-s", "v1:identity:user:owner-2", "v1:accounts:account:client-b", theStore))
		f.answer(t, "wholesaleSettingsById", settingsOf(theStore), openSettings())
		_, err := providerOn(f).setSettings(asAnOperator(), setUp(store, "site-s", false), 0)
		if !errors.Is(err, errAnotherOrganization) {
			t.Fatalf("store named %q: %v, want the site refused as of another organization", store, err)
		}
		f.noWrite(t, store)
		for _, q := range f.queried() {
			if q != "siteById" && q != "wholesaleSettingsById" {
				t.Errorf("store named %q: refusing read %s", store, q)
			}
		}
	}
}

// A set-up naming a site of another owner than the store's settings is refused:
// the row keeps its owner, so it is tied only to a site of that owner.
func TestASetUpNamingAnotherOwnersSiteIsRefused(t *testing.T) {
	f := newEngine()
	f.answer(t, "siteById", siteArgs("site-2"), siteRow("site-2", "v1:identity:user:owner-2", theAccount, theStore))
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), openSettings())
	_, err := providerOn(f).setSettings(asAnOperator(), setUp(theStore, "site-2", true), 0)
	if err == nil || err.Error() != AnotherOwnerSentence {
		t.Fatalf("a set-up through another owner's site: %v", err)
	}
	f.noWrite(t, "another owner's site")
}

// A store named in its canonical form reaches its one row, at the bare id,
// set up or not yet.
func TestTheCanonicalFormOfAStoreIdReachesItsOneSettingsRow(t *testing.T) {
	canonical := "v1:deployables:store:" + theStore
	for name, existing := range map[string]map[string]any{"a store set up": openSettings(), "a new store": nil} {
		f := newEngine()
		f.answer(t, "siteById", siteArgs(theSite), aSite())
		if existing != nil {
			f.answer(t, "wholesaleSettingsById", settingsOf(theStore), existing)
		}
		if _, err := providerOn(f).setSettings(asAnOperator(), setUp(canonical, theSite, true), 0); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		w := f.only(t, "setWholesaleSettingsRow")
		if w.args["settingsId"] != theStore || w.args["storeId"] != theStore {
			t.Fatalf("%s: written %v, want the bare id's row and form", name, w.args)
		}
		if !memql.HasRowVersionFence(w.ctx, settingsConcept, theStore) {
			t.Fatalf("%s: not fenced on the row it read", name)
		}
	}
}

// A set-up is fenced on what it read: an existing row on its version, a new
// one on the row being absent. One that loses its fence asks to reload; a row
// with no version to save against is refused.
func TestASetUpIsFencedOnWhatItRead(t *testing.T) {
	for name, existing := range map[string]map[string]any{"an existing row": openSettings(), "no row": nil} {
		f := newEngine()
		f.answer(t, "siteById", siteArgs(theSite), aSite())
		if existing != nil {
			f.answer(t, "wholesaleSettingsById", settingsOf(theStore), existing)
		}
		if _, err := providerOn(f).setSettings(asAnOperator(), setUp(theStore, theSite, false), 0); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !memql.HasRowVersionFence(f.only(t, "setWholesaleSettingsRow").ctx, settingsConcept, theStore) {
			t.Fatalf("%s: the set-up was not fenced on what it read", name)
		}
	}

	lost := newEngine()
	lost.answer(t, "siteById", siteArgs(theSite), aSite())
	lost.answer(t, "wholesaleSettingsById", settingsOf(theStore), openSettings())
	lost.writeErr = memql.ErrRowVersionChanged
	if _, err := providerOn(lost).setSettings(asAnOperator(), setUp(theStore, theSite, true), 0); err == nil || err.Error() != ChangedWhileEditingSentence {
		t.Fatalf("a set-up that lost its fence: %v", err)
	}

	unversioned := newEngine()
	unversioned.answer(t, "siteById", siteArgs(theSite), aSite())
	row := openSettings()
	delete(row, "createdAt")
	unversioned.answer(t, "wholesaleSettingsById", settingsOf(theStore), row)
	if _, err := providerOn(unversioned).setSettings(asAnOperator(), setUp(theStore, theSite, true), 0); err == nil ||
		!strings.Contains(err.Error(), "carry no version to save against") {
		t.Fatalf("a row with no version: %v", err)
	}
	unversioned.noWrite(t, "a row with no version")
}

// declarationOfWrite is the declaration a settings write holds, in its stored
// form.
func declarationOfWrite(t *testing.T, w ranWrite) []map[string]any {
	t.Helper()
	decl, err := fields.Parse(w.args["applicationFields"])
	if err != nil {
		t.Fatalf("the write's applicationFields: %v", err)
	}
	return fields.Values(decl)
}

// A set-up that names no fields keeps the declaration the store's row holds,
// so closing a store does not drop the fields it asks for. Fields named are
// stored whole, in their stored form; an empty list clears them; a store with
// no row and no fields named writes none.
func TestTheSettingsKeepTheirFieldsUnlessGiven(t *testing.T) {
	stored := []map[string]any{
		{"name": "segment", "required": true, "enum": []string{"A", "B"}},
		{"name": "branches", "numeric": true, "minimum": 1, "maximum": 9999},
	}
	withFields := func(t *testing.T) *fakeEngine {
		f := newEngine()
		f.answer(t, "siteById", siteArgs(theSite), aSite())
		existing := openSettings()
		existing["applicationFields"] = asStored(t, stored...)
		f.answer(t, "wholesaleSettingsById", settingsOf(theStore), existing)
		return f
	}

	kept := withFields(t)
	if _, err := providerOn(kept).setSettings(asAnOperator(), setUp(theStore, theSite, false), 0); err != nil {
		t.Fatal(err)
	}
	if got := declarationOfWrite(t, kept.only(t, "setWholesaleSettingsRow")); !reflect.DeepEqual(got, stored) {
		t.Fatalf("closing the store wrote the fields %v, want the stored %v", got, stored)
	}

	given := withFields(t)
	args := setUp(theStore, theSite, true)
	args["fields"] = []any{
		map[string]any{"name": "notes", "maxLength": int64(400)},
		map[string]any{"name": "taxId", "maxLength": int64(20), "sealed": true, "required": false},
	}
	if _, err := providerOn(given).setSettings(asAnOperator(), args, 0); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{{"name": "notes", "maxLength": 400}, {"name": "taxId", "maxLength": 20, "sealed": true}}
	if got := declarationOfWrite(t, given.only(t, "setWholesaleSettingsRow")); !reflect.DeepEqual(got, want) {
		t.Fatalf("fields named wrote %v, want %v", got, want)
	}

	cleared := withFields(t)
	args = setUp(theStore, theSite, true)
	args["fields"] = []any{}
	if _, err := providerOn(cleared).setSettings(asAnOperator(), args, 0); err != nil {
		t.Fatal(err)
	}
	if got, ok := cleared.only(t, "setWholesaleSettingsRow").args["applicationFields"].([]any); !ok || len(got) != 0 {
		t.Fatalf("an empty list wrote applicationFields %#v, want an empty list", got)
	}

	fresh := newEngine()
	fresh.answer(t, "siteById", siteArgs(theSite), aSite())
	if _, err := providerOn(fresh).setSettings(asAnOperator(), setUp(theStore, theSite, true), 0); err != nil {
		t.Fatal(err)
	}
	if v, ok := fresh.only(t, "setWholesaleSettingsRow").args["applicationFields"]; ok {
		t.Fatalf("a new store with no fields named wrote applicationFields %v", v)
	}
}

// A declaration that breaks a rule is refused, naming the field, before
// anything is read or written.
func TestABrokenDeclarationIsRefusedBeforeAnyRead(t *testing.T) {
	for name, decl := range map[string]any{
		"a stamped name":  []any{map[string]any{"name": "storeId"}},
		"a pack field":    []any{map[string]any{"name": "companyName"}},
		"an unknown key":  []any{map[string]any{"name": "notes", "sealedd": true}},
		"a sealed number": []any{map[string]any{"name": "notes", "numeric": true, "minimum": int64(1), "maximum": int64(2), "sealed": true}},
		"not a list":      map[string]any{"name": "notes"},
	} {
		f := newEngine()
		f.answer(t, "siteById", siteArgs(theSite), aSite())
		args := setUp(theStore, theSite, true)
		args["fields"] = decl
		_, err := providerOn(f).setSettings(asAnOperator(), args, 0)
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		if len(f.calls) != 0 {
			t.Errorf("%s: ran %d statements, want none", name, len(f.calls))
		}
	}
	f := newEngine()
	args := setUp(theStore, theSite, true)
	args["fields"] = []any{map[string]any{"name": "storeId"}}
	if _, err := providerOn(f).setSettings(asAnOperator(), args, 0); err == nil || !strings.Contains(err.Error(), `"storeId"`) {
		t.Fatalf("a stamped name: refused with %v, want the field named", err)
	}
}

package wholesale

// settings_test.go -- setting a store up: who may, which row it writes, whose
// the row is, and what it is fenced on.

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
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
		"siteId": "site-2", "accountId": "v1:accounts:account:client-b", "applicationsOpen": false, "teamEmail": "", "teamSenderId": ""}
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

// The set-up reads the site as the caller, so a site the caller cannot see is
// refused, and the store's settings as the system, which no caller may read;
// it writes as the caller, at internal origin, under the app's permit.
func TestTheSetUpReadsTheSiteAsTheCallerAndWritesAsTheCaller(t *testing.T) {
	f := newEngine()
	f.answer(t, "siteById", siteArgs(theSite), aSite())
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), openSettings())
	if _, err := providerOn(f).setSettings(asAnOperator(), setUp(theStore, theSite, true), 0); err != nil {
		t.Fatal(err)
	}
	const operator = "v1:identity:user:operator-1"
	sites := f.reads("siteById")
	if len(sites) != 1 || actorOf(sites[0].ctx) != operator {
		t.Fatalf("the site was read as %+v, want once, as the operator %q", sites, operator)
	}
	settings := f.reads("wholesaleSettingsById")
	if len(settings) != 1 || actorOf(settings[0].ctx) != "system:wholesale:checks" {
		t.Fatalf("the settings were read as %+v, want once, as system:wholesale:checks", settings)
	}
	w := f.only(t, "setWholesaleSettingsRow")
	if actorOf(w.ctx) != operator || !auth.OriginFromContext(w.ctx).IsInternal() {
		t.Fatalf("written as %q, internal %v, want the operator, internal", actorOf(w.ctx), auth.OriginFromContext(w.ctx).IsInternal())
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
// no row and no fields named writes none. Naming fields that change the
// declaration is for whoever holds the reveal part, which the operator here
// holds.
func TestTheSettingsKeepTheirFieldsUnlessGiven(t *testing.T) {
	revealing := func(f *fakeEngine) *Provider {
		p := providerOn(f)
		p.capable = (&partsHeld{held: map[string][]string{
			"v1:identity:user:operator-1": {"read data", "read app:wholesale", "execute app:wholesale/reveal"},
		}}).capable
		return p
	}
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
	if _, err := revealing(given).setSettings(asAnOperator(), args, 0); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{{"name": "notes", "maxLength": 400}, {"name": "taxId", "maxLength": 20, "sealed": true}}
	if got := declarationOfWrite(t, given.only(t, "setWholesaleSettingsRow")); !reflect.DeepEqual(got, want) {
		t.Fatalf("fields named wrote %v, want %v", got, want)
	}

	cleared := withFields(t)
	args = setUp(theStore, theSite, true)
	args["fields"] = []any{}
	if _, err := revealing(cleared).setSettings(asAnOperator(), args, 0); err != nil {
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

// ---------------------------------------------------------------------------
// Who changes the declared fields
// ---------------------------------------------------------------------------

const theDeveloper = "v1:identity:user:developer-1"

// signedIn is a person signed in with a role of the instance.
func signedIn(user string, role auth.Role) context.Context {
	return auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: user, Role: role})
}

// partsHeld answers what the settings builtin asks the engine about its
// caller: each person holds the parts listed for them, as "verb resource", in
// the store's account and nowhere else. It records every question, as
// "person account verb resource".
type partsHeld struct {
	held  map[string][]string
	asked []string
}

func (h *partsHeld) capable(ctx context.Context, account, verb, resource string) bool {
	who := actorOf(ctx)
	h.asked = append(h.asked, who+" "+account+" "+verb+" "+resource)
	return account == theAccount && slices.Contains(h.held[who], verb+" "+resource)
}

// staff is the store's account as the seeds make it: its developer reads the
// app and sets a store up, and its owner may also reveal a sealed field.
func staff() *partsHeld {
	manage := []string{"read data", "read app:wholesale", "execute app:wholesale/manage"}
	return &partsHeld{held: map[string][]string{
		theDeveloper: manage,
		theOwner:     append(slices.Clone(manage), "execute app:wholesale/reveal"),
	}}
}

// askedToReveal is the question of the reveal part, asked of who in the
// store's account.
func askedToReveal(who string) string {
	return who + " " + theAccount + " execute app:wholesale/reveal"
}

// sealingDeclaration is what a store declares in these tests, a choice and a
// sealed field, in its stored form.
func sealingDeclaration() []map[string]any {
	return []map[string]any{
		{"name": "segment", "required": true, "enum": []string{"A", "B"}},
		{"name": "taxId", "maxLength": 20, "sealed": true},
	}
}

// storeDeclaring is an engine on which the store's site serves it and its
// settings row is open and holds decl, as a row read back holds it.
func storeDeclaring(t *testing.T, decl []map[string]any) *fakeEngine {
	t.Helper()
	f := newEngine()
	f.answer(t, "siteById", siteArgs(theSite), aSite())
	row := openSettings()
	if decl != nil {
		row["applicationFields"] = asStored(t, decl...)
	}
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), row)
	return f
}

// A store's declared fields say which of its fields are sealed, so changing
// them is for whoever may reveal one. A developer, who sets a store up and
// holds no reveal part, is refused a set-up that changes them, whether it
// unseals a field, clears them or declares a store's first ones. The part is
// asked for in the store's account, nothing is written and no line is left.
func TestADeveloperIsRefusedAChangeOfTheDeclaredFields(t *testing.T) {
	unsealed := []any{
		map[string]any{"name": "segment", "required": true, "enum": []any{"A", "B"}},
		map[string]any{"name": "taxId", "maxLength": int64(20)},
	}
	for _, c := range []struct {
		name   string
		engine func() *fakeEngine
		fields []any
	}{
		{"a sealed field unsealed", func() *fakeEngine { return storeDeclaring(t, sealingDeclaration()) }, unsealed},
		{"the declared fields cleared", func() *fakeEngine { return storeDeclaring(t, sealingDeclaration()) }, []any{}},
		{"the first fields of a store set up", func() *fakeEngine { return storeDeclaring(t, nil) }, unsealed},
		{"the first fields of a new store", func() *fakeEngine {
			f := newEngine()
			f.answer(t, "siteById", siteArgs(theSite), aSite())
			return f
		}, unsealed},
	} {
		f := c.engine()
		p, log := logged(f)
		h := staff()
		p.capable = h.capable
		args := setUp(theStore, theSite, true)
		args["fields"] = c.fields
		_, err := p.setSettings(signedIn(theDeveloper, auth.RoleDeveloper), args, 0)
		if !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), "app:wholesale/reveal") {
			t.Errorf("%s: refused with %v, want the reveal part not held", c.name, err)
		}
		f.noWrite(t, c.name)
		if !slices.Contains(h.asked, askedToReveal(theDeveloper)) {
			t.Errorf("%s: asked %v, want the reveal part asked for in the store's account", c.name, h.asked)
		}
		if log.Len() != 0 {
			t.Errorf("%s: the refused set-up left %s", c.name, log.String())
		}
	}
}

// Opening and closing a store stay with whoever sets it up: a developer's
// set-up that names no fields is written and keeps the ones the store
// declares, sealed as they were, asking for no part. So is one that names the
// stored fields again in another spelling, and a new store's first set-up
// that declares none.
func TestADeveloperOpensAndClosesAStoreAndKeepsItsFields(t *testing.T) {
	developer := signedIn(theDeveloper, auth.RoleDeveloper)
	respelled := []any{
		map[string]any{"enum": []any{"A", "B"}, "required": true, "name": "segment", "numeric": false, "sealed": false},
		map[string]any{"sealed": true, "name": "taxId", "maxLength": float64(20), "required": false},
	}
	for _, c := range []struct {
		name   string
		open   bool
		fields []any // nil: none named
	}{
		{"opened", true, nil},
		{"closed", false, nil},
		{"the stored fields named again", true, respelled},
	} {
		f := storeDeclaring(t, sealingDeclaration())
		p := providerOn(f)
		h := staff()
		p.capable = h.capable
		args := setUp(theStore, theSite, c.open)
		if c.fields != nil {
			args["fields"] = c.fields
		}
		if _, err := p.setSettings(developer, args, 0); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		w := f.only(t, "setWholesaleSettingsRow")
		if w.args["applicationsOpen"] != c.open {
			t.Fatalf("%s: wrote applicationsOpen %v", c.name, w.args["applicationsOpen"])
		}
		if got := declarationOfWrite(t, w); !reflect.DeepEqual(got, sealingDeclaration()) {
			t.Fatalf("%s: wrote the fields %v, want the stored %v", c.name, got, sealingDeclaration())
		}
		if len(h.asked) != 0 {
			t.Fatalf("%s: asked %v, want no part asked for", c.name, h.asked)
		}
	}

	fresh := newEngine()
	fresh.answer(t, "siteById", siteArgs(theSite), aSite())
	p := providerOn(fresh)
	h := staff()
	p.capable = h.capable
	args := setUp(theStore, theSite, true)
	args["fields"] = []any{}
	if _, err := p.setSettings(developer, args, 0); err != nil {
		t.Fatalf("a new store declaring none: %v", err)
	}
	fresh.only(t, "setWholesaleSettingsRow")
	if len(h.asked) != 0 {
		t.Fatalf("a new store declaring none: asked %v, want no part asked for", h.asked)
	}
}

// Whoever holds the reveal part in the store's account changes the declared
// fields: the owner's set-up that unseals a field is written as named, after
// the part is asked for in the store's account, with the reads it rests on. The instance acting with no
// person behind it, a synthetic actor, holds every part and is not asked. A
// person's work at internal origin, and a call there with no actor, are asked
// like any other and refused without the part.
func TestWhoMayRevealChangesTheDeclaredFields(t *testing.T) {
	run := func(ctx context.Context) (*fakeEngine, *partsHeld, error) {
		f := storeDeclaring(t, sealingDeclaration())
		p := providerOn(f)
		h := staff()
		p.capable = h.capable
		args := setUp(theStore, theSite, true)
		args["fields"] = []any{map[string]any{"name": "taxId", "maxLength": int64(20)}}
		_, err := p.setSettings(ctx, args, 0)
		return f, h, err
	}

	f, h, err := run(signedIn(theOwner, auth.RoleOwner))
	if err != nil {
		t.Fatalf("the owner: %v", err)
	}
	if got, want := declarationOfWrite(t, f.only(t, "setWholesaleSettingsRow")), []map[string]any{{"name": "taxId", "maxLength": 20}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the owner wrote the fields %v, want %v", got, want)
	}
	// The question is the guard's: the data and the app read, and the part.
	if want := []string{theOwner + " " + theAccount + " read data", theOwner + " " + theAccount + " read app:wholesale",
		askedToReveal(theOwner)}; !slices.Equal(h.asked, want) {
		t.Fatalf("the owner was asked %v, want %v", h.asked, want)
	}

	f, h, err = run(asInternalCode())
	if err != nil {
		t.Fatalf("internal code: %v", err)
	}
	f.only(t, "setWholesaleSettingsRow")
	if len(h.asked) != 0 {
		t.Fatalf("internal code was asked %v, want no part asked for", h.asked)
	}

	for name, ctx := range map[string]context.Context{
		"a person's work at internal origin": auth.ContextWithInternalOrigin(auth.ContextWithUserActor(context.Background(), theDeveloper)),
		"internal origin with no actor":      auth.ContextWithInternalOrigin(context.Background()),
	} {
		f, h, err := run(ctx)
		if !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v, want the reveal part not held", name, err)
		}
		f.noWrite(t, name)
		if len(h.asked) == 0 {
			t.Errorf("%s: asked for no part", name)
		}
	}
}

// theSender is the sending identity a store's notices go out as.
const theSender = "sender-1"

// aSender is that identity: active, and of the store's organization.
func aSender() map[string]any {
	return map[string]any{"id": "v1:campaigns:senderIdentity:" + theSender, "accountId": theAccount, "address": "notices@example.test", "status": "active"}
}

// senderArgs is the read of a sending identity.
func senderArgs(id string) map[string]any { return map[string]any{"senderIdentityId": id} }

// theTeam is the address a store's team is told at.
const theTeam = "team-7f3a@example.test"

// storeTelling is an engine on which the store's site serves it, its settings
// row tells the team at address through sender, "" for neither, and the
// store's organization has its one sender.
func storeTelling(t *testing.T, address, sender string) *fakeEngine {
	t.Helper()
	f := newEngine()
	f.answer(t, "siteById", siteArgs(theSite), aSite())
	row := openSettings()
	row["teamEmail"], row["teamSenderId"] = address, sender
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), row)
	f.answer(t, "senderIdentityById", senderArgs(theSender), aSender())
	return f
}

// The address the store's team is told at, and the sender of the notice, are
// kept by a set-up that names neither, so opening or closing a store never
// silences it, nor asks whether its sender still works. Both are always
// written, "" for none: a field a write leaves out keeps its stored value.
func TestTheSettingsKeepTheTeamsAddressUnlessGiven(t *testing.T) {
	for _, c := range []struct {
		name                string
		heldEmail, heldFrom string
		named               map[string]any
		email, from         string
	}{
		{"kept", theTeam, theSender, nil, theTeam, theSender},
		{"kept, its sender gone", theTeam, "sender-gone", nil, theTeam, "sender-gone"},
		{"none held, none named", "", "", nil, "", ""},
		{"named", "", "", map[string]any{"teamEmail": " " + theTeam + " ", "teamSenderId": "v1:campaigns:senderIdentity:" + theSender}, theTeam, theSender},
		{"another named", "old@example.test", "sender-gone", map[string]any{"teamEmail": theTeam, "teamSenderId": theSender}, theTeam, theSender},
		{"cleared", theTeam, theSender, map[string]any{"teamEmail": ""}, "", ""},
		{"cleared, both named", theTeam, theSender, map[string]any{"teamEmail": "", "teamSenderId": ""}, "", ""},
	} {
		f := storeTelling(t, c.heldEmail, c.heldFrom)
		args := setUp(theStore, theSite, false)
		for k, v := range c.named {
			args[k] = v
		}
		if _, err := providerOn(f).setSettings(asAnOperator(), args, 0); err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		w := f.only(t, "setWholesaleSettingsRow").args
		if w["teamEmail"] != c.email || w["teamSenderId"] != c.from {
			t.Errorf("%s: wrote the address %v and the sender %v, want %q and %q", c.name, w["teamEmail"], w["teamSenderId"], c.email, c.from)
		}
	}

	fresh := newEngine()
	fresh.answer(t, "siteById", siteArgs(theSite), aSite())
	if _, err := providerOn(fresh).setSettings(asAnOperator(), setUp(theStore, theSite, true), 0); err != nil {
		t.Fatal(err)
	}
	if w := fresh.only(t, "setWholesaleSettingsRow").args; w["teamEmail"] != "" || w["teamSenderId"] != "" {
		t.Errorf("a new store was written with the address %v and the sender %v", w["teamEmail"], w["teamSenderId"])
	}
}

// An address and a sender are set together, the address is one plain mailbox,
// and the sender is an active one of the store's organization with another
// address. Anything else could never send, so it is refused, nothing is
// written, and the refusal does not repeat the address.
func TestATeamAddressThatCouldNotBeToldIsRefused(t *testing.T) {
	sender := func(change map[string]any) map[string]any {
		row := aSender()
		for k, v := range change {
			row[k] = v
		}
		return row
	}
	const bare = "team-7f3a"
	for _, c := range []struct {
		name        string
		email, from any
		sender      map[string]any
		says        string
	}{
		{"an address alone", theTeam, nil, aSender(), "are set together"},
		{"an address and an empty sender", theTeam, "", aSender(), "are set together"},
		{"a sender alone", nil, theSender, aSender(), "are set together"},
		{"a sender with the address cleared", "", theSender, aSender(), "are set together"},
		{"a name with the address", "Team <" + theTeam + ">", theSender, aSender(), "is not one plain email address"},
		{"two addresses", theTeam + ", other@example.test", theSender, aSender(), "is not one plain email address"},
		{"no address", bare, theSender, aSender(), "is not one plain email address"},
		{"a domain with no dot", bare + "@localhost", theSender, aSender(), "is not one plain email address"},
		{"an address literal", bare + "@[192.0.2.1]", theSender, aSender(), "is not one plain email address"},
		{"a quoted name", `"team-7f3a x"@example.test`, theSender, aSender(), "is not one plain email address"},
		{"a second line", theTeam + "\r\nBcc: x@example.test", theSender, aSender(), "is not one plain email address"},
		{"a sender that is not there", theTeam, theSender, nil, "no active sender of the store's organization"},
		{"a sender of another organization", theTeam, theSender, sender(map[string]any{"accountId": "v1:accounts:account:client-b"}), "no active sender of the store's organization"},
		{"a sender turned off", theTeam, theSender, sender(map[string]any{"status": "disabled"}), "no active sender of the store's organization"},
		{"the team's own address", theTeam, theSender, sender(map[string]any{"address": strings.ToUpper(theTeam)}), "goes out from another address"},
	} {
		f := newEngine()
		f.answer(t, "siteById", siteArgs(theSite), aSite())
		f.answer(t, "wholesaleSettingsById", settingsOf(theStore), openSettings())
		if c.sender != nil {
			f.answer(t, "senderIdentityById", senderArgs(theSender), c.sender)
		}
		args := setUp(theStore, theSite, true)
		if c.email != nil {
			args["teamEmail"] = c.email
		}
		if c.from != nil {
			args["teamSenderId"] = c.from
		}
		p, log := logged(f)
		_, err := p.setSettings(asAnOperator(), args, 0)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want a refusal that says %q", c.name, err, c.says)
			continue
		}
		if strings.Contains(strings.ToLower(err.Error()+log.String()), bare) {
			t.Errorf("%s: the refusal repeats the address: %v %s", c.name, err, log)
		}
		f.noWrite(t, c.name)
	}
}

// Whether a sender may be named is judged of the sender, not of who can read
// it: it is read as the system, fresh.
func TestTheNamedSenderIsReadAsTheSystem(t *testing.T) {
	f := storeTelling(t, "", "")
	args := setUp(theStore, theSite, true)
	args["teamEmail"], args["teamSenderId"] = theTeam, theSender
	if _, err := providerOn(f).setSettings(asAnOperator(), args, 0); err != nil {
		t.Fatal(err)
	}
	reads := f.reads("senderIdentityById")
	if len(reads) != 1 || actorOf(reads[0].ctx) != "system:"+checksActor || !memql.FreshReadFromContext(reads[0].ctx) {
		t.Fatalf("the sender was read %+v, want one fresh read as the system", reads)
	}
}

// Every set-up that is written leaves one line: the store, the site, who set
// it up, whether the store is open, the names of the fields it seals, whether
// its declared fields changed and whether its team is told of applications.
// The line is pinned whole, so it holds nothing else: no declared value, no
// bound, no enum member, no address.
func TestEverySettingsWriteLeavesOneLine(t *testing.T) {
	for _, c := range []struct {
		name    string
		ctx     context.Context
		by      string
		open    bool
		fields  []any // nil: none named
		sealed  []any
		changed bool
		team    string
	}{
		{"the owner seals one field and unseals another", signedIn(theOwner, auth.RoleOwner), theOwner, true, []any{
			map[string]any{"name": "segment", "required": true, "enum": []any{"A", "B"}},
			map[string]any{"name": "permit", "maxLength": int64(60), "sealed": true},
			map[string]any{"name": "taxId", "maxLength": int64(20)},
		}, []any{"permit"}, true, ""},
		{"the developer closes the store", signedIn(theDeveloper, auth.RoleDeveloper), theDeveloper, false, nil, []any{"taxId"}, false, ""},
		{"internal code opens it", asInternalCode(), "system:wholesale-test", true, nil, []any{"taxId"}, false, ""},
		{"the developer names the team's address", signedIn(theDeveloper, auth.RoleDeveloper), theDeveloper, true, nil, []any{"taxId"}, false, theTeam},
	} {
		f := storeDeclaring(t, sealingDeclaration())
		f.answer(t, "senderIdentityById", senderArgs(theSender), aSender())
		p, log := logged(f)
		p.capable = staff().capable
		args := setUp(theStore, theSite, c.open)
		if c.team != "" {
			args["teamEmail"], args["teamSenderId"] = c.team, theSender
		}
		if c.fields != nil {
			args["fields"] = c.fields
		}
		if _, err := p.setSettings(c.ctx, args, 0); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		text := strings.TrimSpace(log.String())
		if text == "" {
			t.Fatalf("%s: left no line", c.name)
		}
		lines := strings.Split(text, "\n")
		if len(lines) != 1 {
			t.Fatalf("%s: %d lines, want one: %s", c.name, len(lines), text)
		}
		var line map[string]any
		if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		want := map[string]any{"level": "INFO", "msg": SettingsWrittenLine, "component": "wholesale", "storeId": theStore,
			"siteId": theSite, "by": c.by, "applicationsOpen": c.open, "sealedFields": c.sealed, "fieldsChanged": c.changed,
			"teamNotices": c.team != ""}
		if !reflect.DeepEqual(line, want) {
			t.Errorf("%s: the line is %v, want %v", c.name, line, want)
		}
		for _, value := range []string{"maxLength", "enum", `"A"`, "20", "60"} {
			if strings.Contains(lines[0], value) {
				t.Errorf("%s: the line carries %s: %s", c.name, value, lines[0])
			}
		}
	}
}

package wholesale

// team_test.go -- naming where a store's team is told of its applications: who
// may, which addresses and senders are refused, and the row it writes, which is
// apart from the store's settings.

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

const (
	// theTeam is the address a store's team is told at.
	theTeam = "team-7f3a@example.test"
	// theSender is the sending identity the notices go out as.
	theSender = "sender-1"
)

// aSender is that identity: active, and of the store's organization.
func aSender() map[string]any {
	return map[string]any{"id": "v1:campaigns:senderIdentity:" + theSender, "accountId": theAccount, "address": "notices@example.test", "fromName": "Example Shop", "status": "active"}
}

// aTeam is the store's team as its row holds it.
func aTeam() map[string]any {
	return map[string]any{"id": teamConcept + ":" + theStore, "ownerUserId": theOwner, "storeId": theStore, "accountId": theAccount,
		"email": theTeam, "senderId": theSender, "createdAt": "2026-12-01T10:00:00.123456Z"}
}

// named is a call of the builtin that names a store's team.
func named(address, sender string) map[string]any {
	return map[string]any{"storeId": theStore, "email": address, "senderId": sender}
}

// storeTelling is an engine on which the store is set up, its organization has
// its one sender, and its team's row is held, or nil when it has none.
func storeTelling(t *testing.T, held map[string]any) *fakeEngine {
	t.Helper()
	f := newEngine()
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), openSettings())
	f.answer(t, "senderIdentityById", map[string]any{"senderIdentityId": theSender}, aSender())
	if held != nil {
		f.answer(t, "wholesaleTeamById", map[string]any{"teamId": theStore}, held)
	}
	return f
}

// The team has a row of its own at the store's bare id, in the account and
// under the owner of the store's settings, and those are not written: an
// earlier version of the app, which knows nothing of a team, can still change
// them. An empty address clears the row and its sender. The write is fenced on
// what it read, the row or its absence.
func TestATeamIsNamedInARowOfItsOwn(t *testing.T) {
	discoverytest.BothWays(t, testATeamIsNamedInARowOfItsOwn)
}

func testATeamIsNamedInARowOfItsOwn(t *testing.T) {
	for _, c := range []struct {
		name          string
		held          map[string]any
		args          map[string]any
		email, sender string
	}{
		{"a first one", nil, named(" "+theTeam+" ", "v1:campaigns:senderIdentity:"+theSender), theTeam, theSender},
		{"another", map[string]any{"id": teamConcept + ":" + theStore, "email": "old@example.test", "senderId": "sender-gone",
			"createdAt": "2026-12-01T10:00:00Z"}, named(theTeam, theSender), theTeam, theSender},
		{"by the store's canonical id", nil, map[string]any{"storeId": "v1:deployables:store:" + theStore, "email": theTeam, "senderId": theSender}, theTeam, theSender},
		{"none", aTeam(), named("", ""), "", ""},
		{"none, with no word of a sender", aTeam(), map[string]any{"storeId": theStore, "email": ""}, "", ""},
	} {
		f := storeTelling(t, c.held)
		kind, answer := receiptOf(t)(providerOn(f).setTeam(asAnOperator(), c.args, 0))
		w := f.only(t, "setWholesaleTeamRow")
		if want := map[string]any{"teamId": theStore, "ownerUserId": theOwner, "storeId": theStore, "accountId": theAccount,
			"email": c.email, "senderId": c.sender}; !reflect.DeepEqual(w.args, want) {
			t.Errorf("%s: wrote %v, want %v", c.name, w.args, want)
		}
		if !memql.HasRowVersionFence(w.ctx, teamConcept, theStore) {
			t.Errorf("%s: the write is not fenced on what it read", c.name)
		}
		// The answer is a client's to read: it says whether, never where.
		if want := map[string]any{"storeId": theStore, "told": c.email != ""}; kind != "wholesale:team:written" || !reflect.DeepEqual(answer, want) {
			t.Errorf("%s: answered %s %v, want %v", c.name, kind, answer, want)
		}
	}

	lost := storeTelling(t, aTeam())
	lost.writeErr = memql.ErrRowVersionChanged
	if _, err := providerOn(lost).setTeam(asAnOperator(), named(theTeam, theSender), 0); err == nil || err.Error() != ChangedWhileEditingSentence {
		t.Errorf("a write that lost its fence: %v", err)
	}
}

// Only the cluster's operators and trusted server code name a team, and only of
// a store they can read that is set up for an organization. Anyone else is
// refused before anything is read.
func TestOnlyAnOperatorNamesATeam(t *testing.T) {
	discoverytest.RolesDecide(t)
	f := storeTelling(t, nil)
	if _, err := providerOn(f).setTeam(asAWriter(), named(theTeam, theSender), 0); err == nil || !strings.Contains(err.Error(), "set by the cluster's operators") {
		t.Errorf("a writer naming a team: %v", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("a refused call ran %d statements", len(f.calls))
	}
	for name, ctx := range map[string]context.Context{"an operator": asAnOperator(), "internal code": asInternalCode()} {
		f := storeTelling(t, nil)
		if _, err := providerOn(f).setTeam(ctx, named(theTeam, theSender), 0); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		// The store is read as whoever asks, and what judges the call is not.
		if reads := f.reads("wholesaleSettingsById"); len(reads) != 1 || actorOf(reads[0].ctx) != actorOf(ctx) {
			t.Errorf("%s: the store's settings were read %+v, want once, as the caller", name, reads)
		}
		for _, query := range []string{"senderIdentityById", "wholesaleTeamById"} {
			if reads := f.reads(query); len(reads) != 1 || actorOf(reads[0].ctx) != "system:"+checksActor || !memql.FreshReadFromContext(reads[0].ctx) {
				t.Errorf("%s: %s was read %+v, want one fresh read as the system", name, query, reads)
			}
		}
	}

	untied := openSettings()
	untied["accountId"] = ""
	for name, settings := range map[string]map[string]any{"not set up, or not the caller's to read": nil, "of no organization": untied} {
		f := newEngine()
		if settings != nil {
			f.answer(t, "wholesaleSettingsById", settingsOf(theStore), settings)
		}
		if _, err := providerOn(f).setTeam(asAnOperator(), named(theTeam, theSender), 0); err == nil || !strings.Contains(err.Error(), "set the store up first") {
			t.Errorf("a store %s: %v", name, err)
		}
		f.noWrite(t, name)
	}
	if _, err := providerOn(storeTelling(t, nil)).setTeam(asAnOperator(), map[string]any{"email": theTeam, "senderId": theSender}, 0); err == nil || !strings.Contains(err.Error(), "storeId is required") {
		t.Errorf("a team of no store: %v", err)
	}
}

// The team is told of every application from then on, whoever named it. Somebody who came in by
// the link of an invitation may be another than the one it was for. So the engine refuses them,
// also when they were made a developer meanwhile, until the person has shown that the address is
// theirs, and over a stream from before that. Nobody else is asked anything new.
func TestATeamIsNamedOnceAnAddressIsShown(t *testing.T) {
	discoverytest.BothWays(t, testATeamIsNamedOnceAnAddressIsShown)
}

func testATeamIsNamedOnceAnAddressIsShown(t *testing.T) {
	ended := errors.New("the credential has ended")
	role, place := auth.RoleDeveloper, ""
	if auth.PlacesDecide() {
		role, place = auth.RoleManager, "manager"
	}
	byALink := map[string]any{"letInBy": "an-invitation"}
	shown := map[string]any{"letInBy": "an-invitation", "addressShownAt": "2026-12-24T10:00:00Z"}
	reached := func(err error) bool { return err != nil && strings.Contains(err.Error(), "set the store up first") }
	for who, c := range map[string]struct {
		person map[string]any
		stands error
		want   func(error) bool
	}{
		"somebody without a mark":      {nil, nil, reached},
		"their sign-in that showed it": {shown, nil, reached},
		"whoever came in by a link": {byALink, nil, func(err error) bool {
			refusal := (*memql.BuiltinRefusal)(nil)
			return errors.As(err, &refusal) && refusal.Code == memql.ErrOwnAddressNotShown.Code
		}},
		"their stream from before the address was shown": {shown, ended, func(err error) bool { return errors.Is(err, ended) }},
	} {
		row := discoverytest.Row{Kind: "v1:identity:user", ID: discoverytest.Person, Fields: map[string]any{"role": auth.RoleDeveloper, "place": place, "active": true, "displayName": "A Person", "primaryEmail": "person@example.test"}}
		maps.Copy(row.Fields, c.person)
		e := discoverytest.Instance(t, auth.RoleDeveloper, false, "", row,
			discoverytest.Row{Kind: "v1:rbac:capability", ID: "manages", Fields: map[string]any{"roleSlug": "developer", "verb": "execute", "resourceType": "app:wholesale/manage"}})
		if err := e.RegisterIntegration(&Provider{engine: e, hold: (&gates{}).hold, now: func() time.Time { return testNow }}); err != nil {
			t.Fatal(err)
		}
		text, err := parser.RenderCall("builtin wholesaleSetTeam", named(theTeam, theSender))
		if err != nil {
			t.Fatal(err)
		}
		ctx := auth.ContextWithCredentialStanding(discoverytest.CallIn(role, "self", nil), discoverytest.Person, func() error { return c.stands })
		if _, err := e.Execute(ctx, text); !c.want(err) {
			t.Errorf("%s names a team: %v", who, err)
		}
	}
}

// An address and a sender are set together, the address is one plain mailbox,
// and the sender is an active one of the store's organization with another
// address. Anything else could never send, so it is refused, nothing is
// written, and the refusal does not repeat the address. A call that says
// nothing of an address does not clear it.
func TestATeamThatCouldNotBeToldIsRefused(t *testing.T) {
	discoverytest.BothWays(t, testATeamThatCouldNotBeToldIsRefused)
}

func testATeamThatCouldNotBeToldIsRefused(t *testing.T) {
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
		{"no word of an address", nil, nil, aSender(), "email is required"},
		{"a sender alone", nil, theSender, aSender(), "email is required"},
		{"an address alone", theTeam, nil, aSender(), "are set together"},
		{"an address and an empty sender", theTeam, "", aSender(), "are set together"},
		{"a sender with the address cleared", "", theSender, aSender(), "are set together"},
		{"a name with the address", "Team <" + theTeam + ">", theSender, aSender(), "is not one plain email address"},
		{"two addresses", theTeam + ", other@example.test", theSender, aSender(), "is not one plain email address"},
		{"no domain", bare, theSender, aSender(), "is not one plain email address"},
		{"a domain with no dot", bare + "@localhost", theSender, aSender(), "is not one plain email address"},
		{"an address literal", bare + "@[192.0.2.1]", theSender, aSender(), "is not one plain email address"},
		{"a quoted name", `"team-7f3a x"@example.test`, theSender, aSender(), "is not one plain email address"},
		{"a second line", theTeam + "\r\nBcc: x@example.test", theSender, aSender(), "is not one plain email address"},
		{"an invisible character", "\u200b" + theTeam, theSender, aSender(), "is not one plain email address"},
		{"an apostrophe", "o'" + theTeam, theSender, aSender(), "only letters, digits and . _ + - before the @"},
		{"a web address", "www." + theTeam, theSender, aSender(), "nothing that reads as a web address"},
		{"a sender that is not there", theTeam, theSender, nil, "no active sender of the store's organization"},
		{"a sender of another organization", theTeam, theSender, sender(map[string]any{"accountId": "v1:accounts:account:client-b"}), "no active sender of the store's organization"},
		{"a sender turned off", theTeam, theSender, sender(map[string]any{"status": "disabled"}), "no active sender of the store's organization"},
		{"the team's own address", theTeam, theSender, sender(map[string]any{"address": strings.ToUpper(theTeam)}), "goes out from another address"},
	} {
		f := newEngine()
		f.answer(t, "wholesaleSettingsById", settingsOf(theStore), openSettings())
		if c.sender != nil {
			f.answer(t, "senderIdentityById", map[string]any{"senderIdentityId": theSender}, c.sender)
		}
		args := map[string]any{"storeId": theStore}
		if c.email != nil {
			args["email"] = c.email
		}
		if c.from != nil {
			args["senderId"] = c.from
		}
		p, log := logged(f)
		_, err := p.setTeam(asAnOperator(), args, 0)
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

// Every change of a team leaves one line: the store, who made it and whether
// the team is told. It is pinned whole, so it holds no address.
func TestNamingATeamLeavesOneLine(t *testing.T) {
	discoverytest.BothWays(t, testNamingATeamLeavesOneLine)
}

func testNamingATeamLeavesOneLine(t *testing.T) {
	for _, address := range []string{theTeam, ""} {
		p, log := logged(storeTelling(t, aTeam()))
		args := named(address, theSender)
		if address == "" {
			args = named("", "")
		}
		if _, err := p.setTeam(signedIn(theDeveloper, auth.RoleDeveloper), args, 0); err != nil {
			t.Fatal(err)
		}
		var line map[string]any
		if err := json.Unmarshal(log.Bytes(), &line); err != nil {
			t.Fatalf("the log is not one line: %v\n%s", err, log)
		}
		if want := map[string]any{"level": "INFO", "msg": TeamWrittenLine, "component": "wholesale", "storeId": theStore,
			"by": theDeveloper, "told": address != ""}; !reflect.DeepEqual(line, want) {
			t.Errorf("the line is %v, want %v", line, want)
		}
	}
	failed := storeTelling(t, aTeam())
	failed.writeErr = errors.New("the connection went away")
	p, log := logged(failed)
	if _, err := p.setTeam(asAnOperator(), named(theTeam, theSender), 0); err == nil || log.Len() != 0 {
		t.Errorf("a write that failed answered %v and left %s", err, log)
	}
}

// The app offers the builtin the platform's description calls.
func TestTheAppOffersTheTeamBuiltin(t *testing.T) {
	if !slices.ContainsFunc((&Provider{}).Capabilities(), func(c memql.IntegrationCapability) bool { return c.Name == "setWholesaleTeam" }) {
		t.Error("the app offers no setWholesaleTeam")
	}
}

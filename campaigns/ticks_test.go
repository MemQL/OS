package campaigns

// ticks_test.go -- Campaigns where places decide: whoever is ticked for a
// permission does what it says, with no right to data and no title, and nobody
// without it does. The other tests of the package ask where places don't decide.

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// ticked answers a question about a right as the Engine does of a member of self
// for whom these permissions of Campaigns are ticked: each needs see, and nothing
// else is held.
func ticked(permissions ...string) func(context.Context, string, string, string) bool {
	return func(_ context.Context, account, verb, resource string) bool {
		if account != "self" || len(permissions) == 0 {
			return false
		}
		return verb == auth.VerbRead && (resource == appResource || resource == peopleResource && slices.Contains(permissions, "people")) || verb == auth.VerbExecute && slices.Contains(permissions, strings.TrimPrefix(resource, appResource+"/"))
	}
}

// signedIn is a call of somebody in a session of their own, whose sign-in says
// these things too.
func signedIn(id string, role auth.Role, more map[string]any) context.Context {
	claims := map[string]any{"sub": id}
	maps.Copy(claims, more)
	ctx := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: id, Role: role})
	return auth.ContextWithClaims(ctx, claims)
}

// aMember is somebody who is neither the Owner nor a Manager. The worlds here show
// a person their own rows, so they made what they work on.
func aMember() context.Context { return signedIn("owner-1", auth.RoleMember, nil) }

// Each permission is enough for what it says, and the others are not.
func TestATickIsEnoughForCampaigns(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	type may = func(context.Context, string, string, string) bool
	save := func(may may) *saveWorld {
		sw := newSaveWorld(t)
		sw.w.capable = may
		sw.engine.holds = func(account, part string) bool { return may(context.Background(), account, auth.VerbExecute, part) }
		sw.journeyResourcesIn("self")
		return sw
	}
	send := func(may may) *sendingWorld {
		sg := newSendingWorld(t)
		sg.w.capable = may
		return sg
	}
	type answer = func() ([]memorynodes.MemoryNode, error)
	for _, c := range []struct {
		what, permission string
		ask              func(may) answer
	}{
		{"a template", "write", func(may may) answer {
			sw := save(may)
			return func() ([]memorynodes.MemoryNode, error) {
				return sw.w.handleSaveTemplate(aMember(), saveTemplateArgs(readyContent(), func(a map[string]any) { a["templateId"] = "fresh" }), 0)
			}
		}},
		{"a template that is there", "write", func(may may) answer {
			sw := save(may)
			sw.engine.setRow(storedTemplateRow("t1", "ready", nil))
			return func() ([]memorynodes.MemoryNode, error) {
				return sw.w.handleSaveTemplate(aMember(), saveTemplateArgs(nil, revised(templateStored.Format(time.RFC3339Nano), "archive")), 0)
			}
		}},
		{"a list", "write", func(may may) answer {
			sw := save(may)
			return func() ([]memorynodes.MemoryNode, error) {
				return sw.w.handleSaveAudience(aMember(), saveAudienceArgs(func(a map[string]any) { a["audienceId"] = "fresh" }), 0)
			}
		}},
		{"a sender", "set-up", func(may may) answer {
			sw := save(may)
			return func() ([]memorynodes.MemoryNode, error) {
				return sw.w.handleSaveSender(aMember(), saveSenderArgs(func(a map[string]any) { a["senderIdentityId"] = "fresh" }), 0)
			}
		}},
		{"a sender that is there", "set-up", func(may may) answer {
			sw := save(may)
			return func() ([]memorynodes.MemoryNode, error) {
				return sw.w.handleSaveSender(aMember(), saveSenderArgs(func(a map[string]any) { a["fromName"] = "Other News" }), 0)
			}
		}},
		{"the switch of a series", "send", func(may may) answer {
			sg := send(may)
			sg.e.setRow("journey", storedJourneyRow("j1", "self", "paused", map[string]any{"steps": []any{sendStep("hello", "t1", "snd1")}}))
			return func() ([]memorynodes.MemoryNode, error) {
				return sg.w.handleSetJourneyState(aMember(), map[string]any{"journeyId": "j1", "action": "activate", "expectedRevision": templateStored.Format(time.RFC3339Nano)}, 0)
			}
		}},
		{"a newsletter", "send", func(may may) answer {
			sg := send(may)
			return func() ([]memorynodes.MemoryNode, error) {
				return sg.w.handleSendNewsletter(aMember(), map[string]any{"templateId": "t1", "audienceId": "letters", "senderIdentityId": "snd1"}, 0)
			}
		}},
		{"a test email", "send", func(may may) answer {
			sg := send(may)
			return func() ([]memorynodes.MemoryNode, error) {
				return sg.w.handleTestEmail(aMember(), map[string]any{"templateId": "t1", "senderIdentityId": "snd1", "to": "me@example.test"}, 0)
			}
		}},
		{"the host of links", "set-up", func(may may) answer {
			lw := newLinkHostWorld(t)
			lw.w.capable = may
			return func() ([]memorynodes.MemoryNode, error) {
				return lw.w.handleSetLinkHost(aMember(), map[string]any{"accountId": "self", "siteId": "s1", "hostname": "shop.example.test"}, 0)
			}
		}},
		{"a form for a newsletter", "set-up", func(may may) answer {
			nw := newNewsletterWorld(t)
			nw.w.capable, nw.hidden = may, "query siteById" // no website is shown to them
			return func() ([]memorynodes.MemoryNode, error) {
				return nw.w.handleConfigureNewsletter(aMember(), newsletterArgs(nil), 0)
			}
		}},
		{"a person who is moved", "set-up", func(may may) answer {
			mw := newMoveWorld(t)
			mw.w.capable = may
			return func() ([]memorynodes.MemoryNode, error) {
				return mw.w.handleMovePerson(aMember(), map[string]any{"siteId": "s1", "person": partwayRecord("someone@example.test")}, 0)
			}
		}},
		{"whether mail can go", "see", func(may may) answer {
			w, _ := readinessWorker(t, connectedRows())
			w.capable = may
			return func() ([]memorynodes.MemoryNode, error) {
				return w.handleSendingReadiness(aMember(), map[string]any{"accountId": "self"}, 0)
			}
		}},
	} {
		t.Run(c.what, func(t *testing.T) {
			nodes, err := c.ask(ticked(c.permission))()
			if err != nil {
				t.Fatalf("with campaigns/%s: %v", c.permission, err)
			}
			var said map[string]any
			if err := json.Unmarshal(nodes[0].Payload, &said); err != nil || said["reason"] == "refused" {
				t.Errorf("with campaigns/%s: %s, %v", c.permission, nodes[0].Payload, err)
			}
			others := slices.DeleteFunc([]string{"people", "write", "send", "set-up", "link-key"}, func(p string) bool { return p == c.permission })
			if c.permission == "see" {
				others = nil // each of the others needs it
			}
			// Somebody with other permissions, and somebody whose rights could not be read.
			if _, err := c.ask(ticked(others...))(); !errors.Is(err, memql.ErrCapabilityNotHeld) && !errors.Is(err, errNewsletterOwned) {
				t.Errorf("with %v: %v, want a permission that is missing", others, err)
			}
			if _, err := c.ask(func(ctx context.Context, _, _, _ string) bool {
				auth.NoteReadFailure(ctx, errors.New("the database is unreachable"))
				return false
			})(); !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("their rights could not be read: %v, which the Engine does not turn into a request to try again", err)
			}
		})
	}
}

// Whether somebody may set a website's newsletter up is told of no website but
// theirs: any other is as one that is not there.
func TestAWebsiteOfOthersIsNotThere(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	for what, site := range map[string][]map[string]any{
		"none":                   nil,
		"another organization's": {newsletterSiteRow(map[string]any{"accountId": "v1:accounts:account:client-b"})},
	} {
		nw := newNewsletterWorld(t)
		nw.w.capable = ticked("set-up")
		nw.answer("query siteById", site...)
		_, err := nw.w.handleConfigureNewsletter(aMember(), newsletterArgs(nil), 0)
		refusedAs(t, err, newsletterOwnedDeployable)
		if keys, _ := nw.gate.snapshot(); len(keys) != 0 || len(nw.writes()) != 0 {
			t.Errorf("%s: took %v and wrote %v", what, keys, nw.writes())
		}
	}
}

// Whoever turns a form's sign-ups on is asked for the permission once before the lock and once
// under it.
func TestTheSignUpsOfAWebsiteAskOnceBeforeAndUnderTheLock(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	nw := newNewsletterWorld(t)
	may, asked := ticked("set-up"), 0
	nw.w.capable = func(ctx context.Context, account, verb, resource string) bool {
		if resource == setUpPart {
			asked++
		}
		return may(ctx, account, verb, resource)
	}
	if _, err := nw.w.handleConfigureNewsletter(aMember(), newsletterArgs(nil), 0); err != nil || asked != 2 {
		t.Errorf("asked %d times, %v", asked, err)
	}
}

// Whoever sets sending up moves a person as the Owner does. The runs that are
// here already count for them too, although no person but the Owner reads them.
func TestAPersonIsMovedAlikeByEverybodyWhoMay(t *testing.T) {
	const address = "someone@example.test"
	moves := func(places bool, ctx context.Context) (answers []map[string]any, rows map[string]map[string]any) {
		defer auth.SetPlacesDecide(places)()
		mw := newMoveWorld(t)
		if places {
			mw.w.capable = ticked("set-up", "people")
		}
		move := func(record map[string]any) {
			nodes, err := mw.w.handleMovePerson(ctx, map[string]any{"siteId": "s1", "person": record}, 0)
			if err != nil {
				t.Fatal(err)
			}
			var said map[string]any
			if err := json.Unmarshal(nodes[0].Payload, &said); err != nil {
				t.Fatal(err)
			}
			answers = append(answers, said)
		}
		move(partwayRecord(address))
		move(partwayRecord(address))
		// Somebody who confirms here, and then somebody whom the scan no longer reaches.
		mw.formConfirmed("here@example.test", signupNow.Add(2*time.Hour))
		move(lateConfirmerRecord("late@example.test", signupNow.Add(-30*time.Minute)))
		move(lateConfirmerRecord("late@example.test", signupNow.Add(-30*time.Minute)))
		return answers, mw.e.allRows("journeyEnrollment")
	}
	want, runs := moves(false, ownerCall())
	for who, ctx := range map[string]context.Context{"a member": aMember(), "a Manager": signedIn("owner-1", auth.RoleManager, nil)} {
		got, theirs := moves(true, ctx)
		for i := range want {
			if !maps.Equal(got[i], want[i]) {
				t.Errorf("move %d by %s answered %v, and by the Owner %v", i, who, got[i], want[i])
			}
		}
		if !slices.Equal(slices.Sorted(maps.Keys(theirs)), slices.Sorted(maps.Keys(runs))) {
			t.Errorf("moved by %s there are %d runs, and by the Owner %d", who, len(theirs), len(runs))
		}
	}
	// It takes somebody who is signed in all the same.
	t.Cleanup(auth.SetPlacesDecide(true))
	for who, ctx := range map[string]context.Context{"nobody": context.Background(), "the instance": instanceCall(t), "somebody without a name": signedIn("", auth.RoleManager, nil)} {
		mw := newMoveWorld(t)
		if _, err := mw.w.handleMovePerson(ctx, map[string]any{"siteId": "s1", "person": partwayRecord(address)}, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("moved by %s: %v", who, err)
		}
		mw.nothingTaken(t, 0, 0)
	}
}

func instanceCall(t *testing.T) context.Context {
	t.Helper()
	instance, err := memql.ContextAsInstance(context.Background(), "system:campaigns:ticks-test")
	if err != nil {
		t.Fatal(err)
	}
	return instance
}

// The key for links in emails is made and replaced by whoever has the permission
// for it, in a session of their own. The instance keeps it, and it says who made it.
func TestTheLinkKeyGoesByItsPermission(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	manager := signedIn("manager-1", auth.RoleManager, nil)
	w, table, _ := linkKeyWorker(t)
	w.capable = ticked("link-key")
	for i, rotate := range []bool{false, true} {
		if reply, _, err := linkKeyAs(t, w, manager, rotate); err != nil || reply["reason"] != "ok" {
			t.Fatalf("rotate %v answered %v, %v", rotate, reply, err)
		}
		if n := len(table.writes()); n != 1+2*i {
			t.Errorf("rotate %v: %d writes in all", rotate, n)
		}
	}
	for _, call := range table.statements() {
		if ac, _ := auth.AccessFromContext(call.ctx); ac == nil || !ac.Synthetic || ac.UserId != "system:campaigns:link-key" {
			t.Errorf("%.40s ran as %+v, want the instance", call.statement, ac)
		}
		if by := auth.ActorFromContext(call.ctx); strings.HasPrefix(call.statement, "mutation ") && by != "manager-1" {
			t.Errorf("%.40s is on record for %q", call.statement, by)
		}
	}
	for _, write := range table.writes() {
		if write["addedBy"] != "manager-1" {
			t.Errorf("added by %v", write["addedBy"])
		}
	}

	unread := func(ctx context.Context, _, _, _ string) bool {
		auth.NoteReadFailure(ctx, errors.New("the database is unreachable"))
		return false
	}
	for who, c := range map[string]struct {
		ctx     context.Context
		may     func(context.Context, string, string, string) bool
		session bool // it takes a session of their own
	}{
		"a Manager without it":              {manager, ticked("write", "send", "set-up"), false},
		"the Owner without it":              {signedIn("owner-1", auth.RoleOwner, nil), ticked(), false},
		"rights that could not be read":     {manager, unread, false},
		"nobody":                            {context.Background(), ticked("link-key"), false},
		"the instance":                      {instanceCall(t), ticked("link-key"), false},
		"a Manager's personal access token": {signedIn("manager-1", auth.RoleManager, map[string]any{"pat_id": "pat-1"}), ticked("link-key"), true},
		"a Manager's assistant":             {signedIn("manager-1", auth.RoleManager, map[string]any{"class": "assistant"}), ticked("link-key"), true},
		"a Manager's badge":                 {auth.ContextWithAccess(context.Background(), auth.FallbackFromClaims(map[string]any{"sub": "manager-1", "class": "badge"})), ticked("link-key"), true},
		"a program for a Manager":           {auth.ContextWithAccess(context.Background(), auth.FallbackFromClaims(map[string]any{"sub": "manager-1", "class": "app_session"})), ticked("link-key"), true},
	} {
		w, table, gate := linkKeyWorker(t)
		w.capable = c.may
		_, _, err := linkKeyAs(t, w, c.ctx, false)
		if auth.IsPersonSessionRequired(err) != c.session || !c.session && !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v", who, err)
		}
		if taken, _ := gate.snapshot(); len(taken) != 0 || len(table.statements()) != 0 {
			t.Errorf("%s took %v and ran %d statements", who, taken, len(table.statements()))
		}
	}
}

// Whoever is refused is told the permission that it takes, where places decide.
func TestARefusalNamesThePermission(t *testing.T) {
	for places, says := range map[bool][2]string{
		false: {errMoveOwner.Error(), errNotLinkKeyOwner.Error()},
		true:  {discovery.NotPermitted("campaigns/set-up").Error(), discovery.NotPermitted("campaigns/link-key").Error()},
	} {
		undo := auth.SetPlacesDecide(places)
		for who, ctx := range map[string]context.Context{"nobody": context.Background(), "the instance": instanceCall(t)} {
			mw := newMoveWorld(t)
			if _, err := mw.w.handleMovePerson(ctx, map[string]any{"siteId": "s1", "person": partwayRecord("someone@example.test")}, 0); err == nil || err.Error() != says[0] {
				t.Errorf("places %v: %s moves a person: %v", places, who, err)
			}
			w, _, _ := linkKeyWorker(t)
			if _, _, err := linkKeyAs(t, w, ctx, false); err == nil || err.Error() != says[1] {
				t.Errorf("places %v: %s makes the link key: %v", places, who, err)
			}
		}
		undo()
	}
}

// The catalogue offers what the calls let through.
func TestTheCatalogueOffersWhatIsTicked(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	offers := map[string]struct {
		permission string
		ask        func(context.Context, discovery.Request) bool
	}{
		"a new template": {"write", func(ctx context.Context, r discovery.Request) bool {
			return len(templateTask("create").Variants(ctx, r)) > 0
		}},
		"a change of a template": {"write", func(ctx context.Context, r discovery.Request) bool {
			r.Facts = Template{ID: "t1", AccountID: "self", Status: "ready", Revision: templateStored.Format(time.RFC3339Nano)}
			return len(templateTask("archive").Variants(ctx, r)) > 0
		}},
		"a new list":     {"write", audienceSave(false).Check},
		"a new sender":   {"set-up", senderSave(false).Check},
		"moving someone": {"set-up", personMigration},
		"the link key":   {"link-key", linkAdministration},
	}
	for what, offer := range offers {
		for _, permission := range []string{"see", "people", "write", "send", "set-up", "link-key"} {
			sw := newSaveWorld(t)
			sw.w.capable = ticked(permission)
			engine, err := memql.New(nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.RegisterIntegration(sw.w); err != nil {
				t.Fatal(err)
			}
			r := discovery.Request{Engine: engine, Session: memql.DiscoverySession{Account: memql.PersonAccount{AccountID: "self", Primary: true}}}
			if got := offer.ask(aMember(), r); got != (permission == offer.permission) {
				t.Errorf("%s with campaigns/%s: offered %v", what, permission, got)
			}
		}
	}
}

// Each refusal for a permission says which one, in the words with which it is ticked.
func TestEveryRefusalOfEmailNamesItsPermission(t *testing.T) {
	discoverytest.RolesDecide(t)
	const see, write, send, setUp = "See newsletters and results", "Write and edit", "Send, and switch series on or off", "Set up sending"
	w, _ := readinessWorker(t, connectedRows())
	w.capable = ticked()
	asks := map[string]struct {
		ask  func() error
		says string
		old  error
	}{
		"writing":             {func() error { return w.requirePart(aMember(), "self", writePart) }, write, errNoPart(writePart)},
		"sending":             {func() error { return w.requirePart(aMember(), "self", sendPart) }, send, errNoPart(sendPart)},
		"setting up":          {func() error { return w.requirePart(aMember(), "self", setUpPart) }, setUp, errNoPart(setUpPart)},
		"reading":             {func() error { return w.requireRead(aMember(), "self") }, see, errNoRead},
		"a list in use":       {func() error { return alsoSends(errAudienceRunning) }, send, errAudienceRunning},
		"a write of a list":   {func() error { return checkWrite(aMember(), aGuardedWrite("v1:campaigns:audience")) }, write, denied},
		"a write of a sender": {func() error { return checkWrite(aMember(), aGuardedWrite("v1:campaigns:senderIdentity")) }, setUp, denied},
	}
	for what, c := range asks {
		if err := c.ask(); !errors.Is(err, c.old) {
			t.Errorf("%s, without places: %v", what, err)
		}
	}
	t.Cleanup(auth.SetPlacesDecide(true))
	for what, c := range asks {
		if err := c.ask(); !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), strconv.Quote(c.says)) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := alsoSends(errAudienceRunning); !strings.HasSuffix(err.Error(), ", since a series that is on uses it") {
		t.Errorf("a list in use: %v", err)
	}
}

// aGuardedWrite is a write of the app's own, by somebody who holds no part.
func aGuardedWrite(kind string) guarded {
	return guarded{Concept: kind, Mutation: "m", ID: "x", Row: map[string]any{"accountId": "self"}, Permit: permit{"m", "x", "self"}, Permitted: true, Internal: true,
		Holds: func(string, string) bool { return false }}
}

// What a person asks to be sent, or signs somebody up to, by a call that states no
// permission takes the one that the same thing takes elsewhere. The app's own work
// is asked none.
func TestACallThatStatesNoPermissionAsksOne(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	w, _ := readinessWorker(t, connectedRows())
	for _, part := range []string{sendPart, writePart} {
		w.capable = ticked("see")
		if err := w.requireWork(aMember(), "self", part); !errors.Is(err, errNoPart(part)) {
			t.Errorf("%s with see alone: %v", part, err)
		}
		w.capable = ticked(strings.TrimPrefix(part, appResource+"/"))
		if err := w.requireWork(aMember(), "self", part); err != nil {
			t.Errorf("%s with it: %v", part, err)
		}
	}
	e := newSendWorld(t)
	e.w.capable = ticked()
	if err := e.w.requireWork(forOrganization(context.Background(), "journeys", "owner-1", "self"), "self", sendPart); err != nil {
		t.Errorf("the app's own work: %v", err)
	}
}

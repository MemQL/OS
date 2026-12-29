package campaigns

// newsletter_test.go -- saving a site's newsletter binding
// (campaignConfigureNewsletter) on C2's fake engine and a recording gate pool.
// The binding names the audience a site's sign-ups join and the consent
// sentence its form shows. It never touches the site's switch, which is
// os-deploy shopper-forms'.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// The sentences of a binding's save, word for word.
const (
	newsletterSelectDeployable = "select a deployable while connected to the cluster"
	newsletterOwnedDeployable  = "choose an organization-owned deployable"
	newsletterPermission       = "newsletter setup requires permission to update this deployable"
	newsletterChooseSignups    = "choose whether to accept newsletter signups"
	newsletterShortConsent     = "write a short consent sentence for the signup form (10–1000 characters)"
	newsletterMoved            = "a newsletter cannot change organizations"
	newsletterActiveAudience   = "choose an active audience in this organization"
	newsletterChanged          = "this newsletter changed; reload before saving"
	newsletterLocked           = "Someone else is changing this newsletter. Try again in a moment."
	newsletterActiveTesting    = "choose an active audience in this organization for the testing list"
	newsletterTestingApart     = "choose a testing list other than the newsletter's audience"

	newsletterConsent = "Yes, email me news and offers. I can unsubscribe anytime."
)

// newsletterWorld is a worker over C2's fakeEngine that knows the site s1 and
// the audience aud-1 (newsletterSiteRow, audienceRow), with a recording gate
// pool, a fixed clock, and a caller who may do anything unless the test says
// otherwise. It stands between the worker and the engine to note, at each
// mutation, the locks held then.
type newsletterWorld struct {
	t           *testing.T
	w           *Worker
	engine      *fakeEngine
	gate        *holdLog
	asked       []capabilityAsk
	capable     func(account, verb, resource string) bool // nil allows everything
	heldAtWrite [][]string
	hidden      string // the read, by its prefix, that shows a person nothing; "" for none
}

func newNewsletterWorld(t *testing.T) *newsletterWorld {
	t.Helper()
	nw := &newsletterWorld{t: t, gate: &holdLog{}, engine: &fakeEngine{answers: map[string]fakeAnswer{
		"query siteById":     {rows: []map[string]any{newsletterSiteRow(nil)}},
		"query audienceById": {rows: []map[string]any{audienceRow("aud-1", "self", nil)}},
	}}}
	nw.w = &Worker{
		store: NewStore(nw),
		capable: func(_ context.Context, account, verb, resource string) bool {
			nw.asked = append(nw.asked, capabilityAsk{account, verb, resource})
			return nw.capable == nil || nw.capable(account, verb, resource)
		},
		hold: nw.gate.hold,
		now:  func() time.Time { return templateNow },
	}
	return nw
}

// Execute notes the locks held at a mutation, then hands the statement on.
func (nw *newsletterWorld) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	if strings.HasPrefix(statement, "mutation ") {
		nw.heldAtWrite = append(nw.heldAtWrite, newsletterHeld(nw.gate))
	}
	if nw.hidden != "" && strings.HasPrefix(statement, nw.hidden) && !runsAsInstance(ctx) {
		return memql.NewResultWithOutput(nil), nil
	}
	return nw.engine.Execute(ctx, statement)
}

// newsletterHeld is the keys a holdLog holds now, sorted.
func newsletterHeld(g *holdLog) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Sorted(maps.Keys(g.held))
}

// answer makes the engine answer a statement that starts with prefix with
// rows, or with none.
func (nw *newsletterWorld) answer(prefix string, rows ...map[string]any) {
	nw.engine.mu.Lock()
	defer nw.engine.mu.Unlock()
	nw.engine.answers[prefix] = fakeAnswer{rows: rows}
}

// setBinding makes newsletterForSite answer the binding row.
func (nw *newsletterWorld) setBinding(row map[string]any) { nw.answer("query newsletterForSite", row) }

// configure runs campaignConfigureNewsletter as the owner.
func (nw *newsletterWorld) configure(args map[string]any) ([]memorynodes.MemoryNode, error) {
	nw.t.Helper()
	return nw.w.handleConfigureNewsletter(ownerCall(), args, 0)
}

// writes are the mutations the worker made, in order.
func (nw *newsletterWorld) writes() []engineCall { return callsWithPrefix(nw.engine, "mutation ") }

// newsletterSiteRow is the site s1 as siteById answers it: a live storefront
// in self, owned by owner-1, bound to the store store-1, its switch off. more
// replaces fields.
func newsletterSiteRow(more map[string]any) map[string]any {
	row := map[string]any{
		"id": "v1:deployables:site:s1", "ownerUserId": "v1:identity:user:owner-1", "accountId": "v1:accounts:account:self",
		"hostname": "s1.example.test", "kind": "shopify_storefront", "status": "live",
		"binding": map[string]any{"storeId": "store-1"}, "shopperForms": false,
	}
	maps.Copy(row, more)
	return row
}

// newsletterBindingRow is the binding of s1 as newsletterForSite answers it,
// saved at templateStored by owner-1: the audience aud-1, the store store-1
// and the sentence, turned on, every id canonical. more replaces fields.
func newsletterBindingRow(more map[string]any) map[string]any {
	row := map[string]any{
		"id": "v1:campaigns:newsletterBinding:" + newsletterID("s1"), "ownerUserId": "v1:identity:user:owner-1",
		"accountId": "v1:accounts:account:self", "siteId": "v1:deployables:site:s1", "storeId": "v1:deployables:store:store-1",
		"audienceId": "v1:campaigns:audience:aud-1", "consentText": newsletterConsent, "enabled": true,
		"createdAt": templateStored.Format(time.RFC3339Nano),
	}
	maps.Copy(row, more)
	return row
}

// newsletterArgs is a call that turns s1's sign-ups on into aud-1; mutate
// changes it.
func newsletterArgs(mutate func(map[string]any)) map[string]any {
	args := map[string]any{"siteId": "s1", "audienceId": "aud-1", "consentText": newsletterConsent, "enabled": true}
	if mutate != nil {
		mutate(args)
	}
	return args
}

// newsletterSaved is the receipt of a save, as its fields.
func newsletterSaved(t *testing.T, nodes []memorynodes.MemoryNode) map[string]any {
	t.Helper()
	if len(nodes) != 1 || nodes[0].ID != "campaignNewsletterSaved" {
		t.Fatalf("expected one campaignNewsletterSaved node, got %+v", nodes)
	}
	var out map[string]any
	if err := json.Unmarshal(nodes[0].Payload, &out); err != nil {
		t.Fatalf("decoding the receipt: %v", err)
	}
	return out
}

// newsletterForbiddenAs fails the test unless err is the permission refusal of
// sentence: its words, and memql.ErrCapabilityNotHeld to errors.Is, so the
// caller is told PermissionDenied.
func newsletterForbiddenAs(t *testing.T, err error, sentence string) {
	t.Helper()
	if err == nil || err.Error() != sentence {
		t.Fatalf("error = %v, want %q", err, sentence)
	}
	if !errors.Is(err, memql.ErrCapabilityNotHeld) || errors.Is(err, memql.ErrInvalidArgument) {
		t.Errorf("%q is not told as a missing permission: permission %v, invalid argument %v", sentence,
			errors.Is(err, memql.ErrCapabilityNotHeld), errors.Is(err, memql.ErrInvalidArgument))
	}
}

func TestConfigureNewsletterSavesTheBinding(t *testing.T) {
	nw := newNewsletterWorld(t)
	nodes, err := nw.configure(newsletterArgs(func(a map[string]any) { a["consentText"] = "  " + newsletterConsent + "\n" }))
	if err != nil {
		t.Fatal(err)
	}
	writes := nw.writes()
	if len(writes) != 1 {
		t.Fatalf("writes = %v, want the binding's one", writes)
	}
	now := templateNow.Format(time.RFC3339Nano)
	_, name, args := parseRenderedCall(writes[0].statement)
	want := map[string]any{
		"newsletterId": newsletterID("s1"), "accountId": "v1:accounts:account:self", "siteId": "s1", "storeId": "store-1",
		"audienceId": "aud-1", "consentText": newsletterConsent, "enabled": true, "versionTime": now,
		// A call with no testing list writes none, so a stored one is cleared.
		"testingAudienceId": "",
	}
	if name != "configureNewsletter" || !reflect.DeepEqual(args, want) {
		t.Errorf("wrote %s(%v), want configureNewsletter(%v)", name, args, want)
	}
	if p, _ := writes[0].ctx.Value(permitKey{}).(permit); p != (permit{mutation: "configureNewsletter", id: newsletterID("s1"), account: "self"}) ||
		!auth.OriginFromContext(writes[0].ctx).IsInternal() {
		t.Errorf("the write carried the permit %+v", p)
	}
	if !reflect.DeepEqual(nw.heldAtWrite, [][]string{{"campaign-newsletter:site:s1"}}) {
		t.Errorf("locks held at the write: %v, want the site's", nw.heldAtWrite)
	}
	if keys, held := nw.gate.snapshot(); held != 0 || !slices.Equal(keys, []string{"campaign-newsletter:site:s1"}) {
		t.Errorf("locks taken %v, %d still held", keys, held)
	}
	if got, want := newsletterSaved(t, nodes), map[string]any{"saved": true, "newsletterId": newsletterID("s1"), "revision": now, "enabled": true, "testingAudienceId": ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("receipt %v, want %v", got, want)
	}

	// Turning a binding off with its audience unchanged asks nothing of the
	// audience, so one archived since never keeps the form on.
	off := newNewsletterWorld(t)
	off.setBinding(newsletterBindingRow(nil))
	off.answer("query audienceById", audienceRow("aud-1", "self", map[string]any{"status": "archived"}))
	nodes, err = off.configure(newsletterArgs(func(a map[string]any) {
		a["enabled"], a["expectedRevision"] = false, templateStored.Format(time.RFC3339Nano)
	}))
	if err != nil {
		t.Fatalf("turning the binding off: %v", err)
	}
	if writes := off.writes(); len(writes) != 1 {
		t.Fatalf("turning off wrote %v, want one write", writes)
	} else if _, _, args := parseRenderedCall(writes[0].statement); args["enabled"] != false {
		t.Errorf("turning off wrote %v", args)
	}
	if got := newsletterSaved(t, nodes); got["enabled"] != false || got["revision"] != now {
		t.Errorf("receipt %v, want it off at %s", got, now)
	}
	if asked := callsWithPrefix(off.engine, "query audienceById"); len(asked) != 0 {
		t.Errorf("turning off read the audience %d times", len(asked))
	}

	// The sentence's bounds are inclusive: one of 10 bytes and one of 1000 are
	// saved as they are.
	for _, sentence := range []string{strings.Repeat("a", 10), strings.Repeat("a", 1000)} {
		bound := newNewsletterWorld(t)
		if _, err := bound.configure(newsletterArgs(func(a map[string]any) { a["consentText"] = sentence })); err != nil {
			t.Fatalf("a sentence of %d bytes: %v", len(sentence), err)
		}
		if writes := bound.writes(); len(writes) != 1 {
			t.Errorf("a sentence of %d bytes wrote %v, want one write", len(sentence), writes)
		} else if _, _, args := parseRenderedCall(writes[0].statement); args["consentText"] != sentence {
			t.Errorf("a sentence of %d bytes was written as %q", len(sentence), args["consentText"])
		}
	}
}

func TestConfigureNewsletterKeepsItsRevisionWhenNothingChanged(t *testing.T) {
	stored := templateStored.Format(time.RFC3339Nano)
	// The stored binding says what the call says, its ids canonical where the
	// call's are bare. With no revision, or with the stored one, the call
	// writes nothing and answers the stored revision.
	for _, revision := range []any{nil, stored} {
		nw := newNewsletterWorld(t)
		nw.setBinding(newsletterBindingRow(nil))
		nodes, err := nw.configure(newsletterArgs(func(a map[string]any) {
			if revision != nil {
				a["expectedRevision"] = revision
			}
		}))
		if err != nil {
			t.Fatalf("revision %v: %v", revision, err)
		}
		if writes := nw.writes(); len(writes) != 0 {
			t.Errorf("revision %v: an unchanged binding wrote %v", revision, writes)
		}
		if got, want := newsletterSaved(t, nodes), map[string]any{"saved": true, "newsletterId": newsletterID("s1"), "revision": stored, "enabled": true, "testingAudienceId": ""}; !reflect.DeepEqual(got, want) {
			t.Errorf("revision %v: receipt %v, want %v", revision, got, want)
		}
	}

	// A changed sentence at the stored revision writes a later one.
	nw := newNewsletterWorld(t)
	nw.setBinding(newsletterBindingRow(nil))
	const changed = "Yes, send me the monthly letter."
	nodes, err := nw.configure(newsletterArgs(func(a map[string]any) { a["consentText"], a["expectedRevision"] = changed, stored }))
	if err != nil {
		t.Fatal(err)
	}
	later := memql.VersionTimeAfter(templateStored, templateNow)
	if !later.After(templateStored) {
		t.Fatalf("the revision %v is not after %v", later, templateStored)
	}
	writes := nw.writes()
	if len(writes) != 1 {
		t.Fatalf("writes = %v, want one", writes)
	}
	if _, _, args := parseRenderedCall(writes[0].statement); args["consentText"] != changed || args["versionTime"] != later.Format(time.RFC3339Nano) {
		t.Errorf("wrote %v, want the sentence at %s", args, later.Format(time.RFC3339Nano))
	}
	if got := newsletterSaved(t, nodes); got["revision"] != later.Format(time.RFC3339Nano) {
		t.Errorf("receipt %v, want the revision %s", got, later.Format(time.RFC3339Nano))
	}

	// The revision is compared as a time: the stored one, written with another
	// offset, is the same revision.
	offset := newNewsletterWorld(t)
	offset.setBinding(newsletterBindingRow(nil))
	elsewhere := templateStored.In(time.FixedZone("", 2*60*60)).Format(time.RFC3339Nano)
	if elsewhere == stored {
		t.Fatalf("%s is written as the stored revision is", elsewhere)
	}
	if _, err := offset.configure(newsletterArgs(func(a map[string]any) { a["consentText"], a["expectedRevision"] = changed, elsewhere })); err != nil {
		t.Fatalf("the stored revision written as %s: %v", elsewhere, err)
	}
	if writes := offset.writes(); len(writes) != 1 {
		t.Errorf("the stored revision written as %s wrote %v, want one write", elsewhere, writes)
	}

	// A change made from a revision that is not the stored one is refused, and
	// so is one with no revision while a binding exists, or with one while none
	// does. Each changes the sentence: an unchanged call answers the stored
	// receipt before any revision is asked.
	for _, tc := range []struct {
		name     string
		stored   map[string]any
		revision any
	}{
		{"a stale revision", newsletterBindingRow(nil), templateStored.Add(-time.Second).Format(time.RFC3339Nano)},
		{"no revision while a binding exists", newsletterBindingRow(nil), nil},
		{"a revision while none exists", nil, stored},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nw := newNewsletterWorld(t)
			if tc.stored != nil {
				nw.setBinding(tc.stored)
			}
			_, err := nw.configure(newsletterArgs(func(a map[string]any) {
				a["consentText"] = changed
				if tc.revision != nil {
					a["expectedRevision"] = tc.revision
				}
			}))
			refusedAs(t, err, newsletterChanged)
			if writes := nw.writes(); len(writes) != 0 {
				t.Errorf("wrote %v", writes)
			}
		})
	}
}

// testingList changes a call to name id as the binding's testing list.
func testingList(id string) func(map[string]any) {
	return func(a map[string]any) { a["testingAudienceId"] = id }
}

// The testing list, the audience sign-ups on the site's sandbox host join, is
// saved bare beside the audience, compared bare, and answered in the receipt.
// A call that omits it clears it, at a new revision.
func TestConfigureNewsletterSavesItsTestingList(t *testing.T) {
	stored := templateStored.Format(time.RFC3339Nano)
	later := memql.VersionTimeAfter(templateStored, templateNow).Format(time.RFC3339Nano)
	const aud2 = `query audienceById(audienceId: "aud-2")`
	// saved answers the receipt of a call that wrote once, and what it wrote.
	saved := func(t *testing.T, nw *newsletterWorld, call func(map[string]any)) (map[string]any, map[string]any) {
		t.Helper()
		nodes, err := nw.configure(newsletterArgs(call))
		if err != nil {
			t.Fatal(err)
		}
		writes := nw.writes()
		if len(writes) != 1 {
			t.Fatalf("writes = %v, want the binding's one", writes)
		}
		_, _, args := parseRenderedCall(writes[0].statement)
		return newsletterSaved(t, nodes), args
	}

	t.Run("saved bare and answered", func(t *testing.T) {
		nw := newNewsletterWorld(t)
		nw.answer(aud2, audienceRow("aud-2", "self", map[string]any{"confirmation": "required"}))
		receipt, wrote := saved(t, nw, testingList(" v1:campaigns:audience:aud-2 "))
		if wrote["testingAudienceId"] != "aud-2" || wrote["audienceId"] != "aud-1" {
			t.Errorf("wrote the audience %v and the testing list %v, want aud-1 and aud-2", wrote["audienceId"], wrote["testingAudienceId"])
		}
		if receipt["testingAudienceId"] != "aud-2" || receipt["revision"] != templateNow.Format(time.RFC3339Nano) {
			t.Errorf("receipt %v, want the testing list aud-2 at %s", receipt, templateNow.Format(time.RFC3339Nano))
		}
		if asked := callsWithPrefix(nw.engine, aud2); len(asked) != 1 {
			t.Errorf("the testing list was read %d times, want once", len(asked))
		}
	})

	t.Run("the same list, bare or canonical, writes nothing", func(t *testing.T) {
		for _, held := range []string{"aud-2", "v1:campaigns:audience:aud-2"} {
			nw := newNewsletterWorld(t)
			nw.answer(aud2, audienceRow("aud-2", "self", nil))
			nw.setBinding(newsletterBindingRow(map[string]any{"testingAudienceId": held}))
			nodes, err := nw.configure(newsletterArgs(testingList("aud-2")))
			if err != nil {
				t.Fatalf("stored %s: %v", held, err)
			}
			if writes := nw.writes(); len(writes) != 0 {
				t.Errorf("stored %s: an unchanged binding wrote %v", held, writes)
			}
			if got := newsletterSaved(t, nodes); got["testingAudienceId"] != "aud-2" || got["revision"] != stored {
				t.Errorf("stored %s: receipt %v, want the testing list aud-2 at the stored revision", held, got)
			}
		}
	})

	t.Run("another list is a change", func(t *testing.T) {
		nw := newNewsletterWorld(t)
		nw.answer(`query audienceById(audienceId: "aud-3")`, audienceRow("aud-3", "self", nil))
		nw.setBinding(newsletterBindingRow(map[string]any{"testingAudienceId": "aud-2"}))
		receipt, wrote := saved(t, nw, func(a map[string]any) { a["testingAudienceId"], a["expectedRevision"] = "aud-3", stored })
		if wrote["testingAudienceId"] != "aud-3" || receipt["testingAudienceId"] != "aud-3" || receipt["revision"] != later {
			t.Errorf("wrote %v, receipt %v, want the testing list aud-3 at %s", wrote, receipt, later)
		}
	})

	t.Run("a call that omits it clears it", func(t *testing.T) {
		nw := newNewsletterWorld(t)
		nw.setBinding(newsletterBindingRow(map[string]any{"testingAudienceId": "aud-2"}))
		receipt, wrote := saved(t, nw, func(a map[string]any) { a["expectedRevision"] = stored })
		if v, ok := wrote["testingAudienceId"]; !ok || v != "" {
			t.Errorf("wrote %v, want the testing list written empty", wrote)
		}
		if receipt["testingAudienceId"] != "" || receipt["revision"] != later {
			t.Errorf("receipt %v, want no testing list at %s", receipt, later)
		}
		if asked := callsWithPrefix(nw.engine, aud2); len(asked) != 0 {
			t.Errorf("clearing the testing list read it %d times", len(asked))
		}
	})

	t.Run("a call that omits it, with none stored, writes nothing", func(t *testing.T) {
		nw := newNewsletterWorld(t)
		nw.setBinding(newsletterBindingRow(nil))
		if _, err := nw.configure(newsletterArgs(nil)); err != nil {
			t.Fatal(err)
		}
		if writes := nw.writes(); len(writes) != 0 {
			t.Errorf("an unchanged binding wrote %v", writes)
		}
	})

	// As the audience: a testing list archived since does not keep the form on.
	t.Run("turning off asks nothing of an unchanged list", func(t *testing.T) {
		nw := newNewsletterWorld(t)
		nw.answer(aud2, audienceRow("aud-2", "self", map[string]any{"status": "archived"}))
		nw.setBinding(newsletterBindingRow(map[string]any{"testingAudienceId": "aud-2"}))
		receipt, wrote := saved(t, nw, func(a map[string]any) {
			a["testingAudienceId"], a["enabled"], a["expectedRevision"] = "aud-2", false, stored
		})
		if wrote["enabled"] != false || wrote["testingAudienceId"] != "aud-2" || receipt["enabled"] != false {
			t.Errorf("wrote %v, receipt %v, want it off with its testing list", wrote, receipt)
		}
		if asked := callsWithPrefix(nw.engine, aud2); len(asked) != 0 {
			t.Errorf("turning off read the testing list %d times", len(asked))
		}
	})
}

// TestConfigureNewsletterAnUnreadableRevisionIsAFault: a stored binding whose
// createdAt reads as no time is a fault of the stored row, which no reload
// cures. The save answers a plain error, neither a refusal nor a missing
// permission, and writes nothing, whether the call changes the binding or not.
func TestConfigureNewsletterAnUnreadableRevisionIsAFault(t *testing.T) {
	const fault = "newsletter has no readable revision"
	for _, tc := range []struct {
		name      string
		createdAt any
		call      func(map[string]any)
	}{
		{"an unchanged call, the stored revision empty", "", nil},
		{"a changed sentence, the stored revision not a time", "latest", func(a map[string]any) {
			a["consentText"], a["expectedRevision"] = "Yes, send me the monthly letter.", "latest"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nw := newNewsletterWorld(t)
			nw.setBinding(newsletterBindingRow(map[string]any{"createdAt": tc.createdAt}))
			_, err := nw.configure(newsletterArgs(tc.call))
			if err == nil || err.Error() != fault || errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("error = %v, want the plain error %q", err, fault)
			}
			if writes := nw.writes(); len(writes) != 0 {
				t.Errorf("wrote %v", writes)
			}
		})
	}
}

func TestConfigureNewsletterRefusals(t *testing.T) {
	discoverytest.BothWays(t, testConfigureNewsletterRefusals)
}

func testConfigureNewsletterRefusals(t *testing.T) {
	const siteLock = "campaign-newsletter:site:s1"
	deny := func(verb, resource string) func(*newsletterWorld) {
		return func(nw *newsletterWorld) {
			nw.capable = func(account, v, r string) bool { return account != "self" || v != verb || r != resource }
		}
	}
	for _, tc := range []struct {
		name      string
		call      func(map[string]any)
		world     func(*newsletterWorld)
		anonymous bool
		forbidden bool   // the refusal is a missing permission
		sentence  string // the refusal's words
		locked    bool   // whether the site's lock was taken
	}{
		{name: "a site id outside the pattern", call: func(a map[string]any) { a["siteId"] = "s/1" }, sentence: newsletterSelectDeployable},
		{name: "no site id", call: func(a map[string]any) { delete(a, "siteId") }, sentence: newsletterSelectDeployable},
		{name: "no caller", anonymous: true, sentence: newsletterSelectDeployable},
		{name: "a missing site", world: func(nw *newsletterWorld) { nw.answer("query siteById") }, sentence: newsletterOwnedDeployable},
		{name: "a site with no account", world: func(nw *newsletterWorld) {
			nw.answer("query siteById", newsletterSiteRow(map[string]any{"accountId": ""}))
		}, sentence: newsletterOwnedDeployable},
		{name: "a site with no owner", world: func(nw *newsletterWorld) {
			nw.answer("query siteById", newsletterSiteRow(map[string]any{"ownerUserId": ""}))
		}, sentence: newsletterOwnedDeployable},
		{name: "no send authority", world: deny(auth.VerbUpdate, auth.ResourceData), forbidden: true, sentence: errNoSendAuthority.Error()},
		{name: "no read of the deployables", world: deny(auth.VerbRead, "app:deployables"), forbidden: true, sentence: newsletterPermission},
		{name: "no set-up part", world: deny(auth.VerbExecute, setUpPart), forbidden: true, sentence: errNoPart(setUpPart).Error()},
		{name: "the site's lock held by someone else", world: func(nw *newsletterWorld) {
			nw.gate.err = fmt.Errorf("%w: lock wait ended", memql.ErrWriteGateBusy)
		}, sentence: newsletterLocked},

		// Under the lock the site and the right to send are asked again.
		{name: "a site that loses its owner while the lock is taken", world: func(nw *newsletterWorld) {
			nw.gate.taking = func() { nw.answer("query siteById", newsletterSiteRow(map[string]any{"ownerUserId": ""})) }
		}, sentence: newsletterOwnedDeployable, locked: true},
		{name: "the right to send lost while the lock is taken", world: func(nw *newsletterWorld) {
			nw.gate.taking = func() { deny(auth.VerbUpdate, auth.ResourceData)(nw) }
		}, forbidden: true, sentence: errNoSendAuthority.Error(), locked: true},
		{name: "the set-up part lost while the lock is taken", world: func(nw *newsletterWorld) {
			nw.gate.taking = func() { deny(auth.VerbExecute, setUpPart)(nw) }
		}, forbidden: true, sentence: errNoPart(setUpPart).Error(), locked: true},
		{name: "enabled absent", call: func(a map[string]any) { delete(a, "enabled") }, sentence: newsletterChooseSignups, locked: true},
		{name: `enabled "yes"`, call: func(a map[string]any) { a["enabled"] = "yes" }, sentence: newsletterChooseSignups, locked: true},
		{name: "a sentence of 9 bytes", call: func(a map[string]any) { a["consentText"] = "Yes, sure" }, sentence: newsletterShortConsent, locked: true},
		{name: "a sentence of 1001 bytes", call: func(a map[string]any) { a["consentText"] = strings.Repeat("a", 1001) }, sentence: newsletterShortConsent, locked: true},
		{name: "a sentence with an inner newline", call: func(a map[string]any) { a["consentText"] = "Yes, email me news.\nI can unsubscribe." }, sentence: newsletterShortConsent, locked: true},
		{name: "a stored binding in client-b", world: func(nw *newsletterWorld) {
			nw.setBinding(newsletterBindingRow(map[string]any{"accountId": "v1:accounts:account:client-b"}))
		}, sentence: newsletterMoved, locked: true},
		{name: "an audience in client-b", world: func(nw *newsletterWorld) {
			nw.answer("query audienceById", audienceRow("aud-1", "client-b", nil))
		}, sentence: newsletterActiveAudience, locked: true},
		{name: "a missing audience", world: func(nw *newsletterWorld) { nw.answer("query audienceById") }, sentence: newsletterActiveAudience, locked: true},
		{name: "an archived audience", world: func(nw *newsletterWorld) {
			nw.answer("query audienceById", audienceRow("aud-1", "self", map[string]any{"status": "archived"}))
		}, sentence: newsletterActiveAudience, locked: true},

		// The testing list is held to the audience's rules, and is another list.
		{name: "a missing testing list", call: testingList("aud-2"), world: func(nw *newsletterWorld) {
			nw.answer(`query audienceById(audienceId: "aud-2")`)
		}, sentence: newsletterActiveTesting, locked: true},
		{name: "a testing list in client-b", call: testingList("aud-2"), world: func(nw *newsletterWorld) {
			nw.answer(`query audienceById(audienceId: "aud-2")`, audienceRow("aud-2", "client-b", nil))
		}, sentence: newsletterActiveTesting, locked: true},
		{name: "an archived testing list", call: testingList("aud-2"), world: func(nw *newsletterWorld) {
			nw.answer(`query audienceById(audienceId: "aud-2")`, audienceRow("aud-2", "self", map[string]any{"status": "archived"}))
		}, sentence: newsletterActiveTesting, locked: true},
		{name: "the audience as its own testing list", call: testingList("aud-1"), sentence: newsletterTestingApart, locked: true},
		{name: "the audience as its own testing list, by its canonical id", call: testingList("v1:campaigns:audience:aud-1"), sentence: newsletterTestingApart, locked: true},
	} {
		if auth.PlacesDecide() && tc.sentence == errNoSendAuthority.Error() {
			continue // the permission is all it takes there
		}
		if auth.PlacesDecide() && tc.sentence == newsletterPermission {
			continue // whoever sets sending up need not see the websites there
		}
		if auth.PlacesDecide() && tc.sentence == errNoPart(setUpPart).Error() {
			tc.sentence, tc.forbidden = newsletterOwnedDeployable, false // they are told of no website
		}
		t.Run(tc.name, func(t *testing.T) {
			nw := newNewsletterWorld(t)
			if tc.world != nil {
				tc.world(nw)
			}
			ctx := ownerCall()
			if tc.anonymous {
				ctx = context.Background()
			}
			_, err := nw.w.handleConfigureNewsletter(ctx, newsletterArgs(tc.call), 0)
			if tc.forbidden {
				newsletterForbiddenAs(t, err, tc.sentence)
			} else {
				refusedAs(t, err, tc.sentence)
			}
			if writes := nw.writes(); len(writes) != 0 {
				t.Errorf("wrote %v", writes)
			}
			var want []string
			if tc.locked {
				want = []string{siteLock}
			}
			keys, held := nw.gate.snapshot()
			if !slices.Equal(keys, want) {
				t.Errorf("locks taken %v, want %v", keys, want)
			}
			if held != 0 {
				t.Errorf("%d locks still held", held)
			}
		})
	}
}

func TestNewsletterLeavesTheSiteSwitchAlone(t *testing.T) {
	nw := newNewsletterWorld(t)
	on, err := nw.configure(newsletterArgs(nil))
	if err != nil {
		t.Fatal(err)
	}
	saved := newsletterSaved(t, on)
	// The binding as the engine now answers it, then turned off at its
	// revision.
	writes := nw.writes()
	if len(writes) != 1 {
		t.Fatalf("writes = %v, want the binding's one", writes)
	}
	_, _, written := parseRenderedCall(writes[0].statement)
	nw.setBinding(newsletterBindingRow(map[string]any{"siteId": written["siteId"], "storeId": written["storeId"], "audienceId": written["audienceId"], "createdAt": written["versionTime"]}))
	off, err := nw.configure(newsletterArgs(func(a map[string]any) { a["enabled"], a["expectedRevision"] = false, saved["revision"] }))
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range callsWithPrefix(nw.engine, "") {
		if !strings.HasPrefix(c.statement, "query ") && !strings.HasPrefix(c.statement, "mutation configureNewsletter(") {
			t.Errorf("ran %s", c.statement)
		}
		if strings.Contains(c.statement, "updateSiteShopperForms") {
			t.Errorf("touched the switch: %s", c.statement)
		}
	}
	if writes := nw.writes(); len(writes) != 2 {
		t.Errorf("writes = %v, want the binding on, then off", writes)
	}
	for _, ask := range nw.asked {
		if ask.resource == "app:deployables/publish" {
			t.Errorf("asked %+v", ask)
		}
	}
	for _, receipt := range [][]memorynodes.MemoryNode{on, off} {
		if keys := slices.Sorted(maps.Keys(newsletterSaved(t, receipt))); !slices.Equal(keys, []string{"enabled", "newsletterId", "revision", "saved", "testingAudienceId"}) {
			t.Errorf("the receipt says %v", keys)
		}
	}
	if got := newsletterSaved(t, off); got["enabled"] != false {
		t.Errorf("turned off, the receipt says %v", got)
	}
}

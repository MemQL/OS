package campaigns

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// audience_test.go -- campaignSaveAudience: one of an organization's
// audiences, saved as the owner's files describe it, on the savingEngine of
// template_test.go.

const (
	audienceNameRule        = "Name the audience (up to 200 characters)."
	audienceDescriptionRule = "Keep the description under 1000 characters."
	chooseAudience          = "choose an organization and an audience id (up to 160 letters, digits, - and _)"
	audienceConfirmRule     = "choose the audience's confirmation: none or required"
	audienceStatusRule      = "choose the audience's status: active or archived"
	audienceMoved           = "an audience cannot move between organizations; create another instead"
)

// saveAudienceArgs is a call that saves the audience letters of self; each
// mutate changes the arguments.
func saveAudienceArgs(mutate ...func(map[string]any)) map[string]any {
	args := map[string]any{"audienceId": "letters", "accountId": "self", "name": "Letters"}
	for _, m := range mutate {
		m(args)
	}
	return args
}

// savedAudience is the receipt a caller reads.
type savedAudience struct {
	AudienceID string `json:"audienceId"`
	Status     string `json:"status"`
	Saved      bool   `json:"saved"`
}

// saveAudience runs campaignSaveAudience as the owner.
func (sw *saveWorld) saveAudience(args map[string]any) (savedAudience, error) {
	sw.t.Helper()
	nodes, err := sw.w.handleSaveAudience(ownerCall(), args, 0)
	if err != nil {
		return savedAudience{}, err
	}
	if len(nodes) != 1 || nodes[0].ID != "campaignAudienceSaved" {
		sw.t.Fatalf("expected one campaignAudienceSaved node, got %+v", nodes)
	}
	var out savedAudience
	if err := json.Unmarshal(nodes[0].Payload, &out); err != nil {
		sw.t.Fatalf("decoding the receipt: %v", err)
	}
	return out, nil
}

func TestSaveAudienceMovesAlongItsLifecycle(t *testing.T) {
	sw := newSaveWorld(t)
	described := func(a map[string]any) { a["description"] = "News from the shop." }
	for _, step := range []struct {
		name   string
		mutate []func(map[string]any)
		want   []string
		status string
	}{
		{"create", []func(map[string]any){described}, []string{"createAudience"}, "active"},
		{"the same again", []func(map[string]any){described}, nil, "active"},
		{"rename", []func(map[string]any){described, func(a map[string]any) { a["name"] = "Monthly letters" }}, []string{"updateAudience"}, "active"},
		{"the same again", []func(map[string]any){described, func(a map[string]any) { a["name"] = "Monthly letters" }}, nil, "active"},
		{"require confirmation", []func(map[string]any){described, func(a map[string]any) {
			a["name"], a["confirmation"] = "Monthly letters", "required"
		}}, []string{"setAudienceConfirmation"}, "active"},
		{"no confirmation named keeps it", []func(map[string]any){described, func(a map[string]any) { a["name"] = "Monthly letters" }}, nil, "active"},
		{"archive", []func(map[string]any){described, func(a map[string]any) { a["name"], a["status"] = "Monthly letters", "archived" }}, []string{"archiveAudience"}, "archived"},
		{"the same again", []func(map[string]any){described, func(a map[string]any) { a["name"], a["status"] = "Monthly letters", "archived" }}, nil, "archived"},
		{"no status named keeps it", []func(map[string]any){described, func(a map[string]any) { a["name"] = "Monthly letters" }}, nil, "archived"},
		{"restore", []func(map[string]any){described, func(a map[string]any) { a["name"], a["status"] = "Monthly letters", "active" }}, []string{"restoreAudience"}, "active"},
		{"the same again", []func(map[string]any){described, func(a map[string]any) { a["name"], a["status"] = "Monthly letters", "active" }}, nil, "active"},
		{"no description clears it", []func(map[string]any){func(a map[string]any) { a["name"] = "Monthly letters" }}, []string{"updateAudience"}, "active"},
	} {
		before := len(sw.engine.writes())
		receipt, err := sw.saveAudience(saveAudienceArgs(step.mutate...))
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		got := sw.engine.mutations(before)
		if strings.Join(got, ",") != strings.Join(step.want, ",") {
			t.Errorf("%s: wrote %v, want %v", step.name, got, step.want)
		}
		if want := (savedAudience{AudienceID: "letters", Status: step.status, Saved: len(step.want) > 0}); receipt != want {
			t.Errorf("%s: receipt = %+v, want %+v", step.name, receipt, want)
		}
	}

	stored := sw.engine.row("audience", "letters")
	if stored["name"] != "Monthly letters" || stored["description"] != "" || stored["confirmation"] != "required" || stored["status"] != "active" {
		t.Errorf("stored %v", stored)
	}
	writes := sw.engine.writes()
	if _, _, args := parseRenderedCall(writes[0].statement); args["accountId"] != "v1:accounts:account:self" || args["description"] != "News from the shop." {
		t.Errorf("createAudience(%v)", args)
	}
	for _, w := range writes {
		_, name, _ := parseRenderedCall(w.statement)
		if p, _ := w.ctx.Value(permitKey{}).(permit); p != (permit{mutation: name, id: "letters", account: "self"}) || !auth.OriginFromContext(w.ctx).IsInternal() {
			t.Errorf("%s carried the permit %+v", name, p)
		}
	}
	if keys, held := sw.gate.snapshot(); held != 0 || len(keys) == 0 || keys[0] != "campaign-audience:letters" {
		t.Errorf("locks taken %v, %d still held", keys, held)
	}

	// An audience that is to be archived from the start is created, then archived.
	away := newSaveWorld(t)
	receipt, err := away.saveAudience(saveAudienceArgs(func(a map[string]any) { a["status"], a["confirmation"] = "archived", "required" }))
	if err != nil {
		t.Fatal(err)
	}
	if got := away.engine.mutations(0); strings.Join(got, ",") != "createAudience,archiveAudience" || receipt.Status != "archived" {
		t.Errorf("wrote %v with receipt %+v", got, receipt)
	}
	if _, _, args := parseRenderedCall(away.engine.writes()[0].statement); args["confirmation"] != "required" {
		t.Errorf("createAudience(%v): the confirmation goes with the creation", args)
	}
}

func TestSaveAudienceHoldsItsRules(t *testing.T) {
	discoverytest.BothWays(t, testSaveAudienceHoldsItsRules)
}

func testSaveAudienceHoldsItsRules(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		mutate func(map[string]any)
		want   string
	}{
		{"no audience id", ownerCall(), func(a map[string]any) { a["audienceId"] = "" }, chooseAudience},
		{"an audience id with a slash", ownerCall(), func(a map[string]any) { a["audienceId"] = "letters/2" }, chooseAudience},
		{"no organization", ownerCall(), func(a map[string]any) { a["accountId"] = "" }, chooseAudience},
		{"nobody is signed in", context.Background(), func(map[string]any) {}, chooseAudience},
		{"no name", ownerCall(), func(a map[string]any) { a["name"] = " " }, audienceNameRule},
		{"a name of 201 characters", ownerCall(), func(a map[string]any) { a["name"] = strings.Repeat("é", 201) }, audienceNameRule},
		{"a name with a tab", ownerCall(), func(a map[string]any) { a["name"] = "Monthly\tletters" }, audienceNameRule},
		{"a description of 1001 characters", ownerCall(), func(a map[string]any) { a["description"] = strings.Repeat("é", 1001) }, audienceDescriptionRule},
		{"a confirmation outside the two", ownerCall(), func(a map[string]any) { a["confirmation"] = "double" }, audienceConfirmRule},
		{"a status outside the two", ownerCall(), func(a map[string]any) { a["status"] = "deleted" }, audienceStatusRule},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newSaveWorld(t)
			_, err := sw.w.handleSaveAudience(tc.ctx, saveAudienceArgs(tc.mutate), 0)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if keys, _ := sw.gate.snapshot(); len(keys) != 0 || len(sw.engine.calls) != 0 {
				t.Fatalf("a refused audience took the lock or reached the engine: lock %v, calls %v", keys, sw.engine.calls)
			}
		})
	}

	sw := newSaveWorld(t)
	if _, err := sw.saveAudience(saveAudienceArgs(func(a map[string]any) {
		a["name"], a["description"] = strings.Repeat("é", 200), strings.Repeat("é", 1000)+"\n"
	})); err != nil {
		t.Errorf("a name of 200 characters and a description of 1000: %v", err)
	}

	moved := newSaveWorld(t)
	moved.engine.setRow(map[string]any{"id": "v1:campaigns:audience:letters", "accountId": "v1:accounts:account:client-b", "name": "Letters", "status": "active"})
	if _, err := moved.saveAudience(saveAudienceArgs()); err == nil || err.Error() != audienceMoved {
		t.Errorf("another organization's audience: %v, want %q", err, audienceMoved)
	}

	closed := newSaveWorld(t)
	closed.capable = func(string, string, string) bool { return false }
	if _, err := closed.saveAudience(saveAudienceArgs()); !errors.Is(err, without(errNoSendAuthority, "see")) {
		t.Errorf("no send authority: %v, want %q", err, without(errNoSendAuthority, "see"))
	}
	for name, sw := range map[string]*saveWorld{"moved": moved, "closed": closed} {
		if writes := sw.engine.writes(); len(writes) != 0 {
			t.Errorf("%s: wrote %v", name, writes)
		}
	}
	if keys, _ := closed.gate.snapshot(); len(keys) != 0 {
		t.Errorf("no send authority still took the lock %v", keys)
	}
}

// TestWhomARunningSeriesWritesToIsItsSendersToChange: whether a list asks for
// confirmation, and whether it is archived, decide whom a series that is on
// writes to. Whoever writes changes neither without the right to send, and a
// save that would is refused whole. A name, a description, a list that no
// running series is on and a new list ask for no more than writing.
func TestWhomARunningSeriesWritesToIsItsSendersToChange(t *testing.T) {
	discoverytest.BothWays(t, testWhomARunningSeriesWritesToIsItsSendersToChange)
}

func testWhomARunningSeriesWritesToIsItsSendersToChange(t *testing.T) {
	with := func(key, value string) func(map[string]any) { return func(a map[string]any) { a[key] = value } }
	on := func(audience, account, status, kind string) map[string]any {
		return storedJourneyRow("j1", account, status, map[string]any{"trigger": map[string]any{"kind": kind, "audienceId": audience}})
	}
	changes := map[string]struct {
		confirmation, status string // the list's, as stored
		args                 map[string]any
		asks                 bool // for sending too, while a series is on
	}{
		"no more confirmation":       {"required", "active", saveAudienceArgs(with("confirmation", "none")), true},
		"confirmation":               {"", "active", saveAudienceArgs(with("confirmation", "required")), true},
		"an archive":                 {"required", "active", saveAudienceArgs(with("status", "archived")), true},
		"a restore":                  {"required", "archived", saveAudienceArgs(with("status", "active")), true},
		"a name with a confirmation": {"required", "active", saveAudienceArgs(with("name", "News"), with("confirmation", "none")), true},
		"a name":                     {"required", "active", saveAudienceArgs(with("name", "News")), false},
		"a description":              {"required", "active", saveAudienceArgs(with("description", "Monthly.")), false},
		"a name, the rest as it is":  {"", "", saveAudienceArgs(with("name", "News"), with("confirmation", "none"), with("status", "active")), false},
	}
	for _, tc := range []struct {
		name    string
		series  map[string]any
		sending bool // the writer may send too
		runs    bool // a series is on that list
	}{
		{"a series for who joins", on("letters", "self", "active", "joined"), false, true},
		{"a series for who confirms", on("letters", "self", "active", "confirmed"), false, true},
		{"a running series, and they may send", on("letters", "self", "active", "joined"), true, true},
		{"a paused series", on("letters", "self", "paused", "joined"), false, false},
		{"a draft", on("letters", "self", "draft", "joined"), false, false},
		{"a running series on another list", on("others", "self", "active", "joined"), false, false},
		{"no series", nil, false, false},
	} {
		for name, change := range changes {
			t.Run(tc.name+", "+name, func(t *testing.T) {
				sw := newSaveWorld(t)
				sw.engine.setRow(map[string]any{"id": "v1:campaigns:audience:letters", "accountId": "v1:accounts:account:self", "name": "Letters",
					"confirmation": change.confirmation, "status": change.status})
				if tc.series != nil {
					sw.engine.setRow(tc.series)
				}
				sw.capable = func(_, _, resource string) bool { return tc.sending || resource != sendPart }
				got, err := sw.saveAudience(change.args)
				if !change.asks || !tc.runs || tc.sending {
					if err != nil || !got.Saved {
						t.Fatalf("answered %+v, %v, want it saved", got, err)
					}
					return
				}
				if !errors.Is(err, alsoSends(errAudienceRunning)) || !errors.Is(err, memql.ErrCapabilityNotHeld) {
					t.Errorf("error = %v, want %q", err, alsoSends(errAudienceRunning))
				}
				if writes := sw.engine.writes(); len(writes) != 0 {
					t.Errorf("wrote %v", writes)
				}
				for _, scan := range sw.engine.statements("query activeJourneys") {
					if ac, _ := auth.AccessFromContext(scan.ctx); ac == nil || !ac.Synthetic {
						t.Errorf("the series were read as %+v, want the instance", ac)
					}
				}
				if keys, held := sw.gate.snapshot(); held != 0 || !reflect.DeepEqual(keys, []string{"campaign-audience:letters"}) {
					t.Errorf("took the locks %v, %d still held", keys, held)
				}
			})
		}
	}

	unread := func(t *testing.T) *saveWorld {
		sw := newSaveWorld(t)
		sw.engine.unread = map[string]error{"activeJourneys": errors.New("the database is unreachable")}
		sw.capable = func(_, _, resource string) bool { return resource != sendPart }
		return sw
	}
	t.Run("series that cannot be read refuse", func(t *testing.T) {
		sw := unread(t)
		sw.engine.setRow(map[string]any{"id": "v1:campaigns:audience:letters", "accountId": "v1:accounts:account:self", "name": "Letters", "confirmation": "required", "status": "active"})
		if _, err := sw.saveAudience(saveAudienceArgs(with("confirmation", "none"))); err == nil || errors.Is(err, memql.ErrCapabilityNotHeld) || len(sw.engine.writes()) != 0 {
			t.Errorf("error = %v, %d writes, want the read's failure and none", err, len(sw.engine.writes()))
		}
	})
	t.Run("a new list asks nothing of the series", func(t *testing.T) {
		if got, err := unread(t).saveAudience(saveAudienceArgs(with("confirmation", "required"), with("status", "archived"))); err != nil || !got.Saved {
			t.Errorf("answered %+v, %v", got, err)
		}
	})
}

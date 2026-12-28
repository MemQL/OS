//go:build live

package live

// campaigns_rights_live_test.go -- in Campaigns, writing, sending and setting up are three
// rights. A Viewer of the organization is given them by name, one at a time, and does what
// each opens and nothing else. Whoever writes and doesn't send leaves alone a template that a
// running series sends, and whom the series writes to.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/discovery"
)

func TestCampaignRightsLive(t *testing.T) {
	signIn, api := os.Getenv("LIVE_SIGNIN_HTTP"), os.Getenv("LIVE_API_STREAM")
	if signIn == "" || api == "" {
		t.Fatal("run this through `make test-live`, which starts the nodes and names them")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	owner := instanceOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	const id, list, sender = "rights-writer", "rights-list", "rights-sender"
	writer := enrolAs(t, ctx, signIn, owner, id, "viewer")
	giveRole(t, ctx, owner, id, "viewer")
	writer.signIn(t, ctx, signIn, id)
	writer.connect(t, ctx, api)

	does := func(p *livePerson, op string, args fm) client.Row {
		t.Helper()
		rows := p.mustRows(t, ctx, op, call(t, "builtin "+op, args))
		if len(rows) != 1 {
			t.Fatalf("%s answered %v", op, rows)
		}
		return rows[0]
	}
	refused := func(what, op string, args fm) {
		t.Helper()
		_, err := writer.queries.ExecuteNamed(ctx, op, call(t, "builtin "+op, args))
		var refusal *client.QueryError
		if !errors.As(err, &refusal) || refusal.Code != "PermissionDenied" || refusal.ProtocolCode != "capability_not_held" {
			t.Errorf("%s answered %v, want PermissionDenied capability_not_held", what, err)
		}
	}
	grant := func(verb, resource string) (end func()) {
		t.Helper()
		given := does(owner, "grantSet", fm{"subjectKind": "user", "subjectId": id, "verb": verb, "resourceType": resource, "effect": "allow"})
		if given["ok"] != true {
			t.Fatalf("grantSet %s %s answered %v", verb, resource, given)
		}
		return func() {
			t.Helper()
			if ended := does(owner, "grantRevoke", fm{"grantId": given["grantId"]}); ended["ok"] != true {
				t.Fatalf("grantRevoke %s %s answered %v", verb, resource, ended)
			}
		}
	}
	template := func(name, action, revision, text string) fm {
		return fm{"templateId": name, "accountId": "self", "name": name, "action": action, "expectedRevision": revision,
			"content": fm{"subject": "News", "textBody": text + "\n\nLeave the list: {{unsubscribeUrl}}"}}
	}
	published := func(name string) string {
		t.Helper()
		saved := does(owner, "campaignSaveTemplate", template(name, "save", "", "Hello."))
		return fmt.Sprint(does(owner, "campaignSaveTemplate", template(name, "publish", fmt.Sprint(saved["revision"]), "Hello."))["revision"])
	}
	series := func(name, sends, revision string) fm {
		args := fm{"journeyId": name, "accountId": "self", "name": name, "trigger": fm{"kind": "confirmed", "audienceId": list},
			"steps": []any{fm{"id": "hello", "kind": "send", "templateId": sends, "senderIdentityId": sender}}}
		if revision != "" {
			args["expectedRevision"] = revision
		}
		return args
	}
	turned := func(name, action string, revision any) fm {
		return fm{"journeyId": name, "action": action, "expectedRevision": revision}
	}

	// The owner sets up a list, a sender, a series that runs and one that is a draft.
	does(owner, "campaignSaveSender", fm{"senderIdentityId": sender, "accountId": "self", "address": "news@example.test", "fromName": "News"})
	does(owner, "campaignSaveAudience", fm{"audienceId": list, "accountId": "self", "name": "Letters", "confirmation": "required"})
	does(owner, "campaignSaveAudience", fm{"audienceId": "rights-quiet-list", "accountId": "self", "name": "Quiet", "confirmation": "required"})
	running := published("rights-running-email")
	published("rights-draft-email")
	on := does(owner, "campaignSetJourneyState", turned("rights-running", "activate", does(owner, "campaignSaveJourney", series("rights-running", "rights-running-email", ""))["revision"]))
	if on["status"] != "active" {
		t.Fatalf("the series that runs answered %v", on)
	}
	draft := does(owner, "campaignSaveJourney", series("rights-draft", "rights-draft-email", ""))

	// A Viewer changes no records at all, so they are given that too, as os-deploy's role
	// "email" gives it. Alone it opens nothing in Campaigns.
	grant("create", "data")
	grant("update", "data")
	endReading := grant("read", "app:campaigns")
	refused("saving a template with no part of Campaigns", "campaignSaveTemplate", template("rights-new-email", "save", "", "Mine."))

	// Writing alone.
	endWriting := grant("execute", "app:campaigns/write")
	does(writer, "campaignSaveTemplate", template("rights-new-email", "save", "", "Mine."))
	refused("sending a newsletter", "campaignSendNewsletter", fm{"templateId": "rights-draft-email", "audienceId": list, "senderIdentityId": sender})
	refused("switching a series on", "campaignSetJourneyState", turned("rights-draft", "activate", draft["revision"]))
	refused("switching a series off", "campaignSetJourneyState", turned("rights-running", "pause", on["revision"]))
	refused("saving a sender", "campaignSaveSender", fm{"senderIdentityId": sender, "accountId": "self", "address": "other@example.test", "fromName": "News"})
	changed := series("rights-draft", "rights-draft-email", fmt.Sprint(draft["revision"]))
	changed["name"] = "Renamed"
	if draft = does(writer, "campaignSaveJourney", changed); draft["saved"] != true || draft["status"] != "draft" {
		t.Errorf("saving a series that is a draft answered %v", draft)
	}
	refused("saving a template that a running series sends", "campaignSaveTemplate", template("rights-running-email", "save", running, "Other words."))
	refused("archiving a template that a running series sends", "campaignSaveTemplate", template("rights-running-email", "archive", running, "Hello."))

	unconfirmed := fm{"audienceId": list, "accountId": "self", "name": "Letters", "confirmation": "none"}
	refused("asking no confirmation of a list with a running series", "campaignSaveAudience", unconfirmed)
	refused("archiving a list with a running series", "campaignSaveAudience", fm{"audienceId": list, "accountId": "self", "name": "Letters", "status": "archived"})
	// What they are offered for that list is what they may do.
	offered := func() (fields []string) {
		t.Helper()
		for _, in := range discovered(t, ctx, writer, fm{"app": "campaigns", "recordType": "audience", "recordId": list})["campaignSaveAudience.edit"].Inputs {
			if in.Source == discovery.Person {
				fields = append(fields, in.Name)
			}
		}
		slices.Sort(fields)
		return fields
	}
	if got := offered(); !slices.Equal(got, []string{"description", "name"}) {
		t.Errorf("for a list with a running series they are offered %v", got)
	}
	if saved := does(writer, "campaignSaveAudience", fm{"audienceId": list, "accountId": "self", "name": "Letters", "description": "Monthly."}); saved["saved"] != true {
		t.Errorf("describing a list with a running series answered %v", saved)
	}
	if saved := does(writer, "campaignSaveAudience", fm{"audienceId": "rights-quiet-list", "accountId": "self", "name": "Quiet", "confirmation": "none"}); saved["saved"] != true {
		t.Errorf("asking no confirmation of a list with no series answered %v", saved)
	}

	// Writing and sending.
	endSending := grant("execute", "app:campaigns/send")
	if saved := does(writer, "campaignSaveTemplate", template("rights-running-email", "save", running, "Other words.")); saved["status"] != "draft" {
		t.Errorf("saving a template that a running series sends answered %v", saved)
	}
	if got := offered(); !slices.Equal(got, []string{"confirmation", "description", "name", "status"}) {
		t.Errorf("whoever may send too is offered %v", got)
	}
	if draft = does(writer, "campaignSetJourneyState", turned("rights-draft", "activate", draft["revision"])); draft["status"] != "active" {
		t.Errorf("switching a series on answered %v", draft)
	}
	if saved := does(writer, "campaignSaveAudience", unconfirmed); saved["saved"] != true {
		t.Errorf("asking no confirmation of a list with a running series answered %v", saved)
	}

	// Sending alone switches series off, and writes nothing.
	endWriting()
	refused("saving a template", "campaignSaveTemplate", template("rights-newer-email", "save", "", "Mine."))
	for name, revision := range map[string]any{"rights-draft": draft["revision"], "rights-running": on["revision"]} {
		if off := does(writer, "campaignSetJourneyState", turned(name, "pause", revision)); off["status"] != "paused" {
			t.Errorf("switching %s off answered %v", name, off)
		}
	}
	refused("saving a sender", "campaignSaveSender", fm{"senderIdentityId": sender, "accountId": "self", "address": "other@example.test", "fromName": "News"})

	// Setting up alone.
	endSending()
	grant("execute", "app:campaigns/set-up")
	if saved := does(writer, "campaignSaveSender", fm{"senderIdentityId": sender, "accountId": "self", "address": "other@example.test", "fromName": "News"}); saved["saved"] != true {
		t.Errorf("saving a sender answered %v", saved)
	}

	// Without the right to read, no record is saved, one that is stored included.
	endReading()
	refused("saving a sender without reading", "campaignSaveSender", fm{"senderIdentityId": sender, "accountId": "self", "address": "third@example.test", "fromName": "News"})
	refused("making a sender without reading", "campaignSaveSender", fm{"senderIdentityId": "rights-new-sender", "accountId": "self", "address": "third@example.test", "fromName": "News"})
	if stored := owner.mustRows(t, ctx, "senderIdentityById", call(t, "query senderIdentityById", fm{"senderIdentityId": sender})); len(stored) != 1 || stored[0]["address"] != "other@example.test" {
		t.Errorf("the sender is stored as %v", stored)
	}
}

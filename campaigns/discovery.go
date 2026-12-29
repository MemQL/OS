package campaigns

import (
	"context"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery"
)

func init() {
	discovery.Register(discovery.App{Protected: []discovery.Protected{
		{ID: "linkKeys", Title: "Manage email link keys", Operations: "campaignLinkKey", Check: linkAdministration},
		{ID: "journeyEditor", Title: "Edit automation triggers and steps", Operations: "campaignSaveJourney", Check: editAutomation},
		{ID: "enrollments", Title: "Review enrollment history", Operations: "journeyEnrollmentsByStatus", Check: withPeople(selectedJourney)},
		{ID: "retry", Title: "Review failed enrollments", Operations: "campaignRetryEnrollments", Check: inspectFailures},
		{ID: "templateHistory", Title: "Review a saved template revision", Operations: "templateAtRevision", Check: selectedTemplate},
		{ID: "newsletter", Title: "Configure a newsletter and link host", Operations: "campaignConfigureNewsletter campaignSetLinkHost newsletterForSite", Check: sendingSetup},
		{ID: "migration", Title: "Review an individual newsletter migration", Operations: "campaignMovePerson", Check: personMigration},
	},
		RecordType: "audience", RecordTypes: []string{"audience", "sender", "journey", "template"}, Inspect: inspectCampaign, ID: "campaigns", Domain: "campaigns", Provider: "campaigns", Resource: "app:campaigns",
		Excluded: map[string]string{
			"campaignSubscribe":   "storefront only",
			"campaignJourneyExit": "automation only", "campaignJourneyComplete": "automation only",
			"campaignJourneyAdvance": "automation only", "campaignJourneyWait": "automation only",
			"campaignJourneyAwaitConfirmation": "automation only", "campaignJourneySend": "automation only",
			"campaignJourneysToRetire": "automation only", "campaignActiveJourneys": "automation only",
			"campaignRetireJourney": "automation only", "campaignRunJourney": "automation only",
			"campaignJourneySweep": "automation only",
			"campaignLinkKey":      "dedicated handler required",
		}, Name: "Campaigns", Purpose: "Manage audiences and email journeys.", Tasks: []discovery.Binding{
			{Operation: "templatesForAccount", Channel: "query", Subject: "template", Intent: "list", Effect: "List templates in this organization.", Shape: "page", Inputs: map[string]string{"accountId": discovery.Account, "status": discovery.Person}, Outputs: []string{"id", "name", "status", "purpose", "createdAt"}},
			{Operation: "templateById", Channel: "query", Subject: "template", Intent: "read", Effect: "Review the selected template and revision.", Shape: "one", RecordType: "template", RequiresRecord: true, Check: campaignRecord, Inputs: map[string]string{"templateId": discovery.Record}, Outputs: []string{"id", "name", "status", "purpose", "createdAt"}},
			templateTask("create"), templateTask("save"), templateTask("publish"), templateTask("archive"), templateTask("restore"), templateTask("classify"),
			{
				Channel: "query", Operation: "audiences",
				Subject: "audience", Intent: "list",
				Effect: "List audiences in this organization.", Shape: "page",
				Inputs:  map[string]string{"accountId": discovery.Account, "status": discovery.Person},
				Outputs: []string{"id", "name", "status", "confirmation"},
			},
			{
				Channel: "query", Operation: "audienceById",
				Subject: "audience", Intent: "read",
				Effect: "Read the selected audience.", Shape: "one", RequiresRecord: true,
				Check:   selectedAudience,
				Inputs:  map[string]string{"audienceId": discovery.Record},
				Outputs: []string{"id", "name", "description", "status", "confirmation"},
			},
			audienceSave(false), audienceSave(true),
			{Operation: "audienceRosterSize", Channel: "query", Subject: "audience", Intent: "size", Effect: "Count all people in the selected audience.", Shape: "one", RequiresRecord: true, Check: withPeople(selectedAudience), Inputs: map[string]string{"audienceId": discovery.Record}, Outputs: []string{"count", "atLeast"}},
			{Operation: "audienceSubscriberCount", Channel: "query", Subject: "audience", Intent: "subscribers", Effect: "Count subscribers in the selected audience.", Shape: "one", RequiresRecord: true, Check: withPeople(selectedAudience), Inputs: map[string]string{"audienceId": discovery.Record}, Outputs: []string{"count", "atLeast"}},
			numbers("people", "audience", "Count all people in the selected audience."), numbers("subscribers", "audience", "Count subscribers in the selected audience."), numbers("runs", "journey", "Count runs for this journey."),
			{Operation: "campaignSendingReadiness", Channel: "builtin", Subject: "delivery", Intent: "check", Effect: "Check whether this organization can send mail.", Shape: "one",
				Inputs: map[string]string{"accountId": discovery.Account, "senderIdentityId": discovery.Previous}, Outputs: []string{"ready", "reason"},
				Check: func(ctx context.Context, r discovery.Request) bool {
					w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
					return ok && w.requireSendAuthority(ctx, r.Session.Account.AccountID) == nil
				}, Variants: func(context.Context, discovery.Request) []discovery.Variant {
					return []discovery.Variant{{Omit: []string{"senderIdentityId"}}}
				}},
			senderSave(false), senderSave(true),
			{Operation: "senderIdentityById", Channel: "query", Subject: "sender", Intent: "read", Effect: "Inspect the selected sender.", Shape: "one", RecordType: "sender", RequiresRecord: true, Check: campaignRecord, Inputs: map[string]string{"senderIdentityId": discovery.Record}, Outputs: []string{"id", "address", "fromName", "replyTo", "status"}},
			{Operation: "journeyById", Channel: "query", Subject: "journey", Intent: "read", Effect: "Inspect the selected journey and its revision.", Shape: "one", RecordType: "journey", RequiresRecord: true, Check: campaignRecord, Inputs: map[string]string{"journeyId": discovery.Record}, Outputs: []string{"id", "name", "description", "status", "createdAt"}},
			{Operation: "journeyEnrollmentCounts", Channel: "query", Subject: "journey", Intent: "count", Effect: "Count runs for this journey.", Shape: "one", RecordType: "journey", RequiresRecord: true, Check: withPeople(campaignRecord), Inputs: map[string]string{"journeyId": discovery.Record, "status": discovery.Person, "stepId": discovery.Person, "exitReason": discovery.Person}, Outputs: []string{"count", "atLeast"}},
			{Operation: "campaignSetJourneyState", Channel: "builtin", Subject: "journey", Intent: "change", Effect: "Change this journey at its current revision.", Shape: "one", RecordType: "journey", RequiresRecord: true, Confirm: true,
				Inputs: map[string]string{"journeyId": discovery.Record, "action": discovery.Fixed, "expectedRevision": discovery.Fixed}, Outputs: []string{"journeyId", "status", "saved", "revision"}, Affects: []string{"journeys", "journeyById"}, Variants: journeyChoices},
			{
				Channel: "query", Operation: "journeys",
				Subject: "journey", Intent: "list",
				Effect: "List email journeys in this organization.", Shape: "page",
				Inputs:  map[string]string{"accountId": discovery.Account, "status": discovery.Person},
				Outputs: []string{"id", "name", "status"},
			},
			{
				Channel: "query", Operation: "senderIdentitiesForAccount",
				Subject: "sender", Intent: "list",
				Effect: "List sending identities in this organization.", Shape: "page",
				Inputs:  map[string]string{"accountId": discovery.Account},
				Outputs: []string{"id", "fromName", "status"},
			},
		}})
}

// withPeople is check, where places decide for those alone who may see who gets the
// emails: what is offered reads the people themselves.
func withPeople(check discovery.Check) discovery.Check {
	return func(ctx context.Context, r discovery.Request) bool {
		w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
		return check(ctx, r) && discovery.ByPlace(func() bool { return true }, func() bool {
			return ok && discovery.Permitted(ctx, discovery.Asks(w.capable), r.Session.Account.AccountID, "campaigns/people")
		})
	}
}

// numbers is the offer of a count that names nobody, where places decide. Elsewhere the
// counts beside it are enough.
func numbers(of, subject, effect string) discovery.Binding {
	inputs := map[string]string{"of": discovery.Fixed, subject + "Id": discovery.Record}
	if of == "runs" {
		inputs["status"], inputs["stepId"], inputs["exitReason"] = discovery.Person, discovery.Person, discovery.Person
	}
	var unused []string
	for _, input := range []string{"audienceId", "templateId", "journeyId", "status", "stepId", "exitReason", "providerStatus"} {
		if inputs[input] == "" {
			inputs[input], unused = discovery.Person, append(unused, input)
		}
	}
	return discovery.Binding{Operation: "campaignCount", Channel: "builtin", Subject: subject, Intent: of, Effect: effect, Shape: "one", RecordType: subject, RequiresRecord: true,
		Inputs: inputs, Outputs: []string{"count", "atLeast"},
		Check: func(ctx context.Context, r discovery.Request) bool {
			w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
			return ok && r.Target.Kind == subject && campaignRecord(ctx, r) && discovery.ByPlace(func() bool { return false }, func() bool {
				return w.requireRead(ctx, r.Session.Account.AccountID) == nil
			})
		},
		Variants: func(context.Context, discovery.Request) []discovery.Variant {
			return []discovery.Variant{{Fixed: map[string]any{"of": of}, Omit: unused}}
		}}
}

// audienceSave is the offer to create an audience, or to edit the selected one.
// Whoever may not change whom a running series writes to is offered the
// audience's name and description alone.
func audienceSave(edit bool) discovery.Binding {
	save := discovery.Binding{
		Channel: "builtin", Operation: "campaignSaveAudience",
		Form:    &discovery.Form{Method: "saveAudience", Resource: writePart, Concept: "v1:campaigns:audience"},
		Subject: "audience", Intent: "create",
		Effect: "Create an audience in the current organization.", Shape: "one",
		Outputs: []string{"audienceId", "status", "saved"},
		Affects: []string{"audiences", "audienceById"},
		Inputs:  audienceInputs(discovery.Generated),
		Check:   audienceWrite, Confirm: true,
		Variants: func(context.Context, discovery.Request) []discovery.Variant {
			return []discovery.Variant{{Fixed: map[string]any{"expectedVersion": "new"}}}
		},
	}
	if !edit {
		return save
	}
	save.Intent = "edit"
	save.Effect = "Update the selected audience. Archiving keeps its history."
	save.RequiresRecord = true
	save.Inputs = audienceInputs(discovery.Record)
	save.Check = func(ctx context.Context, r discovery.Request) bool {
		return audienceWrite(ctx, r) && selectedAudience(ctx, r)
	}
	save.Variants = func(ctx context.Context, r discovery.Request) []discovery.Variant {
		row, ok := r.Facts.(Audience)
		if !ok {
			return nil
		}
		v := discovery.Variant{Fixed: map[string]any{"expectedVersion": audienceVersion(row)}}
		if w, ok := r.Engine.IntegrationByName("campaigns").(*Worker); !ok {
			return nil
		} else if err := w.requireAudienceChange(ctx, r.Session.Account.AccountID, row.ID); err != nil {
			// A read that failed keeps both back too, as the save would.
			discovery.NoteReadFailure(ctx, err)
			v.Omit = []string{"confirmation", "status"}
		}
		return []discovery.Variant{v}
	}
	return save
}

func audienceInputs(id string) map[string]string {
	return map[string]string{"expectedVersion": discovery.Fixed, "accountId": discovery.Account, "audienceId": id, "name": discovery.Person, "description": discovery.Person, "confirmation": discovery.Person, "status": discovery.Person}
}
func audienceWrite(ctx context.Context, r discovery.Request) bool {
	return mayChange(ctx, r, writePart)
}
func sendingSetup(ctx context.Context, r discovery.Request) bool { return mayChange(ctx, r, setUpPart) }

// mayChange says whether the person may change what part covers in their organization.
func mayChange(ctx context.Context, r discovery.Request, part string) bool {
	w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
	a := r.Session.Account.AccountID
	return ok && w.requireSendAuthority(ctx, a) == nil && w.requirePart(ctx, a, part) == nil && w.requireOrganization(ctx, a) == nil
}

// The same bare ID can name records in different concepts. Resolve exactly
// one type and never reuse an authorized record across subjects.
func inspectCampaign(ctx context.Context, r discovery.Request) any {
	w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
	if !ok || !templateIDPattern.MatchString(r.Target.ID) {
		return nil
	}
	id, account := r.Target.ID, r.Session.Account.AccountID
	switch r.Target.Kind {
	case "template":
		if _, ok := r.Engine.DiscoverableFunction(ctx, "templateById"); !ok {
			return nil
		}
		row, found, err := w.store.TemplateByID(ctx, id)
		if err != nil || !found || row.ID != id || !sameOrganization(row.AccountID, account) {
			return nil
		}
		if templateTime(row.Revision).IsZero() {
			return nil
		}
		switch row.Status {
		case "draft", "ready", "archived":
			return row
		}
	case "audience":
		row, found, err := w.store.AudienceByID(ctx, id)
		if err == nil && found && row.ID == id && sameOrganization(row.AccountID, account) {
			return row
		}
	case "sender":
		row, found, err := w.store.SenderIdentityByID(ctx, id)
		if err == nil && found && row.ID == id && sameOrganization(row.AccountID, account) {
			return row
		}
	case "journey":
		row, err := w.journeyByID(ctx, id)
		if err != nil || row == nil || !sameOrganization(str(row, "accountId"), account) {
			return nil
		}
		j, err := journeyFromRow(row)
		if err == nil && j.ID == id {
			return j
		}
	}
	return nil
}
func selectedAudience(_ context.Context, r discovery.Request) bool {
	return r.Target.Kind == "audience" && r.Facts != nil
}
func campaignRecord(_ context.Context, r discovery.Request) bool { return r.Facts != nil }

func senderSave(edit bool) discovery.Binding {
	id, intent, effect := discovery.Generated, "create", "Create a sender for this organization."
	if edit {
		id, intent, effect = discovery.Record, "edit", "Update the selected sender and its status."
	}
	return discovery.Binding{Operation: "campaignSaveSender", Channel: "builtin", Subject: "sender", Intent: intent, Effect: effect, Shape: "one", RecordType: "sender", RequiresRecord: edit,
		Inputs:  map[string]string{"accountId": discovery.Account, "senderIdentityId": id, "address": discovery.Person, "fromName": discovery.Person, "replyTo": discovery.Person, "status": discovery.Person, "notes": discovery.Person},
		Outputs: []string{"senderIdentityId", "status", "saved"}, Affects: []string{"senderIdentitiesForAccount", "senderIdentityById", "campaignSendingReadiness"},
		Check: func(ctx context.Context, r discovery.Request) bool {
			return sendingSetup(ctx, r) && (!edit || changeableSender(ctx, r))
		}}
}

// changeableSender says whether the person may change the selected sender, which
// one that a running series sends from is not by everybody who sets sending up.
func changeableSender(ctx context.Context, r discovery.Request) bool {
	w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
	row, selected := r.Facts.(SenderIdentity)
	if !ok || !selected {
		return false
	}
	err := w.requireSenderChange(ctx, r.Session.Account.AccountID, row.ID)
	discovery.NoteReadFailure(ctx, err)
	return err == nil
}

func journeyChoices(ctx context.Context, r discovery.Request) []discovery.Variant {
	j, ok := r.Facts.(journeyRow)
	if !ok || j.Revision.IsZero() || j.Status == "archived" {
		return nil
	}
	w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
	if !ok || w.hold == nil || w.requirePart(ctx, j.AccountID, sendPart) != nil || w.requireJourneyOrganization(ctx, j.AccountID) != nil {
		return nil
	}
	var choices []discovery.Variant
	for _, action := range []string{"activate", "pause", "archive"} {
		if !journeyTransitionAllowed(j.Status, action) {
			continue
		}
		if action == "activate" {
			issues, err := w.activationIssues(ctx, j)
			if err != nil || len(issues) > 0 {
				continue
			}
		}
		effect := map[string]string{"activate": "Start this journey for eligible subscribers.", "pause": "Pause this active journey.", "archive": "Archive this journey permanently and end it for everyone still in it."}[action]
		choices = append(choices, discovery.Variant{Intent: action, Effect: effect, Fixed: map[string]any{"action": action, "expectedRevision": j.Revision.UTC().Format(time.RFC3339Nano)}})
	}
	return choices
}

// The editor supplies the whole content object. For publication it must
// supply the saved bytes, never a regenerated message or an unsaved draft.
// The handler ignores the required wire placeholders for non-content actions.
func templateTask(intent string) discovery.Binding {
	effect := map[string]string{
		"create":   "Save a new draft without sending mail.",
		"save":     "Save changes and return the template to draft.",
		"publish":  "Publish exactly the reviewed revision. No email is sent.",
		"archive":  "Archive the template without deleting its history.",
		"restore":  "Restore the archived template as a draft.",
		"classify": "Change the purpose. An active template returns to draft.",
	}[intent]
	id, name := discovery.Record, discovery.Previous
	if intent == "create" {
		id = discovery.Generated
	}
	if intent == "create" || intent == "save" {
		name = discovery.Person
	}
	inputs := map[string]string{"templateId": id, "accountId": discovery.Account, "name": name, "content": discovery.Adapter, "expectedRevision": discovery.Fixed, "action": discovery.Fixed, "purpose": discovery.Fixed}
	if intent == "create" {
		inputs["purpose"] = discovery.Person
	}
	return discovery.Binding{
		Channel: "builtin", Adapter: "saveTemplate", Operation: "campaignSaveTemplate", Subject: "template", Intent: intent, Effect: effect, Shape: "one",
		RecordType: "template", RequiresRecord: intent != "create", Confirm: intent != "create", Inputs: inputs,
		Outputs: []string{"templateId", "revision", "status", "saved", "issues"}, Affects: []string{"templatesForAccount", "templateById", "journeyById"},
		Variants: func(ctx context.Context, r discovery.Request) []discovery.Variant {
			w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
			account := r.Session.Account.AccountID
			if !ok || w.hold == nil || w.requirePart(ctx, account, writePart) != nil || w.requireOrganization(ctx, account) != nil {
				return nil
			}
			if intent == "create" {
				if r.Target.ID != "" || !w.holdsDataRight(ctx, account, auth.VerbCreate) {
					return nil
				}
				return []discovery.Variant{{Fixed: map[string]any{"action": "save"}, Omit: []string{"expectedRevision"}, Choices: map[string][]any{"purpose": {purposeMarketing, purposeTransactional}}}}
			}
			row, ok := r.Facts.(Template)
			if !ok || !w.holdsDataRight(ctx, account, auth.VerbUpdate) {
				return nil
			}
			if err := w.requireTemplateChange(ctx, account, row.ID); err != nil {
				discovery.NoteReadFailure(ctx, err)
				return nil
			}
			v := discovery.Variant{Fixed: map[string]any{"action": intent, "expectedRevision": row.Revision}, Omit: []string{"purpose"}}
			switch intent {
			case "save", "archive":
				if row.Status == "archived" {
					return nil
				}
			case "restore":
				if row.Status != "archived" {
					return nil
				}
			case "classify":
				v.Omit = nil
				purpose := purposeTransactional
				if row.Transactional() {
					purpose = purposeMarketing
				}
				v.Fixed["purpose"] = purpose
				v.Effect = "Change the purpose to " + purpose + ". An archived template stays archived. Otherwise it returns to draft."
			case "publish":
				if row.Status != "draft" {
					return nil
				}
				content := templateContent{Subject: row.Subject, Preheader: row.Preheader, TextBody: row.TextBody, HTMLBody: row.HTMLBody}
				if publishCheck(content, row.Purpose, contentIssues(content, row.Purpose)) != nil {
					return nil
				}
			default:
				return nil
			}
			return []discovery.Variant{v}
		},
	}
}

func linkAdministration(ctx context.Context, r discovery.Request) bool {
	w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
	if !ok || !r.Session.Account.Primary {
		return false
	}
	_, _, err := w.linkKeyOwner(ctx)
	return err == nil
}
func personMigration(ctx context.Context, r discovery.Request) bool {
	return mayMovePeople(ctx) && sendingSetup(ctx, r)
}
func selectedTemplate(_ context.Context, r discovery.Request) bool {
	_, ok := r.Facts.(Template)
	return ok
}
func selectedJourney(_ context.Context, r discovery.Request) bool {
	_, ok := r.Facts.(journeyRow)
	return ok
}
func editAutomation(ctx context.Context, r discovery.Request) bool {
	if r.Target.ID != "" {
		j, ok := r.Facts.(journeyRow)
		if !ok || j.newsletter() || j.Status != "draft" && j.Status != "paused" {
			return false
		}
	}
	w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
	return ok && w.hold != nil && w.requirePart(ctx, r.Session.Account.AccountID, writePart) == nil && w.requireJourneyOrganization(ctx, r.Session.Account.AccountID) == nil
}
func inspectFailures(ctx context.Context, r discovery.Request) bool {
	j, ok := r.Facts.(journeyRow)
	if !ok || j.Status == "archived" {
		return false
	}
	w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
	return ok && w.hold != nil && w.requirePart(ctx, j.AccountID, sendPart) == nil && w.requireJourneyOrganization(ctx, j.AccountID) == nil
}

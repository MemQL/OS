package campaigns

import (
	"context"
	"time"

	"github.com/MemQL/OS/discovery"
)

func init() {
	save := discovery.Binding{
		Channel: "builtin", Operation: "campaignSaveAudience",
		Subject: "audience", Intent: "create",
		Effect: "Create an audience in the current organization.", Shape: "one",
		Outputs: []string{"audienceId", "status", "saved"},
		Affects: []string{"audiences", "audienceById"},
		Inputs:  audienceInputs(discovery.Generated),
		Check:   audienceWrite,
	}
	edit := save
	edit.Intent = "edit"
	edit.Effect = "Update the selected audience. Archiving keeps its history."
	edit.RequiresRecord = true
	edit.Inputs = audienceInputs(discovery.Record)
	edit.Check = func(ctx context.Context, r discovery.Request) bool {
		return audienceWrite(ctx, r) && selectedAudience(ctx, r)
	}
	discovery.Register(discovery.App{RecordType: "audience", RecordTypes: []string{"audience", "sender", "journey"}, Inspect: inspectCampaign, ID: "campaigns", Domain: "campaigns", Provider: "campaigns", Resource: "app:campaigns",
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
			save, edit,
			{Operation: "audienceRosterSize", Channel: "query", Subject: "audience", Intent: "size", Effect: "Count all people in the selected audience.", Shape: "one", RequiresRecord: true, Check: selectedAudience, Inputs: map[string]string{"audienceId": discovery.Record}, Outputs: []string{"count", "atLeast"}},
			{Operation: "audienceSubscriberCount", Channel: "query", Subject: "audience", Intent: "subscribers", Effect: "Count subscribers in the selected audience.", Shape: "one", RequiresRecord: true, Check: selectedAudience, Inputs: map[string]string{"audienceId": discovery.Record}, Outputs: []string{"count", "atLeast"}},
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
			{Operation: "journeyEnrollmentCounts", Channel: "query", Subject: "journey", Intent: "count", Effect: "Count runs for this journey.", Shape: "one", RecordType: "journey", RequiresRecord: true, Check: campaignRecord, Inputs: map[string]string{"journeyId": discovery.Record, "status": discovery.Person, "stepId": discovery.Person}, Outputs: []string{"count", "atLeast"}},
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
func audienceInputs(id string) map[string]string {
	return map[string]string{"accountId": discovery.Account, "audienceId": id, "name": discovery.Person, "description": discovery.Person, "confirmation": discovery.Person, "status": discovery.Person}
}
func audienceWrite(ctx context.Context, r discovery.Request) bool {
	w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
	a := r.Session.Account.AccountID
	return ok && w.requireSendAuthority(ctx, a) == nil && w.requireManagePart(ctx, a) == nil && w.requireOrganization(ctx, a) == nil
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
	case "audience":
		row, found, err := w.store.AudienceByID(ctx, id)
		if err == nil && found && row.ID == id && sameOrganization(row.AccountID, account) {
			return true
		}
	case "sender":
		row, found, err := w.store.SenderIdentityByID(ctx, id)
		if err == nil && found && row.ID == id && sameOrganization(row.AccountID, account) {
			return true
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
			return (!edit || r.Facts != nil) && audienceWrite(ctx, r)
		}}
}
func journeyChoices(ctx context.Context, r discovery.Request) []discovery.Variant {
	j, ok := r.Facts.(journeyRow)
	if !ok || j.Revision.IsZero() || j.Status == "archived" {
		return nil
	}
	w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
	if !ok || w.hold == nil || w.requireManagePart(ctx, j.AccountID) != nil || w.requireJourneyOrganization(ctx, j.AccountID) != nil {
		return nil
	}
	var choices []discovery.Variant
	for _, action := range []string{"activate", "pause", "archive"} {
		if !journeyTransitionAllowed(j.Status, action) {
			continue
		}
		if action == "activate" {
			issues, err := w.journeyIssues(ctx, j.AccountID, journeyDraft{Name: j.Name, Description: j.Description, Trigger: j.Trigger, Steps: j.Steps})
			if err != nil || len(issues) > 0 {
				continue
			}
		}
		effect := map[string]string{"activate": "Start this journey for eligible subscribers.", "pause": "Pause this active journey.", "archive": "Archive the journey and stop future use."}[action]
		choices = append(choices, discovery.Variant{Intent: action, Effect: effect, Fixed: map[string]any{"action": action, "expectedRevision": j.Revision.UTC().Format(time.RFC3339Nano)}})
	}
	return choices
}

package campaigns

import (
	"context"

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
	discovery.Register(discovery.App{RecordType: "audience", ID: "campaigns", Domain: "campaigns", Provider: "campaigns", Resource: "app:campaigns",
		Excluded: map[string]string{
			"campaignSubscribe":   "storefront only",
			"campaignJourneyExit": "automation only", "campaignJourneyComplete": "automation only",
			"campaignJourneyAdvance": "automation only", "campaignJourneyWait": "automation only",
			"campaignJourneyAwaitConfirmation": "automation only", "campaignJourneySend": "automation only",
			"campaignJourneysToRetire": "automation only", "campaignActiveJourneys": "automation only",
			"campaignRetireJourney": "automation only", "campaignRunJourney": "automation only",
			"campaignJourneySweep": "automation only", "campaignSetJourneyState": "action-specific review required",
			"campaignLinkKey": "dedicated handler required",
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
func selectedAudience(ctx context.Context, r discovery.Request) bool {
	w, ok := r.Engine.IntegrationByName("campaigns").(*Worker)
	if !ok || !templateIDPattern.MatchString(r.Target.ID) {
		return false
	}
	row, found, err := w.store.AudienceByID(ctx, r.Target.ID)
	return err == nil && found && sameOrganization(row.AccountID, r.Session.Account.AccountID)
}

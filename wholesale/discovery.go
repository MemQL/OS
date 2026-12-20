package wholesale

import (
	"context"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

func init() {
	discovery.Register(discovery.App{Protected: []discovery.Protected{
		{ID: "reveal", Title: "Review a protected field with an audit record", Operations: "wholesaleRevealApplicationField", Check: mayReviewField},
		{ID: "intake", Title: "Configure intake for the selected store", Operations: "wholesaleSetSettings", Check: mayEditIntake},
	},

		RecordType: "store", RecordTypes: []string{"store", "application"},
		ID: "wholesale", Domain: "wholesale", Name: "Wholesale", Provider: "wholesale",
		Purpose:  "Review applications for a selected store.",
		Resource: "app:wholesale",
		Excluded: map[string]string{"wholesaleSubmitApplication": "storefront only", "wholesaleRevealApplicationField": "dedicated handler required"},
		Tasks: []discovery.Binding{

			{
				Channel: "query", Operation: "applicationsForStore",
				Subject: "application", Intent: "list",
				Effect: "List applications submitted to this store.", Shape: "page", RequiresRecord: true,
				Inputs:  map[string]string{"storeId": discovery.Record},
				Outputs: []string{"id", "companyName", "submittedAt"},
				Check:   selectedStore,
			},
			{
				Channel: "query", Operation: "wholesaleSettingsById",
				Subject: "store", Intent: "read",
				Effect: "Read wholesale availability for this store.", Shape: "one", RequiresRecord: true,
				Inputs:  map[string]string{"settingsId": discovery.Record},
				Outputs: []string{"applicationsOpen"},
				Check:   selectedStore,
			},
		}})
}
func selectedStore(ctx context.Context, r discovery.Request) bool {
	p, ok := r.Engine.IntegrationByName("wholesale").(*Provider)
	if !ok {
		return false
	}
	row, err := p.settingsRowAt(ctx, r.Target.ID)
	if err != nil || row == nil {
		return false
	}
	account, _ := row["accountId"].(string)
	store, _ := row["storeId"].(string)
	return memql.BareShortId(account) == r.Session.Account.AccountID && bareID(store) == r.Target.ID
}

func mayEditIntake(ctx context.Context, r discovery.Request) bool {
	if r.Target.Kind != "store" || r.Target.ID == "" || mayConfigureStores(ctx) != nil || !selectedStore(ctx, r) {
		return false
	}
	p := r.Engine.IntegrationByName("wholesale").(*Provider)
	row, err := p.settingsRowAt(ctx, r.Target.ID)
	if err != nil || row == nil {
		return false
	}
	site, err := p.siteServingStore(ctx, trimmed(row["siteId"]), r.Target.ID)
	return err == nil && site != nil && bareID(trimmed(site["accountId"])) == r.Session.Account.AccountID && trimmed(site["ownerUserId"]) != "" && userRef(trimmed(site["ownerUserId"])) == userRef(trimmed(row["ownerUserId"]))
}

// Read only the ordinary application as the caller. Never ask for a sealed
// value or trigger the handler's audit event while describing its entry.
func mayReviewField(ctx context.Context, r discovery.Request) bool {
	if r.Target.Kind != "application" || r.Target.ID == "" {
		return false
	}
	p, ok := r.Engine.IntegrationByName("wholesale").(*Provider)
	if !ok || !p.mayReveal(ctx, r.Session.Account.AccountID) {
		return false
	}
	if _, ok := r.Engine.DiscoverableFunction(ctx, "applicationById"); !ok {
		return false
	}
	row, err := p.one(ctx, "applicationById", map[string]any{"applicationId": r.Target.ID})
	if err != nil || row == nil || bareID(trimmed(row["id"])) != r.Target.ID || bareID(trimmed(row["accountId"])) != r.Session.Account.AccountID {
		return false
	}
	fingerprints, _ := row["sealedFingerprints"].(map[string]any)
	if len(fingerprints) == 0 {
		return false
	}
	site, err := p.siteServingStore(ctx, trimmed(row["siteId"]), trimmed(row["storeId"]))
	return err == nil && site != nil && bareID(trimmed(site["accountId"])) == r.Session.Account.AccountID
}

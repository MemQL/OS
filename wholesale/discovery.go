package wholesale

import (
	"context"

	"github.com/MemQL/OS/discovery"
)

func init() {
	discovery.Register(discovery.App{Protected: []discovery.Protected{
		{ID: "reveal", Title: "Review a protected field with an audit record", Operations: "wholesaleRevealApplicationField", Check: mayReviewField},
		{ID: "intake", Title: "Configure intake for the selected store", Operations: "wholesaleSetSettings", Check: mayEditIntake},
	},

		Inspect: inspectStore, RecordType: "store", RecordTypes: []string{"store", "application"},
		ID: "wholesale", Domain: "wholesale", Name: "Wholesale", Provider: "wholesale",
		Purpose:  "Review applications for a selected store.",
		Resource: "app:wholesale", Kinds: objectKinds, Pages: ownPages,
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

// A selected store lists its applications. An application has no read or
// state among the app's tasks: reviewing one of its protected fields is a
// protected workflow.
var objectKinds = []discovery.Kind{{
	ID: "application", Name: "application", Plural: "applications", List: "applicationsForStore.list", Title: "companyName",
}}

// A selected store's wholesale availability, with the workflow that
// configures its intake, and the review of a protected field are the app's
// own pages.
var ownPages = []discovery.Page{
	{ID: "availability", Name: "Wholesale availability", Tasks: []string{"wholesaleSettingsById.read"}, Workflows: []string{"wholesale.intake"}},
	{ID: "reveal", Name: "Protected field", Workflows: []string{"wholesale.reveal"}},
}

// Retained settings and applications can outlive a site binding. Review
// both reads and the intake offer against the same current site as the caller.
type storeFacts struct{ sameOwner bool }

func inspectStore(ctx context.Context, r discovery.Request) any {
	if r.Target.Kind != "store" || r.Target.ID == "" {
		return nil
	}
	p, ok := r.Engine.IntegrationByName("wholesale").(*Provider)
	if !ok {
		return nil
	}
	row, err := p.settingsRowAt(ctx, r.Target.ID)
	if err != nil || row == nil || bareID(trimmed(row["accountId"])) != r.Session.Account.AccountID || bareID(trimmed(row["storeId"])) != r.Target.ID {
		return nil
	}
	site, err := p.siteServingStore(ctx, trimmed(row["siteId"]), r.Target.ID)
	if err != nil || site == nil || bareID(trimmed(site["accountId"])) != r.Session.Account.AccountID {
		return nil
	}
	owner := trimmed(site["ownerUserId"])
	return storeFacts{sameOwner: owner != "" && userRef(owner) == userRef(trimmed(row["ownerUserId"]))}
}

func selectedStore(_ context.Context, r discovery.Request) bool {
	_, ok := r.Facts.(storeFacts)
	return ok
}

func mayEditIntake(ctx context.Context, r discovery.Request) bool {
	f, ok := r.Facts.(storeFacts)
	return ok && f.sameOwner && mayConfigureStores(ctx) == nil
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

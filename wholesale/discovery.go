package wholesale

import (
	"context"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

func init() {
	discovery.Register(discovery.App{
		RecordType: "store",
		ID:         "wholesale", Domain: "wholesale", Name: "Wholesale", Provider: "wholesale",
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

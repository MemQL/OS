package deployables

import (
	"context"

	"github.com/MemQL/OS/discovery"
)

func init() {
	discovery.Register(discovery.App{
		RecordType: "website",
		ID:         "deployables", Domain: "deployables", Provider: "packages",
		Resource: "app:deployables",
		Excluded: map[string]string{"deployableChange": "action-specific review required", "deployableSection": "action-specific review required"}, Name: "Deployables",
		Purpose: "Browse websites and their available sections.",
		Tasks: []discovery.Binding{

			{
				Channel: "builtin", Operation: "deployableInventory",
				Subject: "website", Intent: "list",
				Effect: "List websites visible in the current account.", Shape: "page",
				Inputs:  map[string]string{"accountId": discovery.Account, "after": discovery.Cursor, "metric": discovery.Person},
				Outputs: []string{"records", "next"},
			},
			{
				Channel: "builtin", Operation: "deployableDetails",
				Subject: "website", Intent: "read",
				Effect: "Read the selected website's placement and version.", Shape: "one", RequiresRecord: true,
				Inputs:  map[string]string{"accountId": discovery.Account, "siteId": discovery.Record},
				Outputs: []string{"id", "hostname"},
				Check: func(ctx context.Context, r discovery.Request) bool {
					p, ok := r.Engine.IntegrationByName("packages").(*publisher)
					if !ok {
						return false
					}
					reader := inventoryReader{read: p.inventoryRead}
					_, err := reader.site(ctx, "v1:accounts:account:"+r.Session.Account.AccountID, r.Target.ID)
					return err == nil
				}},
		}})
}

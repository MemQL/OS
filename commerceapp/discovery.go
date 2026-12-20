package commerce

import (
	"context"

	"github.com/MemQL/OS/commerceapp/access"
	"github.com/MemQL/OS/discovery"
)

func init() {
	discovery.Register(discovery.App{
		RecordType: "website", Placements: []string{"production", "sandbox"},
		ID: "commerce", Domain: "commerceapp", Provider: "commerce", Name: "Commerce",
		Resource: "app:deployables",
		Purpose:  "Review sales for authorized website placements.",
		Check: func(ctx context.Context, r discovery.Request) bool {
			if !access.Allows(r.Session.Account.AccountID, r.Session.Person) {
				return false
			}
			_, ok := r.Engine.DiscoverableFunction(ctx, "commerceStatistics")
			return ok
		}, Tasks: []discovery.Binding{
			{
				Channel: "builtin", Operation: "commerceStatistics", OptionalPrevious: "product",
				Subject: "store", Intent: "report",
				Effect: "Read sales for the selected website placement.", Shape: "one",
				Inputs:  map[string]string{"accountId": discovery.Account, "siteId": discovery.Record, "placement": discovery.Placement, "period": discovery.Person},
				Outputs: []string{"state", "coverage", "summary"}, RequiresRecord: true,
				Check: func(ctx context.Context, r discovery.Request) bool {
					p, ok := r.Engine.IntegrationByName("commerce").(*provider)
					if !ok || r.Target.Placement == "" {
						return false
					}
					_, _, err := p.reportTarget(ctx, r.Session.Account.AccountID, r.Target.ID, r.Target.Placement)
					return err == nil
				}},
		}})
}

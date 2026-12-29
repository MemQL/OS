package commerce

import (
	"context"

	"github.com/MemQL/OS/commerceapp/access"
	"github.com/MemQL/OS/discovery"
)

var salesEndpoint = discovery.Endpoint{Method: "statistics", Verb: "execute", Resource: "app:deployables/sales"}

func init() {
	discovery.Register(discovery.App{
		RecordType: "website", Placements: []string{"production", "sandbox"},
		ID: "commerce", Domain: "commerceapp", Provider: "commerce", Name: "Commerce",
		Resource: "app:deployables",
		Purpose:  "Review sales for authorized website placements.",
		Opens: func(ctx context.Context, r discovery.Request) bool {
			return discovery.Permitted(ctx, r.Engine, r.Session.Account.AccountID, "commerce/sales")
		},
		Check: func(ctx context.Context, r discovery.Request) bool {
			if !access.Sees(ctx, r.Engine, r.Session.Account.AccountID, r.Session.Person) {
				return false
			}
			f, ok := r.Engine.DiscoverableFunction(ctx, "commerceStatistics")
			return ok && salesEndpoint.Matches("commerce", f)
		}, Tasks: []discovery.Binding{
			{
				Channel: "builtin", Operation: "commerceStatistics", OptionalPrevious: "product",
				Subject: "store", Intent: "report",
				Endpoint: &salesEndpoint, Variants: discovery.Options("period", intervals), Shape: "one",
				Inputs:  map[string]string{"accountId": discovery.Account, "siteId": discovery.Record, "placement": discovery.Placement, "period": discovery.Person},
				Outputs: []string{"state", "coverage", "summary"}, RequiresRecord: true,
				Check: func(ctx context.Context, r discovery.Request) bool {
					p, ok := r.Engine.IntegrationByName("commerce").(*provider)
					if !ok || r.Target.Placement == "" {
						return false
					}
					return p.CanReport(ctx, r.Session.Account.AccountID, r.Target.ID, r.Target.Placement)
				}},
		}})
}

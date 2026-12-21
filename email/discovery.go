package email

import (
	"context"

	"github.com/MemQL/OS/discovery"
)

func init() {
	// Connection credentials and the receiver of delivery reports require
	// their own protected channel. Only the signed-in owner may see this area.
	discovery.Register(discovery.App{Protected: []discovery.Protected{
		{ID: "connection", Title: "Manage the delivery connection", Operations: "emailSetConnection emailSetFeedbackReceiver emailClearFeedbackReceiver", Check: func(ctx context.Context, r discovery.Request) bool {
			_, err := connectionOwner(ctx)
			return err == nil && r.Session.Account.Primary
		}},
	},

		ID: "email", Domain: "email", Name: "Email", Provider: "email",
		Purpose:  "Configure delivery using the protected connection settings.",
		Resource: "app:email/connection", Verb: "execute", Dedicated: true, Pages: ownPages,
		Excluded: map[string]string{"emailSetConnection": "dedicated handler required", "emailSetFeedbackReceiver": "dedicated handler required",
			"emailClearFeedbackReceiver": "dedicated handler required", "emailOperationSweep": "automation only"},
		Check: func(ctx context.Context, r discovery.Request) bool {
			_, err := connectionOwner(ctx)
			_, ok := r.Engine.DiscoverableFunction(ctx, "emailSetConnection")
			return err == nil && ok && r.Session.Account.Primary
		}})
}

// The protected connection is the app's one page.
var ownPages = []discovery.Page{{ID: "connection", Name: "Delivery connection", Workflows: []string{"email.connection"}}}

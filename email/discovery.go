package email

import (
	"context"

	"github.com/MemQL/OS/discovery"
)

func init() {
	// Connection credentials and the receiver of delivery reports require
	// their own protected channel. Only who may make them sees this area.
	discovery.Register(discovery.App{Protected: []discovery.Protected{
		{ID: "connection", Title: "Manage the delivery connection", Operations: "emailSetConnection", Check: mayConnect},
		{ID: "reports", Title: "Manage the receiver of delivery reports", Operations: "emailSetFeedbackReceiver emailClearFeedbackReceiver", Check: mayHearReports},
	},

		ID: "email", Domain: "email", Name: "Email", Provider: "email",
		Purpose:  "Configure delivery using the protected connection settings.",
		Resource: "app:email/connection", Verb: "execute", Dedicated: true,
		Excluded: map[string]string{"emailSetConnection": "dedicated handler required", "emailSetFeedbackReceiver": "dedicated handler required",
			"emailClearFeedbackReceiver": "dedicated handler required", "emailOperationSweep": "automation only"},
		Check: func(ctx context.Context, r discovery.Request) bool {
			_, ok := r.Engine.DiscoverableFunction(ctx, "emailSetConnection")
			return ok && mayConnect(ctx, r)
		}})
}

// mayConnect says whether the person may make the instance's connection, which is
// done in its own organization.
func mayConnect(ctx context.Context, r discovery.Request) bool {
	return may(ctx, r, (*Service).connectionOwner)
}

// mayHearReports says the same of the receiver of delivery reports.
func mayHearReports(ctx context.Context, r discovery.Request) bool {
	return may(ctx, r, (*Service).reportsOwner)
}

func may(ctx context.Context, r discovery.Request, asks func(*Service, context.Context) (string, context.Context, error)) bool {
	s, ok := r.Engine.IntegrationByName("email").(*Service)
	if !ok || !r.Session.Account.Primary {
		return false
	}
	_, _, err := asks(s, ctx)
	return err == nil
}

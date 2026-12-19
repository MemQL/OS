package branding

import (
	"context"

	"github.com/MemQL/OS/discovery"
)

func init() {
	discovery.Register(discovery.App{
		ID: "branding", Domain: "branding", Provider: "branding", Name: "Branding",
		Purpose:  "Inspect brand kits and their available outputs.",
		Resource: "app:branding",
		Check: func(ctx context.Context, r discovery.Request) bool {
			s, ok := r.Engine.IntegrationByName("branding").(*service)
			if !ok {
				return false
			}
			_, err := s.authorize(ctx, r.Session.Person, accountPrefix+r.Session.Account.AccountID, false)
			return err == nil
		}, Tasks: []discovery.Binding{
			{
				Channel: "builtin", Operation: "brandKitList",
				Subject: "brand kit", Intent: "list",
				Effect: "List active kits and the account default.", Shape: "many",
				Inputs:  map[string]string{"accountId": discovery.Account},
				Outputs: []string{"kitId", "name"},
			},
		}})
}

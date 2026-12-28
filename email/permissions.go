package email

import "github.com/MemQL/Engine/component/auth"

// What the right of Email is called, and who it is for.
func init() {
	opens := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	auth.RegisterPermissions("email", auth.Core,
		auth.Permission{ID: "connection", Says: "The connection for mail", For: auth.ForOwnerAndManager, Money: auth.NotMoney,
			Opens: opens(auth.VerbExecute, "app:email/connection")},
	)
}

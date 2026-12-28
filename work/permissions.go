package work

import "github.com/MemQL/Engine/component/auth"

// What the right of Work is called, and who it is for.
func init() {
	opens := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	auth.RegisterPermissions("work", auth.Core,
		auth.Permission{ID: "see", Says: "See what was done for you", For: auth.ForEverybody, Money: auth.NotMoney,
			Opens: opens(auth.VerbRead, resource)},
	)
}

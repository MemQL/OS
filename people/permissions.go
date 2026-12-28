package people

import "github.com/MemQL/Engine/component/auth"

// What the rights of People are called, and who each is for.
func init() {
	opens := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	auth.RegisterPermissions("people", auth.Core,
		auth.Permission{ID: "see", Says: "See who is on the team", For: auth.ForEverybody, Money: auth.NotMoney,
			Opens: opens(auth.VerbRead, resource)},
		auth.Permission{ID: "manage", Says: "Add, change and remove people", For: auth.ForOwnerAndManager, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, manageResource)},
	)
}

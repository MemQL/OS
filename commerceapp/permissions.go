package commerce

import "github.com/MemQL/Engine/component/auth"

// What Commerce's right is called, and who it is for.
func init() {
	opens := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	auth.RegisterPermissions("commerce", auth.Licensed,
		auth.Permission{ID: "sales", Says: "See the sales", For: auth.ForTeam, Money: auth.IsMoney,
			Opens: opens(auth.VerbExecute, "app:deployables/sales")},
	)
	auth.RegisterBundle("commerce", "commerce")
	auth.RegisterAppFolder("commerce", "commerceapp")
}

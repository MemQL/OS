package branding

import "github.com/MemQL/Engine/component/auth"

// What Branding's rights are called, and who each is for.
func init() {
	opens := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	auth.RegisterPermissions("branding", auth.Core,
		auth.Permission{ID: "see", Says: "See the look", For: auth.ForTeam, Money: auth.NotMoney,
			Opens: opens(auth.VerbRead, "app:branding")},
		auth.Permission{ID: "change", Says: "Change the look", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, "app:branding/manage")},
	)
}

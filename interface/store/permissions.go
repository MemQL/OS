package store

import (
	"slices"

	"github.com/MemQL/Engine/component/auth"
)

// What the right to use the apps is called, and who it is for.
func init() {
	opens := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	auth.RegisterPermissions("interface", auth.Core,
		auth.Permission{ID: "use", Says: "Use the apps", For: auth.ForEverybody, Money: auth.NotMoney,
			Opens: slices.Concat(opens(auth.VerbRead, "app:interface"), opens(auth.VerbExecute, "app:interface"))},
	)
}

package reads

import (
	"slices"

	"github.com/MemQL/Engine/component/auth"
)

// What the right to use the apps is called, and who it is for. It is said here,
// where the right is given, so that a program without an interface has it too.
func init() {
	opens := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	auth.RegisterPermissions("interface", auth.Core,
		auth.Permission{ID: "use", Says: "Use the apps", For: auth.ForEverybody, Money: auth.NotMoney,
			Opens: slices.Concat(opens(auth.VerbRead, "app:interface"), opens(auth.VerbExecute, "app:interface"))},
		auth.Permission{ID: "instance", Says: "See which apps this instance has", For: auth.ForOwnerAndManager, Money: auth.NotMoney,
			Opens: opens(auth.VerbRead, instanceResource)},
	)
	auth.RegisterAppFolder("interface", "discovery")
}

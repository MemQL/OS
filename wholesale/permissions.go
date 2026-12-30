package wholesale

import (
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/wholesale/decisions"
)

// What the rights of Wholesale are called, and who each is for.
func init() {
	opens := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	auth.RegisterPermissions("wholesale", auth.Licensed,
		auth.Permission{ID: "see", Says: "See applications", For: auth.ForTeam, Money: auth.NotMoney,
			Opens: opens(auth.VerbRead, "app:wholesale")},
		auth.Permission{ID: "decide", Says: "Decide about applications", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, decisions.Part)},
		auth.Permission{ID: "reveal", Says: "Open a sealed tax number", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, revealPart)},
		auth.Permission{ID: "set-up", Says: "Set up wholesale", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, "app:wholesale/manage")},
	)
	auth.RegisterBundle("commerce", "wholesale")
}

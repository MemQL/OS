package deployables

import (
	"slices"

	"github.com/MemQL/Engine/component/auth"
)

// What the rights of Deployables are called, and who each is for. The reviews
// that wait for a person are an app of their own, whose right is here too.
func init() {
	opens := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	auth.RegisterPermissions("deployables", auth.Licensed,
		auth.Permission{ID: "see", Says: "See websites and apps", For: auth.ForTeam, Money: auth.NotMoney,
			Opens: slices.Concat(opens(auth.VerbRead, "app:deployables"), opens(auth.VerbExecute, partPrefix+"health"))},
		auth.Permission{ID: "build", Says: "Build and try", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: slices.Concat(opens(auth.VerbExecute, partPrefix+"deploy"), opens(auth.VerbExecute, partPrefix+"preview"))},
		auth.Permission{ID: "publish", Says: "Put live", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, partPrefix+"publish")},
		auth.Permission{ID: "domains", Says: "Web addresses", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, partPrefix+"domains")},
		auth.Permission{ID: "access", Says: "Access codes", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, partPrefix+"access")},
		auth.Permission{ID: "store", Says: "Connect a store", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, partPrefix+"store")},
		auth.Permission{ID: "archive", Says: "Archive", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, partPrefix+"retire")},
	)
	auth.RegisterPermissions("reviews", auth.Licensed,
		auth.Permission{ID: "decide", Says: "See and decide about reviews", For: auth.ForTeam, Money: auth.NotMoney,
			Opens: opens(auth.VerbExecute, partPrefix+"reviews")},
	)
	auth.RegisterBundle("deployables", "deployables")
	auth.RegisterBundle("commerce", "reviews")
}

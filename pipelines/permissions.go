package pipelines

import "github.com/MemQL/Engine/component/auth"

// What the rights of Pipelines are called, and who each is for.
func init() {
	opens := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	auth.RegisterPermissions("pipelines", auth.Licensed,
		auth.Permission{ID: "see", Says: "See sources and builds", For: auth.ForTeam, Money: auth.NotMoney,
			Opens: opens(auth.VerbRead, "app:pipelines")},
		auth.Permission{ID: "connect", Says: "Connect a repository", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, "app:pipelines/repositories")},
	)
	auth.RegisterBundle("deployables", "pipelines")
}

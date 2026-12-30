package fleet

import (
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/fleet/queue"
)

// What Fleet's rights are called, and who each is for.
func init() {
	opens := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	auth.RegisterPermissions("fleet", auth.Licensed,
		auth.Permission{ID: "see", Says: "See the computers", For: auth.ForTeam, Money: auth.NotMoney,
			Opens: opens(auth.VerbRead, string(queue.Read))},
		auth.Permission{ID: "use", Says: "Use the models", For: auth.ForTeam, Money: auth.NotMoney,
			Opens: opens(auth.VerbExecute, string(queue.Inference))},
		auth.Permission{ID: "add", Says: "Add own computers", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, string(queue.Machines))},
		auth.Permission{ID: "lend", Says: "Lend own computers", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, string(queue.Lend))},
		auth.Permission{ID: "manage", Says: "Look after everybody's computers", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, string(queue.Manage))},
	)
	auth.RegisterBundle("fleet", "fleet")
}

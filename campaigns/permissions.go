package campaigns

import "github.com/MemQL/Engine/component/auth"

// What Campaigns' rights are called, and who each is for.
func init() {
	opens := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	auth.RegisterPermissions("campaigns", auth.Licensed,
		auth.Permission{ID: "see", Says: "See newsletters and results", For: auth.ForTeam, Money: auth.NotMoney,
			Opens: opens(auth.VerbRead, appResource)},
		auth.Permission{ID: "people", Says: "See who gets them", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbRead, peopleResource)},
		auth.Permission{ID: "write", Says: "Write and edit", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, writePart)},
		auth.Permission{ID: "send", Says: "Send, and switch series on or off", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, sendPart)},
		auth.Permission{ID: "set-up", Says: "Set up sending", For: auth.ForTeam, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, setUpPart)},
		auth.Permission{ID: "link-key", Says: "The key for links in emails", For: auth.ForOwnerAndManager, Money: auth.NotMoney, Needs: "see",
			Opens: opens(auth.VerbExecute, linkKeyPart)},
	)
	auth.RegisterBundle("campaigns", "campaigns")
}

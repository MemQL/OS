package discovery

import "github.com/MemQL/Engine/component/auth"

// Cluster is the app about the instance itself. It says one thing, which the
// Engine answers, and changes nothing.
//
// It is for an owner in the instance's own account. The Engine gives the right
// to the owner's role alone, and its handler asks for that role once more, so a
// role that an instance made and gave the right is told nothing. The check here
// asks for the role as well: nobody is shown an app that refuses them.
func init() {
	owner := instanceGate(auth.IsOwner)
	says := []OfferedField{
		{Name: "state", Says: "one_key (no second one to replace it), not_ready (a node lacks one of the two), ready (an owner can start), running, held (heldBy or next says by what) or done."},
		{Name: "next", Says: "What a person does about it now, in words for them, or that nothing has to be done."},
		{Name: "page", Says: "The address of the instance's own page where an owner starts it with their passkey and sees how it goes; empty when this node does not know the address."},
		{Name: "startedAt", Says: "When the work was last started, in UTC; null when it never was for the keys that the nodes hold now."},
		{Name: "finishedAt", Says: "When the work last came to its end, in UTC; while state is running or held that was an earlier run, and this one is not over; null when it never did."},
		{Name: "quietSince", Says: "When the work last made progress, in UTC, told only once that is more than ten minutes ago; null while it gets on, and while none is under way."},
		{Name: "sealedAgain", Says: "How many stored values it has sealed again with the new key, all runs between these two keys together; 0 also while startedAt is null."},
		{Name: "heldBy", Says: "By name what is in its way: tables or views, then nodes that lack a key or did at the last look; when done, nodes another start would wait for; else null."},
		{Name: "gone", Says: "Those of the nodes in heldBy that are not in service any more; if they stay away, nothing has to be done about them; null when there are none."},
	}
	var named []string
	for _, value := range says {
		named = append(named, value.Name)
	}
	Register(App{
		ID: "cluster", Domain: "cluster", Provider: "masterkey", Name: "Cluster",
		Purpose:  "See where replacing this instance's master key stands.",
		Resource: "app:cluster/master-key", Check: owner,
		Protected: []Protected{{ID: "replaceMasterKey", Title: "Replace the master key", Page: "/master-key", Check: owner}},
		Tasks: []Binding{{
			Channel: "builtin", Operation: "masterKeyReplacement", Subject: "master key", Intent: "read", Shape: "one",
			Effect: "Show where replacing the master key stands. heldBy names what is in the way: tables, then nodes that do not hold both keys. " +
				"gone names those nodes that no longer run. An owner starts it on the instance's own page, with their passkey.",
			Outputs: named,
			// An assistant is told by name what is in the way: tables, and nodes that do
			// not hold both keys. It is never told the mark of a key, nor which
			// credentials and records stood under the old one: the page tells the owner
			// what they need of that, and an assistant has no use for it.
			Offered: &Offered{Read: &OfferedRead{Fields: says, Optional: []string{"startedAt", "finishedAt", "quietSince", "heldBy", "gone"}, ReadAgainSeconds: 30}},
		}},
	})
}

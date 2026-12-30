package deployables

import "github.com/MemQL/OS/internal/erasing"

// What becomes of the app's records when somebody is erased.
func init() {
	erasing.Register("deployables", erasing.Answer{
		Kinds: map[string]string{
			"v1:deployables:customDomain":      "the organization's, and names nobody",
			"v1:deployables:package":           "the organization's; who added and connected it stays, by the id",
			"v1:deployables:packageDeployment": "who started it stays, by the id",
			"v1:deployables:site":              "the organization's; who made it stays, by the id",
			"v1:deployables:store":             "the organization's, and names nobody",
		},
		Tables: map[string]string{
			"deployables_access_events":         "who changed a code stays, by the id",
			"deployables_access_sessions":       "a visitor of a closed website, and names nobody",
			"deployables_audience":              "visits, and names nobody",
			"deployables_history":               "counts, and names nobody",
			"deployables_request_health":        "counts, and names nobody",
			"deployables_review_decisions":      "who decided stays, by the id",
			"deployables_review_invitations":    "a customer who was asked for a review, sealed",
			"deployables_review_policy":         "who approves stays, by the id; the Owner can too",
			"deployables_review_policy_changes": "who changed it stays, by the id",
			"deployables_review_requests":       "an order of a customer, and names nobody",
			"deployables_reviews":               "a customer's, who has a way of their own to have it removed",
			"deployables_site_access":           "the codes of a closed website, and names nobody",
		},
	})
}

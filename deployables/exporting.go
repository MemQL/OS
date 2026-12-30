package deployables

import "github.com/MemQL/OS/internal/exporting"

func init() {
	exporting.Register("deployables", exporting.Answer{
		Kinds: map[string]exporting.Line{
			"v1:deployables:customDomain": {
				In:   []string{"id", "accountId", "failureReason", "hostname", "issuedAt", "lastCheckedAt", "removedAt", "siteId", "status", "verifiedAt"},
				Left: map[string]string{"failureDetail": "it can repeat that proof", "token": "the proof that the address is the organization's"},
			},
			"v1:deployables:package": {
				In:   []string{"id", "accountId", "autoDeploy", "autoDeployChangedAt", "connectedBy", "connectionEnded", "connectionEndedAt", "connectionToldAt", "declares", "deployedVersion", "latestKnownVersion", "name", "ownerUserId", "repoRef", "repoUrl", "sourceKind", "status", "updateAvailable"},
				Left: map[string]string{"credentialId": "the connection of one person"},
			},
			"v1:deployables:packageDeployment": {
				In:   []string{"id", "accountId", "automatic", "builtOn", "candidates", "deployables", "error", "finishedAt", "heartbeatAt", "nodeId", "ownerUserId", "packageId", "report", "requestedBy", "scopedTo", "sourceVersion", "startedAt", "status"},
				Left: map[string]string{"buildLogTail": "what a build printed, which can be anything", "snapshotArtifactId": "where the instance keeps the source"},
			},
			"v1:deployables:site": {
				In: []string{"id", "accountId", "archivedFrom", "binding", "bundleRef", "candidateArtifactId", "candidateRef", "deleted", "hostname", "kind", "ownerUserId", "packageDeployableName", "packageId", "previewBinding", "resolutionTail", "sandboxSettings", "settings", "shopperForms", "status", "storeSettings"},
			},
			"v1:deployables:sitePreviewGrant": {Out: "a pass of one person to a sandbox, for some hours", Personal: true},
			"v1:deployables:store": {
				In:   []string{"id", "accountId", "apiVersion", "domain", "isDevelopment"},
				Left: map[string]string{"storefrontTokenRef": "the name of a secret"},
			},
		},
		Tables: map[string]exporting.Line{
			"deployables_access_events": {
				In: []string{"scope", "revision", "operator_id", "code_id", "action", "changed_at"},
			},
			"deployables_access_sessions": {Out: "passes of visitors to a closed website"},
			"deployables_audience": {
				Account: "account_id",
				In:      []string{"account_id", "site_id", "at", "page", "source", "device", "browser", "os", "country"},
				Left:    map[string]string{"event": "a mark of one visit", "visitor": "a mark of one visitor"},
			},
			"deployables_history": {
				Account: "account_id",
				In:      []string{"account_id", "site_id", "day", "requests", "errors", "not_found", "bytes", "bot_requests", "duration_hist", "visitors", "visits", "page_views", "bounces"},
			},
			"deployables_request_health": {
				Account: "account_id",
				In:      []string{"account_id", "site_id", "bucket", "requests", "snapshot"},
				Left:    map[string]string{"writer": "the program that counted"},
			},
			"deployables_site_access": {Out: "the codes of a closed website"},
		},
	})
	exporting.Register("reviews", exporting.Answer{
		Tables: map[string]exporting.Line{
			"deployables_review_decisions": {
				Account: "account_id",
				In:      []string{"sequence_id", "account_id", "site_id", "store_id", "review_id", "revision", "version", "actor", "action", "reason", "at"},
			},
			"deployables_review_invitations": {Out: "what goes to a customer who is asked for a review, sealed"},
			"deployables_review_policy": {
				Account: "account_id",
				In:      []string{"account_id", "site_id", "store_id", "display", "approver"},
			},
			"deployables_review_policy_changes": {
				Account: "account_id",
				In:      []string{"sequence_id", "account_id", "site_id", "store_id", "actor", "action", "at"},
			},
			"deployables_review_requests": {
				Account: "account_id",
				In:      []string{"account_id", "site_id", "store_id", "product", "verified", "issued_at", "submitted_at", "review_id"},
				Left:    map[string]string{"line_digest": "a mark of the order", "token_digest": "a mark of the link to the customer"},
			},
			"deployables_reviews": {
				Account: "account_id",
				In:      []string{"account_id", "site_id", "store_id", "review_id", "product", "author", "title", "body", "rating", "submitted", "revision", "version", "state"},
			},
		},
	})
}

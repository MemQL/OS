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
				Whole: map[string]string{"declares": "the names and kinds of what the source has"},
				In:    []string{"id", "accountId", "autoDeploy", "autoDeployChangedAt", "connectedBy", "connectionEnded", "connectionEndedAt", "connectionToldAt", "declares", "deployedVersion", "latestKnownVersion", "name", "ownerUserId", "repoRef", "repoUrl", "sourceKind", "status", "updateAvailable"},
				Left:  map[string]string{"credentialId": "the connection of one person"},
			},
			"v1:deployables:packageDeployment": {
				In: []string{"id", "accountId", "automatic", "candidates", "deployables", "error", "finishedAt", "ownerUserId", "packageId", "report", "requestedBy", "scopedTo", "sourceVersion", "startedAt", "status"},
				Left: map[string]string{"buildLogTail": "what a build printed, which can be anything", "builtOn": exporting.Internal["builtOn"],
					"heartbeatAt": exporting.Internal["heartbeatAt"], "nodeId": exporting.Internal["nodeId"], "snapshotArtifactId": exporting.Internal["snapshotArtifactId"]},
				Whole: map[string]string{"deployables": "what became of each website", "error": "why it failed, in words", "report": "what was found in the source, in words"},
			},
			"v1:deployables:site": {
				In:   []string{"id", "accountId", "archivedFrom", "binding", "deleted", "hostname", "kind", "ownerUserId", "packageDeployableName", "packageId", "previewBinding", "resolutionTail", "sandboxSettings", "settings", "shopperForms", "status", "storeSettings"},
				Left: map[string]string{"bundleRef": exporting.Internal["bundleRef"], "candidateArtifactId": exporting.Internal["candidateArtifactId"], "candidateRef": exporting.Internal["candidateRef"]},
				Whole: map[string]string{"binding": "the store that it is for", "previewBinding": "the store that its sandbox is for", "sandboxSettings": "what the website itself shows to everybody",
					"settings": "what the website itself shows to everybody", "storeSettings": "what the website itself shows to everybody"},
			},
			"v1:deployables:sitePreviewGrant": {Out: "a pass of one person to a sandbox, for some hours", Personal: true},
			"v1:deployables:store": {
				In:   []string{"id", "accountId", "apiVersion", "domain", "isDevelopment"},
				Left: map[string]string{"storefrontTokenRef": "the name of a secret"},
			},
		},
		Tables: map[string]exporting.Line{
			"deployables_access_events":   {Out: "of every account, with a mark in the place of the website, so that nobody can tell whose a row is"},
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
				Left:    map[string]string{"writer": exporting.Internal["writer"]},
				Whole:   map[string]string{"snapshot": "counts of answers and how long they took"},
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
				In:      []string{"account_id", "site_id", "store_id", "display", "approver", "invite", "invite_by", "invite_delay", "invite_sender", "invite_template"},
			},
			"deployables_review_policy_changes": {
				Account: "account_id",
				In:      []string{"sequence_id", "account_id", "site_id", "store_id", "actor", "action", "subject", "at"},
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

package campaigns

import "github.com/MemQL/OS/internal/exporting"

func init() {
	exporting.Register("campaigns", exporting.Answer{
		Kinds: map[string]exporting.Line{
			"v1:campaigns:audience": {
				In: []string{"id", "accountId", "confirmation", "description", "name", "ownerUserId", "status"},
			},
			"v1:campaigns:consentEvent": {
				In:   []string{"accountId", "kind", "occurredAt", "ownerUserId", "reason", "recipientId", "source"},
				Left: map[string]string{"emailDigest": "made from the address, which is with the reader", "id": "made from other records, and names nothing else"},
			},
			"v1:campaigns:delivery": {
				In: []string{"id", "accountId", "attempts", "email", "journeyId", "lastError", "nextAttemptAt", "operationId", "ownerUserId", "providerAt", "providerStatus", "recipientId", "requestId", "senderIdentityId", "sentAt", "skipReason", "status", "templateId", "templateRevision"},
			},
			"v1:campaigns:emailLinks": {
				In: []string{"id", "accountId", "hostname", "ownerUserId", "siteId"},
			},
			"v1:campaigns:journey": {
				In:    []string{"id", "accountId", "activatedAt", "closedAt", "description", "lastError", "name", "ownerUserId", "retiredAt", "status", "steps", "trigger"},
				Whole: map[string]string{"steps": "the letters of the series and the waits between them", "trigger": "what begins it"},
			},
			"v1:campaigns:journeyEnrollment": {
				In:   []string{"id", "accountId", "attempts", "completedAt", "enrolledAt", "exitReason", "journeyId", "lastError", "nextAt", "ownerUserId", "recipientId", "status", "stepId", "stepIndex", "triggeredAt"},
				Left: map[string]string{"emailDigest": "made from the address, which is with the reader"},
			},
			"v1:campaigns:newsletterBinding": {
				In: []string{"id", "accountId", "audienceId", "consentText", "enabled", "ownerUserId", "siteId", "storeId", "testingAudienceId"},
			},
			"v1:campaigns:newsletterEngagement": {
				In:   []string{"accountId", "journeyId", "kind", "ownerUserId"},
				Left: map[string]string{"id": "made from the message, and names nothing else"},
			},
			"v1:campaigns:newsletterSignup": {
				In:   []string{"id", "accountId", "audienceId", "consentRevision", "consentText", "displayName", "email", "lastError", "newsletterId", "ownerUserId", "recipientId", "requestedAt", "siteId", "status", "storeId", "submissionId"},
				Left: map[string]string{"emailDigest": "made from the address, which is in it"},
			},
			"v1:campaigns:recipient": {
				In:    []string{"id", "accountId", "audienceId", "confirmedAt", "displayName", "email", "fields", "joinedAt", "ownerUserId", "source", "subscriptionStatus", "unsubscribedAt"},
				Whole: map[string]string{"fields": "what the organization wrote down about a reader"},
				Left:  map[string]string{"emailDigest": "made from the address, which is in it"},
			},
			"v1:campaigns:senderIdentity": {
				In: []string{"id", "accountId", "address", "fromName", "notes", "ownerUserId", "replyTo", "status"},
			},
			"v1:campaigns:singleSendReceipt": {Out: "a mark that a request was answered, so that no letter goes twice; the letter is among the deliveries"},
			"v1:campaigns:suppression": {
				In:   []string{"accountId", "domain", "liftedAt", "note", "reason", "suppressedAt"},
				Left: map[string]string{"emailDigest": "made from the address, which is stored nowhere here", "id": "made from the address"},
			},
			"v1:campaigns:template": {
				In: []string{"id", "accountId", "htmlBody", "name", "ownerUserId", "preheader", "purpose", "status", "subject", "textBody"},
			},
		},
	})
}

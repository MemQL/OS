package wholesale

import "github.com/MemQL/OS/internal/exporting"

func init() {
	exporting.Register("wholesale", exporting.Answer{
		Kinds: map[string]exporting.Line{
			"v1:wholesale:applicantEmail": {
				In: []string{"id", "accountId", "applicationId", "attempt", "dueAt", "kind", "linkAttempt", "nextLookAt", "ownerUserId", "reason", "requestedBy", "sentAt", "siteId", "status", "statusAt", "storeId"},
			},
			"v1:wholesale:applicantLink": {Out: "a mark of the private link in an email to a customer; the emails themselves are in"},
			"v1:wholesale:application": {
				In:    []string{"id", "accountId", "applicantEmail", "applicantName", "companyName", "details", "ownerUserId", "siteId", "source", "storeId", "submittedAt"},
				Whole: map[string]string{"details": "what the applicant answered, but for what is sealed"},
				Left:  map[string]string{"sealedDetails": "sealed: whoever may, reads them one at a time in Wholesale", "sealedFingerprints": "the end of what is sealed"},
			},
			"v1:wholesale:applicationDecision": {
				In: []string{"id", "accountId", "applicationId", "customerRef", "decidedAt", "decidedBy", "ownerUserId", "reason", "siteId", "storeId", "transition"},
			},
			"v1:wholesale:applicationNotice": {
				In: []string{"id", "accountId", "applicationId", "appliedAt", "nextLookAt", "ownerUserId", "reason", "sentAt", "siteId", "status", "statusAt", "storeId"},
			},
			"v1:wholesale:wholesaleEmails": {
				In:    []string{"id", "accountId", "emails", "ownerUserId", "senderId", "siteId", "statement", "storeId"},
				Whole: map[string]string{"emails": "which emails go out by themselves, and with which template"},
			},
			"v1:wholesale:wholesaleProgramEvent": {
				In:   []string{"id", "accountId", "applicationId", "basis", "clientAddress", "documentKey", "evidenceKey", "linkIssuedAt", "operation", "ownerUserId", "position", "recordedAt", "recordedBy", "signedName", "siteId", "statement", "storeId", "streamId", "userAgent", "versionKey"},
				Left: map[string]string{"digest": "a mark by which the instance sees that nothing was changed", "mapHash": "a mark by which the instance sees that nothing was changed", "termsHash": "a mark by which the instance sees that nothing was changed"},
			},
			"v1:wholesale:wholesaleSettings": {
				In:    []string{"id", "accountId", "applicationFields", "applicationsOpen", "ownerUserId", "siteId", "storeId"},
				Whole: map[string]string{"applicationFields": "the questions of the application"},
			},
			"v1:wholesale:wholesaleTeam": {
				In: []string{"id", "accountId", "email", "ownerUserId", "senderId", "storeId"},
			},
		},
	})
}

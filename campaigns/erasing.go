package campaigns

import "github.com/MemQL/OS/internal/erasing"

// What becomes of the app's records when somebody is erased.
func init() {
	erasing.Register("campaigns", erasing.Answer{
		Kinds: map[string]string{
			"v1:campaigns:audience":             "the organization's; who made it stays, by the id",
			"v1:campaigns:consentEvent":         "that a reader said yes or no, with no address",
			"v1:campaigns:delivery":             "a letter to a reader, as recipient; who sent it stays, by the id",
			"v1:campaigns:emailLinks":           "the organization's; who made it stays, by the id",
			"v1:campaigns:journey":              "the organization's; who made it stays, by the id",
			"v1:campaigns:journeyEnrollment":    "how far a reader is in a series, with no address",
			"v1:campaigns:newsletterBinding":    "the organization's; who made it stays, by the id",
			"v1:campaigns:newsletterEngagement": "a count, and names no reader",
			"v1:campaigns:newsletterSignup":     "that a reader signed up, as recipient",
			"v1:campaigns:recipient":            "somebody who gets letters from the organization, on the team or not; it goes by the rules of its list",
			"v1:campaigns:senderIdentity":       "an address that the organization sends from; a setting, so it stays as it is",
			"v1:campaigns:singleSendReceipt":    "that a letter was sent, by the id of its reader",
			"v1:campaigns:suppression":          "that a reader wants no letters, with no address; without it they would get some again",
			"v1:campaigns:template":             "the organization's; who made it stays, by the id",
		},
	})
}

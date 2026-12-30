package campaigns

import (
	"strings"

	"github.com/MemQL/OS/internal/erasing"
)

// senders are the addresses that the organization sends from. One can be somebody's own.
var senders = erasing.Setting{Kind: "v1:campaigns:senderIdentity", Fields: []string{"address", "replyTo"}, Called: func(row map[string]any) string {
	if name, _ := row["fromName"].(string); strings.TrimSpace(name) != "" && !strings.Contains(name, "@") {
		return name
	}
	return "a sender"
}}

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
			"v1:campaigns:senderIdentity":       "an address that the organization sends from; a setting, so it stays as it is now, and goes from its earlier versions",
			"v1:campaigns:singleSendReceipt":    "that a letter was sent, by the id of its reader",
			"v1:campaigns:suppression":          "that a reader wants no letters, with no address; without it they would get some again",
			"v1:campaigns:template":             "the organization's; who made it stays, by the id",
		},
		Erases: senders.Erases, Names: senders.Names,
	})
}

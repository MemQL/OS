package campaigns

// delivery_id.go -- the ids the app derives itself, from what names a row
// rather than from a counter, so every replica derives the same one.

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// sha256Hex is the SHA-256 of s, in lowercase hex.
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// recipientConcept is the concept a delivery row's person is stored under.
const recipientConcept = "v1:campaigns:recipient"

// singleDeliveryRowID is the id recordCampaignDelivery derives for the row of
// one message, sent under a request, to one person:
//
//	id: hash(hash(args.requestId) + hash(canonicalId(args.recipientId, "recipient")))
//
// with hash(x) the lowercase hex SHA-256 of x. Each part is hashed before they
// are joined, so no separator inside an id can make two pairs land on one row.
// The request id is hashed as it is: it is not a concept's id. Each message to
// a person has a row of its own, and a send of the same request again writes a
// new version of that row.
//
// The derivation is the mutation's, and this is a second copy of it, which the
// app needs because the row's id is its write's permit (Store.write): the guard
// admits the write only when the id the stamp derives is the one the permit
// names. delivery_id_test.go evaluates the mutation's own expression and holds
// the two together.
func singleDeliveryRowID(requestID, recipientID string) string {
	recipient := sha256Hex(canonicalIDFor(recipientConcept, recipientID))
	return sha256Hex(sha256Hex(requestID) + recipient)
}

// canonicalIDFor mirrors the engine's canonicalId for the one shape this
// package gives it: a blank id is none, an id tagged with the concept is kept,
// and a bare one is tagged.
//
// The engine also refuses a concept it does not know and an id tagged with
// another concept. This copy refuses nothing: its ids came off rows the engine
// answered, and an id already tagged with something else is kept as given,
// since tagging it again would make up an id.
func canonicalIDFor(concept, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, concept+":") || strings.ContainsRune(value, ':') {
		return value
	}
	return concept + ":" + value
}

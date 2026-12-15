package store

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/MemQL/Engine/component/memql"
)

const (
	accountPrefix = "v1:accounts:account:"
	userPrefix    = "v1:identity:user:"
)

// versionIDForm is the form of a version's id: the lower-case hex SHA-256 of
// its arrangement.
var versionIDForm = regexp.MustCompile(`^[0-9a-f]{64}$`)

// rowID is the concept's prefix and the first 32 hex of the SHA-256 of the
// concept's name and the parts, each after a zero byte.
func rowID(concept, name string, parts ...string) string {
	sum := sha256.Sum256([]byte(name + "\x00" + strings.Join(parts, "\x00")))
	return concept + ":" + hex.EncodeToString(sum[:])[:32]
}

// versionRowID names the row of one generated version. account is a full id.
func versionRowID(account, screen, versionID string) string {
	return rowID(versionConcept, "interfaceVersion", account, screen, versionID)
}

// voteRowID names one person's vote on one version. account and user are
// full ids, so a person has one row a version.
func voteRowID(account, screen, versionID, user string) string {
	return rowID(voteConcept, "interfaceVote", account, screen, versionID, user)
}

// choiceRowID names the one choice of a screen in an account.
func choiceRowID(account, screen string) string {
	return rowID(choiceConcept, "interfaceChoice", account, screen)
}

// fullAccount takes an account in either form, "self" or
// "v1:accounts:account:self", and answers the full form.
func fullAccount(raw string) (string, error) {
	bare, err := memql.BareAccountID(raw)
	if err != nil || (raw != bare && raw != accountPrefix+bare) {
		return "", invalid("expected an account ID, such as self")
	}
	return accountPrefix + bare, nil
}

// fullUser answers a person's id in full form, whichever form the session
// gives it in.
func fullUser(id string) string {
	if strings.Contains(id, ":") {
		return id
	}
	return userPrefix + id
}

// appearanceRowID names the one appearance of an account.
func appearanceRowID(account string) string {
	return rowID(appearanceConcept, "interfaceAppearance", account)
}

// preferenceRowID names one person's own look in an account. account and
// user are full ids.
func preferenceRowID(account, user string) string {
	return rowID(preferenceConcept, "interfacePreference", account, user)
}

// ownChoiceRowID names one person's own choice of a screen in an account.
func ownChoiceRowID(account, user, screen string) string {
	return rowID(ownChoiceConcept, "interfaceOwnChoice", account, user, screen)
}

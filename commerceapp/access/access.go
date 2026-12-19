// Package access restricts sales to the business readers named by an instance.
// This check is additional to membership and the ordinary permissions.
package access

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"regexp"
	"strings"
)

var identifier = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")
var entry = regexp.MustCompile("^[0-9a-f]{64}$")

func Allows(account, person string) bool {
	account = strings.TrimPrefix(account, "v1:accounts:account:")
	person = strings.TrimPrefix(person, "v1:identity:user:")
	if !identifier.MatchString(account) || !identifier.MatchString(person) {
		return false
	}
	list := os.Getenv("MEMQL_COMMERCE_READERS_SHA256")
	if len(list) > 65536 {
		return false
	}
	fingerprint := sha256.Sum256([]byte(account + "/" + person))
	expected := hex.EncodeToString(fingerprint[:])
	allowed := false
	for _, s := range strings.Split(list, ",") {
		if !entry.MatchString(s) {
			return false
		}
		allowed = allowed || s == expected
	}
	return allowed
}

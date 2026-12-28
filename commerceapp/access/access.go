// Package access restricts sales to whoever owns the instance, in its own organization, and the
// business readers it names.
// This check is additional to membership and the ordinary permissions.
package access

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"regexp"
	"strings"

	"github.com/MemQL/OS/discovery"
)

var identifier = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")
var entry = regexp.MustCompile("^[0-9a-f]{64}$")

// Allows says whether person, who calls, may read the sales of account.
func Allows(ctx context.Context, account, person string) bool {
	account = strings.TrimPrefix(account, "v1:accounts:account:")
	person = strings.TrimPrefix(person, "v1:identity:user:")
	if !identifier.MatchString(account) || !identifier.MatchString(person) {
		return false
	}
	if discovery.InstanceOwnerIn(ctx, account, person) {
		return true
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

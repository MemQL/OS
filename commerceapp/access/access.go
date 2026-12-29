// Package access restricts sales to whoever owns the instance, in its own organization, and the
// business readers it names.
// This check is additional to membership and the ordinary permissions.
// Where places decide, the permission to see the sales is all there is (Sees).
package access

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"regexp"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery"
)

var identifier = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")
var entry = regexp.MustCompile("^[0-9a-f]{64}$")

// Sees says whether person, who calls, is let in to the sales of account. Where places decide
// that is whoever has the permission commerce/sales, by the right that it opens. Elsewhere it
// is Allows, and whoever calls this asks for the right besides.
func Sees(ctx context.Context, e discovery.Asker, account, person string) bool {
	return discovery.ByPlace(func() bool { return Allows(ctx, account, person) }, func() bool {
		return e != nil && e.OrganizationCapable(ctx, account, auth.VerbExecute, "app:deployables/sales")
	})
}

// Allows says whether person, who calls, may read the sales of account where places don't
// decide.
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

package access

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

func TestBusinessGrant(t *testing.T) {
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("self/alex")))
	for _, raw := range []string{"", "*", digest + "-x", digest + ",*", digest + ","} {
		t.Setenv("MEMQL_COMMERCE_READERS_SHA256", raw)
		if Allows("self", "alex") {
			t.Fatal("malformed or missing grant")
		}
	}
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", digest)
	if !Allows("self", "alex") || !Allows("v1:accounts:account:self", "v1:identity:user:alex") || Allows("different", "alex") || Allows("self", "another") || Allows("self", "another:alex") || Allows("self", "v1:identity:group:alex") {
		t.Fatal("incorrect business restriction")
	}
}

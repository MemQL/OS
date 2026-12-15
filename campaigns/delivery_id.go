package campaigns

// delivery_id.go -- the ids the app derives itself, from what names a row
// rather than from a counter, so every replica derives the same one.

import (
	"crypto/sha256"
	"encoding/hex"
)

// sha256Hex is the SHA-256 of s, in lowercase hex.
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

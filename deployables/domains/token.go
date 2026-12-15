package domains

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
)

// NewToken mints the ownership token a client publishes at
// `TXT _memql-verify.<hostname>`.
//
// 32 bytes of crypto/rand in base64url without padding: 256 bits in one
// DNS-safe string. Padding is left off because `=` is the character a
// copy-paste through a web form is most likely to lose.
//
// The value is published, so anyone can read it once it is in DNS. What the
// entropy buys is that nobody can predict one before it is minted, which is what
// would let somebody pre-publish the record under a hostname and claim it the
// moment another person asks for it.
func NewToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("domains: mint verification token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

package domains

import (
	"encoding/base64"
	"strings"
	"testing"
)

// The ownership token is 32 random bytes in unpadded base64url: one DNS-safe
// string with no character a zone file or a registrar's form mangles, and a
// fresh one every time.
func TestNewTokenIsThirtyTwoRandomBytesInUnpaddedBase64URL(t *testing.T) {
	a, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	if len(a) != 43 {
		t.Errorf("token %q is %d characters, want 43", a, len(a))
	}
	if strings.ContainsAny(a, "=+/") {
		t.Errorf("token %q carries padding or a character outside base64url", a)
	}
	raw, err := base64.RawURLEncoding.DecodeString(a)
	if err != nil || len(raw) != 32 {
		t.Errorf("token %q decodes to %d byte(s) (%v), want 32", a, len(raw), err)
	}
	b, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	if a == b {
		t.Errorf("two tokens are the same: %q", a)
	}
}

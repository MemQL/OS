package campaigns

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

// unsubscribe_test.go -- the opt-out path's token. The identity the page
// impersonates comes out of the SIGNED token, so no query parameter can aim
// it at another owner's rows: every id the token carries is covered by its
// tag, none can be moved across its separator, and only its own format
// opens.

// testSecret signs these tests' unsubscribe tokens; testOwner and
// testCampaign are the owner and the campaign the tokens carry.
const (
	testSecret   = "unsubscribe-signing-secret-for-tests"
	testOwner    = "user-owner-1"
	testCampaign = "camp-1"
)

// TestTokenBindsAllThreeIds -- every field is covered by the tag, so
// none of them can be swapped in transit. campaignId matters as much as
// the other two: it is what attributes a complaint to a send.
func TestTokenBindsAllThreeIds(t *testing.T) {
	tok, err := MintUnsubscribeToken(testSecret, UnsubscribePayload{OwnerUserID: "owner-a", RecipientID: "rec-a", CampaignID: "camp-a"})
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	payload, err := ParseUnsubscribeToken([]string{testSecret}, tok)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if payload.OwnerUserID != "owner-a" || payload.RecipientID != "rec-a" || payload.CampaignID != "camp-a" {
		t.Fatalf("round trip lost a field: %q %q %q", payload.OwnerUserID, payload.RecipientID, payload.CampaignID)
	}
	if _, err := ParseUnsubscribeToken([]string{"a-different-secret"}, tok); err == nil {
		t.Error("a token verified under the wrong secret")
	}
}

// TestTokenSeparatorCannotBeSmuggled -- the ids are base64url-encoded
// rather than escaped, so an id containing the "." separator cannot make
// two different triples produce one token body. Same injectivity argument
// the DSL's composite-id derivation makes about its separator.
func TestTokenSeparatorCannotBeSmuggled(t *testing.T) {
	a, err := MintUnsubscribeToken(testSecret, UnsubscribePayload{OwnerUserID: "x.y", RecipientID: "z", CampaignID: "c"})
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	b, err := MintUnsubscribeToken(testSecret, UnsubscribePayload{OwnerUserID: "x", RecipientID: "y.z", CampaignID: "c"})
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if a == b {
		t.Fatal("two different (owner, recipient) pairs produced the same token")
	}
	payload, err := ParseUnsubscribeToken([]string{testSecret}, a)
	if err != nil || payload.OwnerUserID != "x.y" || payload.RecipientID != "z" {
		t.Fatalf("a separator-bearing id did not round-trip: %q %q %v", payload.OwnerUserID, payload.RecipientID, err)
	}
}

// TestAU2TokenIsRefused -- u2 is the format before u3: six parts, the
// version, the key id, the owner, the recipient and the campaign, then a tag
// over them. It binds no organization and no mailbox, and no link was ever
// signed in it with this instance's key. A u2 token built the way the format
// built one, tagged under a key the node holds, is refused as a bad token,
// not as an unknown key, and carries nothing out.
func TestAU2TokenIsRefused(t *testing.T) {
	// signed builds a token of the given version from its fields, the way
	// both formats are built: each field base64url, a tag over the body.
	signed := func(version string, fields ...string) string {
		values := []string{version, UnsubscribeKeyID(testSecret)}
		for _, field := range fields {
			values = append(values, base64.RawURLEncoding.EncodeToString([]byte(field)))
		}
		body := strings.Join(values, ".")
		return body + "." + base64.RawURLEncoding.EncodeToString(unsubscribeTag(testSecret, body))
	}

	// Control: built this way, a u3 token is the very token MintUnsubscribeToken
	// makes and it opens, so the u2 token's tag is as valid as a minted one's.
	optOut := organizationOptOut()
	minted, err := MintUnsubscribeToken(testSecret, optOut)
	if err != nil {
		t.Fatal(err)
	}
	if byHand := signed("u3", optOut.OwnerUserID, optOut.RecipientID, optOut.CampaignID, optOut.AccountID, optOut.EmailDigest); byHand != minted {
		t.Fatalf("precondition: the u3 token built by hand is %q, want the minted %q", byHand, minted)
	}
	if _, err := ParseUnsubscribeToken([]string{testSecret}, minted); err != nil {
		t.Fatalf("precondition: the u3 token does not open: %v", err)
	}

	u2 := signed("u2", testOwner, "r-1", testCampaign)
	if parts := strings.Split(u2, "."); len(parts) != 6 || parts[0] != "u2" {
		t.Fatalf("precondition: the u2 token %q is not six parts under version u2", u2)
	}
	payload, err := ParseUnsubscribeToken([]string{testSecret}, u2)
	if !errors.Is(err, errBadToken) {
		t.Errorf("a u2 token tagged under a held key: err = %v, want errBadToken", err)
	}
	if payload != (UnsubscribePayload{}) {
		t.Errorf("a u2 token returned a payload: %+v", payload)
	}
}

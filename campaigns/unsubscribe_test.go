package campaigns

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

// unsubscribe_test.go -- the opt-out path's token. The identity the page
// impersonates comes out of the SEALED token, so no query parameter can aim
// it at another owner's rows: every id the token carries is sealed with the
// others, none can be moved into another's place, and only its own format
// opens. The readable formats before it, u2 and u3, are refused.

// testSecret seals these tests' unsubscribe tokens; testOwner and
// testCampaign are the owner and the campaign the tokens carry.
const (
	testSecret   = "unsubscribe-signing-secret-for-tests"
	testOwner    = "user-owner-1"
	testCampaign = "camp-1"
)

// TestTokenBindsAllThreeIds -- every field is sealed with the others, so
// none of them can be swapped in transit, and only the key that sealed them
// opens them. CampaignID is carried like the other two, though nothing here
// sets it yet.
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

// TestTokenSeparatorCannotBeSmuggled -- the ids are sealed as JSON strings,
// so neither the token's "." separator nor JSON's own quote, comma or colon
// in an id can make two different payloads seal the same plaintext, or move
// a value into another field. Under one nonce, two such payloads still seal
// to two different tokens, and each opens as itself.
func TestTokenSeparatorCannotBeSmuggled(t *testing.T) {
	nonce := testNonce(9)
	pairs := [][2]UnsubscribePayload{
		{{OwnerUserID: "x.y", RecipientID: "z", CampaignID: "c"}, {OwnerUserID: "x", RecipientID: "y.z", CampaignID: "c"}},
		{{OwnerUserID: `x","r":"y`, RecipientID: "z", CampaignID: "c"}, {OwnerUserID: "x", RecipientID: `y","c":"z`, CampaignID: "c"}},
	}
	for _, pair := range pairs {
		var tokens [2]string
		for i, p := range pair {
			token, err := mintUnsubscribeToken(bytes.NewReader(nonce), testSecret, p)
			if err != nil {
				t.Fatalf("mint %+v: %v", p, err)
			}
			tokens[i] = token
		}
		if tokens[0] == tokens[1] {
			t.Fatalf("two different payloads produced the same token: %+v, %+v", pair[0], pair[1])
		}
		for i, token := range tokens {
			payload, err := ParseUnsubscribeToken([]string{testSecret}, token)
			if err != nil || payload != pair[i] {
				t.Fatalf("a separator-bearing id did not round-trip: %+v, want %+v (%v)", payload, pair[i], err)
			}
		}
	}
}

// signedByHand builds a token in the readable, signed shape of the formats
// before u4, from crypto primitives alone: the version, the key id, each
// field in base64url, then base64url(HMAC-SHA256(secret, all of that)[:16]).
func signedByHand(version, secret string, fields ...string) string {
	values := []string{version, unsubscribeKeyIDByHand(secret)}
	for _, field := range fields {
		values = append(values, base64.RawURLEncoding.EncodeToString([]byte(field)))
	}
	body := strings.Join(values, ".")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
}

// sourceU3 is the token the source's MintUnsubscribeToken
// (https://github.com/znasllc-io/memql.git at 2bbe71105,
// component/campaigns/token.go) mints for organizationOptOut() under
// testSecret, and its ParseUnsubscribeToken opens: a known answer, printed by
// the source's own code. Its seventh part is the mailbox digest's hex in
// base64.
const sourceU3 = "u3.7a10393a.dXNlci1vd25lci0x.ci0x.Y2FtcC0x.c2VsZg.ODJkMjQ1Y2ZkZWM2MTBjZWVmOTFlMGY1YjEyM2QwZTVlM2IxMjQ5ZmVkYTM0YTQ4ODg3YjhjYjhhYzA0ZGRlNg.Yi-p92n4Unqk1VIaCOqcDA"

// sourceFields are organizationOptOut()'s fields in u3's order.
func sourceFields() []string {
	p := organizationOptOut()
	return []string{p.OwnerUserID, p.RecipientID, p.CampaignID, p.AccountID, p.EmailDigest}
}

// TestAU2TokenIsRefused -- u2 is the format before u3: six parts, the
// version, the key id, the owner, the recipient and the campaign, then a tag
// over them. It binds no organization and no mailbox, and no link was ever
// signed in it with this instance's key. A u2 token built the way the format
// built one, tagged under a key the node holds, is refused as a bad token,
// not as an unknown key, and carries nothing out.
func TestAU2TokenIsRefused(t *testing.T) {
	// Control: signedByHand builds the source's own u3 token, so the u2
	// token below is tagged as the source tagged one.
	if byHand := signedByHand("u3", testSecret, sourceFields()...); byHand != sourceU3 {
		t.Fatalf("precondition: the u3 token built by hand is %q, want the source's %q", byHand, sourceU3)
	}

	u2 := signedByHand("u2", testSecret, testOwner, "r-1", testCampaign)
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

// TestAU3TokenIsRefused -- u3 is the source's format: eight parts, the
// version, the key id, the owner, the recipient, the campaign, the
// organization and the mailbox digest, readable, then a tag over them. Its
// digest is an unkeyed hash of the address, readable wherever the link is
// logged, which is why u4 seals the same fields. No u3 link was ever signed
// with this instance's key, so the source's own token, tagged under a key the
// node holds as the current key or as the previous one, is a bad token and
// carries nothing out.
func TestAU3TokenIsRefused(t *testing.T) {
	if byHand := signedByHand("u3", testSecret, sourceFields()...); byHand != sourceU3 {
		t.Fatalf("precondition: the u3 token built by hand is %q, want the source's %q", byHand, sourceU3)
	}
	rings := map[string][]string{
		"its key as the current one":  linkKeys{Current: testSecret}.ring(),
		"its key as the previous one": linkKeys{Current: linkSecretB, Previous: testSecret}.ring(),
	}
	for name, ring := range rings {
		payload, err := ParseUnsubscribeToken(ring, sourceU3)
		if !errors.Is(err, errBadToken) {
			t.Errorf("the source's u3 token, %s: err = %v, want errBadToken", name, err)
		}
		if payload != (UnsubscribePayload{}) {
			t.Errorf("the source's u3 token, %s: returned a payload: %+v", name, payload)
		}
	}
}

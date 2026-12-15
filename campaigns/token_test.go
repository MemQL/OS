package campaigns

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"testing"
)

// token_test.go -- the sealed unsubscribe token, u4.
//
// The source's u3 was signed and readable: the owner, the recipient, the
// organization and an unkeyed SHA-256 of the address rode in base64 beside
// their tag, into every access log and browser history the link reached. u4
// seals the same fields as link_token.go seals a page link. What these tests
// protect:
//
//   - nothing in a token reads as what it carries, in any part, decoded or
//     not, and two tokens for one payload are unrelated strings;
//   - nothing can be changed without the key: one flipped byte anywhere is
//     refused, and what is not a u4 token (u2, u3, a page link, a respelled,
//     oversized or truncated token) is refused before any key is derived, as
//     a bad token and never as an unknown key;
//   - neither family opens the other's tokens, relabelled or not, because
//     each derives a key of its own from the link key;
//   - a ring with no usable key refuses every token;
//   - what a token opens to is held to the rules minting applies.
//
// The format is checked against sealUnsubscribeByHand and
// openUnsubscribeByHand, which build and open a token from the written design
// with crypto primitives and literal labels, as link_token_test.go's oracles
// do for l1 (hkdfSHA256ByHand is theirs).

// unsubscribeKeyIDByHand: hex(HMAC-SHA256(secret, "memql/campaigns/unsubscribe/key-id")[:4]).
func unsubscribeKeyIDByHand(secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("memql/campaigns/unsubscribe/key-id"))
	return hex.EncodeToString(mac.Sum(nil)[:4])
}

// aeadByHand is AES-256-GCM under HKDF-SHA256(secret, no salt, info).
func aeadByHand(secret, info string) cipher.AEAD {
	block, err := aes.NewCipher(hkdfSHA256ByHand(secret, info))
	if err != nil {
		panic(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return gcm
}

// sealUnsubscribeByHand builds a token from the written format:
//
//	u4.<keyId>.<base64url(nonce || ciphertext || tag)>
//	keyId = hex(HMAC-SHA256(secret, "memql/campaigns/unsubscribe/key-id")[:4])
//	key   = HKDF-SHA256(secret, no salt, info "memql/email/unsubscribe/v1") -> 32 bytes
//	seal  = AES-256-GCM(key, 12-byte nonce, plaintext, aad = "u4.<keyId>")
//
// It takes the plaintext as raw bytes, so a test can seal what
// MintUnsubscribeToken would refuse.
func sealUnsubscribeByHand(secret string, nonce, plaintext []byte) string {
	return sealUnderInfoByHand(secret, "memql/email/unsubscribe/v1", nonce, plaintext)
}

// sealUnderInfoByHand is sealUnsubscribeByHand with the HKDF info named, so a
// test can seal a token of u4's shape under the other family's key.
func sealUnderInfoByHand(secret, info string, nonce, plaintext []byte) string {
	header := "u4." + unsubscribeKeyIDByHand(secret)
	sealed := aeadByHand(secret, info).Seal(append([]byte(nil), nonce...), nonce, plaintext, []byte(header))
	return header + "." + base64.RawURLEncoding.EncodeToString(sealed)
}

// openUnsubscribeByHand opens a token the way the written format says. It is
// the oracle for what MintUnsubscribeToken produced.
func openUnsubscribeByHand(secret, token string) ([]byte, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("not three segments")
	}
	sealed, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, err
	}
	if len(sealed) < 12+16 {
		return nil, errors.New("shorter than a nonce and a tag")
	}
	return aeadByHand(secret, "memql/email/unsubscribe/v1").Open(nil, sealed[:12], sealed[12:], []byte(parts[0]+"."+parts[1]))
}

// organizationOptOutJSON is organizationOptOut() as u4 seals it, written out:
// the one-letter names LinkPayload uses for the same fields.
func organizationOptOutJSON() []byte {
	return []byte(`{"o":"user-owner-1","r":"r-1","c":"camp-1","a":"self","d":"` + EmailDigest("leaving@example.test") + `"}`)
}

func mustMintUnsubscribe(t *testing.T, secret string, p UnsubscribePayload) string {
	t.Helper()
	token, err := MintUnsubscribeToken(secret, p)
	if err != nil {
		t.Fatalf("MintUnsubscribeToken: %v", err)
	}
	return token
}

// TestUnsubscribeTokenFormatMatchesTheSpecification -- the token is the
// written format, byte for byte, and the payload is sealed as JSON under
// LinkPayload's names. A token minted under a chosen nonce equals the one
// sealed by hand, and the parser takes the one sealed by hand.
func TestUnsubscribeTokenFormatMatchesTheSpecification(t *testing.T) {
	nonce := testNonce(7)
	cases := []struct {
		name      string
		payload   UnsubscribePayload
		plaintext []byte
	}{
		{"an organization's opt-out", organizationOptOut(), organizationOptOutJSON()},
		{"nothing but an owner and a recipient", UnsubscribePayload{OwnerUserID: testOwner, RecipientID: "r-1"}, []byte(`{"o":"user-owner-1","r":"r-1"}`)},
	}
	for _, tc := range cases {
		byHand := sealUnsubscribeByHand(testSecret, nonce, tc.plaintext)
		minted, err := mintUnsubscribeToken(bytes.NewReader(nonce), testSecret, tc.payload)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if minted != byHand {
			t.Errorf("%s: the token differs from the one sealed by hand from the specification.\n got %s\nwant %s", tc.name, minted, byHand)
		}
		got, err := ParseUnsubscribeToken([]string{testSecret}, byHand)
		if err != nil || got != tc.payload {
			t.Errorf("%s: the token sealed by hand was refused or changed: %+v, %v", tc.name, got, err)
		}
	}

	// The header is the version and the key id, in the clear.
	token := mustMintUnsubscribe(t, testSecret, organizationOptOut())
	parts := splitLinkToken(t, token)
	if parts[0] != "u4" || parts[1] != unsubscribeKeyIDByHand(testSecret) || parts[1] != UnsubscribeKeyID(testSecret) {
		t.Errorf("header %s.%s, want u4.%s", parts[0], parts[1], unsubscribeKeyIDByHand(testSecret))
	}
	// And the token goes into a URL as it is.
	if url.QueryEscape(token) != token {
		t.Errorf("the token changes when escaped for a query string: %q", token)
	}
	for _, segment := range parts {
		if !linkSegmentPattern.MatchString(segment) {
			t.Errorf("segment %q is not base64url or hex", segment)
		}
	}
}

// TestAnUnsubscribeTokenCarriesTheBareOrganizationId -- as the source's u3
// did, the organization is sealed in its bare form, and minting leaves the
// caller's payload as it was.
func TestAnUnsubscribeTokenCarriesTheBareOrganizationId(t *testing.T) {
	const canonical = "v1:accounts:account:acct-42"
	p := organizationOptOut()
	p.AccountID = canonical
	token := mustMintUnsubscribe(t, testSecret, p)

	got, err := ParseUnsubscribeToken([]string{testSecret}, token)
	if err != nil {
		t.Fatal(err)
	}
	want := p
	want.AccountID = "acct-42"
	if got != want {
		t.Errorf("payload = %+v, want the organization as %q", got, "acct-42")
	}
	opened, err := openUnsubscribeByHand(testSecret, token)
	if err != nil {
		t.Fatalf("the oracle cannot open the token: %v", err)
	}
	if strings.Contains(string(opened), "v1:accounts") {
		t.Errorf("the sealed payload carries the canonical id: %s", opened)
	}
	if p.AccountID != canonical {
		t.Errorf("minting changed the caller's payload to %q", p.AccountID)
	}
}

// TestNoPartOfAnUnsubscribeTokenReadsAsItsContents -- the token travels in
// footer links, List-Unsubscribe headers and one-click POSTs, so its request
// line reaches access logs and browser history. Nothing it carries may be
// readable there: not the address, not its digest (an unkeyed hash, so
// whoever holds it can confirm a guessed address offline), not an id.
func TestNoPartOfAnUnsubscribeTokenReadsAsItsContents(t *testing.T) {
	const address = "leaving@example.test"
	p := UnsubscribePayload{
		OwnerUserID: "owner-2f6c1d90a7",
		RecipientID: "recipient-8e3b44c5d1",
		CampaignID:  "campaign-5d02f87e3a",
		AccountID:   "account-17a9e0b6c2",
		EmailDigest: EmailDigest(address),
	}
	digest, err := hex.DecodeString(p.EmailDigest)
	if err != nil {
		t.Fatalf("precondition: the digest is not hex: %v", err)
	}
	b64 := func(s string) []byte { return []byte(base64.RawURLEncoding.EncodeToString([]byte(s))) }
	contents := map[string][]byte{
		"the address":                   []byte(address),
		"the address, base64":           b64(address),
		"the digest, as hex":            []byte(p.EmailDigest),
		"the digest, as its 32 bytes":   digest,
		"the digest, base64 of its hex": b64(p.EmailDigest)[:40],
		"the owner":                     []byte(p.OwnerUserID),
		"the owner, base64":             b64(p.OwnerUserID),
		"the recipient":                 []byte(p.RecipientID),
		"the recipient, base64":         b64(p.RecipientID),
		"the campaign":                  []byte(p.CampaignID),
		"the campaign, base64":          b64(p.CampaignID),
		"the organization":              []byte(p.AccountID),
		"the organization, base64":      b64(p.AccountID),
		"the JSON field names":          []byte(`"o":`),
	}

	// Many tokens, so that a leak that depends on the nonce cannot hide in one.
	for n := 0; n < 40; n++ {
		token, err := mintUnsubscribeToken(bytes.NewReader(testNonce(byte(n*5))), testSecret, p)
		if err != nil {
			t.Fatal(err)
		}
		views := map[string][]byte{"the token as written": []byte(token)}
		for i, segment := range strings.Split(token, ".") {
			views["segment "+string(rune('0'+i))+" as written"] = []byte(segment)
			if raw, err := base64.RawURLEncoding.DecodeString(segment); err == nil {
				views["segment "+string(rune('0'+i))+" decoded from base64url"] = raw
			}
			if raw, err := hex.DecodeString(segment); err == nil {
				views["segment "+string(rune('0'+i))+" decoded from hex"] = raw
			}
		}
		for what, content := range contents {
			for view, data := range views {
				if bytes.Contains(data, content) {
					t.Errorf("n=%d: %s appears in %s of the token", n, what, view)
				}
			}
		}
	}
}

// TestTwoUnsubscribeTokensForOnePayloadDiffer -- every token carries a fresh
// random nonce, so one payload sealed twice is two unrelated strings: the link
// in one message says nothing about whether the link in another is for the
// same person.
func TestTwoUnsubscribeTokensForOnePayloadDiffer(t *testing.T) {
	first, second := mustMintUnsubscribe(t, testSecret, organizationOptOut()), mustMintUnsubscribe(t, testSecret, organizationOptOut())
	if first == second {
		t.Fatal("two tokens for one payload are the same string")
	}
	a, b := decodeLinkSegment(t, splitLinkToken(t, first)[2]), decodeLinkSegment(t, splitLinkToken(t, second)[2])
	if bytes.Equal(a[:12], b[:12]) {
		t.Error("two tokens share a nonce")
	}
	if bytes.Equal(a[12:len(a)-16], b[12:len(b)-16]) {
		t.Error("two tokens share ciphertext, so the nonce is not reaching the cipher")
	}

	// And across many: no nonce repeats.
	seen := map[string]bool{}
	for n := 0; n < 2000; n++ {
		nonce := string(decodeLinkSegment(t, splitLinkToken(t, mustMintUnsubscribe(t, testSecret, organizationOptOut()))[2])[:12])
		if seen[nonce] {
			t.Fatalf("a nonce repeated after %d tokens", n)
		}
		seen[nonce] = true
	}
}

// TestTheUnsubscribeNonceComesFromTheRandomSource -- MintUnsubscribeToken
// reads its nonce from the operating system's random source and refuses to
// mint if that fails, rather than seal under a nonce it could not get.
func TestTheUnsubscribeNonceComesFromTheRandomSource(t *testing.T) {
	if _, err := mintUnsubscribeToken(bytes.NewReader(nil), testSecret, organizationOptOut()); err == nil {
		t.Error("a token was minted although no nonce could be read")
	}
	if _, err := mintUnsubscribeToken(bytes.NewReader(make([]byte, 11)), testSecret, organizationOptOut()); err == nil {
		t.Error("a token was minted from a nonce one byte short")
	}
}

// TestAFlippedByteAnywhereInAnUnsubscribeTokenIsRefused -- nothing in a token
// can be changed without the key: not a bit of the nonce, the ciphertext or the
// tag, and not a character of the token as it is written.
func TestAFlippedByteAnywhereInAnUnsubscribeTokenIsRefused(t *testing.T) {
	keys := []string{testSecret, linkSecretB}
	good := mustMintUnsubscribe(t, testSecret, organizationOptOut())
	parts := splitLinkToken(t, good)
	sealed := decodeLinkSegment(t, parts[2])

	for i := range sealed {
		region := "ciphertext"
		switch {
		case i < 12:
			region = "nonce"
		case i >= len(sealed)-16:
			region = "tag"
		}
		for _, bit := range []byte{0x01, 0x10, 0x80} {
			edited := append([]byte(nil), sealed...)
			edited[i] ^= bit
			got, err := ParseUnsubscribeToken(keys, rejoinLinkToken(parts, edited))
			if !errors.Is(err, errBadToken) {
				t.Errorf("byte %d (%s) with bit %#x flipped: err = %v, want errBadToken", i, region, bit, err)
			}
			if got != (UnsubscribePayload{}) {
				t.Errorf("byte %d (%s) flipped: returned payload %+v", i, region, got)
			}
		}
	}

	headerLen := len(parts[0]) + 1 + len(parts[1]) + 1
	for i := 0; i < len(good); i++ {
		replacement := byte('A')
		if good[i] == 'A' {
			replacement = 'B'
		}
		edited := good[:i] + string(replacement) + good[i+1:]
		got, err := ParseUnsubscribeToken(keys, edited)
		if err == nil {
			t.Errorf("character %d of the token replaced: still verified", i)
			continue
		}
		if i >= headerLen && !errors.Is(err, errBadToken) {
			t.Errorf("character %d of the sealed segment replaced: err = %v, want errBadToken", i, err)
		}
		if got != (UnsubscribePayload{}) {
			t.Errorf("character %d replaced: returned payload %+v", i, got)
		}
	}
}

// TestTheTwoFamiliesDoNotOpenEachOthersTokens -- one link key serves both
// families, so each refuses the other's tokens: as they are, with their header
// rewritten to name this family and its key id, and sealed under the other
// family's key with this family's header and associated data. The last differs
// from a genuine token in nothing but the key derivation, so only the two HKDF
// infos can refuse it.
func TestTheTwoFamiliesDoNotOpenEachOthersTokens(t *testing.T) {
	keys := []string{linkSecretA}
	optOut := organizationOptOut()
	unsub := mustMintUnsubscribe(t, linkSecretA, optOut)
	unsubParts := splitLinkToken(t, unsub)

	for _, kind := range linkKinds {
		link := mustMintLink(t, linkSecretA, kind, fullLinkPayload())
		linkParts := splitLinkToken(t, link)

		if got, err := ParseUnsubscribeToken(keys, link); !errors.Is(err, errBadToken) || got != (UnsubscribePayload{}) {
			t.Errorf("a %s link offered as an unsubscribe token: %+v, err = %v, want errBadToken", kind, got, err)
		}
		if got, err := ParseLinkToken(keys, kind, unsub, linkTestNow); !errors.Is(err, errBadLinkToken) || got != (LinkPayload{}) {
			t.Errorf("an unsubscribe token offered as a %s link: %+v, err = %v, want errBadLinkToken", kind, got, err)
		}

		relabelledLink := strings.Join([]string{"u4", UnsubscribeKeyID(linkSecretA), linkParts[2]}, ".")
		if got, err := ParseUnsubscribeToken(keys, relabelledLink); !errors.Is(err, errBadToken) || got != (UnsubscribePayload{}) {
			t.Errorf("a %s link relabelled u4: %+v, err = %v, want errBadToken", kind, got, err)
		}
		relabelledUnsub := strings.Join([]string{"l1", LinkKeyID(linkSecretA), unsubParts[2]}, ".")
		if got, err := ParseLinkToken(keys, kind, relabelledUnsub, linkTestNow); !errors.Is(err, errBadLinkToken) || got != (LinkPayload{}) {
			t.Errorf("an unsubscribe token relabelled l1, as a %s link: %+v, err = %v, want errBadLinkToken", kind, got, err)
		}

		// A page link sealed under the unsubscribe family's key, with the
		// page's header and associated data.
		nonce := testNonce(11)
		pagePlain := mustJSON(t, fullLinkPayload())
		pageHeader := "l1." + linkKeyIDByHand(linkSecretA)
		underUnsubscribeKey := aeadByHand(linkSecretA, "memql/email/unsubscribe/v1").Seal(append([]byte(nil), nonce...), nonce, pagePlain, []byte(linkOracleContexts[kind]+"\x00"+pageHeader))
		if got, err := ParseLinkToken(keys, kind, pageHeader+"."+base64.RawURLEncoding.EncodeToString(underUnsubscribeKey), linkTestNow); !errors.Is(err, errBadLinkToken) || got != (LinkPayload{}) {
			t.Errorf("a %s link sealed under the unsubscribe key: %+v, err = %v, want errBadLinkToken", kind, got, err)
		}
		// Control: the same, sealed under the page links' own key, opens.
		if _, err := ParseLinkToken(keys, kind, sealLinkByHand(linkSecretA, linkOracleContexts[kind], nonce, pagePlain), linkTestNow); err != nil {
			t.Errorf("control: a %s link sealed by hand under its own key was refused: %v", kind, err)
		}
	}

	// An unsubscribe token sealed under the page links' key, with u4's header
	// and associated data.
	nonce := testNonce(12)
	if got, err := ParseUnsubscribeToken(keys, sealUnderInfoByHand(linkSecretA, "memql/email/link/v1", nonce, organizationOptOutJSON())); !errors.Is(err, errBadToken) || got != (UnsubscribePayload{}) {
		t.Errorf("an unsubscribe token sealed under the page links' key: %+v, err = %v, want errBadToken", got, err)
	}
	// Control: the same, sealed under the unsubscribe family's own key, opens.
	if got, err := ParseUnsubscribeToken(keys, sealUnsubscribeByHand(linkSecretA, nonce, organizationOptOutJSON())); err != nil || got != optOut {
		t.Errorf("control: an unsubscribe token sealed by hand under its own key: %+v, %v", got, err)
	}
}

// TestParseRefusesShapesThatAreNotUnsubscribeTokens -- the parser looks at
// the size, the parts, the version, the shape of the key id, the one spelling
// of the sealed segment and its length before it looks at a key. So none of
// these opens, and each is a bad token: a key id of any other shape than the
// one key ids have, or a string that is not a token under a key id nobody
// holds, is never reported as an unknown key, and a short segment under a
// held key is refused before it is cut into a nonce and the rest.
func TestParseRefusesShapesThatAreNotUnsubscribeTokens(t *testing.T) {
	keys := []string{testSecret}
	good := mustMintUnsubscribe(t, testSecret, organizationOptOut())
	parts := splitLinkToken(t, good)
	header := parts[0] + "." + parts[1]
	nobodyID := UnsubscribeKeyID("a-secret-nobody-holds")
	nobody := "u4." + nobodyID
	zeros := func(n int) string { return base64.RawURLEncoding.EncodeToString(make([]byte, n)) }
	if strings.ToUpper(parts[1]) == parts[1] {
		t.Fatalf("precondition: the key id %q has no letter to write in capitals", parts[1])
	}

	cases := map[string]string{
		"empty":                               "",
		"whitespace":                          "   ",
		"the version only":                    "u4",
		"dots only":                           "..",
		"empty segments":                      "u4..",
		"the header only":                     header,
		"four segments":                       good + ".extra",
		"u3's eight segments under u4":        "u4." + strings.Join(strings.Split(sourceU3, ".")[1:], "."),
		"another version":                     "u5." + parts[1] + "." + parts[2],
		"u3's version":                        "u3." + parts[1] + "." + parts[2],
		"a page link's version":               "l1." + parts[1] + "." + parts[2],
		"no version":                          parts[1] + "." + parts[2],
		"a sealed segment that is no base64":  header + ".!!!!",
		"a sealed segment with padding":       good + "==",
		"no sealed bytes":                     header + ".",
		"a few bytes":                         header + "." + zeros(5),
		"a nonce and no tag":                  header + "." + zeros(12),
		"one byte short of a nonce and a tag": header + "." + zeros(27),
		"over the size limit":                 header + "." + strings.Repeat("A", 4096),

		// The genuine sealed segment under a key id of the wrong shape.
		"a key id one character short":              "u4." + parts[1][:len(parts[1])-1] + "." + parts[2],
		"a key id one character long":               "u4." + parts[1] + "0." + parts[2],
		"a key id in capitals":                      "u4." + strings.ToUpper(parts[1]) + "." + parts[2],
		"a key id with a character that is not hex": "u4." + parts[1][:len(parts[1])-1] + "g." + parts[2],
		"no key id": "u4.." + parts[2],

		"another version, under a key nobody holds":     "u5." + nobodyID + "." + parts[2],
		"no base64, under a key nobody holds":           nobody + ".!!!!",
		"a respelled segment, under a key nobody holds": nobody + "." + parts[2][:10] + "\n" + parts[2][10:],
		"one byte short, under a key nobody holds":      nobody + "." + zeros(27),
		"over the size limit, under a key nobody holds": nobody + "." + strings.Repeat("A", 4096),
	}
	for name, token := range cases {
		got, err := ParseUnsubscribeToken(keys, token)
		if !errors.Is(err, errBadToken) {
			t.Errorf("%s: err = %v, want errBadToken", name, err)
		}
		if got != (UnsubscribePayload{}) {
			t.Errorf("%s: returned payload %+v", name, got)
		}
	}

	// Control: the token as minted opens, and so does one pasted with stray
	// whitespace around it.
	for _, token := range []string{good, " " + good + "\n"} {
		if _, err := ParseUnsubscribeToken(keys, token); err != nil {
			t.Errorf("%q was refused: %v", token, err)
		}
	}
}

// TestARespelledUnsubscribeTokenIsRefused -- Go's base64 decoder also accepts
// CR and LF anywhere and non-zero unused bits in the last character, and each
// such respelling decodes to the same bytes and would open. The parser keeps
// exactly one spelling, as ParseLinkToken does.
func TestARespelledUnsubscribeTokenIsRefused(t *testing.T) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	keys := []string{testSecret}
	for _, remainder := range []int{0, 1, 2} {
		// The sealed segment is the payload and 28 bytes; lengthening the
		// recipient moves it through the three remainders mod 3. 1 leaves four
		// unused bits in the last character, 2 leaves two, and 0 leaves none.
		p := organizationOptOut()
		var good string
		for {
			good = mustMintUnsubscribe(t, testSecret, p)
			if len(decodeLinkSegment(t, splitLinkToken(t, good)[2]))%3 == remainder {
				break
			}
			p.RecipientID += "x"
		}
		parts := splitLinkToken(t, good)
		sealed := parts[2]
		goodBytes := decodeLinkSegment(t, sealed)

		respellings := map[string]string{
			"a line feed inside the segment":         sealed[:10] + "\n" + sealed[10:],
			"a carriage return and line feed inside": sealed[:10] + "\r\n" + sealed[10:],
			"padding characters added":               sealed + "==",
		}
		last := strings.IndexByte(alphabet, sealed[len(sealed)-1])
		switch remainder {
		case 1:
			respellings["one unused bit set"] = sealed[:len(sealed)-1] + string(alphabet[last|0x01])
			respellings["every unused bit set"] = sealed[:len(sealed)-1] + string(alphabet[last|0x0f])
		case 2:
			respellings["one unused bit set"] = sealed[:len(sealed)-1] + string(alphabet[last|0x01])
			respellings["every unused bit set"] = sealed[:len(sealed)-1] + string(alphabet[last|0x03])
		}
		for name, respelled := range respellings {
			token := parts[0] + "." + parts[1] + "." + respelled
			// The point of the test: Go's decoder reads these as the very same
			// bytes (the padded one it already rejects), and the seal opens them.
			if name != "padding characters added" {
				decoded, err := base64.RawURLEncoding.DecodeString(respelled)
				if err != nil || !bytes.Equal(decoded, goodBytes) {
					t.Fatalf("precondition: %s no longer decodes to the same bytes (err %v)", name, err)
				}
				if _, err := openUnsubscribeByHand(testSecret, token); err != nil {
					t.Fatalf("precondition: the seal does not open %s: %v", name, err)
				}
			}
			got, err := ParseUnsubscribeToken(keys, token)
			if !errors.Is(err, errBadToken) {
				t.Errorf("remainder %d with %s: err = %v, want errBadToken", remainder, name, err)
			}
			if got != (UnsubscribePayload{}) {
				t.Errorf("remainder %d with %s: returned payload %+v", remainder, name, got)
			}
		}

		// Control: the spelling minted opens.
		if _, err := ParseUnsubscribeToken(keys, good); err != nil {
			t.Errorf("remainder %d in its canonical spelling was refused: %v", remainder, err)
		}
	}
}

// TestUnsubscribeTokensOverTheSizeLimitAreRefusedBothWays -- the parser reads
// nothing past 4096 bytes, so minting refuses a token that long as well: a link
// its own parser would refuse must never go out in a message.
func TestUnsubscribeTokensOverTheSizeLimitAreRefusedBothWays(t *testing.T) {
	keys := []string{testSecret}
	nonce := testNonce(3)
	withPad := func(pad int) UnsubscribePayload {
		p := organizationOptOut()
		p.RecipientID = "r-" + strings.Repeat("x", pad)
		return p
	}

	// Find where the limit falls, then look at both sides of it.
	firstOver := 0
	for pad := 0; ; pad++ {
		if len(sealUnsubscribeByHand(testSecret, nonce, mustJSON(t, withPad(pad)))) > 4096 {
			firstOver = pad
			break
		}
		if pad > 10000 {
			t.Fatal("precondition: no padding made the token exceed 4096 bytes")
		}
	}
	sawFits, sawOver := false, false
	for pad := firstOver - 4; pad <= firstOver+2; pad++ {
		p := withPad(pad)
		byHand := sealUnsubscribeByHand(testSecret, nonce, mustJSON(t, p))
		minted, mintErr := mintUnsubscribeToken(bytes.NewReader(nonce), testSecret, p)
		parsed, parseErr := ParseUnsubscribeToken(keys, byHand)

		if len(byHand) <= 4096 {
			sawFits = true
			if mintErr != nil || minted != byHand {
				t.Errorf("pad %d (%d bytes): a token within the limit was not minted: %v", pad, len(byHand), mintErr)
			}
			if parseErr != nil || parsed != p {
				t.Errorf("pad %d (%d bytes): a token within the limit was refused: %v", pad, len(byHand), parseErr)
			}
			continue
		}
		sawOver = true
		if mintErr == nil {
			t.Errorf("pad %d (%d bytes): minted a token the parser would refuse", pad, len(byHand))
		}
		if !errors.Is(parseErr, errBadToken) {
			t.Errorf("pad %d (%d bytes): a validly sealed oversized token: err = %v, want errBadToken", pad, len(byHand), parseErr)
		}
		if parsed != (UnsubscribePayload{}) {
			t.Errorf("pad %d: an oversized token returned a payload", pad)
		}
	}
	if !sawFits || !sawOver {
		t.Fatalf("the sizes tried did not straddle the limit (fits=%v over=%v)", sawFits, sawOver)
	}
}

// TestABlankKeyInTheUnsubscribeRingVerifiesNothing -- an empty secret derives
// a key like any other, so a ring that held one would open any token its
// forger sealed under it. linkKeys.ring never yields a blank, but
// ParseUnsubscribeToken is exported and the ring is its argument, so it fails
// closed on its own: a ring with no usable key refuses every token, and says
// that no key is held, which is neither a forgery nor a rotation problem.
func TestABlankKeyInTheUnsubscribeRingVerifiesNothing(t *testing.T) {
	for _, blank := range []string{"", "   ", "\t\n"} {
		// Sealed under the blank key by hand: MintUnsubscribeToken refuses to
		// seal with one.
		forged := sealUnsubscribeByHand(blank, testNonce(5), organizationOptOutJSON())
		rings := map[string][]string{
			"only the blank key":            {blank},
			"two blank keys":                {blank, blank},
			"the blank key then a real one": {blank, testSecret},
			"a real key then the blank one": {testSecret, blank},
		}
		for name, ring := range rings {
			got, err := ParseUnsubscribeToken(ring, forged)
			if err == nil {
				t.Errorf("a token sealed under the blank key %q opened against %s", blank, name)
			}
			if got != (UnsubscribePayload{}) {
				t.Errorf("a token sealed under the blank key %q, %s: returned payload %+v", blank, name, got)
			}
		}
	}

	genuine := mustMintUnsubscribe(t, testSecret, organizationOptOut())
	for _, ring := range [][]string{nil, {}, {""}, {"  "}, {"", ""}} {
		_, err := ParseUnsubscribeToken(ring, genuine)
		if err == nil {
			t.Errorf("ring %q opened a genuine token", ring)
			continue
		}
		if errors.Is(err, errUnknownUnsubscribeKey) || errors.Is(err, errBadToken) {
			t.Errorf("ring %q: err = %v. A ring with no usable key holds no key; it is not a rotation problem or a bad link", ring, err)
		}
	}

	// A blank entry beside a real key does not disturb it.
	for _, ring := range [][]string{{"", testSecret}, {testSecret, ""}, {"  ", testSecret}} {
		if _, err := ParseUnsubscribeToken(ring, genuine); err != nil {
			t.Errorf("ring %q refused a genuine token: %v", ring, err)
		}
	}
}

// TestParseChecksTheUnsubscribePayloadPastTheSeal -- a validly sealed token
// that minting would never have made is refused anyway: what a token opens to
// is held to minting's rules. MintUnsubscribeToken cannot make these, so they
// are sealed by hand.
func TestParseChecksTheUnsubscribePayloadPastTheSeal(t *testing.T) {
	keys := []string{testSecret}
	nonce := testNonce(1)
	digest := EmailDigest("leaving@example.test")
	cases := map[string]string{
		"no owner":                          `{"r":"r-1","a":"self","d":"` + digest + `"}`,
		"no recipient":                      `{"o":"user-owner-1","a":"self","d":"` + digest + `"}`,
		"an organization and no digest":     `{"o":"user-owner-1","r":"r-1","a":"self"}`,
		"a digest in capitals":              `{"o":"user-owner-1","r":"r-1","a":"self","d":"` + strings.ToUpper(digest) + `"}`,
		"a digest one character short":      `{"o":"user-owner-1","r":"r-1","a":"self","d":"` + digest[1:] + `"}`,
		"something else as the digest only": `{"o":"user-owner-1","r":"r-1","d":"not-a-digest"}`,
		"a field of the wrong type":         `{"o":"user-owner-1","r":"r-1","d":5}`,
		"not JSON":                          `not json`,
		"a JSON array":                      `[]`,
		"JSON null":                         `null`,
		"nothing at all":                    ``,
	}
	for name, plaintext := range cases {
		got, err := ParseUnsubscribeToken(keys, sealUnsubscribeByHand(testSecret, nonce, []byte(plaintext)))
		if !errors.Is(err, errBadToken) {
			t.Errorf("%s: err = %v, want errBadToken", name, err)
		}
		if got != (UnsubscribePayload{}) {
			t.Errorf("%s: returned payload %+v", name, got)
		}
	}

	// Control: sealed the same way, what minting makes opens.
	if got, err := ParseUnsubscribeToken(keys, sealUnsubscribeByHand(testSecret, nonce, organizationOptOutJSON())); err != nil || got != organizationOptOut() {
		t.Errorf("control: a payload minting would make, sealed by hand: %+v, %v", got, err)
	}
}

// TestMintRefusesAnIncompleteUnsubscribePayload -- no token is minted without a
// key, and none that its own parser would refuse.
func TestMintRefusesAnIncompleteUnsubscribePayload(t *testing.T) {
	for _, secret := range []string{"", "   "} {
		if token, err := MintUnsubscribeToken(secret, organizationOptOut()); err == nil || token != "" {
			t.Errorf("minted %q under the blank key %q (err %v)", token, secret, err)
		}
	}
	edited := func(edit func(*UnsubscribePayload)) UnsubscribePayload {
		p := organizationOptOut()
		edit(&p)
		return p
	}
	cases := map[string]UnsubscribePayload{
		"no owner":                          edited(func(p *UnsubscribePayload) { p.OwnerUserID = "" }),
		"no recipient":                      edited(func(p *UnsubscribePayload) { p.RecipientID = "" }),
		"an organization and no digest":     edited(func(p *UnsubscribePayload) { p.EmailDigest = "" }),
		"a digest in capitals":              edited(func(p *UnsubscribePayload) { p.EmailDigest = strings.ToUpper(p.EmailDigest) }),
		"something else as the digest only": edited(func(p *UnsubscribePayload) { p.AccountID, p.EmailDigest = "", "not-a-digest" }),
	}
	for name, p := range cases {
		if token, err := MintUnsubscribeToken(testSecret, p); err == nil || token != "" {
			t.Errorf("%s: minted %q (err %v)", name, token, err)
		}
	}
}

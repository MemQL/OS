package campaigns

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

// token_rotation_test.go -- rotating the link key.
//
// An unsubscribe link does not expire when the send finishes; it sits in a
// recipient's mailbox for as long as they keep the message. So rotating the
// signing secret does not degrade a feature, it retroactively breaks a legal
// obligation for every message ever sent -- silently on our side, and loudly
// on theirs (the recipient's next move after "This link is not valid" is the
// spam button).
//
// The three properties below are what makes rotation survivable:
//
//	a link signed with the PREVIOUS secret still works    TestTokenSignedWithThePreviousSecretStillVerifies
//	an unknown key id is refused, not 500'd               TestTokenNamingAnUnknownKeyIsRefusedNotCrashed
//	only the CURRENT secret ever signs                    TestOnlyTheCurrentSecretSigns

const (
	currentSecret = "current-unsubscribe-signing-secret-for-tests"
	retiredSecret = "retired-unsubscribe-signing-secret-for-tests"
)

// rotatedKeys is the state a correct rotation leaves behind: the new secret
// signs, the old one still verifies.
func rotatedKeys() linkKeys {
	return linkKeys{Current: currentSecret, Previous: retiredSecret}
}

// TestTokenSignedWithThePreviousSecretStillVerifies -- THE acceptance
// criterion. The link was minted before the rotation and is sitting in a
// mailbox; it has to keep working afterwards.
func TestTokenSignedWithThePreviousSecretStillVerifies(t *testing.T) {
	tok, err := MintUnsubscribeToken(retiredSecret, UnsubscribePayload{OwnerUserID: testOwner, RecipientID: "r-1", CampaignID: testCampaign})
	if err != nil {
		t.Fatalf("mint under the pre-rotation secret: %v", err)
	}

	payload, err := ParseUnsubscribeToken(rotatedKeys().ring(), tok)
	if err != nil {
		t.Fatalf("a link minted before the rotation stopped verifying after it: %v", err)
	}
	if payload.OwnerUserID != testOwner || payload.RecipientID != "r-1" || payload.CampaignID != testCampaign {
		t.Fatalf("round trip across the rotation lost a field: %q %q %q", payload.OwnerUserID, payload.RecipientID, payload.CampaignID)
	}

	// Its key opens it only while a ring holds it. A node that keeps only the
	// new key, and the second rotation, which drops it, report the key as one
	// this node does not hold.
	for name, keys := range map[string]linkKeys{
		"the previous key dropped": {Current: currentSecret},
		"a second rotation":        {Current: "a-third-unsubscribe-secret-for-tests", Previous: currentSecret},
	} {
		if _, err := ParseUnsubscribeToken(keys.ring(), tok); !errors.Is(err, errUnknownUnsubscribeKey) {
			t.Errorf("%s: err = %v, want errUnknownUnsubscribeKey", name, err)
		}
	}
}

// TestTokenNamingAnUnknownKeyIsRefusedNotCrashed -- the second rotation.
// The secret that sealed this link is no longer held by anybody, which is
// the one case that cannot be recovered. On the page it is a 400 with the
// "This link is not valid" page, not a 500, and nothing is written; that
// half comes with the page. This is the parser's half: the token is refused
// as naming a key this node does not hold, not as a forgery, so that the
// page can log which key went missing.
func TestTokenNamingAnUnknownKeyIsRefusedNotCrashed(t *testing.T) {
	tok, err := MintUnsubscribeToken("a-secret-nobody-holds-any-more", UnsubscribePayload{OwnerUserID: testOwner, RecipientID: "r-1", CampaignID: testCampaign})
	if err != nil {
		t.Fatalf("mint: %v", err)
	}

	if _, err := ParseUnsubscribeToken(rotatedKeys().ring(), tok); !errors.Is(err, errUnknownUnsubscribeKey) {
		t.Fatalf("a token signed with a secret this node does not hold: err = %v, want errUnknownUnsubscribeKey", err)
	}
}

// TestMalformedKeyIdIsRefused -- a hand-edited key id is the shape a
// prober sends. It is refused for the same reason a bad tag is, and by
// the same page.
func TestMalformedKeyIdIsRefused(t *testing.T) {
	good, err := MintUnsubscribeToken(currentSecret, UnsubscribePayload{OwnerUserID: testOwner, RecipientID: "r-1", CampaignID: testCampaign})
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	parts := strings.Split(good, ".")
	for _, forgedKeyID := range []string{"", "deadbeef", "zzzz", strings.Repeat("a", 64)} {
		swapped := append([]string{}, parts...)
		swapped[1] = forgedKeyID
		if _, err := ParseUnsubscribeToken(rotatedKeys().ring(), strings.Join(swapped, ".")); err == nil {
			t.Errorf("key id %q verified", forgedKeyID)
		}
	}
}

// TestOnlyTheCurrentSecretSigns -- the previous secret is a VERIFY-only
// key. A mint that reached for it would extend the life of a secret the
// operator is retiring, which is the opposite of a rotation.
func TestOnlyTheCurrentSecretSigns(t *testing.T) {
	keys := rotatedKeys()
	tok, err := MintUnsubscribeToken(keys.Current, UnsubscribePayload{OwnerUserID: testOwner, RecipientID: "r-1", CampaignID: testCampaign})
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) < 2 {
		t.Fatalf("token %q has no key id segment", tok)
	}
	if parts[1] != UnsubscribeKeyID(currentSecret) {
		t.Errorf("token names key id %q, want the CURRENT secret's %q", parts[1], UnsubscribeKeyID(currentSecret))
	}
	if parts[1] == UnsubscribeKeyID(retiredSecret) {
		t.Error("the token was signed with the retired secret")
	}
	// A node that has finished the rotation (previous dropped) still
	// verifies what it just minted.
	if _, err := ParseUnsubscribeToken([]string{currentSecret}, tok); err != nil {
		t.Errorf("a freshly minted token did not verify under the current secret alone: %v", err)
	}
}

// TestKeyIdIsDerivedFromTheSecretNotItsPosition -- why the id is a
// digest rather than "current" / "previous": a token minted today is
// verified by a node on which that same secret has since become the
// PREVIOUS one. A positional label would be wrong the moment it rotated,
// which is precisely when it is needed.
func TestKeyIdIsDerivedFromTheSecretNotItsPosition(t *testing.T) {
	if UnsubscribeKeyID(currentSecret) == UnsubscribeKeyID(retiredSecret) {
		t.Fatal("two different secrets share a key id")
	}
	if UnsubscribeKeyID(currentSecret) != UnsubscribeKeyID(currentSecret) {
		t.Fatal("the key id is not stable for one secret")
	}
	if strings.Contains(UnsubscribeKeyID(currentSecret), currentSecret) {
		t.Fatal("the key id echoes the secret")
	}
}

// TestUnsubscribeKeysAreCurrentFirstAndDeduplicated -- the ring the
// verifier walks. Current first so the common case matches on the first
// try; deduplicated so "previous == current" (a rotation that did not
// happen) is one key rather than two.
func TestUnsubscribeKeysAreCurrentFirstAndDeduplicated(t *testing.T) {
	cases := []struct {
		name string
		keys linkKeys
		want []string
	}{
		{"rotated", rotatedKeys(), []string{currentSecret, retiredSecret}},
		{"never rotated", linkKeys{Current: currentSecret}, []string{currentSecret}},
		{"previous equals current", linkKeys{Current: currentSecret, Previous: currentSecret}, []string{currentSecret}},
		{"previous only", linkKeys{Previous: retiredSecret}, []string{retiredSecret}},
		{"neither", linkKeys{}, nil},
		{"whitespace is not a key", linkKeys{Current: "   "}, nil},
	}
	for _, tc := range cases {
		got := tc.keys.ring()
		if len(got) != len(tc.want) {
			t.Errorf("%s: keys = %d, want %d", tc.name, len(got), len(tc.want))
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s: key %d mismatch", tc.name, i)
			}
		}
	}
}

// TestNoKeysConfiguredRefusesEveryToken -- with nothing to verify
// against, every link renders "not valid". That is already true of the
// mint side (no link is minted without a key), and it must not become a
// panic on the endpoint that a mail client reaches unauthenticated.
func TestNoKeysConfiguredRefusesEveryToken(t *testing.T) {
	tok, err := MintUnsubscribeToken(currentSecret, UnsubscribePayload{OwnerUserID: testOwner, RecipientID: "r-1", CampaignID: testCampaign})
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if _, err := ParseUnsubscribeToken(nil, tok); err == nil {
		t.Error("a token verified against an empty key ring")
	}
}

// rotatedTo makes w read the link keys a rotation leaves: current as the key
// links are signed with, previous as the key it replaced.
func rotatedTo(w *Worker, current, previous string) {
	w.secret = func(_ context.Context, name string) (string, error) {
		switch name {
		case linkKeySecret:
			return current, nil
		case previousLinkKeySecret:
			return previous, nil
		}
		return "", memql.ErrVariableNotFound
	}
}

// TestPreviousSecretUnsubscribesEndToEnd -- the link signed before the
// rotation, through the page rather than the parser, because that is where a
// person meets it: the opt-out happens, and the way back the page offers is
// signed with the current key alone.
func TestPreviousSecretUnsubscribesEndToEnd(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	rotatedTo(w, linkSecretB, linkSecretA)
	rr := oneClick(t, w, unsubscribeToken(t, "r1", "self", linkSecretA), selfSite)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rr.Code, rr.Body)
	}
	var names []string
	for _, s := range e.writes() {
		names = append(names, s.name)
	}
	if want := []string{"recordOrganizationSuppression", "recordConsentWithdraw", "setRecipientSubscription"}; !slices.Equal(names, want) {
		t.Errorf("a link from before the rotation wrote %v, want %v", names, want)
	}
	back := tokenFromLinkURL(t, wayBackIn(rr.Body.String()), "https://shop.example.test"+PreferencesPath)
	if _, err := ParseLinkToken([]string{linkSecretB}, LinkPreferences, back, signupNow); err != nil {
		t.Errorf("the way back does not open under the current key alone: %v", err)
	}
	if _, err := ParseLinkToken([]string{linkSecretA}, LinkPreferences, back, signupNow); !errors.Is(err, errUnknownLinkKey) {
		t.Errorf("the way back under the previous key: err = %v, want errUnknownLinkKey", err)
	}
}

// TestAnUnknownKeyIsTheInvalidPageAndOneWarning -- the page's half of
// TestTokenNamingAnUnknownKeyIsRefusedNotCrashed. A link sealed by a key the
// node does not hold is the invalid page, not a 500, and writes nothing; the
// node warns once, naming the key's id and nothing of the link.
func TestAnUnknownKeyIsTheInvalidPageAndOneWarning(t *testing.T) {
	w, e, _, logs := pageWorker(t)
	rotatedTo(w, linkSecretB, linkSecretA)
	rr := oneClick(t, w, unsubscribeToken(t, "r1", "self", linkSecretC), selfSite)
	if rr.Code != http.StatusBadRequest || rr.Body.String() != pageDocument("Unsubscribe", unsubscribeInvalidCopy) {
		t.Fatalf("status = %d\n%s\nwant 400 and the invalid page", rr.Code, rr.Body)
	}
	if ran := e.statements(""); len(ran) != 0 {
		t.Errorf("a token under an unknown key ran %d statements", len(ran))
	}
	records := logRecords(t, logs)
	if len(records) != 1 {
		t.Fatalf("logged %d records, want one warning: %s", len(records), logs)
	}
	record := records[0]
	if record["level"] != "WARN" ||
		record["msg"] != "campaigns: refused an email link signed by a key this node does not hold; os-deploy email-link-key --rotate keeps the previous key" ||
		record["page"] != "unsubscribe" || record["keyId"] != UnsubscribeKeyID(linkSecretC) {
		t.Errorf("the warning is %v, want the unknown key's, for the unsubscribe page, naming %s", record, UnsubscribeKeyID(linkSecretC))
	}
	if keys := slices.Sorted(maps.Keys(record)); !slices.Equal(keys, []string{"keyId", "level", "msg", "page", "time"}) {
		t.Errorf("the warning carries %v, want the page and the key's id alone", keys)
	}
}

// TestTheWarningNamesOnlyAKeyIDShapedLikeOne -- the key id goes into a log
// line, so it is read only out of a u4 token's shape, and never echoes what a
// sender chose; the readable formats before u4 name none.
func TestTheWarningNamesOnlyAKeyIDShapedLikeOne(t *testing.T) {
	token := unsubscribeToken(t, "r1", "self", linkSecretC)
	if id := unsubscribeKeyIDOf(token); id != UnsubscribeKeyID(linkSecretC) {
		t.Errorf("unsubscribeKeyIDOf = %q, want the id in the token, %q", id, UnsubscribeKeyID(linkSecretC))
	}
	if id := unsubscribeKeyIDOf(" " + token + " "); id != UnsubscribeKeyID(linkSecretC) {
		t.Errorf("unsubscribeKeyIDOf of the token in spaces = %q, want %q", id, UnsubscribeKeyID(linkSecretC))
	}
	keyID := UnsubscribeKeyID(linkSecretA)
	for name, junk := range map[string]string{
		"not a token":                  "not-a-token",
		"empty":                        "",
		"a key id that is not hex":     "u4.zzzzzzzz.a",
		"a key id in capitals":         "u4." + strings.ToUpper(keyID) + ".a",
		"a key id of the wrong length": "u4.deadbeef00.a",
		"too few segments":             "u4." + keyID,
		"too many segments":            token + ".x",
		"another version":              "u5." + strings.Join(splitLinkToken(t, token)[1:], "."),
		"a page link":                  linkToken(t, LinkPreferences, LinkPayload{RecipientID: "r1", AccountID: "self"}, linkSecretC),
		"a u2 token":                   signedByHand("u2", linkSecretC, testOwner, "r-1", testCampaign),
		"the source's u3 token":        sourceU3,
		"oversized":                    "u4." + keyID + "." + strings.Repeat("a", 5000),
	} {
		if id := unsubscribeKeyIDOf(junk); id != "" {
			t.Errorf("unsubscribeKeyIDOf(%s) = %q, want empty", name, id)
		}
	}
}

package campaigns

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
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

// The page. A GET or HEAD only shows: mail clients, link scanners and
// security appliances fetch the links a message carries, and a GET that wrote
// would opt people out of mail they wanted, which is why RFC 8058 names a
// POST. The POST, the page's button or the mail client's one-click, records
// the account's opt-out of the mailbox the token seals, then brings the
// person along. The identity it acts as comes out of the sealed token, never
// out of the request.

// TestGetRendersAndDoesNotUnsubscribe -- the GET shows one button, which
// POSTs the token back, and changes nothing: no write, and no key taken.
func TestGetRendersAndDoesNotUnsubscribe(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	rr := askPage(t, w, http.MethodGet, UnsubscribePath, token, nil, selfSite, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rr.Code, rr.Body)
	}
	want := pageDocument("Unsubscribe from Shop", `<h1>Unsubscribe</h1><p>Confirm that you no longer want to receive emails from Shop.</p>`+
		`<form method="POST"><input type="hidden" name="token" value="`+html.EscapeString(token)+`">`+
		`<button type="submit">Unsubscribe me</button></form>`)
	if body := rr.Body.String(); body != want {
		t.Errorf("the page is\n%s\nwant\n%s", body, want)
	}
	if writes := e.writes(); len(writes) != 0 {
		t.Fatalf("a GET made %d writes. Mail clients and security appliances fetch links ahead of a person, "+
			"so a GET that writes unsubscribes people who never clicked", len(writes))
	}
	if events := g.events(); len(events) != 0 {
		t.Errorf("a GET took keys: %v", events)
	}
}

// TestPostAcceptsTheTokenInTheFormBody -- the page's own button posts the
// token as a form field. When the address carries one too, the address's
// wins: it is the one the mail client was given, and a body that came with it
// is never read.
func TestPostAcceptsTheTokenInTheFormBody(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	rr := askPage(t, w, http.MethodPost, UnsubscribePath, "", url.Values{"token": {token}}, selfSite, nil)
	if rr.Code != http.StatusOK || len(e.statements("mutation recordOrganizationSuppression")) != 1 {
		t.Fatalf("the confirmation page's own button, which posts a form body, did not unsubscribe: %d %s", rr.Code, rr.Body)
	}

	w, e, _, _ = pageWorker(t)
	rr = askPage(t, w, http.MethodPost, UnsubscribePath, token, url.Values{"token": {"u4.00000000.not-a-token"}}, selfSite, nil)
	if rr.Code != http.StatusOK || len(e.statements("mutation recordOrganizationSuppression")) != 1 {
		t.Errorf("a good token in the address with another in the body: %d, want 200 and the opt-out", rr.Code)
	}
	w, e, _, _ = pageWorker(t)
	rr = askPage(t, w, http.MethodPost, UnsubscribePath, "u4.00000000.not-a-token", url.Values{"token": {token}}, selfSite, nil)
	if rr.Code != http.StatusBadRequest || len(e.writes()) != 0 {
		t.Errorf("a bad token in the address with a good one in the body: %d and %d writes, want 400 and none", rr.Code, len(e.writes()))
	}
}

// tamperedTokens are altered versions of good, r1's token under linkSecretA:
// another owner's sealed payload under good's tag, good missing its last
// character, no token at all, and a string of another shape.
func tamperedTokens(t *testing.T, good string) map[string]string {
	t.Helper()
	other := mustMintUnsubscribe(t, linkSecretA, UnsubscribePayload{
		OwnerUserID: "v1:identity:user:someone-else", RecipientID: "r1", AccountID: "self", EmailDigest: pageDigest("r1"),
	})
	goodSealed := decodeLinkSegment(t, splitLinkToken(t, good)[2])
	otherParts := splitLinkToken(t, other)
	otherSealed := decodeLinkSegment(t, otherParts[2])
	return map[string]string{
		"another owner under its tag": rejoinLinkToken(otherParts, slices.Concat(otherSealed[:len(otherSealed)-16], goodSealed[len(goodSealed)-16:])),
		"truncated tag":               good[:len(good)-1],
		"empty":                       "",
		"garbage":                     "u1.aaa.bbb.ccc.ddd",
	}
}

// TestTamperedTokenIsRefusedAndWritesNothing -- an altered token is the
// invalid page, 400, and nothing is read or written for it.
func TestTamperedTokenIsRefusedAndWritesNothing(t *testing.T) {
	good := unsubscribeToken(t, "r1", "self", linkSecretA)
	for name, token := range tamperedTokens(t, good) {
		w, e, g, _ := pageWorker(t)
		rr := oneClick(t, w, token, selfSite)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, rr.Code)
		}
		if body, want := rr.Body.String(), pageDocument("Unsubscribe", unsubscribeInvalidCopy); body != want {
			t.Errorf("%s: the page is\n%s\nwant\n%s", name, body, want)
		}
		if ran := e.statements(""); len(ran) != 0 {
			t.Errorf("%s: an unverified token ran %d statements, the first %q", name, len(ran), ran[0].statement)
		}
		if events := g.events(); len(events) != 0 {
			t.Errorf("%s: an unverified token took keys: %v", name, events)
		}
	}
}

// TestUnsubscribePageIsFramingSafe -- a page reached from an email is the
// classic setup for clickjacking an action that cannot be taken back. It
// shows fixed text and one escaped token, and says so to the browser, in
// place of whatever the site said.
func TestUnsubscribePageIsFramingSafe(t *testing.T) {
	w, _, _, _ := pageWorker(t)
	r := httptest.NewRequest(http.MethodGet, "https://shop.example.test"+UnsubscribePath+"?token="+url.QueryEscape(unsubscribeToken(t, "r1", "self", linkSecretA)), nil)
	rr := httptest.NewRecorder()
	// The site's own headers, as the sites node sets them first.
	rr.Header().Set("Cache-Control", "no-cache")
	rr.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	rr.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
	w.servePage(rr, r, selfSite, &fakeLimit{rw: rr})

	csp := rr.Header().Values("Content-Security-Policy")
	if len(csp) != 1 || csp[0] != pageCSP {
		t.Errorf("Content-Security-Policy = %q, want the page's alone, %q", csp, pageCSP)
	}
	if !strings.Contains(pageCSP, "frame-ancestors 'none'") || !strings.Contains(pageCSP, "default-src 'none'") {
		t.Errorf("the policy %q does not forbid framing and deny by default", pageCSP)
	}
	for name, want := range map[string]string{
		"Cache-Control":          "no-store",
		"Referrer-Policy":        "no-referrer",
		"X-Content-Type-Options": "nosniff",
		"Content-Type":           "text/html; charset=utf-8",
	} {
		if got := rr.Header().Values(name); len(got) != 1 || got[0] != want {
			t.Errorf("%s = %q, want %q alone", name, got, want)
		}
	}
}

// TestUnsupportedMethodIsRefused -- only GET, HEAD and POST reach a page.
func TestUnsupportedMethodIsRefused(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	limit := &fakeLimit{}
	rr := askPageWith(t, w, limit, http.MethodDelete, UnsubscribePath, unsubscribeToken(t, "r1", "self", linkSecretA), nil, selfSite)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", rr.Code)
	}
	if got := rr.Header().Get("Allow"); got != "GET, HEAD, POST" {
		t.Errorf("Allow = %q, want GET, HEAD, POST", got)
	}
	if got := rr.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if len(e.statements("")) != 0 || len(g.events()) != 0 || limit.spent() {
		t.Errorf("a DELETE ran %d statements, took keys %v and spent %+v", len(e.statements("")), g.events(), limit)
	}
}

// TestPostUnsubscribesAndSuppressesTheAccount -- the one-click records the
// account's opt-out of the mailbox, as the instance; then the consent
// withdraw and the person's unsubscribed state, as the token's owner in the
// token's account; each while both keys are held. The page then offers the
// way back, a preferences link on the host the request came to, signed with
// the current key.
func TestPostUnsubscribesAndSuppressesTheAccount(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	digest := pageDigest("r1")
	rr := oneClick(t, w, unsubscribeToken(t, "r1", "self", linkSecretA), selfSite)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rr.Code, rr.Body)
	}
	back := wayBackIn(rr.Body.String())
	want := pageDocument("Unsubscribe from Shop", unsubscribeDoneCopy+
		`<p>Changed your mind? <a href="`+html.EscapeString(back)+`">Manage your email preferences.</a></p>`)
	if body := rr.Body.String(); back == "" || body != want {
		t.Errorf("the page is\n%s\nwant\n%s", body, want)
	}

	writes := e.writes()
	var names []string
	for _, s := range writes {
		names = append(names, s.name)
	}
	if want := []string{"recordOrganizationSuppression", "recordConsentWithdraw", "setRecipientSubscription"}; !slices.Equal(names, want) {
		t.Fatalf("writes = %v, want %v", names, want)
	}
	keys := slices.Sorted(slices.Values([]string{recipientLock("r1"), mailboxLock("self", "person@example.test")}))
	for _, s := range writes {
		if !slices.Equal(s.held, keys) {
			t.Errorf("%s ran while %v were held, want %v", s.name, s.held, keys)
		}
	}

	suppression := writes[0]
	if id := organizationSuppressionID("self", digest); str(suppression.args, "suppressionId") != id || str(suppression.args, "emailDigest") != digest ||
		str(suppression.args, "reason") != "unsubscribed" || str(suppression.args, "domain") != "example.test" || bare(str(suppression.args, "accountId")) != "self" {
		t.Errorf("the suppression is %v, want self's opt-out of the mailbox, unsubscribed, at example.test", suppression.args)
	}
	if !suppression.synthetic || suppression.user != "system:campaigns:suppression" {
		t.Errorf("the suppression was written as %q (instance %v), want the instance, system:campaigns:suppression", suppression.user, suppression.synthetic)
	}
	withdraw := writes[1]
	if str(withdraw.args, "eventId") != withdrawID("r1", pageJoined) || str(withdraw.args, "source") != "one_click" ||
		str(withdraw.args, "recipientId") != "r1" || str(withdraw.args, "emailDigest") != digest ||
		bare(str(withdraw.args, "accountId")) != "self" || str(withdraw.args, "occurredAt") != signupNow.Format(time.RFC3339) {
		t.Errorf("the withdraw is %v, want r1's, one_click, in self, at the worker's clock", withdraw.args)
	}
	subscription := writes[2]
	if str(subscription.args, "recipientId") != "r1" || str(subscription.args, "subscriptionStatus") != "unsubscribed" ||
		str(subscription.args, "unsubscribedAt") != signupNow.Format(time.RFC3339) {
		t.Errorf("the subscription write is %v, want r1 unsubscribed at the worker's clock", subscription.args)
	}
	for _, s := range writes[1:] {
		if s.user != stepOwner || s.synthetic || s.account != "self" {
			t.Errorf("%s ran as %q (instance %v) in %q, want the token's owner, %q, in self", s.name, s.user, s.synthetic, s.account, stepOwner)
		}
	}
	if status := str(e.row("recipient", "r1"), "subscriptionStatus"); status != "unsubscribed" {
		t.Errorf("r1 is %q, want unsubscribed", status)
	}

	token := tokenFromLinkURL(t, back, "https://shop.example.test"+PreferencesPath)
	p, err := ParseLinkToken([]string{linkSecretA}, LinkPreferences, token, signupNow)
	if err != nil {
		t.Fatalf("the way back does not open the preferences page: %v", err)
	}
	if want := (LinkPayload{OwnerUserID: stepOwner, RecipientID: "r1", AccountID: "self", EmailDigest: digest}); p != want {
		t.Errorf("the way back carries %+v, want %+v", p, want)
	}
}

// TestUnsubscribeWithNoResolvableRecipientStillSuppressesTheMailbox -- the
// person may be gone. The token seals the account and the mailbox, so the
// opt-out still lands, with no domain, since there is no address to take it
// from; there is no one to withdraw for or to change.
func TestUnsubscribeWithNoResolvableRecipientStillSuppressesTheMailbox(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	e.removeRow("recipient", "r1")
	rr := oneClick(t, w, unsubscribeToken(t, "r1", "self", linkSecretA), selfSite)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), unsubscribeDoneCopy) {
		t.Fatalf("status = %d, want 200 and the done page: %s", rr.Code, rr.Body)
	}
	writes := e.writes()
	if len(writes) != 1 || writes[0].name != "recordOrganizationSuppression" {
		t.Fatalf("writes = %v, want the suppression alone", writes)
	}
	if args := writes[0].args; str(args, "suppressionId") != organizationSuppressionID("self", pageDigest("r1")) || str(args, "domain") != "" {
		t.Errorf("the suppression is %v, want self's opt-out of the token's mailbox with no domain", args)
	}
}

// TestARepeatedOneClickWritesOnce -- mail clients send the one-click again,
// and people press the button twice. Every POST answers the same page, and
// what was written stays written once: no suppression while an unlifted one
// stands, whatever its reason, no withdraw whose id is stored, no recipient
// write for a person already unsubscribed. The second POST reads the
// withdraw the first wrote as the owner the token carries, spelled as the
// rows spell it.
func TestARepeatedOneClickWritesOnce(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	var first LinkPayload
	for i := range 3 {
		rr := oneClick(t, w, token, selfSite)
		back := wayBackIn(rr.Body.String())
		want := pageDocument("Unsubscribe from Shop", unsubscribeDoneCopy+
			`<p>Changed your mind? <a href="`+html.EscapeString(back)+`">Manage your email preferences.</a></p>`)
		if rr.Code != http.StatusOK || rr.Body.String() != want {
			t.Fatalf("POST %d: %d\n%s\nwant the done page", i+1, rr.Code, rr.Body)
		}
		// Each way back is minted afresh, so only what it carries repeats.
		p, err := ParseLinkToken([]string{linkSecretA}, LinkPreferences, tokenFromLinkURL(t, back, "https://shop.example.test"+PreferencesPath), signupNow)
		if err != nil {
			t.Fatalf("POST %d: the way back: %v", i+1, err)
		}
		if i == 0 {
			first = p
		} else if p != first {
			t.Errorf("POST %d: the way back carries %+v, want the first's %+v", i+1, p, first)
		}
		if n := len(e.writes()); n != 3 {
			t.Errorf("after POST %d, %d writes, want the first's 3", i+1, n)
		}
	}
	reads := e.statements("query newsletterConsentById")
	if len(reads) != 3 {
		t.Fatalf("the withdraw was looked for %d times, want once a POST", len(reads))
	}
	for _, s := range reads {
		if s.user != stepOwner || !s.fresh {
			t.Errorf("the withdraw was looked for as %q (fresh %v), want the token's owner as it carries it, %q, fresh", s.user, s.fresh, stepOwner)
		}
	}
	if owner := str(e.row("consentEvent", withdrawID("r1", pageJoined)), "ownerUserId"); owner != stepOwner {
		t.Errorf("the withdraw's writer is %q, want %q", owner, stepOwner)
	}

	// An opt-out that blocks every message is never replaced by an
	// unsubscribe, and the person still leaves the list.
	w, e, _, _ = pageWorker(t)
	e.setOrganizationOptOut("self", "person@example.test", "hard_bounce")
	for i := range 2 {
		if rr := oneClick(t, w, token, selfSite); rr.Code != http.StatusOK {
			t.Fatalf("POST %d behind a bounce: %d %s", i+1, rr.Code, rr.Body)
		}
	}
	var names []string
	for _, s := range e.writes() {
		names = append(names, s.name)
	}
	if want := []string{"recordConsentWithdraw", "setRecipientSubscription"}; !slices.Equal(names, want) {
		t.Errorf("behind a stored bounce, writes = %v, want %v", names, want)
	}
	if reason := str(e.row("suppression", organizationSuppressionID("self", pageDigest("r1"))), "reason"); reason != "hard_bounce" {
		t.Errorf("the stored opt-out's reason is %q, want hard_bounce kept", reason)
	}
}

// TestHeadAnswersAsGetWithNoBody -- a HEAD is a GET without its body: the
// same status and headers, and like a GET it writes nothing and takes no key.
func TestHeadAnswersAsGetWithNoBody(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	get := askPage(t, w, http.MethodGet, UnsubscribePath, token, nil, selfSite, nil)
	head := askPage(t, w, http.MethodHead, UnsubscribePath, token, nil, selfSite, nil)
	if head.Code != get.Code || get.Code != http.StatusOK {
		t.Errorf("HEAD %d, GET %d, want 200 both", head.Code, get.Code)
	}
	for name := range get.Header() {
		if !slices.Equal(head.Header().Values(name), get.Header().Values(name)) {
			t.Errorf("%s: HEAD %q, GET %q", name, head.Header().Values(name), get.Header().Values(name))
		}
	}
	if len(head.Header()) != len(get.Header()) {
		t.Errorf("HEAD headers %v, GET headers %v", head.Header(), get.Header())
	}
	if head.Body.Len() != 0 || get.Body.Len() == 0 {
		t.Errorf("HEAD body %d bytes, GET body %d bytes, want none and the page", head.Body.Len(), get.Body.Len())
	}
	if len(e.writes()) != 0 || len(g.events()) != 0 {
		t.Errorf("GET and HEAD made %d writes and took keys %v", len(e.writes()), g.events())
	}
}

// answerWatch is a ResponseWriter that notes the keys a gate holds when a
// page answers.
type answerWatch struct {
	*httptest.ResponseRecorder
	gate     *fakeGate
	answered bool
	held     []string
}

func (a *answerWatch) WriteHeader(status int) {
	if !a.answered {
		a.answered, a.held = true, a.gate.held()
	}
	a.ResponseRecorder.WriteHeader(status)
}

// TestAnUnsubscribeDecidesUnderTheMailboxKeys -- a POST decides under the
// person's key and the mailbox's in the account, taken in one hold, C5's
// order, and given back before the page answers. Another membership of the
// same mailbox shares its opt-out, so a decision waits for the mailbox's key
// too; one that cannot have it in time asks to be tried again, having written
// nothing. A gate session lost under a decision writes nothing more.
func TestAnUnsubscribeDecidesUnderTheMailboxKeys(t *testing.T) {
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	recipientKey, mailboxKey := recipientLock("r1"), mailboxLock("self", "person@example.test")
	if mailboxKey != "campaign-email-mailbox:"+organizationSuppressionID("self", pageDigest("r1")) {
		t.Fatalf("precondition: C5's mailbox key is %q", mailboxKey)
	}

	w, e, g, _ := pageWorker(t)
	r := httptest.NewRequest(http.MethodPost, "https://shop.example.test"+UnsubscribePath+"?token="+url.QueryEscape(token), strings.NewReader(oneClickForm().Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	watch := &answerWatch{ResponseRecorder: httptest.NewRecorder(), gate: g}
	w.servePage(watch, r, selfSite, &fakeLimit{rw: watch})
	if watch.Code != http.StatusOK || len(e.writes()) != 3 {
		t.Fatalf("status = %d with %d writes, want 200 and 3", watch.Code, len(e.writes()))
	}
	both := recipientKey + " " + mailboxKey
	if events := g.events(); !slices.Equal(events, []string{"ask " + both, "take " + both, "release " + both}) {
		t.Errorf("the gate saw %v, want one hold of the person's and the mailbox's keys, in that order, given back", events)
	}
	if !watch.answered || len(watch.held) != 0 {
		t.Errorf("the page answered while %v were held, want none", watch.held)
	}

	// The mailbox's key, held by another membership's decision past the
	// gate's wait.
	w, e, g, _ = pageWorker(t)
	g.wait = 20 * time.Millisecond
	other, err := g.hold(context.Background(), mailboxKey)
	if err != nil {
		t.Fatal(err)
	}
	rr := oneClick(t, w, token, selfSite)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" ||
		rr.Body.String() != pageDocument("Unsubscribe", unsubscribeRetryCopy) {
		t.Errorf("with the mailbox's key busy: %d, Retry-After %q\n%s\nwant 503, 30 and the retry page", rr.Code, rr.Header().Get("Retry-After"), rr.Body)
	}
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("with the mailbox's key busy, %d writes, want none", len(writes))
	}
	other.Release()
	if rr := oneClick(t, w, token, selfSite); rr.Code != http.StatusOK || len(e.writes()) != 3 {
		t.Errorf("once the key is free: %d with %d writes, want 200 and 3", rr.Code, len(e.writes()))
	}

	// The session that holds the keys ends after the suppression's write.
	w, e, g, _ = pageWorker(t)
	e.after("mutation recordOrganizationSuppression", func(context.Context, string) { g.end(recipientKey) })
	rr = oneClick(t, w, token, selfSite)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" {
		t.Errorf("with the gate lost: %d, Retry-After %q, want 503 and 30", rr.Code, rr.Header().Get("Retry-After"))
	}
	if writes := e.writes(); len(writes) != 1 || writes[0].name != "recordOrganizationSuppression" {
		t.Errorf("with the gate lost after the suppression, writes = %v, want the suppression alone", writes)
	}
	if status := str(e.row("recipient", "r1"), "subscriptionStatus"); status != "subscribed" {
		t.Errorf("r1 is %q, want subscribed: nothing is written once the gate is lost", status)
	}
}

// TestUnsubscribeFailurePagesSkipTheNameRead -- a page that failed reads
// nothing more for its looks: the account's name is read only for a page
// that has something to say.
func TestUnsubscribeFailurePagesSkipTheNameRead(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	e.failOnce("mutation recordOrganizationSuppression", errors.New("storage unavailable"))
	rr := oneClick(t, w, unsubscribeToken(t, "r1", "self", linkSecretA), selfSite)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" {
		t.Fatalf("a failed suppression: %d, Retry-After %q, want 503 and 30", rr.Code, rr.Header().Get("Retry-After"))
	}
	if names := e.statements("query clientAccountById"); len(names) != 0 {
		t.Errorf("the retry page read the account's name %d times", len(names))
	}

	w, e, _, _ = pageWorker(t)
	rr = oneClick(t, w, tamperedTokens(t, unsubscribeToken(t, "r1", "self", linkSecretA))["another owner under its tag"], selfSite)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("a tampered token: %d, want 400", rr.Code)
	}
	if names := e.statements("query clientAccountById"); len(names) != 0 {
		t.Errorf("the invalid page read the account's name %d times", len(names))
	}
}

// TestAStepsUnsubscribeLinkActsAsItsOwner -- the link a journey's step sends
// carries the owner as the step borrowed it, spelled as the rows spell it, and
// the page borrows that owner exactly as the link carries it: it reads the
// person and writes their consent and state as that owner, never re-spelled.
func TestAStepsUnsubscribeLinkActsAsItsOwner(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	m := newFakeMailer()
	w.mail = m
	if _, err := journeySendStep(t, w, stepArgs(stepRequest), singleSend{}); err != nil {
		t.Fatalf("the step: %v", err)
	}
	sent := m.callsTo("Send")
	if len(sent) != 1 {
		t.Fatalf("the step sent %d messages, want 1", len(sent))
	}
	token := linkInText(t, sent[0].message.TextBody, "https://shop.example.test"+UnsubscribePath)
	if p, err := ParseUnsubscribeToken([]string{linkSecretA}, token); err != nil || p.OwnerUserID != stepOwner {
		t.Fatalf("precondition: the step's link carries %+v (%v), want the owner %q", p, err, stepOwner)
	}
	sentStatements := len(e.statements(""))

	if rr := oneClick(t, w, token, selfSite); rr.Code != http.StatusOK {
		t.Fatalf("the step's link: %d %s", rr.Code, rr.Body)
	}
	for _, s := range e.statements("")[sentStatements:] {
		if s.synthetic {
			continue
		}
		if s.user != stepOwner || s.account != "self" {
			t.Errorf("%s ran as %q in %q, want the step's owner as its link carries it, %q, in self", s.name, s.user, s.account, stepOwner)
		}
	}
	if status := str(e.row("recipient", "r1"), "subscriptionStatus"); status != "unsubscribed" {
		t.Errorf("r1 is %q, want unsubscribed", status)
	}
}

// TestARequestAlreadyOverTakesNoKeys -- nobody waits for the answer to a
// request that is over, so it takes no key, as a sign-up already over takes
// none (holdSignupLocks): it writes nothing and logs no failure, and its link
// still works when the person comes back.
func TestARequestAlreadyOverTakesNoKeys(t *testing.T) {
	w, e, g, logs := pageWorker(t)
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	r := httptest.NewRequest(http.MethodPost, "https://"+selfSite.Host+UnsubscribePath+"?token="+url.QueryEscape(token), strings.NewReader(oneClickForm().Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	over, cancel := context.WithCancel(r.Context())
	cancel()
	rr := httptest.NewRecorder()
	w.servePage(rr, r.WithContext(over), selfSite, &fakeLimit{rw: rr})

	if events := g.events(); len(events) != 0 {
		t.Errorf("a request already over went to the gate: %v", events)
	}
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("a request already over wrote %d statements", len(writes))
	}
	if records := recordsAt(t, logs, "ERROR"); len(records) != 0 {
		t.Errorf("a request already over logged %v", records)
	}
	if strings.Contains(rr.Body.String(), "<h1>Unsubscribed") {
		t.Error("a request already over was told it was unsubscribed")
	}
	if rr := oneClick(t, w, token, selfSite); rr.Code != http.StatusOK || len(e.writes()) != 3 {
		t.Errorf("the link used again: %d with %d writes, want 200 and 3", rr.Code, len(e.writes()))
	}
}

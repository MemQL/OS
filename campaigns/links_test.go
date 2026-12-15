package campaigns

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
)

// links_test.go -- the URL builders, and the links of one message.
//
// The properties that matter are that every link opens on the host its
// organization chose, under /_memql/email/, that the token in a URL is the one
// for THAT page (a link for one page does not open another), and that the
// unsubscribe URL keeps its shape: the host, its path, ?token= and a u4 token
// escaped for a query.

// linkTestHost is the host the builders are given: the production hostname of
// self's site s1 in the link host fixture (fakes_test.go).
const linkTestHost = "shop.example.test"

// tokenFromLinkURL checks the URL is exactly <prefix>?token=<escaped token> and
// returns the token a mail client would hand back to the server: the decoded
// query value.
func tokenFromLinkURL(t *testing.T, raw, prefix string) string {
	t.Helper()
	if !strings.HasPrefix(raw, prefix+"?token=") {
		t.Fatalf("link %q does not start %q", raw, prefix+"?token=")
	}
	if strings.Count(raw, "?") != 1 || strings.Contains(raw, "#") {
		t.Fatalf("link %q has more than one query or a fragment", raw)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("link %q does not parse: %v", raw, err)
	}
	if len(parsed.Query()) != 1 {
		t.Fatalf("link %q carries more than the token: %v", raw, parsed.Query())
	}
	token := parsed.Query().Get("token")
	if token == "" {
		t.Fatalf("link %q has an empty token", raw)
	}
	return token
}

// TestLinkURLsUseTheLinkHost -- every page's link opens on the host it is
// given, at https://<host>/_memql/email/<page>, with no doubled slash, and its
// token opens its own page with the ring of the key that built it.
func TestLinkURLsUseTheLinkHost(t *testing.T) {
	p := fullLinkPayload()
	keys := linkKeys{Current: linkSecretA}.ring()

	cases := []struct {
		name  string
		build func(string, string, LinkPayload) (string, error)
		path  string
		kind  LinkKind
	}{
		{"confirm", ConfirmURL, "/_memql/email/confirm", LinkConfirm},
		{"preferences", PreferencesURL, "/_memql/email/preferences", LinkPreferences},
		{"view", ViewURL, "/_memql/email/view", LinkView},
	}
	for _, tc := range cases {
		got, err := tc.build(linkTestHost, linkSecretA, p)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		token := tokenFromLinkURL(t, got, "https://shop.example.test"+tc.path)
		if strings.Contains(strings.TrimPrefix(got, "https://"), "//") {
			t.Errorf("%s: %q has a doubled slash", tc.name, got)
		}
		// What the server will do with the link: read the token back with the
		// ring and the page's own kind.
		back, err := ParseLinkToken(keys, tc.kind, token, linkTestNow)
		if err != nil {
			t.Errorf("%s: the token in %q does not verify for its own page: %v", tc.name, got, err)
		}
		if back != p {
			t.Errorf("%s: the link carries %+v, want %+v", tc.name, back, p)
		}
	}

	// The path constants are the routes the pages are served from.
	if UnsubscribePath != "/_memql/email/unsubscribe" || ConfirmPath != "/_memql/email/confirm" ||
		PreferencesPath != "/_memql/email/preferences" || ViewPath != "/_memql/email/view" {
		t.Errorf("paths are %q %q %q %q", UnsubscribePath, ConfirmPath, PreferencesPath, ViewPath)
	}
}

// TestLinkURLEscapesWhateverTokenItIsGiven -- real tokens are URL-safe by
// construction, so escaping is a no-op for them and no end-to-end test can see
// it. The helper takes any token, and what it is given must never be able to
// add a parameter or end the query.
func TestLinkURLEscapesWhateverTokenItIsGiven(t *testing.T) {
	got := linkURL("shop.example.test", "/_memql/email/view", "a b&c=d/e?f#g")
	const want = "https://shop.example.test/_memql/email/view?token=a+b%26c%3Dd%2Fe%3Ff%23g"
	if got != want {
		t.Errorf("linkURL:\n got %s\nwant %s", got, want)
	}
}

// TestEachLinkURLCarriesATokenForItsOwnPage -- the token in a confirm URL opens
// the confirm page and no other, and likewise for the others.
func TestEachLinkURLCarriesATokenForItsOwnPage(t *testing.T) {
	keys := linkKeys{Current: linkSecretA}.ring()
	built := map[LinkKind]string{}
	for kind, build := range map[LinkKind]func(string, string, LinkPayload) (string, error){
		LinkConfirm: ConfirmURL, LinkPreferences: PreferencesURL, LinkView: ViewURL,
	} {
		raw, err := build(linkTestHost, linkSecretA, fullLinkPayload())
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		built[kind] = raw
	}
	for minted, raw := range built {
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", minted, err)
		}
		for _, presented := range linkKinds {
			_, err := ParseLinkToken(keys, presented, parsed.Query().Get("token"), linkTestNow)
			if (err == nil) != (presented == minted) {
				t.Errorf("the %s URL's token at the %s page: err = %v", minted, presented, err)
			}
		}
	}
}

// TestLinkURLsAreSignedByTheCurrentSecretOnly -- a builder mints with the key
// it is given, and during a rotation a message's links are minted with the new
// key; the previous one only verifies.
func TestLinkURLsAreSignedByTheCurrentSecretOnly(t *testing.T) {
	raw, err := PreferencesURL(linkTestHost, linkSecretB, fullLinkPayload())
	if err != nil {
		t.Fatal(err)
	}
	token := tokenFromLinkURL(t, raw, "https://shop.example.test"+PreferencesPath)
	if id := splitLinkToken(t, token)[1]; id != LinkKeyID(linkSecretB) {
		t.Errorf("the link names key %q, want the current secret's %q", id, LinkKeyID(linkSecretB))
	}
	if _, err := ParseLinkToken([]string{linkSecretA}, LinkPreferences, token, linkTestNow); err == nil {
		t.Error("the PREVIOUS secret alone verified a link signed with the current one")
	}

	// A node mid-rotation: linkSecretB is the key, linkSecretA the one before it.
	lw, _ := linksTestWorker(t)
	lw.w.secret = func(_ context.Context, name string) (string, error) {
		return map[string]string{linkKeySecret: linkSecretB, previousLinkKeySecret: linkSecretA}[name], nil
	}
	req := linkTestRequest()
	req.Confirm = true
	links, err := lw.w.messageLinks(ownerCall(), req)
	if err != nil {
		t.Fatalf("messageLinks: %v", err)
	}
	rotated := linkKeys{Current: linkSecretB, Previous: linkSecretA}.ring()
	unsubscribe := tokenFromLinkURL(t, links.Unsubscribe, "https://shop.example.test"+UnsubscribePath)
	if id := strings.Split(unsubscribe, ".")[1]; id != UnsubscribeKeyID(linkSecretB) {
		t.Errorf("the unsubscribe link names key %q, want the current secret's %q", id, UnsubscribeKeyID(linkSecretB))
	}
	if _, err := ParseUnsubscribeToken(rotated, unsubscribe); err != nil {
		t.Errorf("the ring does not open the unsubscribe link: %v", err)
	}
	if _, err := ParseUnsubscribeToken([]string{linkSecretA}, unsubscribe); err == nil {
		t.Error("the PREVIOUS secret alone opened the unsubscribe link")
	}
	for _, page := range []struct {
		kind      LinkKind
		raw, path string
	}{
		{LinkPreferences, links.Preferences, PreferencesPath},
		{LinkView, links.View, ViewPath},
		{LinkConfirm, links.Confirm, ConfirmPath},
	} {
		token := tokenFromLinkURL(t, page.raw, "https://shop.example.test"+page.path)
		if id := splitLinkToken(t, token)[1]; id != LinkKeyID(linkSecretB) {
			t.Errorf("the %s link names key %q, want the current secret's %q", page.kind, id, LinkKeyID(linkSecretB))
		}
		if _, err := ParseLinkToken(rotated, page.kind, token, linkTestNow); err != nil {
			t.Errorf("the ring does not open the %s link: %v", page.kind, err)
		}
		if _, err := ParseLinkToken([]string{linkSecretA}, page.kind, token, linkTestNow); err == nil {
			t.Errorf("the PREVIOUS secret alone opened the %s link", page.kind)
		}
	}
}

// TestUnsubscribeURLKeepsItsFormat -- the one-click link behind the
// List-Unsubscribe header is the host, /_memql/email/unsubscribe, ?token= and
// the u4 token escaped for a query. A u4 token is sealed under a fresh nonce,
// so no two are equal: the token in the URL is opened, and what it carries is
// the whole payload that was minted, the campaign and the organization
// included.
func TestUnsubscribeURLKeepsItsFormat(t *testing.T) {
	payload := UnsubscribePayload{
		OwnerUserID: "owner-1", RecipientID: "recipient-1", CampaignID: "campaign-1",
		AccountID: "account-1", EmailDigest: linkTestDigest,
	}
	got, err := UnsubscribeURL(linkTestHost, linkSecretA, payload)
	if err != nil {
		t.Fatalf("UnsubscribeURL: %v", err)
	}
	token := tokenFromLinkURL(t, got, "https://shop.example.test"+UnsubscribePath)
	if want := "https://shop.example.test/_memql/email/unsubscribe?token=" + url.QueryEscape(token); got != want {
		t.Errorf("the link:\n got %s\nwant %s", got, want)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != "u4" || parts[1] != UnsubscribeKeyID(linkSecretA) || parts[2] == "" {
		t.Errorf("the token %q is not u4.<keyId>.<seal> under the key it was given", token)
	}

	// The token in it is an unsubscribe token the unsubscribe page accepts, and
	// it carries exactly what was minted.
	back, err := ParseUnsubscribeToken([]string{linkSecretA}, token)
	if err != nil {
		t.Fatalf("the unsubscribe page would refuse the link: %v", err)
	}
	if back != payload {
		t.Errorf("the link carries %+v, want %+v", back, payload)
	}

	// And a link token is not an unsubscribe token: the two cannot stand in for each other.
	viewLink, err := ViewURL(linkTestHost, linkSecretA, fullLinkPayload())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseUnsubscribeToken([]string{linkSecretA}, tokenFromLinkURL(t, viewLink, "https://shop.example.test"+ViewPath)); err == nil {
		t.Error("a view link's token verified at the unsubscribe page")
	}
}

// TestLinkURLBuildersRefuseWhatMintingRefuses -- an incomplete payload or a
// missing key is an error and an empty URL, never a link to nowhere.
func TestLinkURLBuildersRefuseWhatMintingRefuses(t *testing.T) {
	incomplete := func(edit func(*LinkPayload)) LinkPayload {
		p := fullLinkPayload()
		edit(&p)
		return p
	}
	cases := map[string]func() (string, error){
		"confirm with no expiry": func() (string, error) {
			return ConfirmURL(linkTestHost, linkSecretA, incomplete(func(p *LinkPayload) { p.ExpiresAt = 0 }))
		},
		"confirm with no recipient": func() (string, error) {
			return ConfirmURL(linkTestHost, linkSecretA, incomplete(func(p *LinkPayload) { p.RecipientID = "" }))
		},
		"preferences with no owner": func() (string, error) {
			return PreferencesURL(linkTestHost, linkSecretA, incomplete(func(p *LinkPayload) { p.OwnerUserID = "" }))
		},
		"preferences with no digest": func() (string, error) {
			return PreferencesURL(linkTestHost, linkSecretA, incomplete(func(p *LinkPayload) { p.EmailDigest = "" }))
		},
		"view with no template": func() (string, error) {
			return ViewURL(linkTestHost, linkSecretA, incomplete(func(p *LinkPayload) { p.TemplateID = "" }))
		},
		"view with no revision": func() (string, error) {
			return ViewURL(linkTestHost, linkSecretA, incomplete(func(p *LinkPayload) { p.TemplateRevision = "" }))
		},
		"confirm with no key":     func() (string, error) { return ConfirmURL(linkTestHost, "", fullLinkPayload()) },
		"preferences with no key": func() (string, error) { return PreferencesURL(linkTestHost, "", fullLinkPayload()) },
		"view with no key":        func() (string, error) { return ViewURL(linkTestHost, "", fullLinkPayload()) },
		"unsubscribe with no key": func() (string, error) {
			return UnsubscribeURL(linkTestHost, "", UnsubscribePayload{OwnerUserID: "o", RecipientID: "r"})
		},
		"unsubscribe with no owner": func() (string, error) {
			return UnsubscribeURL(linkTestHost, linkSecretA, UnsubscribePayload{RecipientID: "r"})
		},
		"unsubscribe with no recipient": func() (string, error) {
			return UnsubscribeURL(linkTestHost, linkSecretA, UnsubscribePayload{OwnerUserID: "o"})
		},
	}
	for name, build := range cases {
		got, err := build()
		if err == nil {
			t.Errorf("%s: built %q anyway", name, got)
		}
		if got != "" {
			t.Errorf("%s: returned a URL alongside the error: %q", name, got)
		}
	}
}

// TestLinkURLBuildersRefuseABlankHost -- a link opens on a host: with none it
// would be a relative path like /_memql/email/confirm?token=..., which no mail
// client can open. An origin, a host with a path, a host not in the register's
// canonical form and a site's sandbox host are no link host either. Each is an
// error, not a link.
func TestLinkURLBuildersRefuseABlankHost(t *testing.T) {
	unsubscribe := UnsubscribePayload{OwnerUserID: "owner-1", RecipientID: "recipient-1", EmailDigest: linkTestDigest}
	builders := map[string]func(string) (string, error){
		"confirm":     func(host string) (string, error) { return ConfirmURL(host, linkSecretA, fullLinkPayload()) },
		"preferences": func(host string) (string, error) { return PreferencesURL(host, linkSecretA, fullLinkPayload()) },
		"view":        func(host string) (string, error) { return ViewURL(host, linkSecretA, fullLinkPayload()) },
		"unsubscribe": func(host string) (string, error) { return UnsubscribeURL(host, linkSecretA, unsubscribe) },
	}

	// Control: with a host each builder builds, so the refusals below are about
	// the host and nothing else in the fixtures.
	for name, build := range builders {
		if got, err := build(linkTestHost); err != nil || got == "" {
			t.Fatalf("control: %s with a host: %q, %v", name, got, err)
		}
	}

	for _, host := range []string{"", "https://shop.example.test", "shop.example.test/", "Shop.Example.Test", "test--shop.example.test"} {
		for name, build := range builders {
			got, err := build(host)
			if err == nil {
				t.Errorf("%s on the host %q: built %q", name, host, got)
				continue
			}
			if got != "" {
				t.Errorf("%s on the host %q: returned a URL alongside the error: %q", name, host, got)
			}
			if !strings.Contains(err.Error(), "link host") {
				t.Errorf("%s on the host %q: the error does not say it is the link host: %v", name, host, err)
			}
		}
	}
}

// TestLinksUseTheAccountsHostUnderMemqlEmail -- a message's links open on the
// host its organization chose, read fresh as the instance and checked again:
// self's on shop.example.test, its site's production hostname, or on
// www.shop.example, a live custom domain of the site, and client-b's on
// news.example.test, a live custom domain of its own site. Every link, the
// confirm link included, is under /_memql/email/ at its own page's path. An
// organization with no link host, or one whose host no longer serves its site,
// is told so in a sentence for the owner (a linkRefusal), and so is a node with
// no key; a read that fails is a linkReadFailure, which is not one. The reads
// fail with self's links on the custom domain, the host that has each of them
// read.
func TestLinksUseTheAccountsHostUnderMemqlEmail(t *testing.T) {
	for _, tc := range []struct{ name, account, site, host string }{
		{"self on its site's production hostname", "self", "s1", "shop.example.test"},
		{"self on a live custom domain", "self", "s1", "www.shop.example"},
		{"client-b on a live custom domain", "client-b", "s3", "news.example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lw, _ := linksTestWorker(t)
			answerEmailLinks(t, lw.engine.fakeEngine, tc.account, tc.site, tc.host)
			req := linkTestRequest()
			req.AccountID = "v1:accounts:account:" + tc.account
			req.Confirm = true
			links, err := lw.w.messageLinks(ownerCall(), req)
			if err != nil {
				t.Fatalf("messageLinks: %v", err)
			}
			for _, link := range []struct{ got, path string }{
				{links.Unsubscribe, UnsubscribePath},
				{links.Preferences, PreferencesPath},
				{links.View, ViewPath},
				{links.Confirm, ConfirmPath},
			} {
				if !strings.HasPrefix(link.got, "https://"+tc.host+"/_memql/email/") {
					t.Errorf("the link %q does not open under /_memql/email/ on %s", link.got, tc.host)
				}
				tokenFromLinkURL(t, link.got, "https://"+tc.host+link.path)
			}
			linkHostReadsAsTheInstance(t, lw.engine.fakeEngine)
		})
	}

	refusedWith := func(t *testing.T, links MessageLinks, err error, sentence string) {
		t.Helper()
		var refusal linkRefusal
		if !errors.As(err, &refusal) || err.Error() != sentence {
			t.Errorf("messageLinks answered %v, want the linkRefusal %q", err, sentence)
		}
		if links != (MessageLinks{}) {
			t.Errorf("links came with the refusal: %+v", links)
		}
	}
	t.Run("no link host", func(t *testing.T) {
		lw, _ := linksTestWorker(t)
		delete(lw.engine.answers, rendered(t, "query emailLinksForAccount", map[string]any{"accountId": "self"}))
		links, err := lw.w.messageLinks(ownerCall(), linkTestRequest())
		refusedWith(t, links, err, chooseLinkHostSentence)
	})
	t.Run("a custom domain being removed", func(t *testing.T) {
		lw, _ := linksTestWorker(t)
		answerEmailLinks(t, lw.engine.fakeEngine, "self", "s1", "old.shop.example")
		links, err := lw.w.messageLinks(ownerCall(), linkTestRequest())
		refusedWith(t, links, err, notServingSentence("old.shop.example", "shop.example.test")+chooseAgainSentence)
	})
	t.Run("no key", func(t *testing.T) {
		lw, _ := linksTestWorker(t)
		lw.w.secret = unreadableLinkKey
		links, err := lw.w.messageLinks(ownerCall(), linkTestRequest())
		refusedWith(t, links, err, errNoLinkKey.Error())
		if reads := callsWithPrefix(lw.engine.fakeEngine, "query emailLinksForAccount"); len(reads) != 0 {
			t.Errorf("with no key, the link host was read anyway: %v", reads)
		}
	})
	for name, fail := range linkHostReadFailures() {
		t.Run("a failed read of "+name, func(t *testing.T) {
			lw, _ := linksTestWorker(t)
			answerEmailLinks(t, lw.engine.fakeEngine, "self", "s1", "www.shop.example")
			fail(lw)
			links, err := lw.w.messageLinks(ownerCall(), linkTestRequest())
			var refusal linkRefusal
			var readFailure linkReadFailure
			if err == nil || errors.As(err, &refusal) || !errors.As(err, &readFailure) || links != (MessageLinks{}) {
				t.Errorf("messageLinks answered %+v, %v; want a linkReadFailure and no links", links, err)
			}
		})
	}
}

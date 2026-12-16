package campaigns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	langparser "github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

// render_links_test.go -- the four link merge tags, the footer's sender, where
// the footer sits, and the links one message is given.
//
// WHAT THE FOOTER TESTS LOOK AT. They parse the rendered HTML the way a mail
// client does and ask what is on the screen, not what is in the string. A link
// that sits inside a comment, a raw-text element or an unterminated tag is in
// the string and nowhere else, and "the unsubscribe link is in the message" is
// only true when a client would show it. The footer is the one thing RFC 8058
// compliance cannot go out without, so the question is asked of the parse.

func messageTestLinks() MessageLinks {
	return MessageLinks{
		Unsubscribe: "https://shop.example.test/_memql/email/unsubscribe?token=u4.unsubscribe",
		Preferences: "https://shop.example.test/_memql/email/preferences?token=l1.preferences",
		View:        "https://shop.example.test/_memql/email/view?token=l1.view",
		Confirm:     "https://shop.example.test/_memql/email/confirm?token=l1.confirm",
	}
}

// renderLinks renders a fixed recipient through a template. A zero-valued
// opts.Links gets the four distinct test links, so a test can tell which tag
// resolved to which.
func renderLinks(t *testing.T, tmpl Template, opts RenderOptions) email.Message {
	t.Helper()
	if opts.Links == (MessageLinks{}) {
		opts.Links = messageTestLinks()
	}
	recipient := Recipient{ID: "r-1", Email: "someone@example.test", DisplayName: "Ada"}
	msg, err := renderMessage(tmpl, recipient, opts)
	if err != nil {
		t.Fatalf("renderMessage: %v", err)
	}
	return msg
}

// --- reading a rendered part back the way a client does ------------------

func parseRendered(t *testing.T, body string) *html.Node {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatalf("the rendered HTML does not parse: %v", err)
	}
	return doc
}

// elementsNamed returns every HTML element with the given tag name, in document
// order. Comments and text are never elements, which is the point; an element
// of SVG or MathML is not an HTML one (an SVG <a> is not a link a mail client
// follows); and nothing inside a <template> is returned: a client does not
// render its content.
func elementsNamed(doc *html.Node, name string) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == name && n.Namespace == "" {
			out = append(out, n)
		}
		if n.Type == html.ElementNode && n.Data == "template" {
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out
}

func attrOf(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// anchorHrefs is the href of every <a> a client would build from body, with
// the space and control characters around it dropped as a browser drops them
// (a non-breaking space is not one of them).
func anchorHrefs(t *testing.T, body string) []string {
	t.Helper()
	var out []string
	for _, a := range elementsNamed(parseRendered(t, body), "a") {
		out = append(out, strings.TrimFunc(attrOf(a, "href"), func(r rune) bool { return r <= ' ' }))
	}
	return out
}

func countOf(values []string, want string) int {
	n := 0
	for _, v := range values {
		if v == want {
			n++
		}
	}
	return n
}

const footerSentence = "You are receiving this because"

// --- the four link tags -------------------------------------------------

// TestLinkTagsResolveInBothParts: every message resolves the four tags, in the
// text part and in the HTML part, and nothing shaped like a tag is left over.
func TestLinkTagsResolveInBothParts(t *testing.T) {
	links := messageTestLinks()
	const tags = "U: {{unsubscribeUrl}} P: {{preferencesUrl}} V: {{viewUrl}} C: {{confirmUrl}}"
	tmpl := Template{ID: "t1", Subject: "s", TextBody: "Text " + tags, HTMLBody: "<p>Html " + tags + "</p>"}

	msg := renderLinks(t, tmpl, RenderOptions{})

	want := "U: " + links.Unsubscribe + " P: " + links.Preferences + " V: " + links.View + " C: " + links.Confirm
	if !strings.Contains(msg.TextBody, want) {
		t.Errorf("the text part did not resolve the four tags.\n  want to contain: %s\n  got: %s", want, msg.TextBody)
	}
	if !strings.Contains(msg.HTMLBody, want) {
		t.Errorf("the HTML part did not resolve the four tags.\n  want to contain: %s\n  got: %s", want, msg.HTMLBody)
	}
	if left := unresolvedMergeTags(msg.Subject, msg.TextBody, msg.HTMLBody); len(left) != 0 {
		t.Errorf("tags left in the message: %v", left)
	}
}

// TestAnEmptyLinkRendersEmptyNotLiteral: a link a message was not given (a
// confirm link on a message that is not a confirmation) is a known tag with no
// value, which renders empty like {{accountName}} does. Leaving it literal
// would put "{{confirmUrl}}" in a recipient's inbox.
func TestAnEmptyLinkRendersEmptyNotLiteral(t *testing.T) {
	links := messageTestLinks()
	links.Confirm = ""
	tmpl := Template{ID: "t1", Subject: "s", TextBody: "[{{confirmUrl}}]", HTMLBody: "<p>[{{confirmUrl}}]</p>"}

	msg := renderLinks(t, tmpl, RenderOptions{Links: links})

	for part, body := range map[string]string{"text": msg.TextBody, "html": msg.HTMLBody} {
		if !strings.Contains(body, "[]") {
			t.Errorf("%s part: an empty link did not render empty: %s", part, body)
		}
		if strings.Contains(body, "{{") {
			t.Errorf("%s part: a tag was left literal: %s", part, body)
		}
	}
}

func TestRenderRefusesAMessageWithoutItsUnsubscribeLink(t *testing.T) {
	recipient := Recipient{ID: "r-1", Email: "someone@example.test"}
	tmpl := Template{ID: "t1", Subject: "s", TextBody: "Body", HTMLBody: "<p>Body</p>"}

	for name, opts := range map[string]RenderOptions{
		"no links at all":            {},
		"only the other three links": {Links: MessageLinks{Preferences: "https://x.test/p", View: "https://x.test/v", Confirm: "https://x.test/c"}},
		"a blank unsubscribe link":   {Links: MessageLinks{Unsubscribe: "   "}},
	} {
		_, err := renderMessage(tmpl, recipient, opts)
		if err == nil || !strings.Contains(err.Error(), "a message needs its unsubscribe link") {
			t.Errorf("%s: err = %v, want the refusal that names the missing link", name, err)
		}
	}
}

// --- the footer names the sender -----------------------------------------

func TestFooterNamesTheSenderThenTheOrganization(t *testing.T) {
	for _, tc := range []struct {
		name, sender, organization string
		wantSender                 string
		wantText, wantHTML         string
	}{
		{name: "the sender comes first", sender: "Example News", organization: "Example", wantSender: "Example News",
			wantText: "you subscribed to Example News.", wantHTML: "you subscribed to Example News."},
		{name: "the organization when there is no sender", sender: "", organization: "Example", wantSender: "Example",
			wantText: "you subscribed to Example.", wantHTML: "you subscribed to Example."},
		{name: "neither", sender: "", organization: "", wantSender: "this mailing list",
			wantText: "you subscribed to this mailing list.", wantHTML: "you subscribed to this mailing list."},
		{name: "blank names are no names", sender: "   ", organization: "\t", wantSender: "this mailing list",
			wantText: "you subscribed to this mailing list.", wantHTML: "you subscribed to this mailing list."},
		{name: "a name stays on one line", sender: "Example\r\nNews", organization: "", wantSender: "Example News",
			wantText: "you subscribed to Example News.", wantHTML: "you subscribed to Example News."},
		{name: "markup in a name is text", sender: "Tea & <Co>", organization: "", wantSender: "Tea & <Co>",
			wantText: "you subscribed to Tea & <Co>.", wantHTML: "you subscribed to Tea &amp; &lt;Co&gt;."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := RenderOptions{SenderName: tc.sender, AccountName: tc.organization}
			if got := footerSender(opts); got != tc.wantSender {
				t.Errorf("footerSender = %q, want %q", got, tc.wantSender)
			}
			msg := renderLinks(t, Template{ID: "t1", Subject: "s", TextBody: "Body", HTMLBody: "<p>Body</p>"}, opts)
			if !strings.Contains(msg.TextBody, tc.wantText) {
				t.Errorf("text footer: want %q in %q", tc.wantText, msg.TextBody)
			}
			if !strings.Contains(msg.HTMLBody, tc.wantHTML) {
				t.Errorf("HTML footer: want %q in %q", tc.wantHTML, msg.HTMLBody)
			}
		})
	}
}

// --- the footer sits inside the body -------------------------------------

func TestTheFooterGoesInsideTheBody(t *testing.T) {
	tmpl := Template{ID: "t1", Subject: "s", TextBody: "t", HTMLBody: "<html><body><p>Hi</p></body></html>"}
	body := renderLinks(t, tmpl, RenderOptions{}).HTMLBody

	if !strings.HasSuffix(body, "</body></html>") {
		t.Fatalf("the document does not end with </body></html>, so something sits after the body.\ngot: %s", body)
	}
	closeAt := strings.LastIndex(body, "</body>")
	contentAt := strings.Index(body, "<p>Hi</p>")
	footerAt := strings.Index(body, footerSentence)
	if contentAt < 0 || footerAt < 0 {
		t.Fatalf("content and footer must both be present (content %d, footer %d).\ngot: %s", contentAt, footerAt, body)
	}
	if !(contentAt < footerAt && footerAt < closeAt) {
		t.Errorf("order must be content, footer, </body> (content %d, footer %d, </body> %d).\ngot: %s",
			contentAt, footerAt, closeAt, body)
	}
}

// TestAnUntouchedPartIsLeftAsAuthored: when there is nothing to place (the
// template carries its own link) the HTML part is the substituted template and
// nothing else. Re-serializing it would add a document wrapper and table bodies
// to a layout somebody built by hand.
func TestAnUntouchedPartIsLeftAsAuthored(t *testing.T) {
	const source = "<table><tr><td>Hi {{displayName}}</td></tr></table><a href='{{unsubscribeUrl}}'>Leave</a>"
	msg := renderLinks(t, Template{ID: "t1", Subject: "s", TextBody: "t", HTMLBody: source}, RenderOptions{})

	want := "<table><tr><td>Hi Ada</td></tr></table><a href='" + messageTestLinks().Unsubscribe + "'>Leave</a>"
	if msg.HTMLBody != want {
		t.Errorf("the HTML part was changed although nothing had to be placed.\n  want: %s\n  got:  %s", want, msg.HTMLBody)
	}
}

// --- a template that carries its own unsubscribe link ------------------

func TestATemplateCarryingItsOwnUnsubscribeLinkGetsNoSecondFooter(t *testing.T) {
	links := messageTestLinks()
	const htmlWith = `<p>Hi</p><p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`
	const htmlWithout = `<p>Hi</p>`
	const textWith = "Hi\nUnsubscribe: {{unsubscribeUrl}}\n"
	const textWithout = "Hi\n"

	for _, tc := range []struct {
		name       string
		html, text string
		htmlFooter bool
		textFooter bool
	}{
		{"the HTML carries it, the text does not", htmlWith, textWithout, false, true},
		{"the text carries it, the HTML does not", htmlWithout, textWith, true, false},
		{"both carry it", htmlWith, textWith, false, false},
		{"neither carries it", htmlWithout, textWithout, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := renderLinks(t, Template{ID: "t1", Subject: "s", TextBody: tc.text, HTMLBody: tc.html}, RenderOptions{})

			if got := strings.Contains(msg.HTMLBody, footerSentence); got != tc.htmlFooter {
				t.Errorf("HTML footer appended = %v, want %v.\n%s", got, tc.htmlFooter, msg.HTMLBody)
			}
			if got := strings.Contains(msg.TextBody, footerSentence); got != tc.textFooter {
				t.Errorf("text footer appended = %v, want %v.\n%s", got, tc.textFooter, msg.TextBody)
			}
			// However it got there, each part shows the link exactly once, and
			// the tag is the real URL and not left behind.
			if n := countOf(anchorHrefs(t, msg.HTMLBody), links.Unsubscribe); n != 1 {
				t.Errorf("the HTML part shows %d unsubscribe links, want 1.\n%s", n, msg.HTMLBody)
			}
			if n := strings.Count(msg.TextBody, links.Unsubscribe); n != 1 {
				t.Errorf("the text part carries the unsubscribe URL %d times, want 1.\n%s", n, msg.TextBody)
			}
			for part, body := range map[string]string{"text": msg.TextBody, "html": msg.HTMLBody} {
				if strings.Contains(body, "{{unsubscribeUrl}}") {
					t.Errorf("%s part: the tag was left in the message", part)
				}
			}
			// The header pair does not depend on the body.
			if got := msg.Headers[headerListUnsubscribe]; got != "<"+links.Unsubscribe+">" {
				t.Errorf("List-Unsubscribe = %q", got)
			}
			if got := msg.Headers[headerListUnsubscribePost]; got != oneClickValue {
				t.Errorf("List-Unsubscribe-Post = %q", got)
			}
		})
	}
}

// TestOnlyALinkHrefCountsAsTheHTMLPartsOwnUnsubscribeLink: the tag counts as
// the template's own link only where it is the whole href of an <a>. In a
// preheader, an alt text, a comment, plain text or as part of a longer URL it
// shows nobody a link, so the footer is still appended. Where a send would not
// put the link at all, the template is refused before anything is rendered.
func TestOnlyALinkHrefCountsAsTheHTMLPartsOwnUnsubscribeLink(t *testing.T) {
	for _, tc := range []struct {
		name       string
		source     string
		wantFooter bool
	}{
		{"a double-quoted href", `<a href="{{unsubscribeUrl}}">Leave</a>`, false},
		{"a single-quoted href", `<a href='{{unsubscribeUrl}}'>Leave</a>`, false},
		{"an unquoted href", `<a href={{unsubscribeUrl}}>Leave</a>`, false},
		{"upper-case markup", `<A HREF="{{unsubscribeUrl}}">Leave</A>`, false},
		{"an href padded with space", `<a href=" {{unsubscribeUrl}} ">Leave</a>`, false},
		{"an anchor among others", `<a href="https://shop.example.test">Shop</a> <a class="x" href="{{unsubscribeUrl}}" title="y">Leave</a>`, false},

		{"an href padded with a non-breaking space, which a browser keeps", "<a href=\"\u00a0{{unsubscribeUrl}}\">Leave</a>", true},
		{"a hidden preheader", `<div style="display:none">{{unsubscribeUrl}}</div><p>Hi</p>`, true},
		{"an alt text", `<img src="https://shop.example.test/a.png" alt="{{unsubscribeUrl}}">`, true},
		{"plain text in a paragraph", `<p>Copy this: {{unsubscribeUrl}}</p>`, true},
		{"the text of a link to somewhere else", `<a href="https://shop.example.test">{{unsubscribeUrl}}</a>`, true},
		{"a title on a link to somewhere else", `<a href="https://shop.example.test" title="{{unsubscribeUrl}}">Shop</a>`, true},
		{"a comment", `<!-- <a href="{{unsubscribeUrl}}">Leave</a> -->`, true},
		{"a longer URL", `<a href="https://shop.example.test/?u={{unsubscribeUrl}}">Leave</a>`, true},
		{"a URL with something after it", `<a href="{{unsubscribeUrl}}&x=1">Leave</a>`, true},
		{"a link inside a template element", `<template><a href="{{unsubscribeUrl}}">Leave</a></template>`, true},
		{"a link inside an svg element", `<svg><a href="{{unsubscribeUrl}}"><text>Leave</text></a></svg>`, true},
		{"a link inside a script", `<script>var a = '<a href="{{unsubscribeUrl}}">';</script>`, true},
		{"a link inside a textarea", `<textarea><a href="{{unsubscribeUrl}}">Leave</a></textarea>`, true},
		{"a link inside a noscript", `<noscript><a href="{{unsubscribeUrl}}">Leave</a></noscript>`, true},
		{"a second href that a browser ignores", `<a href="https://shop.example.test" href="{{unsubscribeUrl}}">Leave</a>`, true},
		{"the first of two hrefs", `<a href="{{unsubscribeUrl}}" href="https://shop.example.test">Leave</a>`, false},
		{"a link after a template element", `<template><p>x</p></template><a href="{{unsubscribeUrl}}">Leave</a>`, false},
		{"a link after an svg element", `<svg><circle/></svg><a href="{{unsubscribeUrl}}">Leave</a>`, false},
		{"a link after a script", `<script>var a = 1;</script><a href="{{unsubscribeUrl}}">Leave</a>`, false},
		{"the other link tags", `<a href="{{preferencesUrl}}">Preferences</a>`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			switch tc.name {
			case "an alt text", "the text of a link to somewhere else", "a title on a link to somewhere else", "a comment", "a longer URL", "a URL with something after it", "a link inside an svg element", "a link inside a script", "a link inside a textarea":
				if err := validateRecipientLinkLocations(Template{HTMLBody: tc.source}); err == nil {
					t.Fatal("unsafe recipient link location was accepted")
				}
				return
			}
			msg := renderLinks(t, Template{ID: "t1", Subject: "s", TextBody: "t", HTMLBody: tc.source}, RenderOptions{})
			if got := strings.Contains(msg.HTMLBody, footerSentence); got != tc.wantFooter {
				t.Errorf("footer appended = %v, want %v.\ntemplate: %s\ngot: %s", got, tc.wantFooter, tc.source, msg.HTMLBody)
			}
			if n := countOf(anchorHrefs(t, msg.HTMLBody), messageTestLinks().Unsubscribe); n != 1 {
				t.Errorf("a client would show %d unsubscribe links, want exactly 1.\ngot: %s", n, msg.HTMLBody)
			}
		})
	}
}

// TestOnlyAStandaloneURLCountsAsTheTextPartsOwnUnsubscribeLink: in the text part
// the tag counts as the template's own link only when it stands as a URL on its
// own, so a reader's client can open it. Glued to other text it is not one.
//
// The rule is stricter than it has to be, on purpose: a duplicate footer is
// harmless, and a message whose only visible opt-out is a URL no client will
// link is not.
func TestOnlyAStandaloneURLCountsAsTheTextPartsOwnUnsubscribeLink(t *testing.T) {
	for _, tc := range []struct {
		name       string
		source     string
		wantFooter bool
	}{
		{"after a label", "Hi\nUnsubscribe: {{unsubscribeUrl}}\nBye", false},
		{"on a line of its own", "Hi\n\n{{unsubscribeUrl}}\n\nBye", false},
		{"the whole text", "{{unsubscribeUrl}}", false},
		{"at the very end", "Hi\nUnsubscribe: {{unsubscribeUrl}}", false},
		{"in angle brackets", "Hi\nUnsubscribe: <{{unsubscribeUrl}}>\n", false},
		{"after a tab", "Hi\tunsubscribe\t{{unsubscribeUrl}}\t", false},
		{"the second of two", "see {{unsubscribeUrl}}x and then\n{{unsubscribeUrl}}\n", false},

		{"glued to a label", "Hi\nUnsubscribe:{{unsubscribeUrl}}\n", true},
		{"glued to a word before", "Hi\nleave{{unsubscribeUrl}}\n", true},
		{"glued to a word after", "Hi\n{{unsubscribeUrl}}now\n", true},
		{"followed by a full stop", "Hi\nUnsubscribe here: {{unsubscribeUrl}}.\n", true},
		{"inside parentheses", "Hi\nUnsubscribe ({{unsubscribeUrl}})\n", true},
		{"inside a Markdown link", "Hi\n[Unsubscribe]({{unsubscribeUrl}})\n", true},
		{"in half an angle bracket", "Hi\n<{{unsubscribeUrl}}\n", true},
		{"a longer URL", "Hi\nhttps://shop.example.test/?u={{unsubscribeUrl}}\n", true},
		{"the other link tags", "Hi\nPreferences: {{preferencesUrl}}\n", true},
		{"no tag", "Hi\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			switch tc.name {
			case "the second of two", "glued to a label", "glued to a word before", "glued to a word after", "a longer URL":
				if err := validateRecipientLinkLocations(Template{TextBody: tc.source}); err == nil {
					t.Fatal("attached recipient link was accepted")
				}
				return
			}
			msg := renderLinks(t, Template{ID: "t1", Subject: "s", TextBody: tc.source}, RenderOptions{})
			if got := strings.Contains(msg.TextBody, footerSentence); got != tc.wantFooter {
				t.Errorf("footer appended = %v, want %v.\ntemplate: %q\ngot: %q", got, tc.wantFooter, tc.source, msg.TextBody)
			}
		})
	}
}

// TestALinkInThePreheaderAloneIsNeitherRefusedNorSent: a template arrives
// rendered, its preheader already written into its HTML part, so neither
// publishing nor sending reads the preheader field. A recipient link there
// alone is not refused when the template is published, and the message the
// template makes carries nothing of the preheader in any part: it still gets
// its footer and its header pair, as a template with no link of its own does.
func TestALinkInThePreheaderAloneIsNeitherRefusedNorSent(t *testing.T) {
	const preheader = "Leave whenever you like: {{unsubscribeUrl}}"
	content := templateContent{Subject: "Hello", Preheader: preheader, TextBody: "Hello {{displayName}}.", HTMLBody: "<p>Hello {{displayName}}.</p>"}
	if err := publishCheck(content, purposeMarketing, contentIssues(content, purposeMarketing)); err != nil {
		t.Fatalf("publishing refused a link in the preheader: %v", err)
	}

	links := messageTestLinks()
	msg := renderLinks(t, Template{ID: "t1", Subject: content.Subject, Preheader: preheader, TextBody: content.TextBody, HTMLBody: content.HTMLBody}, RenderOptions{})
	for part, body := range map[string]string{"subject": msg.Subject, "text": msg.TextBody, "html": msg.HTMLBody} {
		if strings.Contains(body, "Leave whenever you like") || strings.Contains(body, "{{unsubscribeUrl}}") {
			t.Errorf("the %s part carries the preheader: %q", part, body)
		}
	}
	if !strings.Contains(msg.TextBody, footerSentence) || !strings.Contains(msg.HTMLBody, footerSentence) {
		t.Errorf("a message whose only link was in the preheader got no footer:\n%s\n%s", msg.TextBody, msg.HTMLBody)
	}
	if n := countOf(anchorHrefs(t, msg.HTMLBody), links.Unsubscribe); n != 1 {
		t.Errorf("the HTML part shows %d unsubscribe links, want the footer's alone.\n%s", n, msg.HTMLBody)
	}
	if got := msg.Headers[headerListUnsubscribe]; got != "<"+links.Unsubscribe+">" {
		t.Errorf("List-Unsubscribe = %q", got)
	}
}

// TestEveryRenderedMessagePassesTheSendersChecks: what renderMessage makes is a
// message the sender takes as it is: Message.Validate passes, with a Reply-To
// and without, with an HTML part and without. The headers are exactly the
// one-click pair, the link in angle brackets, and the Reply-To when there is
// one; none of them is a name the sender composes itself.
func TestEveryRenderedMessagePassesTheSendersChecks(t *testing.T) {
	links := messageTestLinks()
	pair := map[string]string{
		"List-Unsubscribe":      "<" + links.Unsubscribe + ">",
		"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
	}
	withReplyTo := map[string]string{"Reply-To": "replies@example.test"}
	for key, value := range pair {
		withReplyTo[key] = value
	}
	for _, tc := range []struct {
		name, html, replyTo string
		want                map[string]string
	}{
		{"an HTML part and a Reply-To", "<p>Hello {{displayName}}.</p>", "replies@example.test", withReplyTo},
		{"a Reply-To with space around it", "<p>Hello {{displayName}}.</p>", "  replies@example.test ", withReplyTo},
		{"no HTML part", "", "replies@example.test", withReplyTo},
		{"no Reply-To", "<p>Hello {{displayName}}.</p>", "", pair},
		{"a blank Reply-To", "<p>Hello {{displayName}}.</p>", " \t", pair},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmpl := Template{ID: "t1", Subject: "Hello {{displayName}}", TextBody: "Hello {{displayName}}.", HTMLBody: tc.html}
			msg := renderLinks(t, tmpl, RenderOptions{ReplyTo: tc.replyTo, SenderName: "Example News"})
			if err := msg.Validate(); err != nil {
				t.Errorf("the sender refuses the message: %v", err)
			}
			if len(msg.Headers) != len(tc.want) {
				t.Errorf("headers = %v, want %v", msg.Headers, tc.want)
			}
			for key, value := range tc.want {
				if msg.Headers[key] != value {
					t.Errorf("%s = %q, want %q", key, msg.Headers[key], value)
				}
			}
			if msg.To != "someone@example.test" || msg.Subject != "Hello Ada" {
				t.Errorf("to %q, subject %q", msg.To, msg.Subject)
			}
		})
	}
}

// --- minting the links for one message ---------------------------------

// linksTestWorker is a worker on the link host fixture (fakes_test.go) whose
// node reads linkSecretA as the link key and no key before it. self's links open
// on shop.example.test, its site s1's production hostname, and client-b's on
// news.example.test, a live custom domain of its site s3. Its clock is
// linkTestNow, and what it logs is kept.
func linksTestWorker(t *testing.T) (*linkHostWorld, *bytes.Buffer) {
	t.Helper()
	lw := newLinkHostWorld(t)
	answerEmailLinks(t, lw.engine.fakeEngine, "self", "s1", "shop.example.test")
	answerEmailLinks(t, lw.engine.fakeEngine, "client-b", "s3", "news.example.test")
	lw.w.secret = func(_ context.Context, name string) (string, error) {
		if name == linkKeySecret {
			return linkSecretA, nil
		}
		return "", memql.ErrVariableNotFound
	}
	lw.w.now = func() time.Time { return linkTestNow }
	logs := &bytes.Buffer{}
	lw.w.logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return lw, logs
}

// linkTestRequest names everything in canonical form, as a row hands it over, so
// the test can see that the tokens carry the bare ids.
func linkTestRequest() linkRequest {
	return linkRequest{
		OwnerUserID:      "owner-1",
		RecipientID:      "v1:campaigns:recipient:recipient-1",
		AccountID:        "v1:accounts:account:self",
		EmailDigest:      linkTestDigest,
		TemplateID:       "v1:campaigns:template:template-1",
		TemplateRevision: "2026-10-11T09:30:00.123456789Z",
		CampaignName:     "October newsletter",
		SenderName:       "Example News",
	}
}

func TestMessageLinksCarryBareIdsAndWhatWasSent(t *testing.T) {
	lw, _ := linksTestWorker(t)
	keys := linkKeys{Current: linkSecretA}.ring()
	links, err := lw.w.messageLinks(ownerCall(), linkTestRequest())
	if err != nil {
		t.Fatalf("messageLinks: %v", err)
	}
	const origin = "https://shop.example.test"

	unsubscribe, err := ParseUnsubscribeToken(keys, tokenFromLinkURL(t, links.Unsubscribe, origin+UnsubscribePath))
	if err != nil {
		t.Fatalf("the unsubscribe link does not verify: %v", err)
	}
	if want := (UnsubscribePayload{OwnerUserID: "owner-1", RecipientID: "recipient-1", AccountID: "self", EmailDigest: linkTestDigest}); unsubscribe != want {
		t.Errorf("unsubscribe payload = %+v\n  want %+v", unsubscribe, want)
	}

	preferences, err := ParseLinkToken(keys, LinkPreferences, tokenFromLinkURL(t, links.Preferences, origin+PreferencesPath), linkTestNow)
	if err != nil {
		t.Fatalf("the preferences link does not verify for its own page: %v", err)
	}
	if want := (LinkPayload{OwnerUserID: "owner-1", RecipientID: "recipient-1", AccountID: "self", EmailDigest: linkTestDigest}); preferences != want {
		t.Errorf("preferences payload = %+v\n  want %+v (nothing only the view page needs)", preferences, want)
	}

	view, err := ParseLinkToken(keys, LinkView, tokenFromLinkURL(t, links.View, origin+ViewPath), linkTestNow)
	if err != nil {
		t.Fatalf("the view link does not verify for its own page: %v", err)
	}
	want := LinkPayload{
		OwnerUserID: "owner-1", RecipientID: "recipient-1", AccountID: "self",
		EmailDigest: linkTestDigest, TemplateID: "template-1", TemplateRevision: "2026-10-11T09:30:00.123456789Z",
		SenderName: "Example News", CampaignName: "October newsletter",
	}
	if view != want {
		t.Errorf("view payload = %+v\n  want %+v", view, want)
	}

	if links.Confirm != "" {
		t.Errorf("a message that is not a confirmation carries a confirm link: %s", links.Confirm)
	}
	// And a link opens its own page and no other.
	if _, err := ParseLinkToken(keys, LinkView, tokenFromLinkURL(t, links.Preferences, origin+PreferencesPath), linkTestNow); err == nil {
		t.Error("the preferences link opened the view page")
	}
}

// TestMessageLinksCarryTheOwnerAsGiven: the owner goes into every token spelled
// as the caller gives it, here canonical, as a row stores it, and is never
// bared as the ids beside it are. The caller passes it as its rows store it,
// so one person's links carry one spelling.
func TestMessageLinksCarryTheOwnerAsGiven(t *testing.T) {
	const owner = "v1:identity:user:owner-1"
	lw, _ := linksTestWorker(t)
	keys := linkKeys{Current: linkSecretA}.ring()
	req := linkTestRequest()
	req.OwnerUserID = owner
	req.Confirm = true
	links, err := lw.w.messageLinks(ownerCall(), req)
	if err != nil {
		t.Fatalf("messageLinks: %v", err)
	}
	const origin = "https://shop.example.test"

	unsubscribe, err := ParseUnsubscribeToken(keys, tokenFromLinkURL(t, links.Unsubscribe, origin+UnsubscribePath))
	if err != nil || unsubscribe.OwnerUserID != owner {
		t.Errorf("the unsubscribe link carries the owner %q (%v), want %q", unsubscribe.OwnerUserID, err, owner)
	}
	for _, link := range []struct {
		kind      LinkKind
		url, path string
	}{
		{LinkPreferences, links.Preferences, PreferencesPath},
		{LinkView, links.View, ViewPath},
		{LinkConfirm, links.Confirm, ConfirmPath},
	} {
		payload, err := ParseLinkToken(keys, link.kind, tokenFromLinkURL(t, link.url, origin+link.path), linkTestNow)
		if err != nil || payload.OwnerUserID != owner {
			t.Errorf("the %s link carries the owner %q (%v), want %q", link.kind, payload.OwnerUserID, err, owner)
		}
	}
}

func TestMessageLinksMintAConfirmLinkOnlyWhenAsked(t *testing.T) {
	lw, _ := linksTestWorker(t)
	keys := linkKeys{Current: linkSecretA}.ring()
	req := linkTestRequest()
	req.Confirm = true

	links, err := lw.w.messageLinks(ownerCall(), req)
	if err != nil {
		t.Fatalf("messageLinks: %v", err)
	}
	token := tokenFromLinkURL(t, links.Confirm, "https://shop.example.test"+ConfirmPath)
	confirm, err := ParseLinkToken(keys, LinkConfirm, token, linkTestNow)
	if err != nil {
		t.Fatalf("the confirm link does not verify: %v", err)
	}
	if want := linkTestNow.Add(confirmLinkLifetime).Unix(); confirm.ExpiresAt != want {
		t.Errorf("the confirm link expires at %d, want %d (thirty days from the clock)", confirm.ExpiresAt, want)
	}
	if confirm.RecipientID != "recipient-1" || confirm.EmailDigest != linkTestDigest || confirm.AccountID != "self" {
		t.Errorf("confirm payload = %+v", confirm)
	}
	// Thirty days is the whole lifetime.
	if _, err := ParseLinkToken(keys, LinkConfirm, token, linkTestNow.Add(confirmLinkLifetime).Add(time.Second)); err != errExpiredLinkToken {
		t.Errorf("a confirm link past its lifetime gave %v, want errExpiredLinkToken", err)
	}
	// The other three are unaffected by it.
	if links.Unsubscribe == "" || links.Preferences == "" || links.View == "" {
		t.Errorf("the other links went missing: %+v", links)
	}

	// A confirm link given its own end expires then, not thirty days from now.
	req.ConfirmExpiresAt = linkTestNow.Add(48 * time.Hour)
	if links, err = lw.w.messageLinks(ownerCall(), req); err != nil {
		t.Fatalf("messageLinks: %v", err)
	}
	confirm, err = ParseLinkToken(keys, LinkConfirm, tokenFromLinkURL(t, links.Confirm, "https://shop.example.test"+ConfirmPath), linkTestNow)
	if err != nil || confirm.ExpiresAt != req.ConfirmExpiresAt.Unix() {
		t.Errorf("a confirm link given its end expires at %d (%v), want %d", confirm.ExpiresAt, err, req.ConfirmExpiresAt.Unix())
	}
}

// TestAViewLinkThatCannotBeBuiltIsOmittedAndLogged: the view page is a courtesy.
// A message that cannot get one still sends, with the opt-out it has to have,
// and the failure is logged because it can only be a programming error: the
// names that feed the link are cut to fit it.
func TestAViewLinkThatCannotBeBuiltIsOmittedAndLogged(t *testing.T) {
	lw, logs := linksTestWorker(t)
	req := linkTestRequest()
	req.TemplateRevision = ""

	links, err := lw.w.messageLinks(ownerCall(), req)
	if err != nil {
		t.Fatalf("messageLinks refused the whole message over its view link: %v", err)
	}
	if links.View != "" {
		t.Errorf("a view link was built without a revision: %s", links.View)
	}
	if links.Unsubscribe == "" || links.Preferences == "" {
		t.Errorf("the links that can be built were dropped with it: %+v", links)
	}
	got := logs.String()
	for _, want := range []string{"level=ERROR", "view", "template=template-1", "account=self"} {
		if !strings.Contains(got, want) {
			t.Errorf("the failure was not logged with %q: %q", want, got)
		}
	}
	// The recipient's id is a hash of their address that anyone holding the
	// audience id can test a guess against, so the log names neither it nor
	// the digest: the template and the organization locate the fault.
	for _, never := range []string{"recipient-1", linkTestDigest} {
		if strings.Contains(got, never) {
			t.Errorf("the failure's log line names %q: %q", never, got)
		}
	}
}

// TestMessageLinksNeedAHostAndAKey: with no key on the node, or no host the
// organization's links open on, no link is built, and the owner is told why in
// a sentence (a linkRefusal); a key the node fails to read is a
// linkReadFailure, which reaches the failure it carries.
func TestMessageLinksNeedAHostAndAKey(t *testing.T) {
	unavailable := errors.New("storage unavailable at db-7")
	for _, tc := range []struct {
		name   string
		mutate func(*linkHostWorld)
		want   string // the linkRefusal's sentence, or "" for a linkReadFailure
	}{
		{"no key", func(lw *linkHostWorld) { lw.w.secret = unreadableLinkKey }, errNoLinkKey.Error()},
		{"no wiring", func(lw *linkHostWorld) { lw.w.secret = nil }, errNoLinkKey.Error()},
		{"only the previous key", func(lw *linkHostWorld) {
			lw.w.secret = func(_ context.Context, name string) (string, error) {
				if name == previousLinkKeySecret {
					return linkSecretA, nil
				}
				return "", memql.ErrVariableNotFound
			}
		}, errNoLinkKey.Error()},
		{"no host", func(lw *linkHostWorld) {
			delete(lw.engine.answers, rendered(lw.t, "query emailLinksForAccount", map[string]any{"accountId": "self"}))
		}, chooseLinkHostSentence},
		{"a key the node fails to read", func(lw *linkHostWorld) {
			lw.w.secret = func(context.Context, string) (string, error) { return "", unavailable }
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lw, _ := linksTestWorker(t)
			tc.mutate(lw)
			links, err := lw.w.messageLinks(ownerCall(), linkTestRequest())
			if err == nil || links != (MessageLinks{}) {
				t.Fatalf("links were built: %+v, %v", links, err)
			}
			var refusal linkRefusal
			if refused := errors.As(err, &refusal); refused != (tc.want != "") || refused && err.Error() != tc.want {
				t.Errorf("err = %v (a linkRefusal %v), want %q", err, refused, tc.want)
			}
			var readFailure linkReadFailure
			if failed := errors.As(err, &readFailure); failed != (tc.want == "") || failed && !errors.Is(err, unavailable) {
				t.Errorf("err = %v (a linkReadFailure %v), want one that reaches %q only for a key the node fails to read", err, failed, unavailable)
			}
		})
	}
}

// TestMessageLinksNeedTheOwnerRecipientDigestAndOrganization: a request that
// lacks one of them is the caller's mistake, refused before anything is read,
// the link key included, and neither a sentence for the owner nor a read
// failure.
func TestMessageLinksNeedTheOwnerRecipientDigestAndOrganization(t *testing.T) {
	for name, mutate := range map[string]func(*linkRequest){
		"no owner":             func(r *linkRequest) { r.OwnerUserID = "" },
		"no recipient":         func(r *linkRequest) { r.RecipientID = "" },
		"no digest":            func(r *linkRequest) { r.EmailDigest = "" },
		"no organization":      func(r *linkRequest) { r.AccountID = "" },
		"a blank organization": func(r *linkRequest) { r.AccountID = "  " },
		"a blank owner":        func(r *linkRequest) { r.OwnerUserID = " " },
	} {
		t.Run(name, func(t *testing.T) {
			lw, _ := linksTestWorker(t)
			keyReads, readKey := 0, lw.w.secret
			lw.w.secret = func(ctx context.Context, key string) (string, error) {
				keyReads++
				return readKey(ctx, key)
			}
			req := linkTestRequest()
			mutate(&req)
			links, err := lw.w.messageLinks(ownerCall(), req)
			if err == nil || links != (MessageLinks{}) {
				t.Fatalf("links were built: %+v, %v", links, err)
			}
			var refusal linkRefusal
			if errors.As(err, &refusal) {
				t.Errorf("the caller's mistake is a sentence for the owner: %v", err)
			}
			var readFailure linkReadFailure
			if errors.As(err, &readFailure) {
				t.Errorf("the caller's mistake is a read failure: %v", err)
			}
			if calls := callsWithPrefix(lw.engine.fakeEngine, ""); len(calls) != 0 {
				t.Errorf("something was read before the request was checked: %v", calls)
			}
			if keyReads != 0 {
				t.Errorf("the link key was read %d times before the request was checked", keyReads)
			}
		})
	}
}

// --- name lengths -------------------------------------------------------

// TestTheNameCapsKeepTheViewTokenUnderItsLimit: the view link carries the
// campaign's name and the sender's, and a token over maxLinkTokenBytes is
// refused. The caps are what make that refusal impossible, so this is the worst
// case they allow: every character one that JSON spells in six bytes, and every
// id as long as ids get.
func TestTheNameCapsKeepTheViewTokenUnderItsLimit(t *testing.T) {
	longID := strings.Repeat("a", 64)
	p := LinkPayload{
		OwnerUserID: longID, RecipientID: longID, CampaignID: longID, AccountID: longID, TemplateID: longID,
		EmailDigest: linkTestDigest, TemplateRevision: "2026-10-11T09:30:00.123456789Z",
		// '<' is written < by encoding/json: six bytes for one character.
		CampaignName: strings.Repeat("<", maxCampaignNameRunes),
		SenderName:   strings.Repeat("<", maxSenderNameRunes),
	}
	token, err := MintLinkToken(linkSecretA, LinkView, p)
	if err != nil {
		t.Fatalf("a view link with the longest names the caps allow cannot be minted: %v", err)
	}
	if limit := maxLinkTokenBytes * 4 / 5; len(token) > limit {
		t.Errorf("the worst case is %d bytes, over four fifths of the %d byte limit: the caps are not leaving headroom",
			len(token), maxLinkTokenBytes)
	}
}

func TestClipRunesCutsOnCharactersNotBytes(t *testing.T) {
	for _, tc := range []struct {
		in    string
		limit int
		want  string
	}{
		{"abcdef", 3, "abc"},
		{"abc", 3, "abc"},
		{"abc", 10, "abc"},
		{"héllo wörld", 5, "héllo"},
		{"日本語のキャンペーン", 4, "日本語の"},
		{"G clef \U0001D11E\U0001D11E\U0001D11E", 9, "G clef \U0001D11E\U0001D11E"},
		{"abc", 0, ""},
		{"abc", -1, ""},
	} {
		if got := clipRunes(tc.in, tc.limit); got != tc.want {
			t.Errorf("clipRunes(%q, %d) = %q, want %q", tc.in, tc.limit, got, tc.want)
		}
	}
}

// TestTheCampaignNameIsCutAlikeInTheMessageAndItsViewLink: the campaign's name
// is the template's subject, which nothing caps by characters. The view link
// carries it cut to maxCampaignNameRunes, and {{campaignName}} shows it cut the
// same, so the message and the copy the view page renders from its link say
// the same name.
func TestTheCampaignNameIsCutAlikeInTheMessageAndItsViewLink(t *testing.T) {
	name := strings.Repeat("n", maxCampaignNameRunes) + strings.Repeat("x", 50)
	want := strings.Repeat("n", maxCampaignNameRunes)

	lw, _ := linksTestWorker(t)
	req := linkTestRequest()
	req.CampaignName = name
	links, err := lw.w.messageLinks(ownerCall(), req)
	if err != nil {
		t.Fatalf("messageLinks: %v", err)
	}
	view, err := ParseLinkToken(linkKeys{Current: linkSecretA}.ring(), LinkView, tokenFromLinkURL(t, links.View, "https://shop.example.test"+ViewPath), linkTestNow)
	if err != nil {
		t.Fatalf("the view link does not verify: %v", err)
	}
	if view.CampaignName != want {
		t.Errorf("the view link carries a name of %d characters, want the first %d", len(view.CampaignName), maxCampaignNameRunes)
	}

	msg := renderLinks(t, Template{ID: "t1", Subject: "s", TextBody: "[{{campaignName}}]", HTMLBody: "<p>[{{campaignName}}]</p>"},
		RenderOptions{CampaignName: name, Links: links})
	for part, body := range map[string]string{"text": msg.TextBody, "html": msg.HTMLBody} {
		if !strings.Contains(body, "["+want+"]") {
			t.Errorf("the %s part does not show the name cut as the view link cuts it: %q", part, body)
		}
	}
}

// TestTheNameCapsAreDeclaredWhereTheyAreSaved ties maxSenderNameRunes to the
// concept that saves a sender's name, senderIdentity.fromName. The view token's
// size bound is a statement about the longest name a row can hold, so the two
// cannot be allowed to drift apart: a longer name in the concept with the old
// constant here would make the bound a lie.
func TestTheNameCapsAreDeclaredWhereTheyAreSaved(t *testing.T) {
	if got := conceptMaxLength(t, "senderIdentity", "fromName"); got != maxSenderNameRunes {
		t.Errorf("v1:campaigns:senderIdentity.fromName declares maxLength %d, want %d", got, maxSenderNameRunes)
	}
}

// conceptMaxLength reads the @maxLength a concept in the app's concepts.memql
// declares on a field, the way the engine builds it: through the concept
// parser, out of the JSON schema that validates every write. Zero means none.
func conceptMaxLength(t *testing.T, concept, field string) int {
	t.Helper()
	file, err := langparser.ParseFile(campaignsDSL(t, "concepts.memql"))
	if err != nil {
		t.Fatalf("parse the campaigns concepts: %v", err)
	}
	for _, def := range file.Definitions {
		decl, ok := def.(*langparser.ConceptDecl)
		if !ok || decl.Name != concept {
			continue
		}
		built, err := memorynodes.BuildConceptFromDecl(decl, "v1:campaigns:"+concept)
		if err != nil {
			t.Fatalf("build v1:campaigns:%s: %v", concept, err)
		}
		raw, err := built.DefinitionSchema()
		if err != nil {
			t.Fatalf("the schema of v1:campaigns:%s: %v", concept, err)
		}
		var schema struct {
			Properties map[string]struct {
				MaxLength int `json:"maxLength"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("read the schema of v1:campaigns:%s: %v", concept, err)
		}
		if _, declared := schema.Properties[field]; !declared {
			t.Fatalf("v1:campaigns:%s has no field %s", concept, field)
		}
		return schema.Properties[field].MaxLength
	}
	t.Fatalf("v1:campaigns:%s is not declared in concepts.memql", concept)
	return 0
}

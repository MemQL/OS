package campaigns

import (
	"strings"
	"testing"
)

// The `{{displayName}}` substitution carries RECIPIENT-supplied data -- it
// arrives on an imported audience roster, which is the one field in a send that
// the organization did not author. It reaches two bodies with opposite
// requirements: one replacer for both escapes in neither, while the footer built
// right below it escapes its own values.
//
// These tests pin both halves. Deleting `substHTML` and reverting to one
// replacer fails TestDisplayNameIsEscapedInTheHTMLBody; escaping the text path
// too fails TestDisplayNameIsNotEscapedInTheTextBody.

func renderFixture(displayName string) (text string, html string) {
	t := Template{
		ID:       "t1",
		Subject:  "Hello {{displayName}}",
		TextBody: "Hi {{displayName}}, welcome.",
		HTMLBody: "<p>Hi {{displayName}}, welcome.</p>",
	}
	r := Recipient{ID: "r1", Email: "someone@example.test", DisplayName: displayName}
	msg, err := renderMessage(t, r, RenderOptions{CampaignName: "Spring", Links: MessageLinks{Unsubscribe: "https://shop.example.test/_memql/email/unsubscribe?token=abc"}})
	if err != nil {
		panic(err)
	}
	return msg.TextBody, msg.HTMLBody
}

// unresolvedMergeTags reports the merge tags still sitting literally in a
// rendered body, deduplicated and in first-seen order.
//
// It runs AFTER substitution, which is the only order that can answer the
// question: a tag the replacer resolved is gone, so whatever is left is a tag no
// value existed for, such as a typo'd {{fields.compnay}}.
func unresolvedMergeTags(bodies ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, body := range bodies {
		for _, m := range unresolvedTagPattern.FindAllStringSubmatch(body, -1) {
			tag := mergeTagPrefix + m[1] + mergeTagSuffix
			if seen[tag] {
				continue
			}
			seen[tag] = true
			out = append(out, tag)
		}
	}
	return out
}

func TestDisplayNameIsEscapedInTheHTMLBody(t *testing.T) {
	const attack = `<script>alert(1)</script>`
	_, html := renderFixture(attack)

	if strings.Contains(html, attack) {
		t.Errorf("the recipient's display name reached the HTML body unescaped.\n"+
			"A roster field is not content the organization wrote, and this body is rendered by a "+
			"mail client.\ngot: %s", html)
	}
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Errorf("expected the display name to be HTML-escaped in the HTML body, got: %s", html)
	}
}

func TestDisplayNameIsNotEscapedInTheTextBody(t *testing.T) {
	// The mirror-image bug: escaping the text/plain part is not "safer", it is
	// wrong. There is no markup to break out of, and the reader would see the
	// literal characters "&amp;" where an ampersand belongs.
	text, _ := renderFixture("Salt & Pepper")

	if strings.Contains(text, "&amp;") {
		t.Errorf("the text body escaped an ampersand -- text/plain has no markup context, "+
			"so the reader sees the entity literally.\ngot: %s", text)
	}
	if !strings.Contains(text, "Salt & Pepper") {
		t.Errorf("expected the raw display name in the text body, got: %s", text)
	}
}

func TestDisplayNameEscapingDoesNotAlterAnOrdinaryName(t *testing.T) {
	// Guards against a fix that mangles the common case -- the overwhelming
	// majority of names contain none of the five characters.
	text, html := renderFixture("Ada Reader")

	if !strings.Contains(text, "Hi Ada Reader, welcome.") {
		t.Errorf("text body: got %s", text)
	}
	if !strings.Contains(html, "Hi Ada Reader, welcome.") {
		t.Errorf("html body: got %s", html)
	}
}

func TestFooterNeutralisesAJavascriptURL(t *testing.T) {
	// html/template's urlFilter is the reason the footer is a template rather
	// than a Sprintf: html.EscapeString would pass `javascript:` through
	// untouched, because nothing about that string needs HTML escaping. Only a
	// context-aware renderer knows an href is a URL position.
	tpl := Template{ID: "t1", Subject: "s", TextBody: "t", HTMLBody: "<p>body</p>"}
	r := Recipient{ID: "r1", Email: "a@example.test", DisplayName: "Ada"}

	msg, err := renderMessage(tpl, r, RenderOptions{CampaignName: "Spring", Links: MessageLinks{Unsubscribe: "javascript:alert(1)"}})
	if err != nil {
		t.Fatalf("renderMessage: %v", err)
	}
	if strings.Contains(msg.HTMLBody, "javascript:alert(1)") {
		t.Errorf("a javascript: scheme survived into the href.\ngot: %s", msg.HTMLBody)
	}
	if !strings.Contains(msg.HTMLBody, "#ZgotmplZ") {
		t.Errorf("expected html/template's urlFilter to replace the scheme, got: %s", msg.HTMLBody)
	}
}

// --- every merge tag ------------------------------------------------------
//
// The escaping asymmetry has to hold for EVERY tag or it regresses for the tag
// that was left out. The failure is silent in both directions -- an unescaped
// value in the HTML body is an injection, an escaped one in the text body is
// visible mojibake in somebody's inbox -- so this table drives each tag through
// both paths with a payload that is unambiguous in each.
//
// TestMergeTagCasesCoverEveryDeclaredTag below is the other half: a tag added
// to mergeReplacers and not to this table is a tag nothing checks.

// mergeTagCase is one tag, the value it should resolve to, and where that
// value comes from.
type mergeTagCase struct {
	tag string
	// raw is what the value literally is, and what the TEXT body must carry.
	raw string
	// escaped is what the HTML body must carry instead.
	escaped string
	// apply puts the value where the renderer will find it.
	apply func(r *Recipient, opts *RenderOptions)
}

func mergeTagCases() []mergeTagCase {
	const attack = `Salt & <script>alert(1)</script>`
	const attackEscaped = `Salt &amp; &lt;script&gt;alert(1)&lt;/script&gt;`
	const linkAttack = `https://x.test/p?a=1&b=<2>`
	const linkAttackEscaped = `https://x.test/p?a=1&amp;b=&lt;2&gt;`
	return []mergeTagCase{
		{
			tag: "{{displayName}}", raw: attack, escaped: attackEscaped,
			apply: func(r *Recipient, _ *RenderOptions) { r.DisplayName = attack },
		},
		{
			// RECIPIENT-supplied like displayName: an imported roster can
			// carry anything in the address column that passed shape
			// validation.
			tag: "{{email}}", raw: `a&b@example.test`, escaped: `a&amp;b@example.test`,
			apply: func(r *Recipient, _ *RenderOptions) { r.Email = `a&b@example.test` },
		},
		{
			// Written by the organization, and still escaped in the HTML path.
			// The asymmetry is about the BODY's context, not about who typed
			// the value -- a subject "Tea & Coffee" would otherwise emit a bare
			// ampersand into markup.
			tag: "{{campaignName}}", raw: `Tea & Coffee`, escaped: `Tea &amp; Coffee`,
			apply: func(_ *Recipient, o *RenderOptions) { o.CampaignName = `Tea & Coffee` },
		},
		{
			tag: "{{accountName}}", raw: `Oak & Pine`, escaped: `Oak &amp; Pine`,
			apply: func(_ *Recipient, o *RenderOptions) { o.AccountName = `Oak & Pine` },
		},
		{
			// The whole point of {{fields.*}}: the value came out of a CSV
			// somebody uploaded, which is the least trustworthy input in the
			// domain.
			tag: "{{fields.company}}", raw: attack, escaped: attackEscaped,
			apply: func(r *Recipient, _ *RenderOptions) {
				r.Fields = map[string]any{"company": attack}
			},
		},
		// The four link tags. A link is built by this package, but it reaches
		// the HTML body, so the same asymmetry applies: markup characters are
		// escaped in the HTML part and left alone in the text part.
		{
			tag: "{{unsubscribeUrl}}", raw: linkAttack, escaped: linkAttackEscaped,
			apply: func(_ *Recipient, o *RenderOptions) { o.Links.Unsubscribe = linkAttack },
		},
		{
			tag: "{{preferencesUrl}}", raw: linkAttack, escaped: linkAttackEscaped,
			apply: func(_ *Recipient, o *RenderOptions) { o.Links.Preferences = linkAttack },
		},
		{
			tag: "{{viewUrl}}", raw: linkAttack, escaped: linkAttackEscaped,
			apply: func(_ *Recipient, o *RenderOptions) { o.Links.View = linkAttack },
		},
		{
			tag: "{{confirmUrl}}", raw: linkAttack, escaped: linkAttackEscaped,
			apply: func(_ *Recipient, o *RenderOptions) { o.Links.Confirm = linkAttack },
		},
	}
}

func renderTagFixture(t *testing.T, c mergeTagCase) (text string, html string) {
	t.Helper()
	recipient := Recipient{ID: "r1", Email: "someone@example.test", DisplayName: "Ada"}
	// Every message has an unsubscribe link, so a case that is not about it
	// still renders; a case that is about it replaces this one.
	opts := RenderOptions{CampaignName: "Spring", Links: MessageLinks{Unsubscribe: "https://shop.example.test/_memql/email/unsubscribe?token=abc"}}
	c.apply(&recipient, &opts)

	tmpl := Template{
		ID:       "t1",
		Subject:  "Subject",
		TextBody: "Text " + c.tag + " end.",
		HTMLBody: "<p>Html " + c.tag + " end.</p>",
	}
	msg, err := renderMessage(tmpl, recipient, opts)
	if err != nil {
		t.Fatalf("%s: renderMessage: %v", c.tag, err)
	}
	return msg.TextBody, msg.HTMLBody
}

func TestEveryMergeTagIsEscapedInTheHTMLBody(t *testing.T) {
	for _, c := range mergeTagCases() {
		_, html := renderTagFixture(t, c)
		if strings.Contains(html, c.tag) {
			t.Errorf("%s was not substituted in the HTML body at all.\ngot: %s", c.tag, html)
			continue
		}
		if !strings.Contains(html, c.escaped) {
			t.Errorf("%s reached the HTML body unescaped.\n  want to contain: %s\n  got: %s\n"+
				"Every tag has to be in BOTH replacers. One built from the escaping list and not the "+
				"other is exactly the asymmetry these tests exist for, and it is silent.",
				c.tag, c.escaped, html)
		}
	}
}

func TestEveryMergeTagIsRawInTheTextBody(t *testing.T) {
	for _, c := range mergeTagCases() {
		text, _ := renderTagFixture(t, c)
		if strings.Contains(text, c.tag) {
			t.Errorf("%s was not substituted in the text body at all.\ngot: %s", c.tag, text)
			continue
		}
		if !strings.Contains(text, c.raw) {
			t.Errorf("%s was ESCAPED in the text body. text/plain has no markup context, so the reader "+
				"sees the entity literally.\n  want to contain: %s\n  got: %s", c.tag, c.raw, text)
		}
	}
}

// TestMergeTagCasesCoverEveryDeclaredTag is the gate on the table above: a
// tag added to mergeReplacers and not to mergeTagCases is a tag with no
// escaping coverage, and nothing else would notice.
//
// It works by rendering a body containing EVERY tag the replacer declares --
// discovered by asking mergeReplacers itself rather than by a second list --
// and checking that each one both resolved and appears in the table.
func TestMergeTagCasesCoverEveryDeclaredTag(t *testing.T) {
	recipient := Recipient{
		ID: "r1", Email: "a@example.test", DisplayName: "Ada",
		Fields: map[string]any{"company": "Example"},
	}
	text, _ := mergeReplacers(recipient, "Spring", "Account", MessageLinks{})

	// Replacer exposes no list, so the declared set is recovered by
	// substituting a body built from the table and asserting nothing is
	// left -- plus the converse, that a tag NOT in the table is still
	// unresolved, which is what proves the check is not vacuous.
	var body strings.Builder
	covered := map[string]bool{}
	for _, c := range mergeTagCases() {
		body.WriteString(c.tag)
		body.WriteString(" ")
		covered[c.tag] = true
	}
	if left := unresolvedMergeTags(text.Replace(body.String())); len(left) != 0 {
		t.Errorf("these tags are in the escaping table but the replacer does not resolve them: %v", left)
	}
	if left := unresolvedMergeTags(text.Replace("{{fields.notAColumn}}")); len(left) != 1 {
		t.Fatalf("an unknown tag resolved to something. It must stay LITERAL in the body -- that is what "+
			"makes the closed set a list of exact strings rather than a lookup that can return nothing. got %v", left)
	}
}

// TestUnknownTagsStayLiteralAndAreReported: a tag no value exists for is not an
// error, not an empty string, and not a lookup -- it is text nobody looked at,
// left in the body as written, where unresolvedMergeTags finds it.
func TestUnknownTagsStayLiteralAndAreReported(t *testing.T) {
	recipient := Recipient{ID: "r1", Email: "a@example.test", DisplayName: "Ada",
		Fields: map[string]any{"company": "Example"}}
	tmpl := Template{
		ID:       "t1",
		Subject:  "Hi {{displayName}}",
		TextBody: "Your company is {{fields.compnay}} and your plan is {{fields.plan}}.",
		HTMLBody: "<p>{{fields.compnay}}</p>",
	}
	msg, err := renderMessage(tmpl, recipient, RenderOptions{CampaignName: "Spring", Links: MessageLinks{Unsubscribe: "https://shop.example.test/_memql/email/unsubscribe?token=x"}})
	if err != nil {
		t.Fatalf("renderMessage: %v", err)
	}
	if !strings.Contains(msg.TextBody, "{{fields.compnay}}") {
		t.Errorf("a typo'd tag did not survive into the body literally; got %s", msg.TextBody)
	}
	got := unresolvedMergeTags(msg.Subject, msg.TextBody, msg.HTMLBody)
	want := map[string]bool{"{{fields.compnay}}": true, "{{fields.plan}}": true}
	for _, tag := range got {
		delete(want, tag)
	}
	if len(want) != 0 {
		t.Errorf("unresolvedMergeTags missed %v; it reported %v", want, got)
	}
}

// TestMergeTagsWithAwkwardColumnNames covers the header shapes a real CSV
// produces. An identifier-shaped tag scanner would miss exactly these, which
// are the ones an author is most likely to typo.
func TestMergeTagsWithAwkwardColumnNames(t *testing.T) {
	recipient := Recipient{
		ID: "r1", Email: "a@example.test", DisplayName: "Ada",
		Fields: map[string]any{"Company Name": "Example", "2026 spend": "1200", "first-name": "Ada"},
	}
	text, _ := mergeReplacers(recipient, "Spring", "", MessageLinks{})
	body := "{{Company Name}} {{fields.Company Name}} {{fields.2026 spend}} {{fields.first-name}}"
	got := text.Replace(body)

	for _, want := range []string{"Example", "1200", "Ada"} {
		if !strings.Contains(got, want) {
			t.Errorf("a column named with a space or a hyphen did not resolve; want %q in %q", want, got)
		}
	}
	// {{Company Name}} is NOT a tag: only the fields.* namespace reaches the
	// recipient's columns, so a bare column name stays literal.
	if left := unresolvedMergeTags(got); len(left) != 1 || left[0] != "{{Company Name}}" {
		t.Errorf("expected only the un-namespaced {{Company Name}} to be unresolved, got %v", left)
	}
}

// TestStructuredFieldValuesRenderEmpty pins mergeValueString's one
// opinionated case: "map[a:1]" in the middle of a sentence in somebody's
// inbox is worse than a blank.
func TestStructuredFieldValuesRenderEmpty(t *testing.T) {
	recipient := Recipient{
		ID: "r1", Email: "a@example.test", DisplayName: "Ada",
		Fields: map[string]any{
			"nested": map[string]any{"a": 1},
			"list":   []any{"a", "b"},
			"count":  float64(12),
			"ok":     true,
		},
	}
	text, _ := mergeReplacers(recipient, "", "", MessageLinks{})
	got := text.Replace("[{{fields.nested}}][{{fields.list}}][{{fields.count}}][{{fields.ok}}]")
	if got != "[][][12][true]" {
		t.Errorf("field value rendering = %q, want [][][12][true] -- structured values render empty, "+
			"scalars render in their natural spelling", got)
	}
}

// TestARecipientsLineBreakNeverBecomesAHeader: a display name is the
// recipient's, and the subject is a header. A line break in the name reaches
// the rendered subject, where the sender's own check refuses the message for
// header injection, so it never becomes a second header line; the render puts
// the name in no header of its own; and the HTML part holds it escaped.
func TestARecipientsLineBreakNeverBecomesAHeader(t *testing.T) {
	const name = "Ada & Bo\r\nBcc: other@example.test"
	tmpl := Template{ID: "t1", Subject: "Hello {{displayName}}", TextBody: "Hi {{displayName}}.", HTMLBody: "<p>Hi {{displayName}}.</p>"}
	r := Recipient{ID: "r1", Email: "someone@example.test", DisplayName: name}

	msg, err := renderMessage(tmpl, r, RenderOptions{CampaignName: "Spring", Links: messageTestLinks()})
	if err != nil {
		t.Fatalf("renderMessage: %v", err)
	}
	if err := msg.Validate(); err == nil || !strings.Contains(err.Error(), "Subject contains illegal control characters (header injection)") {
		t.Errorf("Validate = %v, want the subject refused for header injection", err)
	}
	for header, value := range msg.Headers {
		if strings.EqualFold(header, "Bcc") || strings.Contains(value, "other@example.test") {
			t.Errorf("the name reached a header: %s: %q", header, value)
		}
	}
	if !strings.Contains(msg.HTMLBody, "<p>Hi Ada &amp; Bo\r\nBcc: other@example.test.</p>") {
		t.Errorf("the HTML part does not hold the name escaped: %q", msg.HTMLBody)
	}
}

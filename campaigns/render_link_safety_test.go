package campaigns

import "testing"

// TestRecipientLinksCannotEscapeThroughTemplateContexts: a recipient's own link
// is the whole address of a link, or text that stands alone. Anywhere else (an
// attribute, a link's words, a comment, a style, part of another address) the
// signed URL it becomes would reach another host.
func TestRecipientLinksCannotEscapeThroughTemplateContexts(t *testing.T) {
	for _, body := range []string{
		`<a href="https://elsewhere.example.test/?token={{confirmUrl}}">Confirm</a>`,
		`<img src="{{preferencesUrl}}">`,
		`<a href="https://elsewhere.example.test">{{viewUrl}}</a>`,
		`<p>https://elsewhere.example.test/?q=<em>{{unsubscribeUrl}}</em></p>`,
		`<p>{{viewUrl}}<em>.elsewhere.example.test</em></p>`,
		`<style>p{background:url({{viewUrl}})}</style>`,
		`<!-- {{confirmUrl}} -->`,
	} {
		t.Run(body, func(t *testing.T) {
			if err := validateRecipientLinkLocations(Template{HTMLBody: body}); err == nil {
				t.Fatal("unsafe recipient link admitted")
			}
		})
	}
	for _, body := range []string{`<p>Confirm: <a href="{{confirmUrl}}">Confirm subscription</a></p>`, `<p>View ({{viewUrl}}).</p>`, `<p>Preferences: {{preferencesUrl}}.</p>`} {
		if err := validateRecipientLinkLocations(Template{HTMLBody: body}); err != nil {
			t.Errorf("safe body refused: %s: %v", body, err)
		}
	}
	if err := validateRecipientLinkLocations(Template{TextBody: `https://elsewhere.example.test/?q={{viewUrl}}`}); err == nil {
		t.Fatal("plain-text token exfiltration admitted")
	}
}

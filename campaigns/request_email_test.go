package campaigns

import (
	"strings"
	"testing"
)

func aRequestTemplate() Template {
	return Template{Status: "ready", Purpose: purposeTransactional, Subject: "Your terms, {{fields.companyName}}",
		TextBody: "Hello {{fields.applicantName}}. Read them: {{fields.termsUrl}}",
		HTMLBody: `<p>Hello {{fields.applicantName}}. <a href="{{fields.termsUrl}}">Read them</a></p>`}
}

func requestFields() map[string]string {
	return map[string]string{"companyName": "A & B", "applicantName": "<b>{{fields.termsUrl}}</b>", "termsUrl": "https://shop.example.test/t?t=a&b=c"}
}

// A value is text wherever it stands: escaped in the HTML part, and never read as
// a tag, whatever a stranger typed.
func TestARequestEmailIsFilledInOnce(t *testing.T) {
	msg, err := aRequestTemplate().RequestEmail(requestFields(), "termsUrl")
	if err != nil {
		t.Fatal(err)
	}
	if msg.Subject != "Your terms, A & B" || msg.TextBody != "Hello <b>{{fields.termsUrl}}</b>. Read them: https://shop.example.test/t?t=a&b=c" ||
		msg.HTMLBody != `<p>Hello &lt;b&gt;{{fields.termsUrl}}&lt;/b&gt;. <a href="https://shop.example.test/t?t=a&amp;b=c">Read them</a></p>` {
		t.Fatalf("filled in as %q, %q and %q", msg.Subject, msg.TextBody, msg.HTMLBody)
	}
	if len(msg.Headers) != 0 || strings.Contains(strings.ToLower(msg.TextBody), "unsubscribe") {
		t.Fatalf("a message about one person's request carries a list's marks: %v", msg.Headers)
	}
}

func TestATemplateThatIsNotFitForARequestIsRefused(t *testing.T) {
	for says, change := range map[string]func(*Template){
		"not a transactional": func(t *Template) { t.Purpose = "marketing" },
		"not published":       func(t *Template) { t.Status = "draft" },
		"a subject and a":     func(t *Template) { t.TextBody = " " },
		"{{fields.other}}":    func(t *Template) { t.TextBody += "{{fields.other}}" },
		"{{unsubscribeUrl}}":  func(t *Template) { t.HTMLBody += "{{unsubscribeUrl}}" },
		"{{displayName}}":     func(t *Template) { t.Preheader = "{{displayName}}" },
		"in each of its":      func(t *Template) { t.HTMLBody = "<p>Hello</p>" },
		"in the body of the":  func(t *Template) { t.Subject = "{{fields.termsUrl}}" },
	} {
		template := aRequestTemplate()
		change(&template)
		_, err := template.RequestEmail(requestFields(), "termsUrl")
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("the error is %v, want one that says %q", err, says)
		} else if strings.Contains(err.Error(), "t=a&b=c") {
			t.Errorf("a refusal holds the link: %v", err)
		}
	}
}

// A link to a site opens where the organization's emails do when that is the same
// site, at the site's own hostname otherwise, and nowhere once it is not served.
func TestTheHostOfALinkToASite(t *testing.T) {
	for _, tc := range []struct{ name, account, site, chosen, want, refused string }{
		{"the host chosen for this site", "self", "s1", "s1", "www.shop.example", ""},
		{"a host chosen for another site", "self", "s2", "s1", "other.example.test", ""},
		{"no host chosen", "self", "s1", "", "shop.example.test", ""},
		{"another organization's site", "self", "s3", "", "", "s3"},
		{"a draft", "self", "s4", "", "", "not live"},
		{"a site nobody has", "self", "s9", "", "", "s9"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lw := newLinkHostWorld(t)
			if tc.chosen != "" {
				answerEmailLinks(t, lw.engine.fakeEngine, "self", tc.chosen, "www.shop.example")
			}
			host, refused, err := lw.w.SiteLinkHost(ownerCall(), tc.account, tc.site)
			if err != nil || host != tc.want || (refused == "") != (tc.refused == "") || !strings.Contains(refused, tc.refused) {
				t.Fatalf("answered %q, %q, %v; want %q, %q", host, refused, err, tc.want, tc.refused)
			}
			linkHostReadsAsTheInstance(t, lw.engine.fakeEngine)
		})
	}
	for name, fail := range linkHostReadFailures() {
		lw := newLinkHostWorld(t)
		answerEmailLinks(t, lw.engine.fakeEngine, "self", "s1", "www.shop.example")
		fail(lw)
		if host, refused, err := lw.w.SiteLinkHost(ownerCall(), "self", "s1"); err == nil || refused != "" || host != "" {
			t.Errorf("with a failed read of %s it answered %q, %q, %v", name, host, refused, err)
		}
	}
}

package campaigns

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MemQL/OS/email"
)

// content.go -- what a template holds: the email as its four parts and the
// rules each part keeps; what keeps the email from being sent as it is (its
// issues); and the merge tags a send fills in.

// templateContent is the email a template holds, as it is sent: a subject, a
// preheader (the line an inbox shows after the subject), and the plain-text
// and HTML bodies. The HTML is the author's, kept byte for byte as written.
type templateContent struct{ Subject, Preheader, TextBody, HTMLBody string }

// contentParts are the parts of a template's content, in the order they are
// checked.
var contentParts = []string{"subject", "preheader", "textBody", "htmlBody"}

const (
	// maxSubjectBytes is one header line.
	maxSubjectBytes   = 998
	maxPreheaderChars = 200
	// maxFieldNameChars is how much of a field nobody declared a refusal
	// quotes.
	maxFieldNameChars = 60
)

// parseContent reads the content of a save: the four parts, each text (a part
// sent as null is no text). A field the content does not have is refused by
// name, the first in sorted order; then a part that is not text, in the order
// of contentParts; then the first rule a part breaks: the subject is one
// nonempty line that fits a header, the preheader one line of at most 200
// characters, and the plain-text body is not empty. An HTML body is optional.
func parseContent(content map[string]any) (templateContent, error) {
	var unknown []string
	for key := range content {
		if !slices.Contains(contentParts, key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return templateContent{}, refusal("unknown field " + strconv.Quote(clipFieldName(unknown[0])))
	}
	parts := make(map[string]string, len(contentParts))
	for _, key := range contentParts {
		switch value := content[key].(type) {
		case nil:
		case string:
			parts[key] = value
		default:
			return templateContent{}, refusal(key + " must be text")
		}
	}
	c := templateContent{Subject: parts["subject"], Preheader: parts["preheader"], TextBody: parts["textBody"], HTMLBody: parts["htmlBody"]}
	if strings.TrimSpace(c.Subject) == "" || strings.IndexFunc(c.Subject, unicode.IsControl) >= 0 || len(c.Subject) > maxSubjectBytes {
		return templateContent{}, refusal("email subject must be a nonempty single line under 999 bytes")
	}
	if utf8.RuneCountInString(c.Preheader) > maxPreheaderChars || strings.IndexFunc(c.Preheader, unicode.IsControl) >= 0 {
		return templateContent{}, refusal("the preheader must be one line of at most 200 characters")
	}
	if strings.TrimSpace(c.TextBody) == "" {
		return templateContent{}, refusal("email needs a plain-text body")
	}
	return c, nil
}

// clipFieldName is a field's name cut to maxFieldNameChars characters, for a
// refusal that quotes it.
func clipFieldName(name string) string {
	n := 0
	for i := range name {
		if n == maxFieldNameChars {
			return name[:i] + "..."
		}
		n++
	}
	return name
}

// Issue is one thing that keeps an email from being sent as it is, with the
// sentence a person reads about it. A save lists every issue; publishing is
// refused while any remains.
type Issue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// The issue codes.
const (
	IssueImageUnavailable   = "image_unavailable"    // a picture a send cannot embed
	IssueEmailTooLarge      = "email_too_large"      // more HTML than a send takes, its pictures embedded
	IssueUnsubscribePresent = "unsubscribe_present"  // {{unsubscribeUrl}} or {{preferencesUrl}} in a transactional email
	IssueViewLinkPresent    = "view_link_present"    // {{viewUrl}} in a transactional email
	IssueConfirmLinkPresent = "confirm_link_present" // {{confirmUrl}} in a transactional email
)

// sendLimit is the most HTML a send takes: the limit of
// email.RewriteImageSources, which every send's pictures pass through.
const sendLimit = 2 << 20

// TooLargeMessage is the sentence for an email that is more than a send takes
// (IssueEmailTooLarge).
const TooLargeMessage = "This email is larger than 2 MiB once its pictures are embedded. Use fewer or smaller pictures."

const (
	// UnsubscribePresentMessage is the unsubscribe_present issue's sentence.
	UnsubscribePresentMessage = "A message about one person's own request carries no unsubscribe link. Remove it."
	// ViewLinkPresentMessage is the view_link_present issue's sentence.
	ViewLinkPresentMessage = "A message about one person's own request has no web copy. Remove the view-in-browser link."
	// ConfirmLinkPresentMessage is the confirm_link_present issue's sentence.
	ConfirmLinkPresentMessage = "A message about one person's own request has nothing to confirm. Remove the confirmation link."
)

// contentIssues are what keeps the email from being sent as it is, judged by
// the template's purpose; an empty list, never nil, when there are none. An
// email larger than a send takes is that one issue, since its pictures are
// never looked at; otherwise a picture a send cannot embed is one. A template
// about one person's own request (transactional) also has an issue for each
// kind of list link it carries.
func contentIssues(c templateContent, purpose string) []Issue {
	issues := []Issue{}
	if len(c.HTMLBody) > sendLimit {
		issues = append(issues, Issue{Code: IssueEmailTooLarge, Message: TooLargeMessage})
	} else if _, _, err := email.ExtractImages(c.HTMLBody); err != nil {
		issues = append(issues, Issue{Code: IssueImageUnavailable, Message: "A picture in this email cannot be sent: " + err.Error()})
	}
	if purpose == purposeTransactional {
		issues = append(issues, TransactionalLinkIssues(c.Subject, c.Preheader, c.TextBody, c.HTMLBody)...)
	}
	return issues
}

// transactionalLinks are the engine's links a message about one person's own
// request cannot carry, in the order their issues are told: it is sent to no
// list (so nothing to unsubscribe from or manage), keeps no web copy and asks
// nothing to be confirmed. Each tag allows spaces inside the braces: a tag a
// person wrote is a tag they meant, filled or not.
var transactionalLinks = []struct {
	code, message string
	tag           *regexp.Regexp
}{
	{IssueUnsubscribePresent, UnsubscribePresentMessage, regexp.MustCompile(`\{\{\s*(unsubscribeUrl|preferencesUrl)\s*\}\}`)},
	{IssueViewLinkPresent, ViewLinkPresentMessage, regexp.MustCompile(`\{\{\s*viewUrl\s*\}\}`)},
	{IssueConfirmLinkPresent, ConfirmLinkPresentMessage, confirmTag},
}

// confirmTag is the confirmation link as a person wrote it.
var confirmTag = regexp.MustCompile(`\{\{\s*confirmUrl\s*\}\}`)

// TransactionalLinkIssues answers, for a message about one person's own
// request, an issue for each kind of engine link it cannot carry that is in any
// of parts: at most one per kind, always in the same order. It is the one
// judgment of which links those are and what is said of each.
func TransactionalLinkIssues(parts ...string) []Issue {
	var out []Issue
	for _, link := range transactionalLinks {
		for _, part := range parts {
			if link.tag.MatchString(part) {
				out = append(out, Issue{Code: link.code, Message: link.message})
				break
			}
		}
	}
	return out
}

// mergeTagPrefix and mergeTagSuffix delimit a merge tag. Named because the
// tag scanner has to look for the same delimiters a send's replacer writes,
// and two spellings of "{{" is how a reporter comes to disagree with the thing
// it reports on.
const (
	mergeTagPrefix = "{{"
	mergeTagSuffix = "}}"

	// mergeFieldsPrefix is the one namespaced tag family: {{fields.<key>}}
	// resolves against the recipient's own imported columns.
	mergeFieldsPrefix = "fields."
)

// The four link tags. Each resolves to the message's own link of that name,
// and renders empty when the message was not given one.
const (
	tagUnsubscribeURL = "unsubscribeUrl"
	tagPreferencesURL = "preferencesUrl"
	tagViewURL        = "viewUrl"
	tagConfirmURL     = "confirmUrl"
)

// unresolvedTagPattern finds anything shaped like a merge tag. Deliberately
// permissive about what may sit between the braces: an imported column can be
// called "Company Name" or "2026 spend", so a tag naming one contains a space
// or a digit-leading segment, and an identifier-shaped pattern would miss
// exactly the typos this exists to catch. Bounded so a stray "{{" in a body
// cannot make the scanner walk the whole message as one match.
var unresolvedTagPattern = regexp.MustCompile(`\{\{([^{}\r\n]{1,120}?)\}\}`)

// knownMergeTags are exactly the tags a send fills besides fields.<key>.
var knownMergeTags = map[string]bool{
	"displayName": true, "email": true, "campaignName": true, "accountName": true,
	tagUnsubscribeURL: true, tagPreferencesURL: true, tagViewURL: true, tagConfirmURL: true,
}

// UnknownMergeTags reports the {{...}} tags in the bodies that no send fills
// in, deduplicated in first-seen order. A tag is known by its name alone, so
// it needs no recipient and can gate publishing. A send fills fields.<key>
// with the key as it is written, so a key with space around it is a tag no
// send fills.
func UnknownMergeTags(bodies ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, body := range bodies {
		for _, m := range unresolvedTagPattern.FindAllStringSubmatch(body, -1) {
			name := m[1]
			key, field := strings.CutPrefix(name, mergeFieldsPrefix)
			if knownMergeTags[name] || field && key != "" && strings.TrimSpace(key) == key {
				continue
			}
			tag := mergeTagPrefix + name + mergeTagSuffix
			if !seen[tag] {
				seen[tag] = true
				out = append(out, tag)
			}
		}
	}
	return out
}

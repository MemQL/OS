package campaigns

// request_email.go -- an organization's own email about one person's own request
// (a transactional template), filled in for an app that sends it: the message, and
// the host its links open on. Nothing here sends, and a list never takes this
// path: such a message carries no unsubscribe.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/email"
)

// RequestEmail is the template filled in with the values of fields, each by its
// {{fields.NAME}} tag, as text in the text part and escaped in the HTML part.
//
// It is strict where a list's render is not, since the message is one person's
// and nobody previews it: the template is transactional and published, and every
// tag in it is one of fields. link, when there is one, names the field that holds
// the person's private link: each part shows it, and the subject and the preheader
// do not, which mail systems keep in their logs. An error is a sentence for
// whoever chose the template, and never holds a value.
func (t Template) RequestEmail(fields map[string]string, link string) (email.Message, error) {
	switch {
	case !t.Transactional():
		return email.Message{}, errors.New("the template is not a transactional one")
	case t.Status != "ready":
		return email.Message{}, errors.New("the template is not published")
	case strings.TrimSpace(t.Subject) == "" || strings.TrimSpace(t.TextBody) == "":
		return email.Message{}, errors.New("the template needs a subject and a text part")
	}
	for _, part := range []string{t.Subject, t.Preheader, t.TextBody, t.HTMLBody} {
		for _, tag := range unresolvedTagPattern.FindAllStringSubmatch(part, -1) {
			key, field := strings.CutPrefix(tag[1], mergeFieldsPrefix)
			if _, filled := fields[key]; !field || !filled {
				return email.Message{}, fmt.Errorf("the template holds %s, which this email does not fill in", tag[0])
			}
		}
	}
	if tag := mergeTagPrefix + mergeFieldsPrefix + link + mergeTagSuffix; link != "" {
		if !strings.Contains(t.TextBody, tag) || t.HTMLBody != "" && !strings.Contains(t.HTMLBody, tag) {
			return email.Message{}, fmt.Errorf("the template does not show the link %s in each of its parts", tag)
		}
		if strings.Contains(t.Subject+t.Preheader, tag) {
			return email.Message{}, fmt.Errorf("the link %s belongs in the body of the template alone", tag)
		}
	}
	raw, escaped := make([]string, 0, 2*len(fields)), make([]string, 0, 2*len(fields))
	for key, value := range fields {
		tag := mergeTagPrefix + mergeFieldsPrefix + key + mergeTagSuffix
		raw, escaped = append(raw, tag, value), append(escaped, tag, htmlEscape(value))
	}
	text := strings.NewReplacer(raw...)
	return email.Message{Subject: text.Replace(t.Subject), TextBody: text.Replace(t.TextBody),
		HTMLBody: strings.NewReplacer(escaped...).Replace(t.HTMLBody)}, nil
}

// SiteLinkHost is the host a link to one of the organization's sites opens on:
// the one the organization chose for its emails when it is that site's
// (campaignSetLinkHost), and the site's own hostname otherwise. refused says why
// the site is served at neither; a failed read is an error, never a refusal.
func (w *Worker) SiteLinkHost(ctx context.Context, account, siteID string) (host, refused string, err error) {
	links, refused, err := w.linkHost(ctx, account)
	if err != nil {
		return "", "", err
	}
	if refused == "" && links.SiteID == bare(siteID) {
		return links.Hostname, "", nil
	}
	instance, err := asInstance(ctx, "links")
	if err != nil {
		return "", "", err
	}
	rows, err := w.store.serverRows(instance, "siteById", map[string]any{"siteId": sites.SiteConcept + ":" + bare(siteID)})
	if err != nil {
		return "", "", err
	}
	if len(rows) != 1 {
		return "", fmt.Sprintf(noSuchSite, bare(siteID)), nil
	}
	host = str(rows[0], "hostname")
	serving, err := w.servesSite(ctx, account, siteID, host)
	if err != nil || serving.Reason != "" {
		return "", serving.Message, err
	}
	return host, "", nil
}

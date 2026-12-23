package campaigns

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/MemQL/OS/email"
)

// engagement.go -- what the provider reports of a tracked newsletter: that a
// message was opened, or a link of it followed (email.EngagementReport). Only
// totals are kept: a row for each message and kind, under an id that names
// nobody.

const engagementConcept = "v1:campaigns:newsletterEngagement"

// emailPagePrefix begins the path of every email page: a person who
// unsubscribes or changes a preference followed no link of the newsletter.
var emailPagePrefix = strings.TrimSuffix(UnsubscribePath, "unsubscribe")

// ApplyEngagement counts one report. The delivery's row says which newsletter
// the message is of; one of no newsletter, or a test, is counted nowhere. A
// row not written yet answers email.ErrDeliveryNotRecorded, so the report
// comes again.
func (w *Worker) ApplyEngagement(ctx context.Context, r email.EngagementReport) error {
	if r.DeliveryID == "" {
		return nil
	}
	row, err := w.store.reportedDeliveryByID(ctx, r.DeliveryID)
	if err != nil {
		return err
	}
	if row == nil {
		return fmt.Errorf("campaigns: %w", email.ErrDeliveryNotRecorded)
	}
	account, journey := bare(r.AccountID), bare(str(row, "journeyId"))
	if account == "" || bare(str(row, "accountId")) != account {
		return errDeliveryReportMismatch
	}
	if link, err := url.Parse(r.Link); journey == "" || err == nil && strings.HasPrefix(link.Path, emailPagePrefix) {
		return nil
	}
	instance, err := asInstance(ctx, "deliveries")
	if err != nil {
		return err
	}
	id := sha256Hex("campaign-engagement\x00" + r.MessageID + "\x00" + r.Kind)
	return detachedWrite(instance, func(write context.Context) error {
		return w.store.write(write, "recordNewsletterEngagement", id, account, map[string]any{
			"engagementId": id, "accountId": accountRef(account), "journeyId": journey, "kind": r.Kind,
		})
	})
}

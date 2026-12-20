package campaigns

// delivery_report.go -- what a provider's delivery report records here, once
// the email app matched it with its send receipt (email.FeedbackHandler): the
// provider's outcome on the delivery's row and, for a bounce or the provider's
// own suppression, the organization's opt-out of the mailbox as a hard bounce.
// Nothing is mailed, and no run, person, consent or list changes.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

// hardBounceNote is the note of an opt-out a delivery report records: fixed,
// never the provider's own text.
const hardBounceNote = "The email provider reported that the mailbox bounced, or that it suppressed the mailbox."

// errDeliveryReportMismatch is a delivery row that is not about the report's
// organization or address.
var errDeliveryReportMismatch = fmt.Errorf("campaigns: the delivery row is not the one the delivery report is about: %w", email.ErrReportUnmatched)

// hardDeliveryReport says whether a provider's status says the mailbox takes
// no mail: a bounce, or the provider's own suppression of it.
func hardDeliveryReport(status string) bool { return status == "bounced" || status == "suppressed" }

// HoldDelivery takes, in one hold, the locks a report's writes are made under,
// before its receipt's: the send's, which every write about the send takes
// (singleSendLock of the receipt its intent names), and for a bounce or a
// suppression the mailbox's in the organization, which every writer of the
// mailbox's opt-out takes (mailboxDigestLock). A send that keeps no receipt
// here takes only the mailbox's; a report that needs neither takes no hold.
func (w *Worker) HoldDelivery(ctx context.Context, r email.DeliveryReport) (email.DeliveryGate, error) {
	var keys []string
	if receipt, ok := strings.CutPrefix(r.Intent, singleSendIntent("")); ok && receipt != "" {
		keys = append(keys, singleSendLock(receipt))
	}
	if digest := EmailDigest(r.Recipient); hardDeliveryReport(r.Status) && bare(r.AccountID) != "" && digest != "" {
		keys = append(keys, mailboxDigestLock(bare(r.AccountID), digest))
	}
	if len(keys) == 0 {
		return nil, nil
	}
	if w.hold == nil {
		return nil, errors.New("campaigns: write coordination is unavailable")
	}
	hold, err := w.hold(ctx, keys...)
	if err != nil {
		return nil, err
	}
	return hold, nil
}

// ApplyDelivery records a report that changed its receipt's outcome, under
// the locks HoldDelivery took and the receipt's, each write asking the report
// whether they are still held. A bounce or a suppression first records the
// organization's opt-out of the mailbox, unless an opt-out that blocks every
// message is already there. Then the delivery's row, read fresh as the
// instance, must be the report's organization's and address's, and records the
// provider's status and the attempt's time unless it says so already. A row
// not written yet answers email.ErrDeliveryNotRecorded, after the opt-out, so
// the report comes again; a send that keeps no row has none to record.
func (w *Worker) ApplyDelivery(ctx context.Context, r email.DeliveryReport) error {
	account, digest := bare(r.AccountID), EmailDigest(r.Recipient)
	if account == "" || digest == "" || r.Held == nil {
		return errors.New("campaigns: a delivery report needs its organization, its recipient and its locks")
	}
	if hardDeliveryReport(r.Status) {
		if err := w.suppressBouncedMailbox(ctx, r, account, digest); err != nil {
			return err
		}
	}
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
	if bare(str(row, "accountId")) != account || EmailDigest(str(row, "email")) != digest {
		return errDeliveryReportMismatch
	}
	at := r.At.UTC()
	if str(row, "providerStatus") == r.Status && templateTime(row["providerAt"]).Equal(at) {
		return nil
	}
	values := map[string]any{
		"deliveryId": r.DeliveryID, "providerStatus": r.Status, "providerAt": at.Format(time.RFC3339Nano),
		"versionTime": memql.VersionTimeAfter(templateTime(row["createdAt"]), w.nowUTC()).Format(time.RFC3339Nano),
	}
	if err := r.Held(ctx); err != nil {
		return err
	}
	return detachedWrite(ctx, func(write context.Context) error {
		return w.store.recordProviderDelivery(write, r.DeliveryID, account, values)
	})
}

// suppressBouncedMailbox records the organization's opt-out of the mailbox as
// a hard bounce, with the address's domain and hardBounceNote. An opt-out that
// already blocks every message, a complaint's, an operator's or a bounce's, is
// kept as it is, so a report sent again writes nothing; an unsubscribe, which
// stops only a list's mail, becomes the bounce.
func (w *Worker) suppressBouncedMailbox(ctx context.Context, r email.DeliveryReport, account, digest string) error {
	stored, err := w.store.organizationSuppression(ctx, account, digest)
	if err != nil {
		return err
	}
	if stored != nil && str(stored, "liftedAt") == "" && blocksATransactionalMessage(str(stored, "reason")) {
		return nil
	}
	if err := r.Held(ctx); err != nil {
		return err
	}
	return detachedWrite(ctx, func(write context.Context) error {
		return w.store.RecordOrganizationSuppression(write, account, digest, "hard_bounce", EmailDomain(r.Recipient), hardBounceNote)
	})
}

// deliveryReportRoutes are the receiver's routes on a node of nodeType. They
// are served on the sites node alone, public, at the interface's host, which
// the sign-in node's base URL names (identity.ShellHomeURL), as fleet's
// machine API is: the API node serves no public route, and its signed-in
// routes take only an instance session, which Event Grid's static Bearer is
// not. Every method reaches the receiver, which answers 405 to all but POST:
// GET would otherwise reach the interface's pages, and any other method the
// node's sign-in check. Each method is a pattern of its own (GET's takes HEAD
// too), as one pattern for every method would conflict with the interface's
// GET of its host's root. A sites node that cannot name the interface's host
// serves none, and why says so, as the interface's page does: the receiver
// never stops a node from starting.
func deliveryReportRoutes(nodeType, identityBaseURL string, handler http.Handler) (routes []app.Route, why string) {
	if nodeType != "sites" {
		return nil, ""
	}
	home, err := url.Parse(identity.ShellHomeURL("", identityBaseURL))
	if err != nil || home.Hostname() == "" {
		return nil, "MEMQL_IDENTITY_BASE_URL names no interface host, such as https://identity.example.com"
	}
	if _, err := memql.CanonicalHostname(home.Hostname()); err != nil {
		return nil, "the interface host MEMQL_IDENTITY_BASE_URL names is not a hostname"
	}
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete,
		http.MethodOptions, http.MethodTrace, http.MethodConnect} {
		routes = append(routes, app.Route{Pattern: method + " " + home.Hostname() + email.FeedbackPath, Surface: app.Public, Handler: handler})
	}
	return routes, ""
}

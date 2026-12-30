package email

// feedback.go -- the receiver of the delivery reports Azure Event Grid posts
// for the instance's ACS resource. A batch is taken only from the subscription
// the owner configured (FeedbackSecret): its secret bearer, its account, its
// subscription's name and its resource. Each report is matched with the send
// receipt of the message it names, and records what became of the delivery
// there and, through the outcomes the wiring gives (FeedbackOutcomes), on the
// delivery's row and the mailbox's opt-out. A report that cannot be recorded
// yet is answered 503 with Retry-After, and Event Grid sends it again.

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MemQL/Engine/component/memql"
)

// FeedbackPath is the path Event Grid posts the resource's delivery reports
// to.
const FeedbackPath = "/email/events/azure"

// FeedbackSecret is the instance secret the receiver is sealed in: one JSON
// object of the account its reports are matched in, the secret Event Grid
// sends as its bearer, the subscription's name and the resource's id
// (feedbackReceiver). A cleared receiver is an empty object, which takes
// nothing.
const FeedbackSecret = "EMAIL_ACS_FEEDBACK"

const (
	azureDeliveryEvent   = "Microsoft.Communication.EmailDeliveryReportReceived"
	azureEngagementEvent = "Microsoft.Communication.EmailEngagementTrackingReportReceived"
	azureValidationEvent = "Microsoft.EventGrid.SubscriptionValidationEvent"
	// feedbackBodyLimit is the largest batch taken; Event Grid's own is 1 MB.
	feedbackBodyLimit = 1 << 20
	// feedbackBatchLimit is the most events a batch may hold: Event Grid's own
	// largest batch.
	feedbackBatchLimit = 5000
	// feedbackRetryAfter is the Retry-After of a report to be sent again.
	feedbackRetryAfter = "15"
	// feedbackRequestLimit bounds the work of one batch, below the 30 s Event
	// Grid waits for an answer.
	feedbackRequestLimit = 25 * time.Second
	// feedbackWriteLimit bounds the receipt's write, made on a context the
	// request's end does not cut, so a write once started finishes under the
	// receipt's lock.
	feedbackWriteLimit = 10 * time.Second
)

// ErrDeliveryNotRecorded is what an outcome answers for a report about a
// delivery whose row is not written yet. The report is answered 503, and
// applied again when Event Grid sends it again.
var ErrDeliveryNotRecorded = errors.New("email: the delivery the report is about is not recorded yet")

// ErrReportUnmatched is what a report that can never be applied answers: no
// send receipt holds its message, or what it names is another organization's
// or address's. The report is set aside: answered 204, and not sent again.
var ErrReportUnmatched = errors.New("email: the delivery report matches nothing it could be applied to")

var (
	errReceiptUnavailable = errors.New("email: the send receipts cannot be searched by message")
	errReceiverUnreadable = errors.New("email: the configured receiver cannot be read")
	errReceiptMissing     = fmt.Errorf("email: no send receipt holds the report's message: %w", ErrReportUnmatched)
	errReceiptAmbiguous   = fmt.Errorf("email: more than one send receipt holds the report's message: %w", ErrReportUnmatched)
	errReportMismatch     = fmt.Errorf("email: the delivery report does not match its send receipt: %w", ErrReportUnmatched)
)

// The causes of an event or a report set aside, as the log names them.
const (
	asideInvalidEvent = iota
	asideForeignEvent
	asideReceiptMissing
	asideReceiptAmbiguous
	asideReceiptMismatch
	asideDeliveryMismatch
)

var asideCauses = [...]string{"invalid_event", "foreign_event", "receipt_missing", "receipt_ambiguous", "receipt_mismatch", "delivery_mismatch"}

// unmatchedCause is the cause of a report that can never be applied, and
// false for one that may be applied when it is sent again.
func unmatchedCause(err error) (int, bool) {
	switch {
	case errors.Is(err, errReceiptMissing):
		return asideReceiptMissing, true
	case errors.Is(err, errReceiptAmbiguous):
		return asideReceiptAmbiguous, true
	case errors.Is(err, errReportMismatch):
		return asideReceiptMismatch, true
	case errors.Is(err, ErrReportUnmatched):
		return asideDeliveryMismatch, true
	}
	return 0, false
}

// DeliveryReport is one authenticated delivery report, matched with the
// receipt of the send it is about, as its outcomes apply it: the account the
// receipt was kept in, the delivery row and the intent the send named, the
// report's recipient, its status (azureDeliveryStatus) and the time of the
// attempt it reports. The recipient is the report's own, whose digest is the
// receipt's: it is held for the call alone, never stored. Held says whether
// every lock the report is applied under is still held; a write made for it
// asks Held right before.
type DeliveryReport struct {
	AccountID, DeliveryID, Intent, Recipient, Status string
	At                                               time.Time
	Held                                             func(context.Context) error
}

// DeliveryGate is a hold of locks: whether they are still held, and their
// release.
type DeliveryGate interface {
	Verify(context.Context) error
	Release()
}

// FeedbackOutcomes records what a delivery report says outside its receipt.
// HoldDelivery takes the locks its writes are made under, before the
// receipt's own lock is taken, as a send takes them; a nil gate holds none.
// ApplyDelivery records a report that changes the receipt's outcome, under
// both; its error leaves the receipt as it was, and the report is answered 503
// to be sent again, so it must apply a report it already applied as a no-op.
type FeedbackOutcomes interface {
	HoldDelivery(ctx context.Context, report DeliveryReport) (DeliveryGate, error)
	ApplyDelivery(ctx context.Context, report DeliveryReport) error
	// ApplyEngagement counts an opened message or a followed link once,
	// however often either is reported.
	ApplyEngagement(ctx context.Context, report EngagementReport) error
}

// EngagementReport is one authenticated report that a message was opened, or
// that a link of it was followed, matched with the receipt of the send it is
// about. Link is held for the call alone, never stored.
type EngagementReport struct {
	AccountID, DeliveryID, MessageID, Kind, Link string
}

// The kinds of an EngagementReport.
const (
	EngagementOpened  = "opened"
	EngagementClicked = "clicked"
)

// feedbackReceiver is the receiver the owner configured, as FeedbackSecret
// seals it.
type feedbackReceiver struct {
	AccountID    string `json:"accountId"`
	Secret       string `json:"secret"`
	Subscription string `json:"subscription"`
	Topic        string `json:"topic"`
}

// receiver reads the configured receiver, fresh: a receiver replaced or
// cleared on another node applies to the next report here. found is false for
// none and for a cleared one. err is a receiver this node cannot read or open:
// a read that failed, one sealed under another master key or outside the
// secrets the email app may read, or a value that is no receiver. That is the
// node's fault, not the sender's, and is answered 503, never 401.
func (s *Service) receiver(ctx context.Context) (receiver feedbackReceiver, found bool, err error) {
	if s.secret == nil {
		return receiver, false, nil
	}
	value, err := s.secret(memql.ContextWithFreshRead(ctx), FeedbackSecret)
	switch {
	case memql.IsVariableNotFound(err):
		return receiver, false, nil
	case err != nil:
		return receiver, false, err
	}
	if json.Unmarshal([]byte(value), &receiver) != nil {
		return feedbackReceiver{}, false, errReceiverUnreadable
	}
	switch {
	case receiver == (feedbackReceiver{}):
		return receiver, false, nil
	case receiver.AccountID == "" || receiver.Secret == "" || receiver.Subscription == "" || receiver.Topic == "":
		return feedbackReceiver{}, false, errReceiverUnreadable
	}
	return receiver, true, nil
}

// azureEvent is one event of an Event Grid batch, in its own schema.
type azureEvent struct {
	ID        string          `json:"id"`
	Topic     string          `json:"topic"`
	EventType string          `json:"eventType"`
	Data      json.RawMessage `json:"data"`
}

// azureDeliveryData is a delivery report's data.
type azureDeliveryData struct {
	Sender      string    `json:"sender"`
	Recipient   string    `json:"recipient"`
	MessageID   string    `json:"messageId"`
	Status      string    `json:"status"`
	AttemptTime time.Time `json:"deliveryAttemptTimeStamp"`
}

// azureEngagementData is an engagement report's data. When it happened, and with
// which program, is never read.
type azureEngagementData struct {
	Sender    string `json:"sender"`
	MessageID string `json:"messageId"`
	Type      string `json:"engagementType"`
	Link      string `json:"engagementContext"`
}

// azureEngagementKind is the receiver's name for an engagement ACS reports, and
// "" for any other. Its documentation writes them in both cases.
func azureEngagementKind(kind string) string {
	return map[string]string{"view": EngagementOpened, "click": EngagementClicked}[strings.ToLower(kind)]
}

// azureDeliveryStatus is the receiver's name for a status ACS reports, and ""
// for any other.
func azureDeliveryStatus(status string) string {
	return map[string]string{
		"Delivered": "delivered", "Suppressed": "suppressed", "Bounced": "bounced", "Quarantined": "quarantined",
		"FilteredSpam": "filtered-spam", "Expanded": "expanded", "Failed": "failed",
	}[status]
}

// deliveryRank orders the statuses a receipt keeps as its outcome: a bounce
// stays one whatever a delayed report says later, and a later failure never
// erases a mailbox's acceptance.
var deliveryRank = map[string]int{
	"expanded": 1, "failed": 2, "quarantined": 2, "filtered-spam": 2, "delivered": 3, "bounced": 4, "suppressed": 4,
}

// sameAzureResource compares two resource ids as Azure does, in any case and
// percent-decoded. An id that does not decode, or is empty, is no resource.
func sameAzureResource(a, b string) bool {
	left, err := url.PathUnescape(a)
	if err != nil {
		return false
	}
	right, err := url.PathUnescape(b)
	if err != nil {
		return false
	}
	return left != "" && strings.EqualFold(left, right)
}

// FeedbackHandler is the receiver. It authenticates Event Grid's static
// delivery attributes before it reads anything else: Authorization: Bearer
// with the configured secret, the scheme in any case and the secret byte for
// byte, compared in constant time; X-Memql-Email-Account with the configured
// account; and aeg-subscription-name with the configured subscription, in any
// case. Each, and aeg-event-type, must come once. A refusal is 401, logged
// once a minute for each reason on a node and with nothing beside its reason.
// A receiver the node cannot read or open is the node's fault: 503, with
// Retry-After: 15, so Event Grid sends the batch again once it is mended.
// Then the batch: 1 to 5,000 events, Event Grid's largest, at most 1 MiB. A
// lone SubscriptionValidation event of the configured resource is answered
// with its code. A Notification is a batch of delivery and engagement reports,
// each taken on its own, as Event Grid answers for a batch as a whole: an event
// that is no such report of the configured resource, or a report that can never
// be applied (ErrReportUnmatched), is set aside, logged with a word for its
// cause once a minute for each cause on a node, and never sent again; the
// others are applied in turn (applyDeliveryReport, applyEngagement). The answer
// is 204 once each is recorded or set aside, and 503 with Retry-After: 15 when
// one is not: the batch sent again applies what it already applied as a no-op.
func (s *Service) FeedbackHandler(outcomes FeedbackOutcomes) http.Handler {
	const (
		invalidHeaders = iota
		invalidAccount
		invalidScheme
		unconfiguredReceiver
		wrongCredential
		wrongSubscription
	)
	reasons := [...]string{"invalid_headers", "invalid_account", "invalid_bearer_scheme", "receiver_unconfigured", "credential_mismatch", "subscription_mismatch"}
	// An event or a report set aside is logged in the same way, at most once
	// a minute for each cause on a node, with nothing beside its cause.
	var nextAside [len(asideCauses)]atomic.Int64
	aside := func(cause int) {
		if s.logger == nil {
			return
		}
		now := time.Now().Unix()
		next := nextAside[cause].Load()
		if now >= next && nextAside[cause].CompareAndSwap(next, now+60) {
			s.logger.Info("email feedback set aside", "cause", asideCauses[cause])
		}
	}
	// A public receiver must not let refused requests flood the log: each
	// reason is logged at most once a minute on this node, and no value of
	// the request or of the receiver, nor any length, goes with it.
	var nextWarning [len(reasons)]atomic.Int64
	reject := func(w http.ResponseWriter, reason int) {
		if s.logger != nil {
			now := time.Now().Unix()
			next := nextWarning[reason].Load()
			if now >= next && nextWarning[reason].CompareAndSwap(next, now+60) {
				s.logger.Warn("email feedback authorization refused", "reason", reasons[reason])
			}
		}
		http.Error(w, "invalid email feedback authorization", http.StatusUnauthorized)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if outcomes == nil {
			http.Error(w, "email feedback unavailable", http.StatusServiceUnavailable)
			return
		}
		for _, name := range []string{"Authorization", "X-Memql-Email-Account", "Aeg-Subscription-Name", "Aeg-Event-Type"} {
			values := r.Header.Values(name)
			if len(values) != 1 || values[0] == "" || strings.Contains(values[0], ",") {
				reject(w, invalidHeaders)
				return
			}
		}
		account := r.Header.Get("X-Memql-Email-Account")
		authorization := r.Header.Get("Authorization")
		if len(account) > 128 || memql.BareShortId(account) != account || strings.ContainsAny(account, "/\\\r\n\t ") {
			reject(w, invalidAccount)
			return
		}
		// An authentication scheme is matched in any case (RFC 9110, 11.1),
		// and RFC 6750 lets one or more spaces follow it. Only those are
		// consumed: the token is compared byte for byte, nothing trimmed.
		scheme, credential, separated := strings.Cut(authorization, " ")
		credential = strings.TrimLeft(credential, " ")
		if !separated || !strings.EqualFold(scheme, "Bearer") || credential == "" || len(authorization) > 512 {
			reject(w, invalidScheme)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), feedbackRequestLimit)
		defer cancel()
		receiver, found, err := s.receiver(ctx)
		if err != nil {
			w.Header().Set("Retry-After", feedbackRetryAfter)
			http.Error(w, "email feedback unavailable", http.StatusServiceUnavailable)
			return
		}
		if !found || receiver.AccountID != account {
			reject(w, unconfiguredReceiver)
			return
		}
		if subtle.ConstantTimeCompare([]byte(credential), []byte(receiver.Secret)) != 1 {
			reject(w, wrongCredential)
			return
		}
		// Azure may answer a resource's name in another case than it was
		// created in, and compares names in any case.
		if !strings.EqualFold(r.Header.Get("Aeg-Subscription-Name"), receiver.Subscription) {
			reject(w, wrongSubscription)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, feedbackBodyLimit))
		if err != nil {
			http.Error(w, "email feedback is too large", http.StatusRequestEntityTooLarge)
			return
		}
		var events []azureEvent
		if json.Unmarshal(data, &events) != nil || len(events) == 0 || len(events) > feedbackBatchLimit {
			http.Error(w, "invalid email feedback", http.StatusBadRequest)
			return
		}
		eventType := r.Header.Get("Aeg-Event-Type")
		if len(events) == 1 && events[0].EventType == azureValidationEvent {
			var validation struct {
				Code string `json:"validationCode"`
			}
			if event := events[0]; event.ID == "" || len(event.ID) > 256 || !sameAzureResource(event.Topic, receiver.Topic) {
				http.Error(w, "invalid email feedback source", http.StatusBadRequest)
				return
			}
			if eventType != "SubscriptionValidation" || json.Unmarshal(events[0].Data, &validation) != nil || validation.Code == "" || len(validation.Code) > 512 {
				http.Error(w, "invalid subscription validation", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"validationResponse": validation.Code})
			return
		}
		if eventType != "Notification" {
			http.Error(w, "invalid email feedback event", http.StatusBadRequest)
			return
		}
		retry := false
		for _, event := range events {
			var report azureDeliveryData
			var engagement azureEngagementData
			apply := func() error { return s.applyDeliveryReport(ctx, receiver, outcomes, report) }
			switch {
			case event.ID == "" || len(event.ID) > 256:
				aside(asideInvalidEvent)
				continue
			case !sameAzureResource(event.Topic, receiver.Topic):
				aside(asideForeignEvent)
				continue
			case event.EventType == azureEngagementEvent:
				if json.Unmarshal(event.Data, &engagement) != nil || !azureUUID.MatchString(engagement.MessageID) ||
					azureEngagementKind(engagement.Type) == "" || azureMailboxDigest(engagement.Sender) == "" {
					aside(asideInvalidEvent)
					continue
				}
				apply = func() error { return s.applyEngagement(ctx, receiver, outcomes, engagement) }
			case event.EventType != azureDeliveryEvent || json.Unmarshal(event.Data, &report) != nil || !azureUUID.MatchString(report.MessageID) ||
				azureDeliveryStatus(report.Status) == "" || azureMailboxDigest(report.Recipient) == "" || azureMailboxDigest(report.Sender) == "" ||
				report.AttemptTime.IsZero() || report.AttemptTime.After(s.clock().Add(10*time.Minute)):
				aside(asideInvalidEvent)
				continue
			}
			err := apply()
			if err == nil {
				continue
			}
			if cause, never := unmatchedCause(err); never {
				aside(cause)
				continue
			}
			// The cause alone: never the report, an address or a secret.
			if s.logger != nil {
				s.logger.Warn("email feedback will be retried", "cause", feedbackCause(err))
			}
			retry = true
		}
		if retry {
			w.Header().Set("Retry-After", feedbackRetryAfter)
			http.Error(w, "email feedback could not be recorded; retry", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// feedbackCause is what the log says of a report to be sent again: a word for
// its cause, never its error's text, which may carry a statement's arguments.
func feedbackCause(err error) string {
	switch {
	case errors.Is(err, errReceiptUnavailable):
		return "receipt_unavailable"
	case errors.Is(err, ErrDeliveryNotRecorded):
		return "delivery_not_recorded"
	case memql.IsWriteGateBusy(err):
		return "busy"
	case errors.Is(err, memql.ErrWriteGateLost):
		return "lost"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "ended"
	}
	return "failed"
}

// receiptsByMessage is a receipt store that can also find the receipts of an
// account that hold a provider's message id.
type receiptsByMessage interface {
	acsOperationStore
	byMessage(ctx context.Context, account, messageID string) ([]string, error)
}

// receiptOf finds and reads the one receipt of the configured account that holds
// the message's id.
func (s *Service) receiptOf(ctx context.Context, receiver feedbackReceiver, message string) (receiptsByMessage, string, acsOperation, error) {
	store, ok := s.receipts.(receiptsByMessage)
	if !ok {
		return nil, "", acsOperation{}, errReceiptUnavailable
	}
	keys, err := store.byMessage(ctx, receiver.AccountID, message)
	switch {
	case err != nil:
		return nil, "", acsOperation{}, err
	case len(keys) == 0:
		return nil, "", acsOperation{}, errReceiptMissing
	case len(keys) > 1:
		return nil, "", acsOperation{}, errReceiptAmbiguous
	}
	op, _, found, err := store.read(ctx, keys[0])
	if err == nil && !found {
		err = errReceiptMissing
	}
	return store, keys[0], op, err
}

// applyEngagement hands one engagement report to the outcomes, once its message
// has a receipt that names the same message, account and sender. The receipt
// is only read, so no lock is taken.
func (s *Service) applyEngagement(ctx context.Context, receiver feedbackReceiver, outcomes FeedbackOutcomes, data azureEngagementData) error {
	_, _, op, err := s.receiptOf(ctx, receiver, data.MessageID)
	if err != nil {
		return err
	}
	if op.ID != data.MessageID || op.AccountID != receiver.AccountID || op.SenderDigest != azureMailboxDigest(data.Sender) {
		return errReportMismatch
	}
	return outcomes.ApplyEngagement(ctx, EngagementReport{
		AccountID: receiver.AccountID, DeliveryID: op.DeliveryID, MessageID: op.ID, Kind: azureEngagementKind(data.Type), Link: data.Link,
	})
}

// applyDeliveryReport records one report on the receipt of the message it
// names: the one receipt of the configured account that holds its message id.
// The outcomes' locks are taken first, then the receipt's, and the receipt is
// read again under them: it must still name the report's message, account,
// recipient and sender, and the delivery and intent read before. The receipt
// keeps each status's latest attempt; a report that changes its outcome, the
// status of highest rank at its latest attempt, is applied to the outcomes
// before the receipt is written. A report the receipt already holds, or older
// than the latest of its status, changes nothing. The receipt's send status is
// left to the sweep. A report no receipt holds, more than one hold, or its
// receipt does not match, answers ErrReportUnmatched, unless it says that a letter
// of the sign-in node did not arrive (cameBack): a receipt is written
// before its message is posted, so none will match it later, and the receiver
// sets it aside, as it does a report outcomes can never apply.
func (s *Service) applyDeliveryReport(ctx context.Context, receiver feedbackReceiver, outcomes FeedbackOutcomes, data azureDeliveryData) error {
	store, key, initial, err := s.receiptOf(ctx, receiver, data.MessageID)
	if errors.Is(err, errReceiptMissing) && didNotArrive[azureDeliveryStatus(data.Status)] {
		// A letter of the sign-in node has no receipt, and is known to the Engine by its id.
		letter, untold := s.cameBack(ctx, data.MessageID)
		if untold != nil {
			return untold
		}
		if letter {
			return nil
		}
	}
	if err != nil {
		return err
	}
	report := DeliveryReport{
		AccountID: receiver.AccountID, DeliveryID: initial.DeliveryID, Intent: initial.Intent,
		Recipient: data.Recipient, Status: azureDeliveryStatus(data.Status), At: data.AttemptTime.UTC(),
	}
	// The locks are held on a context the request's end does not cut, so what
	// is written under them is written before they are given back.
	held, release := context.WithTimeout(context.WithoutCancel(ctx), acsHoldLimit)
	defer release()
	outer, err := outcomes.HoldDelivery(held, report)
	if err != nil {
		return err
	}
	if outer != nil {
		defer outer.Release()
	}
	hold, err := store.lock(held, key)
	if err != nil {
		return err
	}
	defer hold.Release()
	report.Held = func(ctx context.Context) error {
		if err := hold.Verify(ctx); err != nil {
			return err
		}
		if outer != nil {
			return outer.Verify(ctx)
		}
		return nil
	}
	op, prior, found, err := store.read(ctx, key)
	if err != nil {
		return err
	}
	if !found || op.ID != data.MessageID || op.AccountID != receiver.AccountID || op.DeliveryID != initial.DeliveryID || op.Intent != initial.Intent ||
		op.RecipientDigest != azureMailboxDigest(data.Recipient) || op.SenderDigest != azureMailboxDigest(data.Sender) {
		return errReportMismatch
	}
	if at := op.DeliveryEvents[report.Status]; !at.IsZero() && !report.At.After(at) {
		return nil
	}
	rank, current := deliveryRank[report.Status], deliveryRank[op.DeliveryStatus]
	if rank > current || (rank == current && report.At.After(op.DeliveryAt)) {
		if err := report.Held(ctx); err != nil {
			return err
		}
		if err := outcomes.ApplyDelivery(ctx, report); err != nil {
			return err
		}
		op.DeliveryStatus, op.DeliveryAt = report.Status, report.At
	}
	if op.DeliveryEvents == nil {
		op.DeliveryEvents = map[string]time.Time{}
	}
	op.DeliveryEvents[report.Status] = report.At
	if err := report.Held(ctx); err != nil {
		return err
	}
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), feedbackWriteLimit)
	defer cancel()
	_, err = store.write(write, key, op, prior)
	return err
}

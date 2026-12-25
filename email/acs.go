package email

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/id"
)

const acsEmailAPIVersion = "2025-09-01"

// ACSConfig is a connection to an Azure Communication Services resource: its
// endpoint, https://<name>.communication.azure.com, and its access key.
type ACSConfig struct{ Endpoint, AccessKey string }

// NewACSSender's two refusals, told apart. Neither carries the value it refused.
var (
	errEndpointInvalid  = errors.New("email: Azure Communication Services endpoint is invalid")
	errAccessKeyInvalid = errors.New("email: Azure Communication Services credential is invalid")
)

// ACSSender uses ACS's outbound Email API. A successful call means Azure
// ACCEPTED the message, not that the recipient received it. Redirects are
// refused so credentials never leave the connection's endpoint.
type ACSSender struct {
	cfg        ACSConfig
	key        []byte
	client     *http.Client
	now        func() time.Time
	operations acsOperationStore
}

// NewACSSender checks a connection and keeps its endpoint without a trailing
// slash. An endpoint that is not https://<name>.communication.azure.com, or that
// carries a user, a port, a query (a bare query mark too, which the endpoint
// would keep and every request path would follow), a fragment or a path, is
// errEndpointInvalid; a key that is not the base64 of at least 32 bytes is
// errAccessKeyInvalid.
func NewACSSender(cfg ACSConfig) (*ACSSender, error) {
	u, err := url.Parse(strings.TrimSpace(cfg.Endpoint))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" ||
		u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") ||
		!strings.HasSuffix(strings.ToLower(u.Hostname()), ".communication.azure.com") {
		return nil, errEndpointInvalid
	}
	key, err := base64.StdEncoding.DecodeString(cfg.AccessKey)
	if err != nil || len(key) < 32 {
		return nil, errAccessKeyInvalid
	}
	cfg.Endpoint = strings.TrimRight(u.String(), "/")
	return &ACSSender{cfg: cfg, key: key, now: time.Now, client: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (s *ACSSender) Send(ctx context.Context, msg Message, as SendAs) error {
	if err := msg.Validate(); err != nil {
		return permanentSendRefusal(err.Error())
	}
	if err := as.Validate(); err != nil {
		return permanentSendRefusal(err.Error())
	}
	address, err := identity(as)
	if err != nil {
		return err
	}
	to, err := mail.ParseAddress(msg.To)
	if err != nil {
		return &SendError{Permanent: true, NotAccepted: true, Detail: "recipient address is invalid", Cause: ErrRecipient}
	}
	headers := make(map[string]string, len(msg.Headers))
	var replyTo []map[string]string
	for name, value := range msg.Headers {
		if strings.EqualFold(name, "Reply-To") {
			parsed, err := mail.ParseAddress(value)
			if err != nil || len(replyTo) > 0 {
				return permanentSendRefusal("Reply-To must name one valid mailbox")
			}
			replyTo = []map[string]string{{"address": parsed.Address, "displayName": parsed.Name}}
			continue
		}
		if strings.TrimSpace(value) == "" {
			continue // An empty header says nothing.
		}
		headers[name] = value
	}
	htmlBody, images, err := ExtractImages(msg.HTMLBody)
	if err != nil {
		return permanentSendRefusal(err.Error())
	}
	content := map[string]string{"subject": msg.Subject, "plainText": msg.TextBody}
	if htmlBody != "" {
		content["html"] = htmlBody
	}
	payload := map[string]any{
		"senderAddress":                  address,
		"recipients":                     map[string]any{"to": []map[string]string{{"address": to.Address, "displayName": to.Name}}},
		"content":                        content,
		"headers":                        headers,
		"userEngagementTrackingDisabled": true, // ACS tracks no opens or clicks
	}
	if len(images) > 0 {
		attachments := make([]map[string]string, 0, len(images))
		for _, image := range images {
			attachments = append(attachments, map[string]string{"name": image.ContentID + "." + strings.TrimPrefix(image.MIMEType, "image/"), "contentType": image.MIMEType, "contentInBase64": base64.StdEncoding.EncodeToString(image.Data), "contentId": image.ContentID})
		}
		payload["attachments"] = attachments
	}
	if len(replyTo) != 0 {
		payload["replyTo"] = replyTo
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return permanentSendRefusal("could not encode Azure email request")
	}
	if len(body) > 10<<20 {
		return permanentSendRefusal("email exceeds the Azure message size limit")
	}
	return s.submitOnce(withACSMessage(ctx, msg, address), sendAccount(as), msg, body)
}

func (s *ACSSender) post(ctx context.Context, operationID string, body []byte) error {
	// A transport says when it looks for a connection and, before it writes the
	// request, when it has one. One that looked and never had one submitted nothing.
	var looked, had atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn: func(string) { looked.Store(true) },
		GotConn: func(httptrace.GotConnInfo) { had.Store(true) },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		s.cfg.Endpoint+"/emails:send?api-version="+acsEmailAPIVersion, bytes.NewReader(body))
	if err != nil {
		return permanentSendRefusal("could not construct Azure email request")
	}
	req.Header.Set("Operation-Id", operationID)
	s.sign(req, body)
	response, err := s.client.Do(req)
	if err != nil && looked.Load() && !had.Load() {
		return &SendError{NotAccepted: true, Unreached: true, Detail: "Azure could not be reached; nothing was submitted"}
	}
	if err != nil {
		return lostAnswer()
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64*1024))
	if response.StatusCode == http.StatusAccepted {
		return nil
	}
	// Never return provider response bodies: they can echo message contents,
	// addresses or request credentials into a persisted error.
	if response.StatusCode == http.StatusConflict {
		// Azure already holds an operation under this Operation-Id: an earlier
		// submission of this delivery reached it, and this one was not taken. Its
		// outcome is Azure's record.
		return &SendError{StatusCode: http.StatusConflict, Permanent: true, HeldEarlier: true, Detail: "Azure already has an operation for this send; its outcome is being confirmed"}
	}
	if response.StatusCode < 400 {
		return unconfirmedSend("Azure returned an unexpected email response; no redirect was followed")
	}
	// Any other answer refused the request, a server error included. For a caller
	// that names its delivery with a stable IntentID, a request Azure did take
	// despite answering with an error is not taken twice: the delivery's next
	// submission goes under the same Operation-Id (submitOnce). A caller that names
	// none gets a fresh intent, and so a fresh Operation-Id, on every Send.
	refusal := classifyHTTPSend(response.StatusCode, response.Header.Get("Retry-After"), "Azure did not accept the message")
	refusal.NotAccepted = true
	return refusal
}

// acsHoldLimit bounds how long one delivery holds its receipt's lock: the POST (the
// client gives up at 30 s) and the write of its outcome (5 s), with room. Far
// inside the gate session's idle limit.
const acsHoldLimit = 90 * time.Second

// acsBusyRetryAfter is how long a delivery that could not take its receipt's lock
// asks its caller to wait. The lock is the instance's own, not the provider's, and
// it clears in moments; the caller's provider-throttle handling does the waiting.
const acsBusyRetryAfter = 15 * time.Second

// heldOperationKey carries, in a context, the receipt key whose lock the caller
// reserved (Reserve) and holds until the delivery is over.
type heldOperationKey struct{}

type heldOperationScope struct {
	key  string
	hold acsOperationGate
}

func withHeldOperation(ctx context.Context, key string, hold acsOperationGate) context.Context {
	return context.WithValue(ctx, heldOperationKey{}, heldOperationScope{key: key, hold: hold})
}
func heldOperation(ctx context.Context) heldOperationScope {
	hold, _ := ctx.Value(heldOperationKey{}).(heldOperationScope)
	return hold
}

type boundedOperationGate struct {
	acsOperationGate
	cancel context.CancelFunc
}

func (h boundedOperationGate) Release() { h.acsOperationGate.Release(); h.cancel() }

// lockDelivery takes a delivery's receipt lock and returns the function that gives
// it up. The lock is held on a context the caller's CANCELLATION does not end: a
// request that stops waiting while the message is out still has the outcome it
// never saw recorded under the lock, not after the lock was rolled back with the
// caller's transaction. It is bounded (acsHoldLimit), and a caller whose own
// context is done by the time the lock is taken gets that back with nothing
// attempted.
//
// A lock that is busy is a refusal made before anything is attempted, and it says
// so as a throttle: the callers that already know how to wait for a provider wait,
// and it costs no attempt.
func (s *ACSSender) lockDelivery(ctx context.Context, key string) (acsOperationGate, error) {
	hold, cancel := context.WithTimeout(context.WithoutCancel(ctx), acsHoldLimit)
	gate, err := s.operations.lock(hold, key)
	if err != nil {
		cancel()
		if memql.IsWriteGateBusy(err) {
			return nil, &SendError{
				Throttled: true, RetryAfter: acsBusyRetryAfter, NotAccepted: true,
				Detail: "Azure send coordination is busy, so nothing was submitted; try again in a moment (" + memql.ErrWriteGateBusy.Error() + ")",
				Cause:  err,
			}
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		gate.Release()
		cancel()
		return nil, err
	}
	return boundedOperationGate{acsOperationGate: gate, cancel: cancel}, nil
}

// Reserve takes the receipt's lock for a delivery before its caller records that an
// attempt has begun (Reserver). The Send that follows, called with the context
// returned here, does not ask for the lock again; the caller gives it back when the
// delivery is over.
//
// A delivery Azure throttled is refused here until the time Azure named, with what
// is left of the wait: before its caller records an attempt, so the caller spends
// none, writes nothing, and waits as asked. A delivery held in doubt by another
// resource (heldElsewhere) is refused for good, as Send refuses it, ahead of any
// wait that resource named.
func (s *ACSSender) Reserve(ctx context.Context, msg Message, as SendAs) (context.Context, func(), error) {
	if s.operations == nil || msg.IntentID == "" {
		return ctx, func() {}, nil
	}
	key := operationKey(sendAccount(as), msg.IntentID)
	hold, err := s.lockDelivery(ctx, key)
	if err != nil {
		return nil, nil, err
	}
	op, _, found, err := s.operations.read(ctx, key)
	if err == nil && found {
		if heldElsewhere(op, s.cfg.Endpoint) {
			err = heldElsewhereRefusal()
		} else {
			err = s.asksToWait(op)
		}
	}
	if err != nil {
		hold.Release()
		return nil, nil, notSubmitted(err)
	}
	return withHeldOperation(ctx, key, hold), hold.Release, nil
}

// asksToWait refuses a delivery Azure throttled until the time it named. Nothing is
// submitted, and the refusal carries what is left of the wait.
func (s *ACSSender) asksToWait(op acsOperation) error {
	if op.Status == "throttled" && s.now().Before(op.NextPollAt) {
		return &SendError{Throttled: true, NotAccepted: true, RetryAfter: op.NextPollAt.Sub(s.now()), Detail: "Azure asked this delivery to wait"}
	}
	return nil
}

// sameACSResource says whether two endpoints name the same Azure Communication
// Services resource: the same host name, in any case. A bare colon after the name
// names no port, so it does not tell them apart.
func sameACSResource(a, b string) bool {
	ua, err := url.Parse(a)
	if err != nil {
		return false
	}
	ub, err := url.Parse(b)
	return err == nil && ua.Hostname() != "" && strings.EqualFold(ua.Hostname(), ub.Hostname())
}

// heldElsewhere says whether a receipt is held in doubt by another resource than
// endpoint's, the connection's now: it may be submitted again (acsMaySubmitAgain),
// but its POST went to another resource (sameACSResource), which may hold it --
// not every POST under its id provably took nothing (Untaken and acsTookNothing),
// and Azure did not record the operation failed or canceled. An Operation-Id is
// matched only by the resource it was posted to, so the delivery is refused, by
// Send and by Reserve alike, and reads unknown (deliveryOutcome). An empty
// endpoint, no connection, names no resource, so every receipt that may be held
// reads held.
//
// A held receipt is rejected, throttled or notfound, statuses the sweep never
// lists (emailPendingSendOperations). Nothing here settles it: it reads unknown
// for as long as the connection names another resource.
func heldElsewhere(op acsOperation, endpoint string) bool {
	return acsMaySubmitAgain(op.Status) && !sameACSResource(op.Endpoint, endpoint) &&
		!(op.Untaken && acsTookNothing(op)) && op.Status != "failed" && op.Status != "canceled"
}

// heldElsewhereRefusal is what a send or a reservation of a delivery held
// elsewhere (heldElsewhere) answers: permanent, and not as unaccepted, since the
// resource it went to may hold it.
func heldElsewhereRefusal() error {
	return unconfirmedSend("this delivery went to another Azure Communication Services resource, which may hold it; it is not sent through this one")
}

// submitOnce submits one delivery under its Azure receipt.
//
// A delivery Azure definitely did not accept may be submitted again
// (acsMaySubmitAgain): rendered afresh, as a retry is -- its links are minted again,
// so its bytes differ. It goes under the receipt's Operation-Id, so a request Azure
// did take despite answering with an error is not taken twice; only an operation
// Azure took and could not finish (failed, canceled) goes under a new one, since
// its own id names that failed operation. Azure's repeatable-request headers are
// not sent: Azure matches a repeat by its content, and a retry's content is never
// the original's.
//
// It goes to the connection as it is now while that is the resource the receipt's
// submission went to (sameACSResource): an Operation-Id is matched only by the
// resource it was posted to. After the connection moves to another resource, a
// delivery goes there only if the old one provably holds nothing of it: every POST
// under its id took nothing (Untaken, and the latest was refused or throttled
// outright), or Azure recorded the operation failed or canceled. Any other -- after
// a server error, a timeout, a 503 that named a wait, no record at Azure, or a
// refusal after one of those -- is held in doubt (heldElsewhere): refused
// permanently, not as unaccepted, at once, with no request and its receipt as it
// was. The old resource may hold it, and only that resource can match it.
//
// A REVISED message (Message.Revised: its caller changed what the delivery sends
// after Azure definitely did not accept it) goes under a new Operation-Id only
// while the receipt proves that EVERY POST under the current id took nothing
// (acsOperation.Untaken) and the latest was refused or throttled outright
// (acsTookNothing). One server error, lost answer or notfound under the id, or a
// receipt written before the proof existed, keeps the id for good, whatever is
// answered later: a 404 proves nothing was taken only for a submission under the
// same id, so a POST Azure took after all is matched by it, and the person gets
// at most one of the messages, once.
//
// Azure answering that it already holds an operation under a kept id (409) means
// this message was not taken and an earlier submission was: the receipt goes on
// describing that submission (its digest, sender and delivery, and the time it was
// made, kept apart in HeldSubmittedAt), so its outcome decides the delivery. The
// window for asking Azure about it starts at this POST.
//
// A delivery Azure may have accepted -- an answer was lost, or is still being
// confirmed -- is never submitted again, by this caller or any other, until
// Azure's record of the operation says it was not accepted (getOperation); revised
// or not.
func (s *ACSSender) submitOnce(ctx context.Context, account string, msg Message, body []byte) error {
	if s.operations == nil {
		return permanentSendRefusal("Azure send receipt storage is unavailable")
	}
	intent := msg.IntentID
	if intent == "" {
		intent = "transactional:" + id.NewShortId()
	}
	key := operationKey(account, intent)
	// ONE hold, from before the first receipt to after the last. The lock is not
	// given up while the message is out and asked for again afterwards: a request
	// for it that is refused for being busy once the POST has gone would leave a
	// message the provider accepted, whose receipt says "submitting" and so can
	// never be submitted again, and whose caller was told it failed. Nothing that
	// can be refused for being busy happens after the first receipt.
	scope := heldOperation(ctx)
	if scope.key != key {
		hold, err := s.lockDelivery(ctx, key)
		if err != nil {
			return notSubmitted(err)
		}
		defer hold.Release()
		scope = heldOperationScope{key: key, hold: hold}
	}
	op, prior, found, err := s.operations.read(ctx, key)
	if err != nil {
		return notSubmitted(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	earlier := op // the submission the receipt describes, before this one
	if found {
		again := acsMaySubmitAgain(op.Status)
		moved := !sameACSResource(op.Endpoint, s.cfg.Endpoint)
		if op.AccountID != account || !again && (moved || op.Digest != digest) {
			return unconfirmedSend("this delivery already has an Azure receipt for a different message or connection; it will not be sent again")
		}
		if !again {
			return operationSendOutcome(op)
		}
		// Held in doubt ahead of any wait the old resource named: no wait makes it
		// sendable here.
		if heldElsewhere(op, s.cfg.Endpoint) {
			return heldElsewhereRefusal()
		}
		if err := s.asksToWait(op); err != nil {
			return err
		}
		// A new id only when the receipt proves Azure took nothing under the old one
		// that the old id could still match: Azure recorded the operation as failed or
		// canceled (the id names that failed operation), or, for a revised message,
		// every POST under the id took nothing and the latest was refused or
		// throttled outright. A new id has had nothing posted under it, and no
		// delivery report: one of the operation before says nothing of this one.
		if op.Status == "failed" || op.Status == "canceled" || msg.Revised && op.Untaken && acsTookNothing(op) {
			op.ID, op.Untaken = id.NewShortId(), true
			op.DeliveryStatus, op.DeliveryAt, op.DeliveryEvents = "", time.Time{}, nil
		}
		op.Endpoint, op.Digest = s.cfg.Endpoint, digest
	} else {
		op = acsOperation{ID: id.NewShortId(), AccountID: account, Endpoint: s.cfg.Endpoint, Digest: digest, Intent: intent, Untaken: true}
	}
	if message, ok := ctx.Value(acsMessageKey{}).(acsMessageIdentity); ok {
		op.DeliveryID, op.RecipientDigest, op.SenderDigest = message.DeliveryID, message.RecipientDigest, message.SenderDigest
	}
	op.Status, op.Detail, op.SubmittedAt, op.NextPollAt = "submitting", "", s.now().UTC(), s.now().UTC().Add(15*time.Second)
	// A new submission: an earlier answer's class, and an earlier 409's held time,
	// are not its own. (The proof is about every POST under the id, and stays.)
	op.Refusal, op.HeldSubmittedAt = "", time.Time{}
	if err = scope.hold.Verify(ctx); err != nil {
		return notSubmitted(err)
	}
	// The engine may finish a dispatched mutation after the caller stops
	// waiting. Keep the reservation until this bounded receipt commit settles.
	commit, finish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	if err = scope.hold.Verify(commit); err == nil {
		_, err = s.operations.write(commit, key, op, prior)
	}
	finish()
	if err != nil {
		// No POST before its durable receipt. (Should the write have landed after
		// all, the receipt says "submitting" and Azure's record decides.)
		return notSubmitted(err)
	}
	sendErr := s.post(ctx, op.ID, body)
	if !msg.RetriesUnreached && refusalClass(sendErr) == "unreached" {
		sendErr = lostAnswer() // To every other caller it is one (Message.RetriesUnreached).
	}
	op.CheckedAt = s.now().UTC()
	switch wait, throttled := IsThrottled(sendErr); {
	case sendErr == nil:
		op.Status = "accepted"
	case throttled:
		if wait < time.Second {
			wait = time.Minute
		}
		op.Status, op.NextPollAt, op.Refusal = "throttled", s.now().UTC().Add(wait), refusalClass(sendErr)
	case IsNotAccepted(sendErr):
		op.Status, op.Detail, op.Refusal = "rejected", "Azure did not take this send request.", refusalClass(sendErr)
	default:
		op.Status, op.Detail = "unknown", "Azure has not confirmed whether it accepted this message. It is not submitted again unless Azure has no record of it."
		if HeldEarlier(sendErr) && found && op.ID == earlier.ID {
			// Azure holds the earlier submission under this id, not this message. The
			// time it was made is kept apart: SubmittedAt stays this POST's, so Azure
			// is asked about it for the full window from now.
			op.Digest, op.DeliveryID, op.RecipientDigest, op.SenderDigest = earlier.Digest, earlier.DeliveryID, earlier.RecipientDigest, earlier.SenderDigest
			op.HeldSubmittedAt = earlier.heldSince()
			op.Detail = "Azure already holds an earlier submission of this delivery under its Operation-Id. This message was not taken; the earlier one's outcome is being confirmed."
		}
	}
	if !acsTookNothing(op) {
		// Anything but an outright refusal or a throttle may have left Azure
		// holding this POST: the id can never again be proved untaken.
		op.Untaken = false
	}
	// The outcome is written on a context the caller's cancellation does not end,
	// under the lock this delivery has held since before its first receipt.
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	current, revision, exists, err := s.operations.read(persist, key)
	if err != nil || !exists || current.ID != op.ID {
		return unconfirmedSend("Azure acceptance needs reconciliation; the saved attempt prevents another submission")
	}
	// A background GET may already know more than this delayed POST response.
	if current.Status != "submitting" && current.Status != "unknown" {
		return operationSendOutcome(current)
	}
	prior = revision
	if err = scope.hold.Verify(persist); err != nil {
		return unconfirmedSend("Azure acceptance needs reconciliation; the saved attempt prevents another submission")
	}
	if _, err = s.operations.write(persist, key, op, prior); err != nil {
		return unconfirmedSend("Azure acceptance needs reconciliation; the saved attempt prevents another submission")
	}
	return sendErr
}

// DeliveryOutcome reads what this delivery's Azure receipt says (DeliveryOutcomes,
// deliveryOutcome), held elsewhere as this sender's own endpoint decides, so it
// answers as Send and Reserve act.
func (s *ACSSender) DeliveryOutcome(ctx context.Context, msg Message, as SendAs) (Outcome, error) {
	return deliveryOutcome(ctx, s.operations, msg, as, func(context.Context) (string, error) { return s.cfg.Endpoint, nil })
}

// AcceptedAt is when this delivery's Azure receipt says the message was submitted,
// for a message it records as accepted (AcceptanceTimes, acceptedAt).
func (s *ACSSender) AcceptedAt(ctx context.Context, msg Message, as SendAs) (time.Time, error) {
	return acceptedAt(ctx, s.operations, msg, as)
}

func (s *ACSSender) sign(req *http.Request, body []byte) {
	digest := sha256.Sum256(body)
	contentHash := base64.StdEncoding.EncodeToString(digest[:])
	date := s.now().UTC().Format(http.TimeFormat)
	mac := hmac.New(sha256.New, s.key)
	_, _ = io.WriteString(mac, req.Method+"\n"+req.URL.RequestURI()+"\n"+date+";"+req.URL.Host+";"+contentHash)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-ms-date", date)
	req.Header.Set("x-ms-content-sha256", contentHash)
	req.Header.Set("Authorization", "HMAC-SHA256 SignedHeaders=x-ms-date;host;x-ms-content-sha256&Signature="+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
}

// permanentSendRefusal is a refusal made before anything was submitted: nothing
// can have been accepted, and this exact message cannot succeed on a retry.
func permanentSendRefusal(detail string) error {
	return &SendError{Permanent: true, NotAccepted: true, Detail: detail}
}

// unconfirmedSend is a delivery Azure may have accepted although nothing said so.
// Permanent, so no caller retries it blindly; not NotAccepted, so nothing submits
// it again until Azure's record of the operation says it was not accepted.
func unconfirmedSend(detail string) error {
	return &SendError{Permanent: true, Detail: detail}
}

// lostAnswer is a POST nobody answered. A lost response can follow acceptance, and
// blindly retrying the POST duplicates mail: the delivery is left for explicit
// reconciliation.
func lostAnswer() error {
	return unconfirmedSend("Azure email acceptance is unknown; check the Azure delivery log before retrying")
}

// notSubmitted is a failure that came before the POST, so nothing was submitted.
// A failure already classified keeps its own classification.
func notSubmitted(err error) error {
	var se *SendError
	if errors.As(err, &se) {
		return err
	}
	return &SendError{NotAccepted: true, Detail: err.Error(), Cause: err}
}

// identity is the mailbox a send leaves from: one bare address, exactly as
// net/mail reads it, sent lowercased. Whether the connection may send as it is
// for ACS to say, by its own refusal. The display name is never sent; ACS uses
// the one registered for the address.
func identity(as SendAs) (string, error) {
	address := strings.TrimSpace(as.Address)
	parsed, err := mail.ParseAddress(address)
	if err != nil || parsed.Address != address {
		return "", permanentSendRefusal("a send names the mailbox it leaves from")
	}
	return strings.ToLower(address), nil
}

// azureUUID is the form of an operation id this sender mints (id.NewShortId) and
// the only form it asks Azure about.
var azureUUID = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`)

// errOperationUnconfirmed is an answer that says nothing new about an operation.
var errOperationUnconfirmed = errors.New("Azure has not confirmed this send status")

// getOperation follows no provider-supplied URL. Credentials are signed for the
// connection's endpoint and the operation id this sender chose only. Succeeded
// means ACS finished processing, not that the recipient received the message.
// Not found ("notfound") means Azure has no operation under the id now; what that
// proves depends on what the receipt already knew.
func (s *ACSSender) getOperation(ctx context.Context, operationID string) (string, time.Duration, error) {
	if !azureUUID.MatchString(operationID) {
		return "", 0, fmt.Errorf("invalid Azure operation identity")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.Endpoint+"/emails/operations/"+operationID+"?api-version="+acsEmailAPIVersion, nil)
	if err != nil {
		return "", 0, err
	}
	s.sign(req, nil)
	response, err := s.client.Do(req)
	if err != nil {
		return "", time.Minute, fmt.Errorf("Azure send status is temporarily unavailable")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
		return "notfound", 0, nil
	}
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
		return "", 5 * time.Minute, errOperationUnconfirmed
	}
	var value struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&value) != nil || value.ID != operationID {
		return "", time.Minute, fmt.Errorf("Azure returned an invalid send receipt")
	}
	state := map[string]string{"NotStarted": "accepted", "Running": "running", "Succeeded": "succeeded", "Failed": "failed", "Canceled": "canceled"}[value.Status]
	if state == "" {
		return "", time.Minute, fmt.Errorf("Azure returned an unknown processing status")
	}
	wait := parseRetryAfter(response.Header.Get("Retry-After"))
	if wait < 15*time.Second {
		wait = 15 * time.Second
	}
	if wait > 15*time.Minute {
		wait = 15 * time.Minute
	}
	return state, wait, nil
}

// errKeyUnconfirmed is checkKey's answer for anything but the refusal that
// confirms the key. It carries no part of the answer.
var errKeyUnconfirmed = errors.New("email: Azure Communication Services did not confirm the access key")

// checkKey asks the resource whether the connection's key is its own, and sends
// nothing. It POSTs exactly {} to emails:send, signed as a send is, with no
// Operation-Id: an empty object names no sender, recipient or content, so it can
// never be sent. ACS answers it at once: signed with the resource's key, 400
// with the error code BadRequest, its refusal of what the object lacks; signed
// with any other key, 401. Only that 400 confirms the key. Any other answer --
// another status, a 2xx or a redirect included, or a 400 of another code or
// with no readable body -- or none confirms nothing (errKeyUnconfirmed).
func (s *ACSSender) checkKey(ctx context.Context) error {
	body := []byte("{}")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.Endpoint+"/emails:send?api-version="+acsEmailAPIVersion, bytes.NewReader(body))
	if err != nil {
		return err
	}
	s.sign(req, body)
	response, err := s.client.Do(req)
	if err != nil {
		return errKeyUnconfirmed
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	var refusal struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err != nil || response.StatusCode != http.StatusBadRequest || json.Unmarshal(answer, &refusal) != nil || refusal.Error.Code != "BadRequest" {
		return errKeyUnconfirmed
	}
	return nil
}

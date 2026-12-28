package email

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// SendError is a classified delivery failure from a Sender, so a caller can
// tell a permanent refusal, a throttle and a retryable failure apart. The
// distinction is made where the response is read, because that is the only
// place the status code and the Retry-After header exist.
type SendError struct {
	// StatusCode is the provider's HTTP status, or 0 for a transport
	// error that never reached one.
	StatusCode int
	// RetryAfter is how long the provider asked us to wait. Zero when it
	// did not say, INCLUDING on a throttle -- a 429 without the header is
	// still a throttle, and the caller supplies its own default rather
	// than reading zero as "retry immediately".
	RetryAfter time.Duration
	// Throttled reports that the provider refused because of rate
	// limiting specifically, rather than because of the message.
	Throttled bool
	// Permanent reports that retrying this exact message cannot succeed.
	Permanent bool
	// NotAccepted reports that the message was definitely not accepted: the
	// provider answered with a refusal, or the message was refused before
	// anything was submitted. A caller may submit it again.
	//
	// Its absence says nothing either way. A request that got no answer, or a
	// message an earlier submission of which is still being confirmed, may have
	// been accepted, and is not submitted again until the provider's own record
	// says it was not (DeliveryOutcomes).
	NotAccepted bool
	// HeldEarlier reports that the provider already holds an earlier submission
	// of this delivery under the same key (a 409 under a reused Operation-Id): this message was not taken, and the earlier one's outcome
	// decides the delivery. Like any answer that is not NotAccepted, the earlier
	// one may have been accepted.
	HeldEarlier bool
	// Unreached reports that no connection to the provider was made, so nothing
	// of the message left the instance.
	Unreached bool
	// Detail is the provider's own message, truncated by the caller
	// before it is persisted.
	Detail string
	// Cause is the underlying error, for a failure classified from one rather
	// than from a provider response: there is no status code to read on a send
	// refused before the wire. Exposed through Unwrap so
	// one value answers both questions a caller has: IsPermanent for the
	// retry decision, errors.Is for what it actually was.
	Cause error
}

// Unwrap exposes Cause to errors.Is / errors.As. Nil-safe: a SendError built
// from a provider response carries no cause and unwraps to nothing.
func (e *SendError) Unwrap() error { return e.Cause }

func (e *SendError) Error() string {
	switch {
	// A refusal that never reached a provider has no status to report, and
	// "(status 0)" in front of an operator-facing message reads as a bug in
	// the message rather than the point of it. Only an error classified from a
	// Cause takes this branch.
	case e.StatusCode == 0 && e.Cause != nil:
		return e.Detail
	case e.Throttled && e.RetryAfter > 0:
		return fmt.Sprintf("email: provider throttled (status %d, retry after %s): %s", e.StatusCode, e.RetryAfter, e.Detail)
	case e.Throttled:
		return fmt.Sprintf("email: provider throttled (status %d, no Retry-After): %s", e.StatusCode, e.Detail)
	case e.Permanent:
		return fmt.Sprintf("email: permanent failure (status %d): %s", e.StatusCode, e.Detail)
	default:
		return fmt.Sprintf("email: delivery failed (status %d): %s", e.StatusCode, e.Detail)
	}
}

// IsPermanent reports whether err is a SendError the caller must not
// retry. A non-SendError is NEVER permanent: an unclassified failure is
// treated as retryable, because giving up on an error nobody classified
// discards mail, while retrying one costs an attempt.
func IsPermanent(err error) bool {
	var se *SendError
	return errors.As(err, &se) && se.Permanent
}

// IsNotAccepted reports whether err says the message was definitely not
// accepted (SendError.NotAccepted), so that submitting it again cannot deliver
// it twice. Anything else -- including an error that is not a SendError -- may
// follow an acceptance nobody heard about.
func IsNotAccepted(err error) bool {
	var se *SendError
	return errors.As(err, &se) && se.NotAccepted
}

// HeldEarlier reports whether err says the provider already holds an earlier
// submission of this delivery, so this message was not taken (SendError.HeldEarlier).
func HeldEarlier(err error) bool {
	var se *SendError
	return errors.As(err, &se) && se.HeldEarlier
}

// IsThrottled reports whether err is a provider rate-limit refusal, and
// returns the requested wait when the provider supplied one.
func IsThrottled(err error) (time.Duration, bool) {
	var se *SendError
	if errors.As(err, &se) && se.Throttled {
		return se.RetryAfter, true
	}
	return 0, false
}

// IsKeyRefused reports whether the provider refused the instance's access key,
// or what it may do. That says nothing of the message or of who it is for, and
// every other message gets the same answer until the connection is put right.
func IsKeyRefused(err error) bool {
	var se *SendError
	return errors.As(err, &se) && (se.StatusCode == http.StatusUnauthorized || se.StatusCode == http.StatusForbidden)
}

// classifyHTTPSend turns a provider HTTP response into a SendError.
//
// 429 and 503 are the throttle pair: 429 is the standard
// throttling response, and 503 with a Retry-After is how a service says
// "shedding load, come back". A 503 WITHOUT Retry-After is a plain
// retryable failure rather than a throttle, because there is no signal to
// pace against and treating it as one would stall the whole send on an
// arbitrary default.
//
// 408 is retryable (a timeout is not the message's fault). Every other 4xx
// is permanent: the request was understood and refused, and re-sending the
// same bytes gets the same refusal. That includes 401 -- a 401 means the
// credential itself is wrong, and retrying it per recipient across a whole
// audience is a lockout risk rather than a recovery.
//
// A throttle and every 4xx refused the REQUEST, so the message was not accepted
// (NotAccepted). A plain 5xx is a server failing, and the status alone does not
// say whether the request took effect first: a provider whose next submission
// cannot be accepted twice (under the same Operation-Id) says so itself.
func classifyHTTPSend(status int, retryAfter string, detail string) *SendError {
	se := &SendError{StatusCode: status, Detail: detail}
	wait := parseRetryAfter(retryAfter)
	switch {
	case status == http.StatusTooManyRequests:
		se.Throttled, se.RetryAfter, se.NotAccepted = true, wait, true
	case status == http.StatusServiceUnavailable && wait > 0:
		se.Throttled, se.RetryAfter, se.NotAccepted = true, wait, true
	case status == http.StatusRequestTimeout:
		se.NotAccepted = true // retryable
	case status >= 500:
		// retryable; zero value
	case status >= 400:
		se.Permanent, se.NotAccepted = true, true
	}
	return se
}

// parseRetryAfter reads the RFC 7231 header in both of its forms:
// delta-seconds, and an HTTP-date. A negative or unparseable value is
// zero, which the caller reads as "the provider did not say".
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(v); err == nil {
		if d := time.Until(when); d > 0 {
			return d
		}
	}
	return 0
}

// ErrNotConfigured is what a send answers on an instance that has no email
// connection. It is wrapped in a permanent SendError: nothing about waiting
// connects an instance.
var ErrNotConfigured = errors.New("email: this instance has no email connection")

// ErrRecipient is the cause of a refusal of the recipient's address before
// anything is submitted: no later try of this message can go.
var ErrRecipient = errors.New("email: the recipient address is invalid")

// notConfigured builds that refusal. It is permanent, and nothing was handed to
// a provider, so the message was not accepted either (NotAccepted). Cause
// carries the sentinel through, so IsPermanent answers whether to retry and
// errors.Is answers what it was.
func notConfigured() error {
	detail := ErrNotConfigured.Error() + "; the cluster owner connects it with `os-deploy email-connection`"
	return &SendError{Permanent: true, NotAccepted: true, Detail: detail, Cause: ErrNotConfigured}
}

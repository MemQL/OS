package email

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestClassifyThrottle(t *testing.T) {
	se := classifyHTTPSend(http.StatusTooManyRequests, "120", "throttled")
	wait, throttled := IsThrottled(se)
	if !throttled || wait != 120*time.Second {
		t.Fatalf("429 with Retry-After: throttled=%v wait=%v, want true / 2m", throttled, wait)
	}
	if IsPermanent(se) {
		t.Error("a throttle was classified permanent; the message was never judged on its merits")
	}

	// A 429 with no header is still a throttle: the caller supplies its own
	// default rather than reading zero as "retry immediately".
	se = classifyHTTPSend(http.StatusTooManyRequests, "", "throttled")
	if wait, throttled = IsThrottled(se); !throttled || wait != 0 {
		t.Fatalf("429 without Retry-After: throttled=%v wait=%v, want true / 0", throttled, wait)
	}
}

func TestClassifyPermanentVsRetryable(t *testing.T) {
	cases := map[int]struct{ permanent bool }{
		400: {true}, // understood and refused
		401: {true}, // the credential itself is wrong
		403: {true},
		404: {true},
		408: {false}, // a timeout is not the message's fault
		500: {false},
		502: {false},
	}
	for status, want := range cases {
		se := classifyHTTPSend(status, "", "detail")
		if IsPermanent(se) != want.permanent {
			t.Errorf("status %d: permanent=%v, want %v", status, IsPermanent(se), want.permanent)
		}
	}
	// 503 is a throttle only when it says how long. Without a Retry-After
	// there is nothing to pace against, and inventing one would stall the
	// send on a guess.
	if _, throttled := IsThrottled(classifyHTTPSend(503, "", "x")); throttled {
		t.Error("a bare 503 was treated as a throttle")
	}
	if _, throttled := IsThrottled(classifyHTTPSend(503, "30", "x")); !throttled {
		t.Error("a 503 WITH Retry-After was not treated as a throttle")
	}
}

func TestUnclassifiedErrorIsNeverPermanent(t *testing.T) {
	// Giving up on an error nobody classified discards mail; retrying one
	// costs an attempt. Only one of those is recoverable.
	if IsPermanent(&SendError{Detail: "connection reset"}) {
		t.Error("an unclassified SendError was treated as permanent")
	}
}

func TestParseRetryAfterAcceptsBothForms(t *testing.T) {
	if got := parseRetryAfter("45"); got != 45*time.Second {
		t.Errorf("delta-seconds: %v", got)
	}
	future := time.Now().Add(90 * time.Second).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(future); got <= 0 || got > 95*time.Second {
		t.Errorf("HTTP-date: %v", got)
	}
	for _, bad := range []string{"", "  ", "soon", "-5", "0"} {
		if got := parseRetryAfter(bad); got != 0 {
			t.Errorf("parseRetryAfter(%q) = %v, want 0", bad, got)
		}
	}
	// A date already in the past is "no wait", not a negative one.
	past := time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(past); got != 0 {
		t.Errorf("a past HTTP-date produced %v", got)
	}
}

func TestTheRefusalOfAnUnconnectedInstanceIsPermanent(t *testing.T) {
	err := notConfigured()
	if !errors.Is(err, ErrNotConfigured) {
		t.Errorf("the refusal does not match ErrNotConfigured: %v", err)
	}
	if !IsPermanent(err) {
		t.Error("nothing about waiting connects an instance, yet the refusal is not permanent")
	}
	if !IsNotAccepted(err) {
		t.Error("nothing was handed to a provider, yet the refusal is not marked not accepted")
	}
	if !strings.Contains(err.Error(), "os-deploy email-connection") {
		t.Errorf("the refusal does not name the way out: %v", err)
	}
}

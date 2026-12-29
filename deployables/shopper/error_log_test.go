package shopper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

// A construct's error can name a row whose id derives from a person's address.
// The surface keeps the visitor's answer and the operator's refusal code and
// failure class, but never logs that error's text.
func TestConstructErrorsLogOnlyCodeAndClass(t *testing.T) {
	const (
		rowID     = "v1:campaigns:recipient:0123456789abcdef"
		address   = "person@example.test"
		sensitive = "mutation write: row " + rowID + " refused for " + address
	)
	for _, tc := range []struct {
		name    string
		err     error
		class   string
		refusal string
	}{
		{"an ordinary failure", fmt.Errorf("%s", sensitive), "failed", "undeclared"},
		{"a declared refusal", fmt.Errorf("write: %w", NewRefusal("declined", sensitive)), "failed", "declined"},
		{"a busy gate", fmt.Errorf("%w: %s", memql.ErrWriteGateBusy, sensitive), "busy", "undeclared"},
		{"a lost gate", fmt.Errorf("%w: %s", memql.ErrWriteGateLost, sensitive), "lost", "undeclared"},
		{"a missing capability", fmt.Errorf("%w: %s", memql.ErrCapabilityNotHeld, sensitive), "refused", "undeclared"},
		{"an app that is not there", fmt.Errorf("%w: %s", memql.ErrNotLicensed, sensitive), "refused", "undeclared"},
		{"an invalid argument", fmt.Errorf("%w: %s", memql.ErrInvalidArgument, sensitive), "refused", "undeclared"},
		{"an ended context", fmt.Errorf("%w: %s", context.DeadlineExceeded, sensitive), "ended", "undeclared"},
	} {
		for _, construct := range []string{"form", "read"} {
			t.Run(tc.name+"/"+construct, func(t *testing.T) {
				h, exec := fixture(t)
				exec.err = tc.err
				var logged bytes.Buffer
				h.Logger = slog.New(slog.NewJSONHandler(&logged, nil))

				var rec *httptest.ResponseRecorder
				if construct == "form" {
					form, ok := FormFor("reviews", "review")
					if !ok {
						t.Fatal("the fixture's form is not registered")
					}
					form.Refusals = []string{"declined"}
					rec = httptest.NewRecorder()
					h.serveForm(rec, formRequest(reviewForm, strings.NewReader(goodReview)), readySite(), form, netip.MustParseAddr("198.51.100.7"))
					wantReason := "failed"
					if tc.refusal != "undeclared" {
						wantReason = tc.refusal
					}
					assertRedirect(t, rec, "/reviews/problem", wantReason)
				} else {
					read, ok := ReadFor("reviews", "published")
					if !ok {
						t.Fatal("the fixture's read is not registered")
					}
					read.Refusals = []string{"declined"}
					rec = httptest.NewRecorder()
					h.serveRead(rec, readRequest(publishedRead), readySite(), read)
					wantStatus := http.StatusBadGateway
					if tc.refusal != "undeclared" {
						wantStatus = http.StatusUnprocessableEntity
					}
					if rec.Code != wantStatus {
						t.Fatalf("the read answered %d, want %d", rec.Code, wantStatus)
					}
				}

				text := logged.String()
				for _, private := range []string{sensitive, rowID, address, tc.err.Error()} {
					if strings.Contains(text, private) {
						t.Errorf("the log contains %q: %s", private, text)
					}
				}
				var line map[string]any
				if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &line); err != nil {
					t.Fatalf("the warning is not one JSON line: %q: %v", text, err)
				}
				if line["error"] != tc.class || line["refusal"] != tc.refusal {
					t.Errorf("the warning is %v, want error %q and refusal %q", line, tc.class, tc.refusal)
				}
				if _, exists := line["err"]; exists {
					t.Errorf("the warning still carries the raw err attribute: %v", line)
				}
			})
		}
	}
}

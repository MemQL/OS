package email

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type captureLogin func(*http.Request) (*http.Response, error)

func (f captureLogin) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestIsolatedSignInDelivery(t *testing.T) {
	const endpoint = "https://mail.communication.azure.com"
	const from = "login@example.org"
	link := "https://os.example.org/look#signin=" + strings.Repeat("a", 43)
	called := 0
	s := Service{secret: func(_ context.Context, k string) (string, error) {
		switch k {
		case EndpointSecret:
			return endpoint, nil
		case AccessKeySecret:
			return base64.StdEncoding.EncodeToString(make([]byte, 32)), nil
		}
		t.Fatal("unexpected scope")
		return "", nil
	}}
	s.transport = captureLogin(func(r *http.Request) (*http.Response, error) {
		called++
		var body struct {
			SenderAddress                  string
			Content                        struct{ PlainText, HTML string }
			UserEngagementTrackingDisabled bool
		}
		if r.URL.Host != "mail.communication.azure.com" || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || !body.UserEngagementTrackingDisabled || body.SenderAddress != from || !strings.Contains(body.Content.PlainText, link) || !strings.Contains(body.Content.HTML, link) || r.Header.Get("Operation-Id") == "" {
			t.Fatal("delivery contract")
		}
		return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if s.deliverSignIn(context.Background(), endpoint, from, "reader@example.org", link, time.Minute) != nil || called != 1 {
		t.Fatal("mail")
	}
	if s.deliverSignIn(context.Background(), "https://other.communication.azure.com", from, "reader@example.org", link, time.Minute) == nil || called != 1 {
		t.Fatal("connection drift")
	}
}

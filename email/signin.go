package email

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/mail"
	"os"
	"regexp"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/identity/magiclink"
	"github.com/MemQL/Engine/core/id"
)

var loginEndpoint = regexp.MustCompile(`^https://[a-z0-9-]+(\.[a-z0-9-]+)?\.communication\.azure\.com$`)
var errLogin = errors.New("sign-in delivery unavailable")

// BrowserSignInDelivery runs only on the sign-in node. Pinning the endpoint
// separately prevents a connection change from redirecting login links.
func (s *Service) BrowserSignInDelivery(w *app.Wiring) (magiclink.Delivery, error) {
	endpoint := os.Getenv("MEMQL_IDENTITY_BROWSER_ACS_ENDPOINT")
	if w.NodeType() != "identity" || !loginEndpoint.MatchString(endpoint) {
		return nil, errLogin
	}
	scope, err := w.Secrets(EndpointSecret, AccessKeySecret)
	if err != nil {
		return nil, errLogin
	}
	private := &Service{secret: scope.Resolve, transport: s.transport}
	return func(ctx context.Context, from, to, link string, lifetime time.Duration) error {
		return private.deliverSignIn(ctx, endpoint, from, to, link, lifetime)
	}, nil
}

// Use the transport directly. A sign-in link must never enter campaign
// rendering, click tracking, delivery receipts, stored bodies or retries.
func (s *Service) deliverSignIn(ctx context.Context, endpoint, from, to, link string, lifetime time.Duration) error {
	for _, address := range []string{from, to} {
		a, err := mail.ParseAddress(address)
		if err != nil || a.Address != address {
			return errLogin
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	sender, err := s.sender(ctx)
	if err != nil || sender.cfg.Endpoint != endpoint {
		return errLogin
	}
	help := fmt.Sprintf("Open this link to sign in. If it opens in a different browser, choose Generate code and enter it where you started. Never share the code. The link works once and expires in %d minutes.", (lifetime+time.Minute-1)/time.Minute)
	const note = "If you did not request this email, ignore it."
	body, err := json.Marshal(map[string]any{
		"senderAddress": from,
		"recipients":    map[string]any{"to": []map[string]string{{"address": to}}},
		"content": map[string]string{"subject": "Sign in to MemQL", "plainText": help + "\n\n" + link + "\n\n" + note,
			"html": "<p>" + help + "</p><p><a href=\"" + html.EscapeString(link) + "\">Sign in to MemQL</a></p><p>" + note + "</p>"},
		"userEngagementTrackingDisabled": true,
	})
	if err != nil || sender.post(ctx, id.NewShortId(), body) != nil {
		return errLogin
	}
	return nil
}

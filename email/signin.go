package email

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/mail"
	"net/url"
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
	private, endpoint, err := s.signInSender(w)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, from, to, link string, lifetime time.Duration) error {
		return private.deliverSignIn(ctx, endpoint, from, to, link, lifetime)
	}, nil
}

// OwnerInvitationDelivery writes the invitations to the two owner roles, on
// the same node and with the same pin.
func (s *Service) OwnerInvitationDelivery(w *app.Wiring) (magiclink.OwnerInvitationDelivery, error) {
	private, endpoint, err := s.signInSender(w)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, in magiclink.OwnerInvitation) error {
		return private.deliverInvitation(ctx, endpoint, in)
	}, nil
}

func (s *Service) signInSender(w *app.Wiring) (*Service, string, error) {
	endpoint := os.Getenv("MEMQL_IDENTITY_BROWSER_ACS_ENDPOINT")
	if w.NodeType() != "identity" || !loginEndpoint.MatchString(endpoint) {
		return nil, "", errLogin
	}
	scope, err := w.Secrets(EndpointSecret, AccessKeySecret)
	if err != nil {
		return nil, "", errLogin
	}
	return &Service{secret: scope.Resolve, transport: s.transport, logger: w.Logger()}, endpoint, nil
}

func (s *Service) deliverSignIn(ctx context.Context, endpoint, from, to, link string, lifetime time.Duration) error {
	return s.deliverLink(ctx, endpoint, from, to, linkLetter{
		subject: "Sign in to MemQL",
		lead:    fmt.Sprintf("Open this link to sign in. If it opens in a different browser, choose Generate code and enter it where you started. Never share the code. The link works once and expires in %d minutes.", (lifetime+time.Minute-1)/time.Minute),
		link:    link,
		label:   "Sign in to MemQL",
		note:    "If you did not request this email, ignore it.",
	})
}

func (s *Service) deliverInvitation(ctx context.Context, endpoint string, in magiclink.OwnerInvitation) error {
	subject := "You are invited to become " + in.Role
	at, err := url.Parse(in.Link)
	if err != nil || at.Host == "" {
		return s.unsent(subject, "the link is not a whole address")
	}
	return s.deliverLink(ctx, endpoint, in.From, in.To, linkLetter{
		subject: subject,
		lead:    fmt.Sprintf("You are invited to become %s on %s. Open this link to review the invitation and accept it with a passkey. The link works once and expires in %d hours. Never forward it.", in.Role, at.Host, int(in.Lifetime.Hours())),
		link:    in.Link,
		label:   "Review the invitation",
		note:    "If you did not expect this email, ignore it.",
	})
}

// linkLetter is a letter around one private link.
type linkLetter struct{ subject, lead, link, label, note string }

// unsent is all that Identity hears of a letter that did not go. The operator
// finds the cause in this node's log, with no link, address or key.
func (s *Service) unsent(subject, cause string) error {
	if s.logger != nil {
		s.logger.Warn("a letter with a private link was not sent", "letter", subject, "cause", cause)
	}
	return errLogin
}

// Use the transport directly. A private link must never enter campaign
// rendering, click tracking, delivery receipts, stored bodies or retries.
func (s *Service) deliverLink(ctx context.Context, endpoint, from, to string, l linkLetter) error {
	for _, address := range []string{from, to} {
		a, err := mail.ParseAddress(address)
		if err != nil || a.Address != address {
			return s.unsent(l.subject, "an address is not a plain one")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	sender, err := s.sender(ctx)
	if err != nil {
		return s.unsent(l.subject, err.Error())
	}
	if sender.cfg.Endpoint != endpoint {
		return s.unsent(l.subject, "the connection is not the one that MEMQL_IDENTITY_BROWSER_ACS_ENDPOINT names")
	}
	body, err := json.Marshal(map[string]any{
		"senderAddress": from,
		"recipients":    map[string]any{"to": []map[string]string{{"address": to}}},
		"content": map[string]string{"subject": l.subject, "plainText": l.lead + "\n\n" + l.link + "\n\n" + l.note,
			"html": "<p>" + html.EscapeString(l.lead) + "</p><p><a href=\"" + html.EscapeString(l.link) + "\">" + html.EscapeString(l.label) + "</a></p><p>" + html.EscapeString(l.note) + "</p>"},
		"userEngagementTrackingDisabled": true,
	})
	if err == nil {
		err = sender.post(ctx, id.NewShortId(), body)
	}
	if err != nil {
		return s.unsent(l.subject, err.Error())
	}
	return nil
}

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
	"strings"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/identity/magiclink"
	"github.com/MemQL/Engine/component/memql"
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

// OwnerLetterDelivery sends what the sign-in node writes to an owner about who can sign in, on
// the same node and with the same pin. Such a letter has no private link.
func (s *Service) OwnerLetterDelivery(w *app.Wiring) (func(ctx context.Context, from, to, subject, text string) error, error) {
	private, endpoint, err := s.signInSender(w)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, from, to, subject, text string) error {
		return private.deliverOwnerLetter(ctx, endpoint, from, to, subject, text)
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
	return &Service{secret: scope.Resolve, transport: s.transport, letters: s.letters, now: s.now, logger: w.Logger()}, endpoint, nil
}

func (s *Service) deliverSignIn(ctx context.Context, endpoint, from, to, link string, lifetime time.Duration) error {
	letter := linkLetter{
		subject: "Sign in to MemQL",
		lead:    "Open this link to sign in. If it opens in a different browser, choose Generate code and enter it where you started. Never share the code.",
		link:    link,
		label:   "Sign in to MemQL",
		note:    "If you did not request this email, ignore it.",
	}
	if magiclink.LetterFor(ctx) == magiclink.ForPasskey {
		// What the Engine's own mailbox says of it: the code is worth more here.
		letter.subject, letter.label = "Add a passkey to your account", "Add a passkey"
		letter.lead = "Open this link to add a passkey to your account. With that passkey you then approve what you began. The link itself approves nothing. In a different browser, choose Generate code and enter the code in the browser where you started. Whoever has this code can add a passkey to your account and sign in as you. Give it to nobody."
	}
	letter.lead += fmt.Sprintf(" The link works once and expires in %d minutes.", (lifetime+time.Minute-1)/time.Minute)
	return s.deliverLink(ctx, endpoint, from, to, letter)
}

func (s *Service) deliverInvitation(ctx context.Context, endpoint string, in magiclink.OwnerInvitation) error {
	subject := "You are invited to become " + in.Role
	at, err := url.Parse(in.Link)
	if err != nil || at.Host == "" {
		return s.unsent(linkUnsent, subject, "the link is not a whole address")
	}
	return s.deliverLink(ctx, endpoint, in.From, in.To, linkLetter{
		subject: subject,
		lead:    fmt.Sprintf("You are invited to become %s on %s. Open this link to review the invitation and accept it with a passkey. The link works once and expires in %d hours. Never forward it.", in.Role, at.Host, int(in.Lifetime.Hours())),
		link:    in.Link,
		label:   "Review the invitation",
		note:    "If you did not expect this email, ignore it.",
	})
}

// deliverOwnerLetter sends the words of the sign-in node as they are.
func (s *Service) deliverOwnerLetter(ctx context.Context, endpoint, from, to, subject, text string) error {
	var page strings.Builder
	for paragraph := range strings.SplitSeq(strings.TrimSpace(text), "\n\n") {
		page.WriteString("<p>" + html.EscapeString(paragraph) + "</p>")
	}
	return s.deliver(ctx, endpoint, from, to, ownerUnsent, subject, text, page.String())
}

// linkLetter is a letter around one private link.
type linkLetter struct{ subject, lead, link, label, note string }

func (s *Service) deliverLink(ctx context.Context, endpoint, from, to string, l linkLetter) error {
	return s.deliver(ctx, endpoint, from, to, linkUnsent, l.subject, l.lead+"\n\n"+l.link+"\n\n"+l.note,
		"<p>"+html.EscapeString(l.lead)+"</p><p><a href=\""+html.EscapeString(l.link)+"\">"+html.EscapeString(l.label)+"</a></p><p>"+html.EscapeString(l.note)+"</p>")
}

// What the log says of a letter that did not go.
const (
	linkUnsent  = "a letter with a private link was not sent"
	ownerUnsent = "a letter to an owner was not sent"
)

// unsent is all that Identity hears of a letter that did not go. The operator
// finds the cause in this node's log, with no link, address or key.
func (s *Service) unsent(says, subject, cause string) error {
	if s.logger != nil {
		s.logger.Warn(says, "letter", subject, "cause", cause)
	}
	return errLogin
}

// Use the transport directly. A private link must never enter campaign
// rendering, click tracking, delivery receipts, stored bodies or retries.
func (s *Service) deliver(ctx context.Context, endpoint, from, to, unsent, subject, plain, page string) error {
	for _, address := range []string{from, to} {
		a, err := mail.ParseAddress(address)
		if err != nil || a.Address != address {
			return s.unsent(unsent, subject, "an address is not a plain one")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	sender, err := s.sender(ctx)
	if err != nil {
		return s.unsent(unsent, subject, err.Error())
	}
	if sender.cfg.Endpoint != endpoint {
		return s.unsent(unsent, subject, "the connection is not the one that MEMQL_IDENTITY_BROWSER_ACS_ENDPOINT names")
	}
	body, err := json.Marshal(map[string]any{
		"senderAddress":                  from,
		"recipients":                     map[string]any{"to": []map[string]string{{"address": to}}},
		"content":                        map[string]string{"subject": subject, "plainText": plain, "html": page},
		"userEngagementTrackingDisabled": true,
	})
	if err == nil {
		letter := s.letterID(ctx)
		if letter == "" {
			err = sender.post(ctx, id.NewShortId(), body)
		} else {
			err = s.post(ctx, sender, letter, body)
		}
	}
	if err != nil {
		return s.unsent(unsent, subject, err.Error())
	}
	return nil
}

// letterID is the id of the letter that is being sent, and "" for one that nothing waits for.
func (s *Service) letterID(ctx context.Context) string {
	if s.goesUnder != nil {
		return s.goesUnder()
	}
	return memql.IdentityLetterID(ctx)
}

// post sends a letter that something waits for, under the letter's own id. So a report about it
// names the letter (cameBack), nothing is stored about it, and one that is sent twice goes once.
func (s *Service) post(ctx context.Context, sender *ACSSender, letter string, body []byte) error {
	err := sender.post(ctx, letter, body)
	var refused *SendError
	if !errors.As(err, &refused) || !refused.HeldEarlier {
		return err
	}
	// Azure has it from an earlier time that this node could not finish.
	state, _, unread := sender.getOperation(ctx, letter)
	switch {
	case unread != nil:
		return unread
	case state == "accepted" || state == "running" || state == "succeeded":
		return nil
	case state == "failed" || state == "canceled":
		// Under this id it never goes. Said to have come back, another one takes its place.
		if _, untold := s.cameBack(ctx, letter); untold != nil {
			return untold
		}
	}
	return err
}

// lettersBack is how the Engine hears that a letter of its own came back.
type lettersBack interface {
	IdentityLetterBounced(ctx context.Context, letter string, now time.Time) (bool, error)
}

// cameBack tells the Engine that a letter did not arrive. It answers false for a message that is
// no such letter, or of which the Engine heard already.
func (s *Service) cameBack(ctx context.Context, letter string) (bool, error) {
	if s.letters == nil {
		return false, nil
	}
	return s.letters.IdentityLetterBounced(ctx, letter, s.clock())
}

// didNotArrive are the reports after which nobody has the message.
var didNotArrive = map[string]bool{"bounced": true, "suppressed": true, "failed": true, "quarantined": true, "filtered-spam": true}

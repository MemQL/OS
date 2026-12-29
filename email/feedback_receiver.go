package email

// feedback_receiver.go -- the owner's builtins that seal the delivery report
// receiver (feedback.go) as one instance secret, FeedbackSecret, and clear it.
// Whoever may connect the instance (connectionOwner) sets or clears it. Nothing
// is asked of Azure: the owner makes the Event Grid subscription, whose static
// delivery attributes carry the same secret and account, and its validation reaches the
// receiver once the receiver is set.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/core/id"
)

// feedbackHold is the gate the receiver is written under.
const feedbackHold = "email:feedback"

var (
	// feedbackBearerPattern is a secret Event Grid can send as a bearer token
	// in one header value: RFC 6750's token characters, no space and no comma,
	// at least 32 of them.
	feedbackBearerPattern = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{32,256}$`)
	// feedbackSubscriptionPattern is a name Event Grid takes for an event
	// subscription.
	feedbackSubscriptionPattern = regexp.MustCompile(`^[A-Za-z0-9-]{3,64}$`)
	// feedbackTopicPattern is the id of an Azure Communication Services
	// resource, the topic of its events.
	feedbackTopicPattern = regexp.MustCompile(`(?i)^/subscriptions/[^/\s]+/resourceGroups/[^/\s]+/providers/Microsoft\.Communication/CommunicationServices/[^/\s]+$`)
)

// invalid is the reason Event Grid could not deliver to the receiver as it is
// configured, or "".
func (r feedbackReceiver) invalid() string {
	switch {
	case r.AccountID == "" || len(r.AccountID) > 128 || memql.BareShortId(r.AccountID) != r.AccountID || strings.ContainsAny(r.AccountID, ":/\\\r\n\t "):
		return "account_invalid"
	case !feedbackBearerPattern.MatchString(r.Secret):
		return "secret_invalid"
	case !feedbackSubscriptionPattern.MatchString(r.Subscription):
		return "subscription_invalid"
	case len(r.Topic) > 1024 || !feedbackTopicPattern.MatchString(r.Topic):
		return "topic_invalid"
	}
	return ""
}

// setReceiver is the builtin emailSetFeedbackReceiver's handler, the
// capability setFeedbackReceiver: it seals the receiver over the row of
// FeedbackSecret it finds, or in a new one, and answers {reason, accountId,
// subscription, topic, fingerprint} -- never the secret, of which only the
// fingerprint is written in the clear. A receiver Event Grid could not deliver
// to is refused by its reason alone, with nothing held or written.
func (s *Service) setReceiver(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	person, writer, err := s.connectionOwner(ctx)
	if err != nil {
		return nil, err
	}
	text := func(name string) string { value, _ := args[name].(string); return value }
	receiver := feedbackReceiver{AccountID: text("accountId"), Secret: text("secret"), Subscription: text("subscription"), Topic: text("topic")}
	if reason := receiver.invalid(); reason != "" {
		return emailResult(map[string]any{"reason": reason})
	}
	value, err := json.Marshal(receiver)
	if err != nil {
		return nil, err
	}
	fingerprint := secret.Fingerprint(receiver.Secret)
	reason, _, err := s.writeReceiver(writer, person, string(value), fingerprint, true)
	if err != nil {
		return nil, err
	}
	if reason != "ok" {
		return emailResult(map[string]any{"reason": reason})
	}
	return emailResult(map[string]any{
		"reason": "ok", "accountId": receiver.AccountID, "subscription": receiver.Subscription, "topic": receiver.Topic, "fingerprint": fingerprint,
	})
}

// clearReceiver is the builtin emailClearFeedbackReceiver's handler, the
// capability clearFeedbackReceiver: it seals an empty receiver, inactive, over
// the row it finds, so every report is refused from then on, and answers
// {reason, cleared}. With no row there is nothing to clear, and nothing is
// written.
func (s *Service) clearReceiver(ctx context.Context, _ map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	person, writer, err := s.connectionOwner(ctx)
	if err != nil {
		return nil, err
	}
	reason, cleared, err := s.writeReceiver(writer, person, "{}", "cleared", false)
	if err != nil {
		return nil, err
	}
	if reason != "ok" {
		return emailResult(map[string]any{"reason": reason})
	}
	return emailResult(map[string]any{"reason": "ok", "cleared": cleared})
}

// writeReceiver seals value as FeedbackSecret, added by user, under the
// receiver's hold: over the one row of the name it finds, fresh, or, when it
// finds none, in a new row if active, and nowhere if not. Two rows of the name
// are refused (secret_name_ambiguous), with nothing written. ctx is the writer
// that connectionOwner gave.
func (s *Service) writeReceiver(ctx context.Context, user, value, fingerprint string, active bool) (reason string, written bool, err error) {
	ctx = memql.ContextWithFreshRead(ctx)
	hold, err := s.hold(ctx, feedbackHold)
	if err != nil {
		return "", false, err
	}
	defer hold.Release()
	ids, err := s.find(ctx, FeedbackSecret)
	if err != nil {
		return "", false, err
	}
	if len(ids) > 1 {
		return "secret_name_ambiguous", false, nil
	}
	rowID := rand.Text()
	switch {
	case len(ids) == 1:
		rowID = ids[0]
	case !active:
		return "ok", false, nil
	}
	sealed, _, err := secret.Encrypt(value)
	if err != nil {
		return "", false, err
	}
	if err := hold.Verify(ctx); err != nil {
		return "", false, err
	}
	if _, err := s.call(ctx, "mutation setGlobalSecret", map[string]any{
		"id": rowID, "name": FeedbackSecret, "encryptedValue": sealed, "fingerprint": fingerprint, "kind": "webhook_secret",
		"description": "The email delivery report receiver: its account, Event Grid secret, subscription and topic.",
		"addedBy":     user, "active": active,
	}); err != nil {
		return "", false, err
	}
	return "ok", true, nil
}

// emailResult is a builtin's one node, which carries its reply.
func emailResult(reply map[string]any) ([]memorynodes.MemoryNode, error) {
	payload, err := json.Marshal(reply)
	if err != nil {
		return nil, err
	}
	return []memorynodes.MemoryNode{{ID: "email:" + id.NewShortId(), Concept: "integration:email:result", Type: memorynodes.NodeTypeObject, CreatedAt: time.Now().UTC(), Payload: payload}}, nil
}

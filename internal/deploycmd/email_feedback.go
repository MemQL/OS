package deploycmd

import (
	"context"
	"errors"
)

// EmailFeedback sets the receiver of the delivery reports Azure Event Grid
// posts for the instance's ACS resource: the account they are matched in, the
// event subscription's name, the resource's id as its topic, and the secret
// the subscription sends as its bearer, which goes only to the builtin and is
// never printed. It prints the receiver as stored and the secret's
// fingerprint.
func EmailFeedback(ctx context.Context, c Call, account, subscription, topic, secret string) (map[string]any, error) {
	row, err := single(ctx, c, "builtin emailSetFeedbackReceiver", map[string]any{
		"accountId": account, "subscription": subscription, "topic": topic, "secret": secret,
	})
	if err != nil {
		return nil, err
	}
	switch col(row, "reason") {
	case "ok":
		return map[string]any{
			"accountId": col(row, "accountId"), "subscription": col(row, "subscription"), "topic": col(row, "topic"),
			"status": "set", "fingerprint": col(row, "fingerprint"),
		}, nil
	case "account_invalid":
		return nil, errors.New("the account must be the bare id of an organization of the instance")
	case "secret_invalid":
		return nil, errors.New("MEMQL_ACS_FEEDBACK_SECRET must hold 32 to 256 of the characters A-Z, a-z, 0-9 and . _ ~ + / = -")
	case "subscription_invalid":
		return nil, errors.New("the subscription must be the event subscription's name: 3 to 64 letters, digits and hyphens")
	case "topic_invalid":
		return nil, errors.New("the topic must be the resource's id, /subscriptions/.../resourceGroups/.../providers/Microsoft.Communication/CommunicationServices/NAME")
	case "secret_name_ambiguous":
		return nil, errors.New("the instance holds more than one secret under the receiver's name; nothing was stored")
	default:
		return nil, errors.New("the email feedback receiver was refused")
	}
}

// EmailFeedbackClear clears the receiver, so every report is refused from
// then on. It prints cleared, or none when no receiver was set.
func EmailFeedbackClear(ctx context.Context, c Call) (map[string]any, error) {
	row, err := single(ctx, c, "builtin emailClearFeedbackReceiver", map[string]any{})
	if err != nil {
		return nil, err
	}
	switch {
	case col(row, "reason") == "ok" && row["cleared"] == true:
		return map[string]any{"status": "cleared"}, nil
	case col(row, "reason") == "ok":
		return map[string]any{"status": "none"}, nil
	case col(row, "reason") == "secret_name_ambiguous":
		return nil, errors.New("the instance holds more than one secret under the receiver's name; nothing was cleared")
	default:
		return nil, errors.New("clearing the email feedback receiver was refused")
	}
}

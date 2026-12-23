package deploycmd

import (
	"context"
	"errors"
	"fmt"
)

// The canonical prefixes of the other ids the newsletter commands take. Each
// is sent bare.
const (
	templateType = "v1:campaigns:template:"
	senderType   = "v1:campaigns:senderIdentity:"
	audienceType = "v1:campaigns:audience:"
)

// asked runs one of the instance's commands that answers a refusal as a
// result, {reason, message}: the message is the error, and any other answer is
// the row.
func asked(ctx context.Context, c Call, op string, args map[string]any) (map[string]any, error) {
	row, err := single(ctx, c, op, args)
	if err != nil {
		return nil, err
	}
	if reason := col(row, "reason"); reason != "ok" {
		if message := col(row, "message"); message != "" {
			return nil, errors.New(message)
		}
		return nil, fmt.Errorf("the instance refused: %s", reason)
	}
	return row, nil
}

// picked are the fields of a row a command prints: what an instance answers
// beside them is never printed.
func picked(row map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, key := range keys {
		out[key] = row[key]
	}
	return out
}

// EmailTest sends one of an organization's emails once, to one address, as a
// test, and prints what went: the template's revision and status, the subject,
// the mailbox it went out as, and the tags nothing filled in.
func EmailTest(ctx context.Context, c Call, templateID, senderID, to string) (map[string]any, error) {
	templateID, senderID = bareIn(templateType, templateID), bareIn(senderType, senderID)
	if templateID == "" || senderID == "" {
		return nil, errors.New("expected a template ID and a sender ID")
	}
	row, err := asked(ctx, c, "builtin campaignTestEmail", map[string]any{"templateId": templateID, "senderIdentityId": senderID, "to": to})
	if err != nil {
		return nil, err
	}
	out := picked(row, "templateId", "revision", "templateStatus", "subject", "sender", "unfilled")
	out["status"] = "sent"
	return out, nil
}

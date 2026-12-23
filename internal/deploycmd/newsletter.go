package deploycmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// personFields are what a list prints of a person.
var personFields = []string{"recipientId", "email", "displayName", "stands", "why", "source", "joinedAt", "confirmedAt", "unsubscribedAt"}

// EmailPeople reads one page of an audience's people and where each stands,
// those who stand as stands says when it is given, from after, the next of the
// page before. An empty next is the end.
func EmailPeople(ctx context.Context, c Call, audienceID, stands, after string) (map[string]any, error) {
	if audienceID = bareIn(audienceType, audienceID); audienceID == "" {
		return nil, errors.New("expected an audience ID")
	}
	args := map[string]any{"audienceId": audienceID}
	if stands != "" {
		args["stands"] = stands
	}
	if after != "" {
		args["after"] = after
	}
	row, err := asked(ctx, c, "builtin campaignPeople", args)
	if err != nil {
		return nil, err
	}
	people := []map[string]any{}
	for _, person := range records(row["people"]) {
		people = append(people, picked(person, personFields...))
	}
	return map[string]any{"audienceId": audienceID, "name": col(row, "name"), "people": people, "next": col(row, "next")}, nil
}

// EmailPeopleCount counts an audience's people by where they stand, and names
// nobody.
func EmailPeopleCount(ctx context.Context, c Call, audienceID string) (map[string]any, error) {
	if audienceID = bareIn(audienceType, audienceID); audienceID == "" {
		return nil, errors.New("expected an audience ID")
	}
	row, err := asked(ctx, c, "builtin campaignPeople", map[string]any{"audienceId": audienceID, "countOnly": true})
	if err != nil {
		return nil, err
	}
	return picked(row, "audienceId", "name", "total", "counts"), nil
}

// EmailPeopleExport writes the people EmailPeople reads to out, every page,
// one JSON object a line, and prints how many: the file alone names them.
func EmailPeopleExport(ctx context.Context, c Call, audienceID, stands string, out io.Writer) (map[string]any, error) {
	lines, written := json.NewEncoder(out), 0
	lines.SetEscapeHTML(false)
	seen := map[string]bool{}
	for after := ""; ; {
		page, err := EmailPeople(ctx, c, audienceID, stands, after)
		if err != nil {
			return nil, err
		}
		for _, person := range records(page["people"]) {
			if err := lines.Encode(person); err != nil {
				return nil, errors.New("cannot write the people file")
			}
			written++
		}
		if after = col(page, "next"); after == "" {
			return map[string]any{"audienceId": page["audienceId"], "name": page["name"], "written": written}, nil
		}
		if seen[after] {
			return nil, errors.New("the instance answered the same page twice")
		}
		seen[after] = true
	}
}

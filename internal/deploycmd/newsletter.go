package deploycmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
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
	return accepted(row)
}

// accepted is the answer of such a command, or its refusal as the error.
func accepted(row map[string]any) (map[string]any, error) {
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
	if note := col(row, "note"); note != "" {
		out["status"], out["note"] = "handed over", note
	}
	return out, nil
}

// EmailAdd adds one person to an audience by hand, waiting to confirm, and
// prints how they stand; somebody on it already is left as they are.
func EmailAdd(ctx context.Context, c Call, audienceID, address, name string) (map[string]any, error) {
	if audienceID = bareIn(audienceType, audienceID); audienceID == "" {
		return nil, errors.New("expected an audience ID")
	}
	args := map[string]any{"audienceId": audienceID, "email": address}
	if name != "" {
		args["displayName"] = name
	}
	row, err := asked(ctx, c, "builtin campaignAddPerson", args)
	if err != nil {
		return nil, err
	}
	// Somebody who may not see who is on the list is told nothing of the person.
	if col(row, "stands") == "" && col(row, "message") != "" {
		return picked(row, "audienceId", "message"), nil
	}
	return picked(row, "audienceId", "recipientId", "added", "stands"), nil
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

// newsletterWord is a newsletter's status as a person reads it: the instance
// keeps a newsletter as a journey, with a journey's words.
func newsletterWord(status string) string {
	switch status {
	case "draft":
		return "preparing"
	case "active":
		return "sending"
	case "paused":
		return "stopped"
	case "archived":
		return "ended"
	}
	return status
}

// NewsletterSend prints what a newsletter would send, to how many and as whom,
// with the value that confirms exactly that, and changes nothing. Given that
// value it starts the newsletter, however many calls the instance takes to
// enroll its people. One that started is printed as it is.
func NewsletterSend(ctx context.Context, c Call, templateID, audienceID, senderID, confirm string, track bool) (map[string]any, error) {
	templateID, audienceID, senderID = bareIn(templateType, templateID), bareIn(audienceType, audienceID), bareIn(senderType, senderID)
	if templateID == "" || audienceID == "" || senderID == "" {
		return nil, errors.New("expected a template ID, an audience ID and a sender ID")
	}
	args := map[string]any{"templateId": templateID, "audienceId": audienceID, "senderIdentityId": senderID}
	if confirm != "" {
		args["confirm"] = confirm
	}
	if track {
		args["track"] = true
	}
	for enrolled := -1; ; {
		row, err := asked(ctx, c, "builtin campaignSendNewsletter", args)
		if err != nil {
			return nil, err
		}
		switch status := col(row, "status"); {
		case status == "not started":
			return picked(row, "journeyId", "status", "people", "leftOut", "audienceId", "audience", "templateId", "revision", "name", "subject", "sender", "tracked", "perHour", "hours", "confirm"), nil
		case row["again"] == true:
			return map[string]any{"journeyId": col(row, "journeyId"), "status": newsletterWord(status), "started": col(row, "started"), "again": true}, nil
		case status != "preparing":
			return map[string]any{"journeyId": col(row, "journeyId"), "status": newsletterWord(status), "started": col(row, "started"), "people": row["people"]}, nil
		}
		now, err := number(row, "enrolled")
		if err != nil {
			return nil, err
		}
		if now <= enrolled {
			return nil, errors.New("the instance stopped preparing the newsletter; nothing was sent, and the same command goes on")
		}
		enrolled = now
	}
}

// skippedReasons are why a newsletter's person was not mailed, as their run
// says it.
var skippedReasons = []string{"unsubscribed", "suppressed", "not confirmed", "bounced", "complained", "membership renewed", "address changed", "removed", "left out", "automation retired"}

// providerStatuses are what the provider's delivery reports settle a message
// as.
var providerStatuses = []string{"delivered", "bounced", "suppressed", "quarantined", "filtered-spam", "failed", "expanded"}

// reports is what the provider's delivery reports said of the messages which
// names, sent of them: each status that has any, and how many have no report.
// Past the engine's window a count is only a floor: atLeast says whether sent
// or any other is one, and then how many have no report is not told.
func reports(ctx context.Context, c Call, which map[string]any, sent int, atLeast bool) (map[string]any, bool, error) {
	out := map[string]any{}
	for _, status := range providerStatuses {
		if sent <= 0 && !atLeast {
			break
		}
		args := map[string]any{"status": "sent", "providerStatus": status}
		maps.Copy(args, which)
		n, past, err := counted(ctx, c, "query deliveryCounts", args)
		if err != nil {
			return nil, false, err
		}
		if atLeast = atLeast || past; n > 0 {
			out[status], sent = n, sent-n
		}
	}
	if !atLeast {
		out["noReport"] = max(sent, 0)
	}
	return out, atLeast, nil
}

// addressPattern finds an address in a provider's error.
var addressPattern = regexp.MustCompile(`[^\s<>"'` + "`" + `,;:()]+@[^\s<>"'` + "`" + `,;:()]+`)

// failuresNeed stands where the reasons would, for somebody who is not shown them.
const failuresNeed = "Why they failed is shown with the permission \"See who gets them\"."

// NewsletterStatus reads, and only reads, how a newsletter stands: how many of
// its people wait, were sent it, failed and why, and were skipped and why, and
// what the provider reported of the sent, and of one that is tracked how many
// were opened or had a link followed. It names no person.
func NewsletterStatus(ctx context.Context, c Call, id string) (map[string]any, error) {
	if id = bareIn(journeyType, id); id == "" {
		return nil, errors.New("expected a newsletter ID")
	}
	rows, err := c(ctx, "query journeyById", map[string]any{"journeyId": id})
	if err != nil {
		return nil, err
	}
	var trigger struct{ Kind, AudienceID string }
	var steps []struct {
		TemplateID, TemplateRevision, SentAs string
		Tracked                              bool
	}
	if len(rows) == 1 {
		if err := errors.Join(decodeStored(rows[0]["trigger"], &trigger), decodeStored(rows[0]["steps"], &steps)); err != nil {
			return nil, fmt.Errorf("newsletter %s: %w", id, err)
		}
	}
	if len(rows) != 1 || trigger.Kind != "newsletter" || len(steps) != 1 {
		return nil, fmt.Errorf("no newsletter %s is readable", id)
	}
	atLeast := false
	runs := func(args map[string]any) (int, error) {
		args["journeyId"] = id
		n, past, err := counted(ctx, c, "query journeyEnrollmentCounts", args)
		atLeast = atLeast || past
		return n, err
	}
	counts := map[string]int{}
	for _, status := range []string{"active", "completed", "failed", "exited"} {
		if counts[status], err = runs(map[string]any{"status": status}); err != nil {
			return nil, err
		}
	}
	skipped, left := map[string]any{}, counts["exited"]
	for _, reason := range skippedReasons {
		if left <= 0 && !atLeast {
			break
		}
		n, err := runs(map[string]any{"status": "exited", "exitReason": reason})
		if err != nil {
			return nil, err
		}
		if n > 0 {
			skipped[reason], left = n, left-n
		}
	}
	if left > 0 && !atLeast {
		skipped["other"] = left
	}
	failures := []string{}
	if counts["failed"] > 0 {
		failed, err := c(ctx, "query journeyEnrollmentsByStatus", map[string]any{"journeyId": id, "status": "failed"})
		if err != nil {
			return nil, err
		}
		// Emails failed and no run that did is shown: that takes the permission.
		if len(failed) == 0 {
			failures = append(failures, failuresNeed)
		}
		for _, run := range failed {
			if why := addressPattern.ReplaceAllString(col(run, "lastError"), "[address]"); !slices.Contains(failures, why) {
				failures = append(failures, why)
			}
		}
	}
	provider, atLeast, err := reports(ctx, c, map[string]any{"journeyId": id}, counts["completed"], atLeast)
	if err != nil {
		return nil, err
	}
	status := newsletterWord(col(rows[0], "status"))
	switch {
	case status == "ended" && (counts["active"] > 0 || skipped["automation retired"] != nil):
		status = "cancelled"
	case status == "ended", status == "sending" && counts["active"] == 0:
		status = "finished"
	}
	out := map[string]any{
		"journeyId": id, "name": col(rows[0], "name"), "status": status, "started": col(rows[0], "activatedAt"),
		"lastError":  addressPattern.ReplaceAllString(col(rows[0], "lastError"), "[address]"),
		"audienceId": bareOf(trigger.AudienceID), "templateId": bareOf(steps[0].TemplateID), "revision": steps[0].TemplateRevision, "sender": steps[0].SentAs,
		"people": counts["active"] + counts["completed"] + counts["failed"] + counts["exited"], "waiting": counts["active"], "sent": counts["completed"],
		"failed": counts["failed"], "failures": failures, "skipped": skipped, "reports": provider, "tracked": steps[0].Tracked,
	}
	if atLeast {
		out["atLeast"] = true
	}
	if steps[0].Tracked {
		for _, kind := range []string{"opened", "clicked"} {
			if out[kind], _, err = counted(ctx, c, "query newsletterEngagementCounts", map[string]any{"journeyId": id, "kind": kind}); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// EmailReport counts what became of an organization's emails, automated ones
// and newsletters, by template, or of the one template named: how many were
// sent, failed or were skipped, and what the provider reported of the sent. An
// email nobody was sent is left out, unless it was named. It names no person.
func EmailReport(ctx context.Context, c Call, account, templateID string) (map[string]any, error) {
	if account = bareIn(accountType, account); account == "" {
		return nil, errors.New("expected an account ID")
	}
	op, args := "query templates", map[string]any(nil)
	if templateID != "" {
		if templateID = bareIn(templateType, templateID); templateID == "" {
			return nil, errors.New("expected a template ID")
		}
		op, args = "query templateById", map[string]any{"templateId": templateID}
	}
	rows, err := c(ctx, op, args)
	if err != nil {
		return nil, err
	}
	emails := []map[string]any{}
	for _, row := range rows {
		if bareOf(col(row, "accountId")) != account {
			continue
		}
		id := bareOf(col(row, "id"))
		email, tried, atLeast := map[string]any{"templateId": id, "name": col(row, "name"), "subject": col(row, "subject")}, 0, false
		for _, status := range []string{"sent", "failed", "skipped"} {
			n, past, err := counted(ctx, c, "query deliveryCounts", map[string]any{"templateId": id, "status": status})
			if err != nil {
				return nil, err
			}
			email[status], tried, atLeast = n, tried+n, atLeast || past
		}
		if tried == 0 && templateID == "" {
			continue
		}
		if email["reports"], atLeast, err = reports(ctx, c, map[string]any{"templateId": id}, email["sent"].(int), atLeast); err != nil {
			return nil, err
		}
		if atLeast {
			email["atLeast"] = true
		}
		emails = append(emails, email)
	}
	if templateID != "" && len(emails) == 0 {
		return nil, fmt.Errorf("no template %s of this organization is readable", templateID)
	}
	return map[string]any{"accountId": account, "emails": emails, "more": templateID == "" && len(rows) >= emailPage}, nil
}

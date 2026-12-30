package campaigns

// send_fakes_test.go -- the engine and the mailer behind one step's email, for
// the tests of a send under its receipt (sendToRecipientHeld) and of the
// owner's retry, which asks that receipt before it starts a run again; the
// scans and the enrollment a pass of the drain makes (drainJourneys); and a
// person moved from another instance (move.go) and a sign-up of the form
// beside them.
//
// sendEngine keeps the rows a send reads and writes, by concept and bare id,
// and answers every statement the send and the retry make from them; a write
// is checked as the engine checks it, against its declared arguments and the
// app's guard, before it is kept. A read that is not fresh is answered with
// the row as it was before its last write, as another node's cache can answer.
// fakeMailer stands in for C1's email.Service: it keeps a record per intent,
// answers each POST as the test scripts it, and answers an intent it already
// holds as C1 does, with no POST. sendWorker and journeySendStep put them
// together as a journey's step sends.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

// sendStatement is one statement a sendEngine was given, read back, and what
// its context carried.
type sendStatement struct {
	ctx        context.Context
	statement  string
	kind, name string
	args       map[string]any
	fresh      bool     // memql.FreshReadFromContext
	internal   bool     // its origin was internal
	user       string   // the actor's user id, as given
	synthetic  bool     // the actor is the instance
	owner      bool     // the actor is a cluster owner (the instance is one too)
	account    string   // the account the call stated
	permit     permit   // the app's permit, for a write
	permitted  bool     // a permit was in the context
	held       []string // the keys the gate held as it ran, sorted
}

// asTheAppsOwn fails the test unless s ran as the app's own work of part, for
// self.
func asTheAppsOwn(t *testing.T, s sendStatement, part string) {
	t.Helper()
	if s.user != "system:campaigns:"+part || !s.synthetic || s.account != "self" {
		t.Errorf("%s ran as %q (the instance: %v) in %q, want the app's own %s in self", s.name, s.user, s.synthetic, s.account, part)
	}
}

// sees reports whether the actor the statement ran as reads row: the instance
// reads every row, and a person the rows they own.
func (s sendStatement) sees(row map[string]any) bool {
	return row != nil && (s.synthetic || bare(str(row, "ownerUserId")) == bare(s.user))
}

// sendWrites are the writes a send and the retry make: the concept of the row
// each writes, the argument naming the row (none for a delivery, whose id the
// mutation derives), and whether it inserts the row whole or changes the one
// stored.
var sendWrites = map[string]struct {
	concept, id string
	insert      bool
}{
	"recordCampaignSingleSend":   {"singleSendReceipt", "receiptId", true},
	"recordCampaignDelivery":     {"delivery", "", true},
	"settleDeferredSingleSend":   {"delivery", "deliveryId", false},
	"recordProviderDelivery":     {"delivery", "deliveryId", false},
	"recordNewsletterEngagement": {"newsletterEngagement", "engagementId", true},
	"advanceJourneyEnrollment":   {"journeyEnrollment", "enrollmentId", false},
	"recordJourneyDrain":         {"journey", "journeyId", false},
	"enrollJourneyRecipient":     {"journeyEnrollment", "enrollmentId", true},

	// A newsletter's start, and an owner's pause.
	"createJourney":    {"journey", "journeyId", true},
	"updateJourney":    {"journey", "journeyId", false},
	"setJourneyStatus": {"journey", "journeyId", false},

	// An unsubscribe page's: the account's opt-out of the mailbox, the
	// consent withdraw, and the person's subscription.
	"recordOrganizationSuppression": {"suppression", "suppressionId", true},
	"recordConsentWithdraw":         {"consentEvent", "eventId", true},
	"setRecipientSubscription":      {"recipient", "recipientId", false},
	"addRecipient":                  {"recipient", "recipientId", true},

	// The link pages': the consent grant, the person's confirmation and new
	// membership, the lift of the account's opt-out, and the nudge of a run
	// waiting on a confirmation.
	"recordConsentGrant":           {"consentEvent", "eventId", true},
	"confirmRecipientSubscription": {"recipient", "recipientId", false},
	"restartRecipientMembership":   {"recipient", "recipientId", false},
	"liftOrganizationSuppression":  {"suppression", "suppressionId", false},
	"nudgeJourneyEnrollment":       {"journeyEnrollment", "enrollmentId", false},

	// A sign-up's row, and a person moved from another instance: the
	// membership and the runs.
	"recordNewsletterSignup": {"newsletterSignup", "signupId", true},
	"moveRecipient":          {"recipient", "recipientId", true},
	"moveJourneyEnrollment":  {"journeyEnrollment", "enrollmentId", true},
}

// sendServerOnly are the queries the engine answers only with internal
// origin (@serverOnly).
var sendServerOnly = map[string]bool{
	"campaignSingleSendById": true, "providerDeliveryById": true, "reportedDeliveryById": true, "journeyEnrollmentById": true,
	"failedEnrollmentsForJourney": true, "suppressionByDigest": true, "suppressionForOrganization": true,
	"emailLinksForAccount": true, "suppressionsByIds": true,
	// The drain's scans and reads.
	"activeJourneys": true, "journeysSayingAnAddress": true, "journeysToRetire": true, "journeysToClose": true, "journeyEnrollmentCounts": true, "newestJourneyEnrollment": true, "audienceJoinersSince": true,
	"audienceConfirmationsSince": true, "dueEnrollmentsForJourney": true, "openEnrollmentsForJourney": true,
	// The link pages' scan of a person's runs that wait on their confirmation.
	"waitingEnrollmentsForRecipient": true,
	// A sign-up's scan of a person's runs, whether their confirmation ran out.
	"recipientJourneyEnrollments": true,
}

// sendFailure fails the first statement match accepts.
type sendFailure struct {
	match func(sendStatement) bool
	err   error
}

// sendEngine is the engine behind a send, in memory. It knows two active
// organizations, self (named Shop) and client-b; in self, the template t1,
// ready, the person r1, subscribed, the sender snd1, active, and the host
// self's links open on; and the sites and custom domains of C3's link-host
// fixture (fakes_test.go).
type sendEngine struct {
	gate *fakeGate // nil records no keys
	// declared is each mutation's arguments, and whether each is required.
	declared map[string]map[string]bool
	// deliveryID is the id recordCampaignDelivery stamps for its arguments,
	// evaluated off the mutation's own source.
	deliveryID func(args map[string]any) string

	mu       sync.Mutex
	rows     map[string]map[string]map[string]any // by concept, then bare id
	before   map[string]map[string]any            // by concept/id: the row before its last write, nil when there was none
	failures []sendFailure
	blocks   map[string]*signupBlock
	hooks    map[string][]func(context.Context, string)
	ran      []sendStatement
	// pages are pages a test scripts for the statements match accepts,
	// answered in order before the rows are read (answerPages).
	pages []sendPage
	// revisions are the versions of each template a later one replaced
	// (editTemplate), by bare id, oldest first.
	revisions map[string][]map[string]any
}

// The rows of a send's world, as their queries answer them.
var (
	sendTextBody = "Hello {{displayName}}.\r\n\r\nLeave the list: {{unsubscribeUrl}}"
)

// sendTemplateRow is the template id, ready, in account: subject News, with
// {{unsubscribeUrl}} in its text, saved at templateStored by owner-1.
func sendTemplateRow(id, account string) map[string]any {
	return map[string]any{
		"id": "v1:campaigns:template:" + id, "ownerUserId": "v1:identity:user:owner-1", "accountId": "v1:accounts:account:" + account,
		"name": "News", "subject": "News", "textBody": sendTextBody, "htmlBody": "", "status": "ready", "purpose": "marketing",
		"createdAt": templateStored.Format(time.RFC3339Nano),
	}
}

// sendRecipientRow is a person in account's audience letters, placed there by
// owner-1.
func sendRecipientRow(id, account, address, status string) map[string]any {
	return map[string]any{
		"id": "v1:campaigns:recipient:" + id, "ownerUserId": "v1:identity:user:owner-1", "accountId": "v1:accounts:account:" + account,
		"audienceId": "v1:campaigns:audience:letters", "email": address, "emailDigest": EmailDigest(address),
		"displayName": "", "subscriptionStatus": status,
	}
}

// sendSenderRow is a sending identity of account, saved by owner-1.
func sendSenderRow(id, account, address, fromName, status string) map[string]any {
	return map[string]any{
		"id": "v1:campaigns:senderIdentity:" + id, "ownerUserId": "v1:identity:user:owner-1", "accountId": "v1:accounts:account:" + account,
		"address": address, "fromName": fromName, "replyTo": "", "status": status, "notes": "",
	}
}

func newSendEngine(t *testing.T, g *fakeGate) *sendEngine {
	t.Helper()
	e := &sendEngine{
		gate:       g,
		declared:   declaredMutationArgs(t),
		deliveryID: deliveryIDFromTheMutation(t),
		rows:       map[string]map[string]map[string]any{},
		before:     map[string]map[string]any{},
		blocks:     map[string]*signupBlock{},
		hooks:      map[string][]func(context.Context, string){},
	}
	e.setRow("account", map[string]any{"id": "v1:accounts:account:self", "name": "Shop", "status": "active"})
	e.setRow("account", map[string]any{"id": "v1:accounts:account:client-b", "name": "Client B", "status": "active"})
	e.setRow("template", sendTemplateRow("t1", "self"))
	e.setRow("recipient", sendRecipientRow("r1", "self", "person@example.test", "subscribed"))
	e.setRow("senderIdentity", sendSenderRow("snd1", "self", "news@shop.example.test", "Shop News", "active"))
	e.setRow("emailLinks", emailLinksRow("self", "s1", "shop.example.test"))
	for _, row := range []map[string]any{
		linkHostSite("s1", "self", "shop.example.test", "live"),
		linkHostSite("s2", "self", "other.example.test", "live"),
		linkHostSite("s3", "client-b", "b-shop.example.test", "live"),
		linkHostSite("s4", "self", "draft.example.test", "draft"),
	} {
		e.setRow("site", row)
	}
	for _, row := range []map[string]any{
		linkHostDomain("d1", "s1", "self", "www.shop.example", "live"),
		linkHostDomain("d2", "s1", "self", "old.shop.example", "removing"),
		linkHostDomain("d3", "s3", "client-b", "news.example.test", "live"),
	} {
		e.setRow("customDomain", row)
	}
	return e
}

func (e *sendEngine) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	if _, err := parser.ParseExpression(statement); err != nil {
		return nil, fmt.Errorf("the statement does not parse: %w", err)
	}
	if strings.HasPrefix(statement, secretRead("")[:len(secretRead(""))-2]) {
		return memql.NewResultWithOutput(e.secrets(statement)), nil
	}
	kind, name, args := parseRenderedCall(statement)
	s := sendStatement{
		ctx: ctx, statement: statement, kind: kind, name: name, args: args,
		fresh: memql.FreshReadFromContext(ctx), internal: auth.OriginFromContext(ctx).IsInternal(),
	}
	if ac, ok := auth.AccessFromContext(ctx); ok && ac != nil {
		s.user, s.synthetic, s.owner = ac.UserId, ac.Synthetic, ac.IsClusterOwner()
	}
	s.account, _ = auth.CallAccountFromContext(ctx)
	s.permit, s.permitted = ctx.Value(permitKey{}).(permit)
	if e.gate != nil {
		s.held = e.gate.held()
	}
	e.mu.Lock()
	e.ran = append(e.ran, s)
	var failure error
	for i, f := range e.failures {
		if f.match(s) {
			failure = f.err
			e.failures = slices.Delete(e.failures, i, i+1)
			break
		}
	}
	var block *signupBlock
	if prefix, ok := signupPrefixOf(statement, e.blocks); ok && failure == nil {
		block = e.blocks[prefix]
		delete(e.blocks, prefix)
	}
	e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if failure != nil {
		return nil, failure
	}
	if block != nil {
		close(block.entered)
		select {
		case <-block.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	e.mu.Lock()
	var rows []map[string]any
	var err error
	var page fakeAnswer
	scripted := false
	if kind == "mutation" {
		err = e.keep(s)
	} else if page, scripted = e.scriptedPage(s); scripted {
		rows, err = page.rows, page.err
	} else {
		rows, err = e.read(s)
	}
	var hooks []func(context.Context, string)
	for prefix, run := range e.hooks {
		if strings.HasPrefix(statement, prefix) {
			hooks = append(hooks, run...)
		}
	}
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	for _, hook := range hooks {
		hook(ctx, statement)
	}
	out := make([]any, len(rows))
	for i, row := range rows {
		out[i] = row
	}
	result := memql.NewResultWithOutput(out)
	if scripted && (page.hasMore || page.cursor != "") {
		result.Meta = &memql.ResultMeta{HasMore: page.hasMore, Cursor: page.cursor}
	}
	return result, nil
}

// secrets answers a raw read of the instance's secret rows of one name.
func (e *sendEngine) secrets(statement string) []any {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []any{}
	for _, row := range e.rows["globalSecret"] {
		if statement == secretRead(str(row["payload"].(map[string]any), "name")) {
			out = append(out, row)
		}
	}
	return out
}

// stored is the row of concept with the bare id as a read sees it: as it is
// now for a fresh read, and as it was before its last write for any other.
// Its caller holds e.mu.
func (e *sendEngine) stored(concept, id string, fresh bool) map[string]any {
	if !fresh {
		if prior, wrote := e.before[concept+"/"+id]; wrote {
			return prior
		}
	}
	return e.rows[concept][id]
}

// read answers one query from the rows the engine holds. Its caller holds
// e.mu.
func (e *sendEngine) read(s sendStatement) ([]map[string]any, error) {
	if sendServerOnly[s.name] && !s.internal {
		return nil, fmt.Errorf("%w: %s is the server's alone", memql.ErrCapabilityNotHeld, s.name)
	}
	arg := func(key string) string { return bare(str(s.args, key)) }
	one := func(row map[string]any, visible bool) []map[string]any {
		if row == nil || !visible {
			return nil
		}
		return []map[string]any{maps.Clone(row)}
	}
	get := func(concept, id string) map[string]any { return e.stored(concept, id, s.fresh) }
	switch s.name {
	case "clientAccountById":
		return one(get("account", arg("accountId")), true), nil
	case "templateById", "recipientById", "senderIdentityById", "journeyById":
		concept, key := strings.TrimSuffix(s.name, "ById"), strings.TrimSuffix(s.name, "ById")+"Id"
		row := get(concept, arg(key))
		return one(row, s.sees(row)), nil
	case "journeyEnrollmentById":
		// The filter is actor.isClusterOwner == true.
		return one(get("journeyEnrollment", arg("enrollmentId")), s.synthetic || s.owner), nil
	case "journeys":
		// An organization's automations, as the caller reads them, in the order
		// of their ids, one page: a cluster owner reads every one, whoever saved
		// it, as the journey concept's clusterOwner arm admits it.
		var rows []map[string]any
		for _, id := range slices.Sorted(maps.Keys(e.rows["journey"])) {
			if row := get("journey", id); row != nil && (s.owner || s.sees(row)) && bare(str(row, "accountId")) == arg("accountId") && len(rows) < journeysPage {
				rows = append(rows, maps.Clone(row))
			}
		}
		return rows, nil
	case "failedEnrollmentsForJourney":
		var rows []map[string]any
		for _, id := range slices.Sorted(maps.Keys(e.rows["journeyEnrollment"])) {
			row := get("journeyEnrollment", id)
			if s.synthetic && row != nil && str(row, "status") == "failed" && bare(str(row, "journeyId")) == arg("journeyId") {
				rows = append(rows, maps.Clone(row))
			}
		}
		return rows, nil
	case "campaignSingleSendById":
		// The query is the server's alone, and the kind leaves its rows to it
		// (gatedQueries): whoever the app acts as, it reads the receipt.
		return one(get("singleSendReceipt", arg("receiptId")), true), nil
	case "providerDeliveryById", "reportedDeliveryById":
		return one(get("delivery", arg("deliveryId")), s.synthetic), nil
	case "suppressionByDigest":
		return one(get("suppression", str(s.args, "emailDigest")), s.synthetic), nil
	case "suppressionForOrganization":
		return one(get("suppression", str(s.args, "suppressionId")), s.synthetic), nil
	case "suppressionsByIds":
		ids, _ := s.args["suppressionIds"].([]any)
		return e.scan(s, "suppression", func(row map[string]any) bool { return slices.Contains(ids, any(bare(str(row, "id")))) }), nil
	case "audienceRosterForSend":
		var rows []map[string]any
		for _, id := range slices.Sorted(maps.Keys(e.rows["recipient"])) {
			if row := get("recipient", id); s.sees(row) && bare(str(row, "audienceId")) == arg("audienceId") {
				rows = append(rows, maps.Clone(row))
			}
		}
		return rows, nil
	case "audienceRosterSize":
		n := 0
		for id := range e.rows["recipient"] {
			if row := get("recipient", id); s.sees(row) && bare(str(row, "audienceId")) == arg("audienceId") {
				n++
			}
		}
		return []map[string]any{{"count": n}}, nil
	case "siteById":
		return one(get("site", arg("siteId")), true), nil
	case "customDomainById":
		return one(get("customDomain", arg("domainId")), true), nil
	case "emailLinksForAccount":
		return one(get("emailLinks", arg("accountId")), true), nil
	case "newsletterConsentById":
		row := get("consentEvent", arg("eventId"))
		return one(row, s.sees(row)), nil
	case "audienceById":
		row := get("audience", arg("audienceId"))
		return one(row, s.sees(row)), nil
	// The drain's scans, across owners: each answers the instance alone (the
	// cluster owner), on one page, in the order of the rows' ids.
	case "journeysSayingAnAddress":
		return e.scan(s, "journey", func(row map[string]any) bool { return strings.Contains(str(row, "lastError"), "@") }), nil
	case "journeysToClose":
		return e.scan(s, "journey", func(row map[string]any) bool {
			return str(row, "status") == "paused" && templateTime(row["closedAt"]).IsZero()
		}), nil
	case "journeyEnrollmentCounts":
		return []map[string]any{{"count": len(e.scan(s, "journeyEnrollment", func(row map[string]any) bool {
			return bare(str(row, "journeyId")) == arg("journeyId") && str(row, "status") == str(s.args, "status")
		}))}}, nil
	case "activeJourneys", "journeysToRetire":
		return e.scan(s, "journey", func(row map[string]any) bool {
			if s.name == "activeJourneys" {
				return str(row, "status") == "active"
			}
			return str(row, "status") == "archived" && templateTime(row["retiredAt"]).IsZero()
		}), nil
	case "newestJourneyEnrollment":
		// The filter is actor.isClusterOwner == true: the drain reads it as the
		// instance, and a move as the instance owner who runs it.
		var newest map[string]any
		for _, id := range slices.Sorted(maps.Keys(e.rows["journeyEnrollment"])) {
			row := get("journeyEnrollment", id)
			if (!s.synthetic && !s.owner) || row == nil || bare(str(row, "journeyId")) != arg("journeyId") {
				continue
			}
			if newest == nil || templateTime(row["triggeredAt"]).After(templateTime(newest["triggeredAt"])) {
				newest = row
			}
		}
		return one(newest, true), nil
	case "audienceJoinersSince", "audienceConfirmationsSince":
		field, since := "joinedAt", templateTime(s.args["since"])
		if s.name == "audienceConfirmationsSince" {
			field = "confirmedAt"
		}
		return e.scan(s, "recipient", func(row map[string]any) bool {
			status, at := str(row, "subscriptionStatus"), templateTime(row[field])
			return bare(str(row, "audienceId")) == arg("audienceId") && !at.IsZero() && !at.Before(since) &&
				(status == "subscribed" || status == "pending" && field == "joinedAt")
		}), nil
	case "dueEnrollmentsForJourney", "openEnrollmentsForJourney":
		return e.scan(s, "journeyEnrollment", func(row map[string]any) bool {
			status := str(row, "status")
			return bare(str(row, "journeyId")) == arg("journeyId") && (status == "active" || status == "waiting") &&
				(s.name == "openEnrollmentsForJourney" || !templateTime(row["nextAt"]).After(templateTime(s.args["dueAt"])))
		}), nil
	// The link pages': a template as one revision left it, and a person's runs
	// that wait on their confirmation or gave up waiting on it, across owners,
	// by the person's id as the drain writes it, bare.
	case "templateAtRevision":
		row := e.templateAt(arg("templateId"), templateTime(s.args["revision"]))
		return one(row, s.sees(row)), nil
	case "waitingEnrollmentsForRecipient":
		return e.scan(s, "journeyEnrollment", func(row map[string]any) bool {
			status := str(row, "status")
			return str(row, "recipientId") == str(s.args, "recipientId") &&
				(status == "waiting" || status == "exited" && str(row, "exitReason") == "not confirmed")
		}), nil
	// A site's newsletter, a sign-up and the rows of one mailbox in an
	// audience, as a sign-up and a move read them; and a person's runs, across
	// owners, as a sign-up asks whether their confirmation ran out.
	case "newsletterForSite":
		for _, id := range slices.Sorted(maps.Keys(e.rows["newsletterBinding"])) {
			if row := get("newsletterBinding", id); bare(str(row, "siteId")) == arg("siteId") {
				return one(row, s.sees(row)), nil
			}
		}
		return nil, nil
	case "newsletterSignupById":
		row := get("newsletterSignup", arg("signupId"))
		return one(row, s.sees(row)), nil
	case "recipientInAudienceByDigest":
		var rows []map[string]any
		for _, id := range slices.Sorted(maps.Keys(e.rows["recipient"])) {
			row := get("recipient", id)
			if s.sees(row) && bare(str(row, "audienceId")) == arg("audienceId") && str(row, "emailDigest") == str(s.args, "emailDigest") && len(rows) < digestWindow {
				rows = append(rows, maps.Clone(row))
			}
		}
		return rows, nil
	case "recipientJourneyEnrollments":
		return e.scan(s, "journeyEnrollment", func(row map[string]any) bool { return bare(str(row, "recipientId")) == arg("recipientId") }), nil
	}
	return nil, fmt.Errorf("the fake engine answers no %s %s", s.kind, s.name)
}

// scan is the rows of concept that keep admits, as s reads them, in the order
// of their ids: none unless s runs as the instance. Its caller holds e.mu.
func (e *sendEngine) scan(s sendStatement, concept string, keep func(map[string]any) bool) []map[string]any {
	var rows []map[string]any
	for _, id := range slices.Sorted(maps.Keys(e.rows[concept])) {
		if row := e.stored(concept, id, s.fresh); s.synthetic && row != nil && keep(row) {
			rows = append(rows, maps.Clone(row))
		}
	}
	return rows
}

// keptBy is on whose record a row stays that user made with args, as the
// mutations stamp it: whom the app's own work names, and else its writer. The
// engine keeps no actor of the instance's as an owner.
func keptBy(args map[string]any, user string, synthetic bool) string {
	switch owner := str(args, "ownerUserId"); {
	case owner != "":
		return owner
	case synthetic:
		return ""
	}
	return user
}

// keep checks one write and keeps it, as the engine would: its arguments
// against the mutation's in mutations.memql, then the app's guard over the row
// as it will be stored, with the stored one as its prior and the rows it names
// read as the writer. Its caller holds e.mu.
func (e *sendEngine) keep(s sendStatement) error {
	write, known := sendWrites[s.name]
	if !known {
		return fmt.Errorf("the fake engine keeps no %s", s.name)
	}
	declared := e.declared[s.name]
	for name := range s.args {
		if _, ok := declared[name]; !ok {
			return fmt.Errorf("%w: %s takes no argument %s", memql.ErrInvalidArgument, s.name, name)
		}
	}
	for name, required := range declared {
		if _, given := s.args[name]; required && !given {
			return fmt.Errorf("%w: %s needs its argument %s", memql.ErrInvalidArgument, s.name, name)
		}
	}
	id := bare(str(s.args, write.id))
	if write.id == "" {
		id = e.deliveryID(s.args)
	}
	prior := e.rows[write.concept][id]
	if s.name == "enrollJourneyRecipient" && prior != nil {
		return nil // @createOnly: a run that exists stays as it is
	}
	var row map[string]any
	switch {
	case write.insert:
		row = map[string]any{"ownerUserId": keptBy(s.args, s.user, s.synthetic), "createdAt": time.Now().UTC().Format(time.RFC3339Nano)}
		if write.concept == "delivery" {
			row["attempts"] = 0
		}
	case prior == nil:
		return fmt.Errorf("%s: no %s %s to update", s.name, write.concept, id)
	default:
		row = maps.Clone(prior)
	}
	for name, value := range s.args {
		switch name {
		case write.id:
		case "versionTime":
			row["createdAt"] = value
		default:
			row[name] = value
		}
	}
	if s.name == "enrollJourneyRecipient" {
		// The mutation's stamp: a run starts at its first step, due when it was
		// enrolled.
		maps.Copy(row, map[string]any{"stepIndex": 0, "nextAt": s.args["enrolledAt"], "status": "active", "attempts": 0, "exitReason": "", "lastError": "", "completedAt": ""})
	}
	// The stamps a page reads back: a confirmation's state, and when an opt-out
	// was made, not lifted.
	switch s.name {
	case "confirmRecipientSubscription":
		row["subscriptionStatus"] = "subscribed"
	case "recordOrganizationSuppression":
		row["suppressedAt"], row["liftedAt"] = time.Now().UTC().Format(time.RFC3339Nano), ""
	// A sign-up's outcome and a moved person's and run's stamps, as their
	// mutations stamp them.
	case "createJourney":
		row["status"] = "draft"
	case "recordNewsletterSignup":
		row["status"], row["lastError"] = strOr(s.args, "status", "pending"), ""
	case "addRecipient":
		row["joinedAt"], row["emailDigest"] = row["createdAt"], EmailDigest(str(s.args, "email"))
	case "moveRecipient":
		row["source"], row["emailDigest"] = "import", sha256Hex(strings.ToLower(strings.TrimSpace(str(s.args, "email"))))
	case "moveJourneyEnrollment":
		for _, field := range []string{"exitReason", "lastError", "completedAt"} {
			if _, given := s.args[field]; !given {
				row[field] = ""
			}
		}
	}
	row["id"] = "v1:campaigns:" + write.concept + ":" + id
	writer := s
	if err := checkWrite(s.ctx, guarded{
		Concept: "v1:campaigns:" + write.concept, Mutation: s.name, ID: str(row, "id"), Prior: prior, Row: row,
		Permit: s.permit, Permitted: s.permitted, Internal: s.internal, Instance: s.synthetic,
		Holds: func(string, string) bool { return true },
		Read: func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			writer.kind, writer.name, writer.args, writer.fresh, writer.internal = "query", op, args, true, true
			return e.read(writer)
		},
	}); err != nil {
		return err
	}
	e.before[write.concept+"/"+id] = maps.Clone(prior)
	e.putRow(write.concept, id, row)
	return nil
}

// putRow stores row as the concept's row with the bare id. Its caller holds
// e.mu.
func (e *sendEngine) putRow(concept, id string, row map[string]any) {
	if e.rows[concept] == nil {
		e.rows[concept] = map[string]map[string]any{}
	}
	e.rows[concept][id] = row
}

// setRow stores a row as it is, as some earlier day left it, by its bare id;
// nothing remembers what it replaced.
func (e *sendEngine) setRow(concept string, row map[string]any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.putRow(concept, bare(str(row, "id")), maps.Clone(row))
}

// setShared puts the address digest on the list every organization shares,
// for reason.
func (e *sendEngine) setShared(digest, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.putRow("suppression", digest, map[string]any{"id": "v1:campaigns:suppression:" + digest, "reason": reason, "suppressedAt": templateStored.Format(time.RFC3339Nano)})
}

// row is the stored row of concept by its bare id, nil when there is none.
func (e *sendEngine) row(concept, id string) map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	return maps.Clone(e.rows[concept][id])
}

// change applies change to the stored row of concept with the bare id.
func (e *sendEngine) change(concept, id string, change func(map[string]any)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	change(e.rows[concept][id])
}

// failOnce makes the next statement that starts with prefix fail with err.
func (e *sendEngine) failOnce(prefix string, err error) {
	e.failWhen(func(s sendStatement) bool { return strings.HasPrefix(s.statement, prefix) }, err)
}

// failWhen makes the next statement match accepts fail with err.
func (e *sendEngine) failWhen(match func(sendStatement) bool, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.failures = append(e.failures, sendFailure{match: match, err: err})
}

// block holds the next statement that starts with prefix, before it runs,
// until release is called or the statement's context ends. entered is closed
// once the statement is held.
func (e *sendEngine) block(prefix string) (entered <-chan struct{}, release func()) {
	b := &signupBlock{entered: make(chan struct{}), release: make(chan struct{})}
	e.mu.Lock()
	e.blocks[prefix] = b
	e.mu.Unlock()
	var once sync.Once
	return b.entered, func() { once.Do(func() { close(b.release) }) }
}

// after runs hook after each statement that starts with prefix succeeds,
// before its answer is returned, with the statement's context.
func (e *sendEngine) after(prefix string, hook func(ctx context.Context, statement string)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.hooks[prefix] = append(e.hooks[prefix], hook)
}

// statements is every statement given that starts with prefix, in order.
func (e *sendEngine) statements(prefix string) []sendStatement {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []sendStatement
	for _, s := range e.ran {
		if strings.HasPrefix(s.statement, prefix) {
			out = append(out, s)
		}
	}
	return out
}

// writes is every mutation given, in order, refused or kept.
func (e *sendEngine) writes() []sendStatement { return e.statements("mutation ") }

// mailRecord is what the provider's side knows of one intent: how many times
// it was POSTed, where the latest POST went and what it carried, and what
// became of it.
type mailRecord struct {
	account    string
	posts      int
	resource   string
	outcome    email.Outcome
	acceptedAt time.Time
	message    email.Message
	// untaken: every POST under the intent was refused or throttled outright,
	// so no resource holds anything of it.
	untaken bool
}

// mailCall is one call of a fakeMailer, with its message and identity.
type mailCall struct {
	op      string // Reserve, Send, DeliveryOutcome or AcceptedAt
	message email.Message
	as      email.SendAs
	posted  bool // a Send that POSTed
}

// mailAnswer is how the provider answers one POST: accepted (the zero
// value); lost, the POST went and its answer did not come back; refused with a
// status; throttled (429) with the wait it names; or held earlier (409), when
// the provider holds an earlier submission under the id. unsaved accepts it
// and leaves the record in doubt, as C1's receipt stays when its own write
// after the POST fails. before answers its error with nothing POSTed and
// nothing recorded, as C1 refuses a send ahead of its receipt (an instance
// with no connection).
type mailAnswer struct {
	lost, held, unsaved bool
	status              int
	wait                time.Duration
	before              error
}

var (
	postAccepted    = mailAnswer{}
	postLost        = mailAnswer{lost: true}
	postHeldEarlier = mailAnswer{held: true}
	postUnsaved     = mailAnswer{unsaved: true}
)

func postRefused(status int) mailAnswer           { return mailAnswer{status: status} }
func postThrottled(wait time.Duration) mailAnswer { return mailAnswer{status: 429, wait: wait} }

// fakeMailer is a mailer, C1's email.Service as a send sees it. It POSTs to
// one resource at a time (move changes it), answers each POST as scripted and
// then accepts, and answers an intent it already holds as C1's sender does:
// accepted at the resource it posts to now with the same
// message, nil and no POST; accepted elsewhere or with another message, in
// doubt, or not accepted at another resource that may hold it, a permanent
// refusal and no POST; not accepted otherwise, a new POST. Reserve answers as
// scripted, and refuses an intent held at another resource ahead of any wait.
// DeliveryOutcome and AcceptedAt read the record; an intent in doubt, here or
// held at another resource, is unknown. settle stands for C1's sweep.
type fakeMailer struct {
	mu       sync.Mutex
	resource string
	records  map[string]*mailRecord // by intent
	posts    []mailAnswer           // the answers of the next POSTs, in order
	offline  error                  // what Connected answers
	reserves []error                // the answers of the next Reserves, in order
	calls    []mailCall
	now      func() time.Time
}

func newFakeMailer() *fakeMailer {
	return &fakeMailer{resource: "resource-a", records: map[string]*mailRecord{}, now: func() time.Time { return signupNow }}
}

// heldElsewhere: not accepted at another resource than now, which may hold
// it. Its caller holds m.mu.
func (m *fakeMailer) heldElsewhere(rec *mailRecord) bool {
	return rec.outcome == email.OutcomeNotAccepted && rec.resource != m.resource && !rec.untaken
}

// held is the record of msg's intent for the account as, nil when there is
// none. Its caller holds m.mu.
func (m *fakeMailer) held(msg email.Message, as email.SendAs) *mailRecord {
	rec := m.records[msg.IntentID]
	if rec == nil || msg.IntentID == "" || rec.account != bare(as.AccountID) {
		return nil
	}
	return rec
}

// sameMail reports whether two messages carry the same email.
func sameMail(a, b email.Message) bool {
	return a.To == b.To && a.Subject == b.Subject && a.TextBody == b.TextBody && a.HTMLBody == b.HTMLBody && maps.Equal(a.Headers, b.Headers)
}

func (m *fakeMailer) Connected(context.Context) error { return m.offline }

func (m *fakeMailer) Send(_ context.Context, msg email.Message, as email.SendAs) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	call := mailCall{op: "Send", message: msg, as: as}
	defer func() { m.calls = append(m.calls, call) }()
	rec := m.held(msg, as)
	if rec != nil {
		switch {
		case rec.outcome == email.OutcomeAccepted && rec.resource == m.resource && sameMail(rec.message, msg):
			return nil
		case rec.outcome == email.OutcomeAccepted:
			return &email.SendError{Permanent: true, Detail: "this delivery already went as another message or through another connection"}
		case rec.outcome != email.OutcomeNotAccepted:
			return &email.SendError{Permanent: true, Detail: "acceptance is being confirmed; this delivery is not submitted again meanwhile"}
		case m.heldElsewhere(rec):
			return &email.SendError{Permanent: true, Detail: "this delivery went to another resource, which may hold it"}
		}
	}
	answer := postAccepted
	if len(m.posts) > 0 {
		answer, m.posts = m.posts[0], m.posts[1:]
	}
	if answer.before != nil {
		return answer.before
	}
	if rec == nil {
		rec = &mailRecord{account: bare(as.AccountID), untaken: true}
		if msg.IntentID != "" {
			m.records[msg.IntentID] = rec
		}
	}
	call.posted = true
	rec.posts++
	rec.resource, rec.message = m.resource, msg
	switch {
	case answer.lost:
		rec.outcome, rec.untaken = email.OutcomeUnknown, false
		return errors.New("the provider's answer was lost")
	case answer.held:
		rec.outcome, rec.untaken = email.OutcomeUnknown, false
		return &email.SendError{StatusCode: 409, Permanent: true, HeldEarlier: true, Detail: "the provider holds an earlier submission of this delivery"}
	case answer.status == 429:
		rec.outcome = email.OutcomeNotAccepted
		return &email.SendError{StatusCode: 429, Throttled: true, NotAccepted: true, RetryAfter: answer.wait, Detail: "the provider asked to wait"}
	case answer.status >= 500:
		rec.outcome, rec.untaken = email.OutcomeNotAccepted, false
		return &email.SendError{StatusCode: answer.status, NotAccepted: true, Detail: "the provider failed the request"}
	case answer.status >= 400:
		rec.outcome = email.OutcomeNotAccepted
		return &email.SendError{StatusCode: answer.status, Permanent: true, NotAccepted: true, Detail: "the provider refused the request"}
	}
	rec.untaken = false
	rec.outcome, rec.acceptedAt = email.OutcomeAccepted, m.now().UTC()
	if answer.unsaved {
		rec.outcome = email.OutcomeUnknown
	}
	return nil
}

func (m *fakeMailer) Reserve(ctx context.Context, msg email.Message, as email.SendAs) (context.Context, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, mailCall{op: "Reserve", message: msg, as: as})
	if rec := m.held(msg, as); rec != nil && m.heldElsewhere(rec) {
		return nil, nil, &email.SendError{Permanent: true, Detail: "this delivery went to another resource, which may hold it"}
	}
	if len(m.reserves) > 0 {
		err := m.reserves[0]
		m.reserves = m.reserves[1:]
		if err != nil {
			return nil, nil, err
		}
	}
	return ctx, func() {}, nil
}

func (m *fakeMailer) DeliveryOutcome(_ context.Context, msg email.Message, as email.SendAs) (email.Outcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, mailCall{op: "DeliveryOutcome", message: msg, as: as})
	rec := m.held(msg, as)
	if rec == nil || m.heldElsewhere(rec) {
		return email.OutcomeUnknown, nil
	}
	return rec.outcome, nil
}

func (m *fakeMailer) AcceptedAt(_ context.Context, msg email.Message, as email.SendAs) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, mailCall{op: "AcceptedAt", message: msg, as: as})
	if rec := m.held(msg, as); rec != nil && rec.outcome == email.OutcomeAccepted {
		return rec.acceptedAt, nil
	}
	return time.Time{}, nil
}

// answer scripts the answers of the next POSTs, in order.
func (m *fakeMailer) answer(answers ...mailAnswer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.posts = append(m.posts, answers...)
}

// refuseReserve scripts the answers of the next Reserves, in order.
func (m *fakeMailer) refuseReserve(errs ...error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reserves = append(m.reserves, errs...)
}

// settle records what became of an intent, as C1's sweep learns it.
func (m *fakeMailer) settle(intent string, outcome email.Outcome, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.records[intent]
	rec.outcome, rec.acceptedAt = outcome, at
}

// holdIntent puts a record of intent for the bare account on the provider's
// side, POSTed once at the resource it posts to now, as an earlier day left
// it.
func (m *fakeMailer) holdIntent(intent, account string, outcome email.Outcome, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records[intent] = &mailRecord{account: account, posts: 1, resource: m.resource, outcome: outcome, acceptedAt: at}
}

// move points the connection at another resource.
func (m *fakeMailer) move(resource string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resource = resource
}

// record is a copy of the record of an intent, the zero record when there is
// none.
func (m *fakeMailer) record(intent string) mailRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec := m.records[intent]; rec != nil {
		return *rec
	}
	return mailRecord{}
}

// callsTo is every call of op, in order; every call when op is "".
func (m *fakeMailer) callsTo(op string) []mailCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []mailCall
	for _, c := range m.calls {
		if op == "" || c.op == op {
			out = append(out, c)
		}
	}
	return out
}

// postCount is how many POSTs went, under every intent.
func (m *fakeMailer) postCount() int {
	n := 0
	for _, c := range m.callsTo("Send") {
		if c.posted {
			n++
		}
	}
	return n
}

// sendWorker is signupWorker over e and g with the mailer m (none when m is
// nil), a limiter of 30 a minute, a send timeout of 30 seconds, 3 attempts a
// step, the link key linkSecretA, and C3's register of hosts.
func sendWorker(t *testing.T, e *sendEngine, g *fakeGate, m *fakeMailer) *Worker {
	t.Helper()
	w := signupWorker(e, g)
	if m != nil {
		w.mail = m
	}
	w.limiter = newRateLimiter(30, func() time.Time { return signupNow })
	w.sendTimeout = 30 * time.Second
	w.maxAttempts = 3
	w.secret = func(_ context.Context, name string) (string, error) {
		if name == linkKeySecret {
			return linkSecretA, nil
		}
		return "", memql.ErrVariableNotFound
	}
	w.holder = registerHolder(linkHostRegister())
	return w
}

// stepRequest is the request a step of the run e1 at its step hello sends
// under.
const stepRequest = "journey-e1-hello"

// stepOwner is owner-1 as the rows store it, canonical: the spelling a step
// takes from its run, and so the one its receipt and its links keep.
const stepOwner = "v1:identity:user:owner-1"

// stepArgs is a step's send of t1 to r1 as snd1, under request.
func stepArgs(request string) map[string]any {
	return map[string]any{"templateId": "t1", "recipientId": "r1", "senderIdentityId": "snd1", "requestId": request}
}

// journeySendStep sends as a journey's step does: it builds the receipt for
// owner-1, takes the receipt's lock (singleSendLock) through w.hold, and sends
// under it as the app's own work for self, on the record of owner-1 exactly as
// the rows spell the owner (stepOwner).
func journeySendStep(t *testing.T, w *Worker, args map[string]any, opts singleSend) ([]memorynodes.MemoryNode, error) {
	t.Helper()
	receipt, err := singleSendReceiptFor("owner-1", args, opts)
	if err != nil {
		return nil, err
	}
	hold, err := w.hold(context.Background(), singleSendLock(receipt.id))
	if err != nil {
		return nil, err
	}
	defer hold.Release()
	receipt.hold = hold
	return w.sendToRecipientHeld(forOrganization(context.Background(), "journeys", stepOwner, "self"), args, receipt, opts)
}

// sendWorld is a send's world: the engine, its gate, the mailer and the
// worker over them.
type sendWorld struct {
	t *testing.T
	e *sendEngine
	g *fakeGate
	m *fakeMailer
	w *Worker
}

func newSendWorld(t *testing.T) *sendWorld {
	t.Helper()
	g := &fakeGate{}
	e := newSendEngine(t, g)
	m := newFakeMailer()
	return &sendWorld{t: t, e: e, g: g, m: m, w: sendWorker(t, e, g, m)}
}

// step sends a step's email under request, as journeySendStep does, and
// answers its result, or its error.
func (sw *sendWorld) step(request string, opts singleSend) (map[string]any, error) {
	sw.t.Helper()
	return sw.stepWith(stepArgs(request), opts)
}

// stepWith is step with the send's arguments given whole.
func (sw *sendWorld) stepWith(args map[string]any, opts singleSend) (map[string]any, error) {
	sw.t.Helper()
	nodes, err := journeySendStep(sw.t, sw.w, args, opts)
	if err != nil {
		return nil, err
	}
	return sendResult(sw.t, nodes), nil
}

// stepDelivery is the delivery row of r1 under request, nil when none was
// written.
func (sw *sendWorld) stepDelivery(request string) map[string]any {
	return sw.e.row("delivery", singleDeliveryRowID(request, "r1"))
}

// stepReceipt is the receipt of owner-1's send under request, nil when none
// was written.
func (sw *sendWorld) stepReceipt(request string) map[string]any {
	return sw.e.row("singleSendReceipt", stepReceiptID(request))
}

// noConnection is how C1 refuses a send on an instance with no email
// connection: permanently, and not accepted.
func noConnection() error {
	return &email.SendError{Permanent: true, NotAccepted: true, Detail: "no email connection", Cause: email.ErrNotConfigured}
}

// sendResult is a send's answer.
func sendResult(t *testing.T, nodes []memorynodes.MemoryNode) map[string]any {
	t.Helper()
	if len(nodes) != 1 || nodes[0].ID != "campaignRecipientSend" {
		t.Fatalf("expected one campaignRecipientSend node, got %+v", nodes)
	}
	var out map[string]any
	if err := json.Unmarshal(nodes[0].Payload, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// stepReceiptID is the id of the receipt of a step's send for owner-1 under
// request.
func stepReceiptID(request string) string { return singleSendReceiptID("owner-1", request) }

// linkInText is the token of the first link in text that starts with prefix.
func linkInText(t *testing.T, text, prefix string) string {
	t.Helper()
	i := strings.Index(text, prefix)
	if i < 0 {
		t.Fatalf("no link starting %q in %q", prefix, text)
	}
	raw := text[i:]
	if end := strings.IndexAny(raw, " \r\n\"<>"); end >= 0 {
		raw = raw[:end]
	}
	return tokenFromLinkURL(t, raw, prefix)
}

// sendPage is a page a test scripts for the statements match accepts.
type sendPage struct {
	match func(sendStatement) bool
	page  fakeAnswer
}

// answerPages scripts the pages the next statements match accepts are
// answered with, in order: the first such statement gets the first page, the
// next the second. Once they are used, the rows answer again. A page says
// whether more follow and where they start, as the engine's does.
func (e *sendEngine) answerPages(match func(sendStatement) bool, pages ...fakeAnswer) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, page := range pages {
		e.pages = append(e.pages, sendPage{match: match, page: page})
	}
}

// scriptedPage takes the first page scripted for s, false when none is. A
// server-only query is answered only with internal origin, as read answers
// it. Its caller holds e.mu.
func (e *sendEngine) scriptedPage(s sendStatement) (fakeAnswer, bool) {
	for i, scripted := range e.pages {
		if !scripted.match(s) {
			continue
		}
		e.pages = slices.Delete(e.pages, i, i+1)
		if sendServerOnly[s.name] && !s.internal {
			return fakeAnswer{err: fmt.Errorf("%w: %s is the server's alone", memql.ErrCapabilityNotHeld, s.name)}, true
		}
		return scripted.page, true
	}
	return fakeAnswer{}, false
}

// templateAt is the version of the template with the bare id that stood at
// revision, as templateAtRevision's asOf answers: of the versions a later one
// replaced (editTemplate) and the row as it is now, the latest made at or
// before revision; nil when none was. Its caller holds e.mu.
func (e *sendEngine) templateAt(id string, revision time.Time) map[string]any {
	var at map[string]any
	for _, version := range append(slices.Clone(e.revisions[id]), e.rows["template"][id]) {
		made := templateTime(version["createdAt"])
		if version != nil && !made.After(revision) && (at == nil || made.After(templateTime(at["createdAt"]))) {
			at = version
		}
	}
	return at
}

// editTemplate saves a new version of the template with the bare id, made at
// made, with change applied to it, and keeps the version it replaces for
// templateAtRevision.
func (e *sendEngine) editTemplate(id string, made time.Time, change func(map[string]any)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.revisions == nil {
		e.revisions = map[string][]map[string]any{}
	}
	prior := e.rows["template"][id]
	e.revisions[id] = append(e.revisions[id], maps.Clone(prior))
	row := maps.Clone(prior)
	change(row)
	row["createdAt"] = made.UTC().Format(time.RFC3339Nano)
	e.putRow("template", id, row)
}

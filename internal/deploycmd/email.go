package deploycmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
)

// EmailConnection connects the instance to its Azure Communication Services
// resource. The instance checks the endpoint and the access key with one
// request that sends no mail, then seals both. Only the connection's builtin
// receives the key, and no result or error repeats it: the result names the
// endpoint and the key's fingerprint, and each refusal is a fixed error.
func EmailConnection(ctx context.Context, c Call, endpoint, accessKey string) (map[string]any, error) {
	row, err := single(ctx, c, "builtin emailSetConnection", map[string]any{"endpoint": endpoint, "accessKey": accessKey})
	if err != nil {
		return nil, err
	}
	switch col(row, "reason") {
	case "ok":
		return map[string]any{"endpoint": col(row, "endpoint"), "status": "connected", "fingerprint": col(row, "fingerprint")}, nil
	case "endpoint_invalid":
		return nil, errors.New("the endpoint must be https://RESOURCE.communication.azure.com, with no port, path or query")
	case "access_key_invalid":
		return nil, errors.New("MEMQL_ACS_ACCESS_KEY must hold one of the resource's access keys, as Azure shows it")
	case "connection_refused":
		return nil, errors.New("the resource refused the access key, or did not answer; nothing was stored")
	case "secret_name_ambiguous":
		return nil, errors.New("the instance holds more than one secret under one of the connection's names; nothing was stored")
	default:
		return nil, errors.New("the email connection was refused")
	}
}

// The canonical prefixes of the ids the email commands take. Each is sent
// bare.
const (
	accountType    = "v1:accounts:account:"
	journeyType    = "v1:campaigns:journey:"
	enrollmentType = "v1:campaigns:journeyEnrollment:"
)

// stableID is the id of the item an owner's files name by slug in an account:
// the first 32 hex characters of the SHA-256 of the bare account, the kind and
// the slug. Every run names the same rows, and no two organizations' files
// name one.
func stableID(account, kind, slug string) string {
	sum := sha256.Sum256([]byte(strings.TrimPrefix(strings.TrimSpace(account), accountType) + "\x00" + kind + "\x00" + slug))
	return hex.EncodeToString(sum[:])[:32]
}

// bareIn is id without the canonical prefix kind, "" when it is not an id of
// that kind.
func bareIn(kind, id string) string { return strings.TrimPrefix(normalizeID(kind, id), kind) }

// bareOf is an id the instance answered, without its concept.
func bareOf(id string) string { return id[strings.LastIndex(id, ":")+1:] }

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// emailStep is a journey step as the instance stores it: the fields its kind
// uses, its ids bare, a confirmation's wait 7 days when its file names none.
type emailStep struct {
	ID               string `json:"id"`
	Kind             string `json:"kind"`
	TemplateID       string `json:"templateId"`
	SenderIdentityID string `json:"senderIdentityId"`
	Days             int    `json:"days"`
	Hours            int    `json:"hours"`
	Minutes          int    `json:"minutes"`
	TimeoutDays      int    `json:"timeoutDays"`
}

// emailItem is one sender, audience, template or journey of an owner's files.
type emailItem struct {
	kind, slug, file, id string
	save                 map[string]any // its save's arguments, as the save stores them
	status               string         // a template's status, which a save of its own sets
	steps                []emailStep    // a journey's steps
	stored               map[string]any // the row the instance holds, nil when none
	storedTrigger        emailTrigger   // a stored journey's trigger
	storedSteps          []emailStep    // a stored journey's steps
}

// emailTrigger is a journey's trigger as the instance stores it.
type emailTrigger struct {
	Kind       string `json:"kind"`
	AudienceID string `json:"audienceId"`
}

// emailOps are, by kind, the builtin that saves an item, the query that reads
// it, and the argument both name it by.
var emailOps = map[string]struct{ save, read, id string }{
	"sender":   {"builtin campaignSaveSender", "query senderIdentityById", "senderIdentityId"},
	"audience": {"builtin campaignSaveAudience", "query audienceById", "audienceId"},
	"template": {"builtin campaignSaveTemplate", "query templateById", "templateId"},
	"journey":  {"builtin campaignSaveJourney", "query journeyById", "journeyId"},
}

// EmailApply makes an organization's senders, audiences, templates and
// journeys what the owner's files say. It reads every file and resolves every
// slug a journey names within them, then reads each item's row; a stored
// journey whose trigger or steps it cannot read, or a journey that is on, or
// archived, and whose file changes it, stops the run before anything is
// written. Then, senders first, then audiences, templates and journeys, it
// saves each item that is new or differs from its row, and turns a template
// to its file's status. Each item is created, updated or unchanged as its
// comparison with its row says. It never turns a journey on. A refusal stops
// the run with an error naming the item and the items applied before it.
func EmailApply(ctx context.Context, c Call, account string, files fs.FS) (map[string]any, error) {
	account = bareIn(accountType, account)
	if account == "" {
		return nil, errors.New("expected an account ID")
	}
	items, err := readEmailFiles(account, files)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		op := emailOps[it.kind]
		rows, err := c(ctx, op.read, map[string]any{op.id: it.id})
		if err != nil {
			return nil, fmt.Errorf("%s %s (%s): reading it: %w", it.kind, it.slug, it.file, err)
		}
		if len(rows) > 1 || len(rows) == 1 && bareOf(col(rows[0], "id")) != it.id {
			return nil, fmt.Errorf("%s %s (%s): the instance answered another row for %s", it.kind, it.slug, it.file, it.id)
		}
		if len(rows) == 1 {
			it.stored = rows[0]
		}
		if it.kind == "journey" && it.stored != nil {
			if err := errors.Join(decodeStored(it.stored["trigger"], &it.storedTrigger), decodeStored(it.stored["steps"], &it.storedSteps)); err != nil {
				return nil, fmt.Errorf("%s: the stored journey %s does not read: %w", it.file, it.id, err)
			}
		}
	}
	for _, it := range items {
		if it.kind != "journey" || it.stored == nil || !it.differs() {
			continue
		}
		switch col(it.stored, "status") {
		case "active":
			return nil, fmt.Errorf("%s changes a journey that is on; pause it first with email-journey --id %s --state paused", it.file, it.id)
		case "archived":
			return nil, fmt.Errorf("%s changes a journey that is archived, which never changes; give it another slug", it.file)
		}
	}
	out, applied := make([]map[string]any, 0, len(items)), []string{}
	for _, it := range items {
		result, issues, err := it.apply(ctx, c)
		if err != nil {
			before := "nothing was applied before it"
			if len(applied) > 0 {
				before = "applied before it: " + strings.Join(applied, ", ")
			}
			return nil, fmt.Errorf("%s %s (%s): %w; %s", it.kind, it.slug, it.file, err, before)
		}
		if result != "unchanged" {
			applied = append(applied, fmt.Sprintf("%s %s (%s)", it.kind, it.slug, result))
		}
		out = append(out, map[string]any{"kind": it.kind, "slug": it.slug, "id": it.id, "result": result, "issues": issues})
	}
	return map[string]any{"accountId": account, "items": out}, nil
}

// differs reports whether the item's file differs from its row, and so
// whether applying it updates it: whether a save would change the row, or a
// template's status differs from its stored one.
func (it *emailItem) differs() bool {
	return it.fieldsDiffer() || it.kind == "template" && it.status != orDefault(col(it.stored, "status"), "draft")
}

// fieldsDiffer reports whether a save of the item would change its row:
// whether a field its file sets, after the defaults, differs from the stored
// one. A template's status is not among them.
func (it *emailItem) fieldsDiffer() bool {
	row, s := it.stored, it.save
	if row == nil {
		return true
	}
	switch it.kind {
	case "sender":
		return s["address"] != col(row, "address") || s["fromName"] != col(row, "fromName") || s["replyTo"] != col(row, "replyTo") ||
			s["notes"] != col(row, "notes") || s["status"] != orDefault(col(row, "status"), "active")
	case "audience":
		return s["name"] != col(row, "name") || s["description"] != col(row, "description") ||
			s["confirmation"] != orDefault(col(row, "confirmation"), "none") || s["status"] != orDefault(col(row, "status"), "active")
	case "template":
		content, _ := s["content"].(map[string]any)
		return s["name"] != col(row, "name") || s["purpose"] != orDefault(col(row, "purpose"), "marketing") ||
			content["subject"] != col(row, "subject") || content["preheader"] != col(row, "preheader") ||
			content["textBody"] != col(row, "textBody") || content["htmlBody"] != col(row, "htmlBody")
	}
	want, _ := s["trigger"].(map[string]any)
	return s["name"] != col(row, "name") || s["description"] != col(row, "description") ||
		want["kind"] != it.storedTrigger.Kind || want["audienceId"] != bareOf(it.storedTrigger.AudienceID) || !slices.Equal(it.steps, it.storedSteps)
}

// decodeStored reads a stored value into out, its ids bare.
func decodeStored(v any, out any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return err
	}
	if steps, ok := out.(*[]emailStep); ok {
		for i := range *steps {
			step := &(*steps)[i]
			step.TemplateID, step.SenderIdentityID = bareOf(step.TemplateID), bareOf(step.SenderIdentityID)
		}
	}
	return nil
}

// apply saves the item when a save would change its row, and then turns a
// template to its file's status: publish, archive, or a save, which leaves it
// a draft, each at the revision the call before answered. It answers what
// became of the item, which its comparison with its row alone decides, and
// the issues the instance answered.
func (it *emailItem) apply(ctx context.Context, c Call) (string, []any, error) {
	result, issues := "unchanged", []any{}
	switch {
	case it.stored == nil:
		result = "created"
	case it.differs():
		result = "updated"
	}
	revision, status := col(it.stored, "createdAt"), orDefault(col(it.stored, "status"), "draft")
	call := func(action string) error {
		args := maps.Clone(it.save)
		if revision != "" && (it.kind == "template" || it.kind == "journey") {
			args["expectedRevision"] = revision
		}
		if it.kind == "template" {
			args["action"] = action
		}
		receipt, err := single(ctx, c, emailOps[it.kind].save, args)
		if err != nil {
			return fmt.Errorf("%s: %w", action, err)
		}
		if list, ok := receipt["issues"].([]any); ok {
			issues = list
		}
		revision, status = col(receipt, "revision"), col(receipt, "status")
		return nil
	}
	saved := it.fieldsDiffer()
	if saved {
		if err := call("save"); err != nil {
			return "", nil, err
		}
	}
	if it.kind == "template" && it.status != status {
		if err := call(map[string]string{"draft": "save", "ready": "publish", "archived": "archive"}[it.status]); err != nil {
			if saved {
				return "", nil, fmt.Errorf("%w; its content was saved as a draft", err)
			}
			return "", nil, err
		}
	}
	return result, issues, nil
}

// EmailJourney turns one of an organization's journeys on, pauses it or
// archives it, at the revision it reads first. A journey with a wait under one
// hour is turned on only with shortWaits: such a wait is for a trial. It
// answers the journey's status and revision and its waits, in minutes.
func EmailJourney(ctx context.Context, c Call, id, state, goesTo string, shortWaits bool) (map[string]any, error) {
	id = bareIn(journeyType, id)
	if id == "" {
		return nil, errors.New("expected a journey ID")
	}
	action, ok := map[string]string{"on": "activate", "paused": "pause", "archived": "archive"}[state]
	if !ok {
		return nil, errors.New("the state must be on, paused or archived")
	}
	rows, err := c(ctx, "query journeyById", map[string]any{"journeyId": id})
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 || bareOf(col(rows[0], "id")) != id {
		return nil, fmt.Errorf("no journey %s is readable", id)
	}
	var steps []emailStep
	if err := decodeStored(rows[0]["steps"], &steps); err != nil {
		return nil, fmt.Errorf("the steps of journey %s: %w", id, err)
	}
	waits := []map[string]any{}
	for _, step := range steps {
		if step.Kind == "wait" {
			waits = append(waits, map[string]any{"step": step.ID, "minutes": step.Days*24*60 + step.Hours*60 + step.Minutes})
		}
	}
	for _, wait := range waits {
		if state == "on" && !shortWaits && wait["minutes"].(int) < 60 {
			return nil, fmt.Errorf("journey %s waits %d minutes at step %s; a wait under one hour needs --short-waits", id, wait["minutes"], wait["step"])
		}
	}
	args := map[string]any{"journeyId": id, "action": action, "expectedRevision": col(rows[0], "createdAt")}
	if goesTo != "" {
		args["goesTo"] = goesTo
	}
	receipt, err := single(ctx, c, "builtin campaignSetJourneyState", args)
	if err != nil {
		return nil, err
	}
	if n := col(receipt, "goesTo"); n != "" {
		return map[string]any{"journeyId": id, "status": col(receipt, "status"), "goesTo": n,
			"next": "This newsletter still goes to " + n + " of its people, and nothing was changed. Run the command again with --goes-to " + n + " to go on."}, nil
	}
	return map[string]any{"journeyId": id, "status": col(receipt, "status"), "revision": col(receipt, "revision"), "waits": waits}, nil
}

// EmailRetry starts a journey's failed runs again: every one, or the one
// named. It answers how many runs it started again, and how many it left
// failed because their email may have gone (unconfirmed), which nothing sends
// again.
func EmailRetry(ctx context.Context, c Call, journeyID, enrollmentID string) (map[string]any, error) {
	journeyID = bareIn(journeyType, journeyID)
	if journeyID == "" {
		return nil, errors.New("expected a journey ID")
	}
	args := map[string]any{"journeyId": journeyID}
	if enrollmentID != "" {
		if enrollmentID = bareIn(enrollmentType, enrollmentID); enrollmentID == "" {
			return nil, errors.New("expected an enrollment ID")
		}
		args["enrollmentIds"] = []string{enrollmentID}
	}
	row, err := single(ctx, c, "builtin campaignRetryEnrollments", args)
	if err != nil {
		return nil, err
	}
	retried, err := number(row, "retried")
	if err != nil {
		return nil, err
	}
	unconfirmed, err := number(row, "unconfirmed")
	if err != nil {
		return nil, err
	}
	return map[string]any{"retried": retried, "unconfirmed": unconfirmed}, nil
}

// emailPage is the most rows the audiences and journeys queries answer: a
// full page may have more after it, which EmailStatus does not read.
const emailPage = 50

// EmailStatus reads, and only reads, where an organization's email stands:
// whether it can send, with the instance's connection and link key, its
// audiences with how many people each holds and how many can be mailed, and
// its journeys with their runs in each status, and its newsletters, whose runs
// NewsletterStatus counts. Under more it says which list came back a full page,
// and so may be cut short; an audience, or a journey's
// runs, says atLeast when a count of it is a lower bound, past the engine's
// window. Its readiness also names the organization's link host, and whether
// the host still serves its site.
func EmailStatus(ctx context.Context, c Call, account string) (map[string]any, error) {
	account = bareIn(accountType, account)
	if account == "" {
		return nil, errors.New("expected an account ID")
	}
	ready, err := single(ctx, c, "builtin campaignSendingReadiness", map[string]any{"accountId": account})
	if err != nil {
		return nil, err
	}
	connection, _ := ready["connection"].(map[string]any)
	connected, ok := connection["connected"].(bool)
	if !ok {
		return nil, errors.New("the instance answered no connection in its readiness")
	}
	linkKey, _ := ready["linkKey"].(map[string]any)
	made, madeOK := linkKey["made"].(bool)
	readable, readableOK := linkKey["readable"].(bool)
	if !madeOK || !readableOK {
		return nil, errors.New("the instance answered no link key in its readiness")
	}
	links, _ := ready["links"].(map[string]any)
	serving, ok := links["serving"].(bool)
	if !ok {
		return nil, errors.New("the instance answered no link host in its readiness")
	}
	readiness := map[string]any{"accountId": bareOf(col(ready, "accountId")), "ready": ready["ready"] == true, "reason": col(ready, "reason"),
		"senderRefusal": col(ready, "senderRefusal"),
		"connection":    map[string]any{"connected": connected, "fingerprint": col(connection, "fingerprint")},
		"linkKey": map[string]any{"made": made, "fingerprint": col(linkKey, "fingerprint"), "previous": col(linkKey, "previous"),
			"readable": readable},
		"links": map[string]any{"hostname": col(links, "hostname"), "siteId": bareOf(col(links, "siteId")), "serving": serving}}
	count := func(op string, args map[string]any) (int, bool, error) { return counted(ctx, c, op, args) }
	audienceRows, err := c(ctx, "query audiences", map[string]any{"accountId": account})
	if err != nil {
		return nil, err
	}
	audiences := []map[string]any{}
	for _, row := range audienceRows {
		id := bareOf(col(row, "id"))
		recipients, recipientsPast, err := count("query audienceRosterSize", map[string]any{"audienceId": id})
		if err != nil {
			return nil, err
		}
		subscribers, subscribersPast, err := count("query audienceSubscriberCount", map[string]any{"audienceId": id})
		if err != nil {
			return nil, err
		}
		audience := map[string]any{"id": id, "name": col(row, "name"), "status": orDefault(col(row, "status"), "active"),
			"confirmation": orDefault(col(row, "confirmation"), "none"), "recipients": recipients, "subscribers": subscribers}
		if recipientsPast || subscribersPast {
			audience["atLeast"] = true
		}
		audiences = append(audiences, audience)
	}
	journeyRows, err := c(ctx, "query journeys", map[string]any{"accountId": account})
	if err != nil {
		return nil, err
	}
	journeys := []map[string]any{}
	for _, row := range journeyRows {
		id, enrollments := bareOf(col(row, "id")), map[string]any{}
		for _, status := range []string{"active", "waiting", "completed", "exited", "failed"} {
			n, past, err := count("query journeyEnrollmentCounts", map[string]any{"journeyId": id, "status": status})
			if err != nil {
				return nil, err
			}
			enrollments[status] = n
			if past {
				enrollments["atLeast"] = true
			}
		}
		journeys = append(journeys, map[string]any{"id": id, "name": col(row, "name"), "status": col(row, "status"), "lastError": col(row, "lastError"),
			"enrollments": enrollments})
	}
	newsletterRows, err := c(ctx, "query newsletters", map[string]any{"accountId": account})
	if err != nil {
		return nil, err
	}
	newsletters := []map[string]any{}
	for _, row := range newsletterRows {
		newsletters = append(newsletters, map[string]any{"id": bareOf(col(row, "id")), "name": col(row, "name"), "status": newsletterWord(col(row, "status")),
			"started": col(row, "activatedAt"), "lastError": col(row, "lastError")})
	}
	return map[string]any{"accountId": account, "readiness": readiness, "audiences": audiences, "journeys": journeys, "newsletters": newsletters,
		"more": map[string]any{"audiences": len(audienceRows) >= emailPage, "journeys": len(journeyRows) >= emailPage, "newsletters": len(newsletterRows) >= emailPage}}, nil
}

// countOf is what campaignCount calls each count.
var countOf = map[string]string{"query audienceRosterSize": "people", "query audienceSubscriberCount": "subscribers",
	"query journeyEnrollmentCounts": "runs", "query deliveryCounts": "messages", "query newsletterEngagementCounts": "engagement"}

// WithCounts is c for a command that counts people: campaignCount answers the counts, which name
// nobody.
func WithCounts(c Call) Call {
	return func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
		of := countOf[op]
		if of == "" {
			return c(ctx, op, args)
		}
		asking := maps.Clone(args)
		asking["of"] = of
		row, err := single(ctx, c, "builtin campaignCount", asking)
		if err != nil {
			return nil, fmt.Errorf("counting the people: %w. The instance may be older than this os-deploy. If it is, update it first", err)
		}
		if row, err = accepted(row); err != nil {
			return nil, err
		}
		return []map[string]any{row}, nil
	}
}

// counted is a count the instance answered, and whether it is a lower bound.
func counted(ctx context.Context, c Call, op string, args map[string]any) (int, bool, error) {
	row, err := single(ctx, c, op, args)
	if err != nil {
		return 0, false, err
	}
	n, err := number(row, "count")
	return n, row["atLeast"] == true, err
}

// number is a whole number the instance answered.
func number(row map[string]any, key string) (int, error) {
	switch n := row[key].(type) {
	case float64:
		return int(n), nil
	case int:
		return n, nil
	case json.Number:
		v, err := n.Int64()
		return int(v), err
	}
	return 0, fmt.Errorf("the instance answered no %s", key)
}

// EmailLinkKey has the instance make its link key, or rotate it, inside the
// instance: no key is sent, and none comes back. It prints the status and the
// fingerprints of the new key, of the key kept and of the key dropped,
// leaving out the empty ones. A refusal is the instance's sentence, or names
// its reason when the instance gave none.
func EmailLinkKey(ctx context.Context, c Call, rotate bool) (map[string]any, error) {
	row, err := single(ctx, c, "builtin campaignLinkKey", map[string]any{"rotate": rotate})
	if err != nil {
		return nil, err
	}
	if reason := col(row, "reason"); reason != "ok" {
		if message := col(row, "message"); message != "" {
			return nil, errors.New(message)
		}
		return nil, fmt.Errorf("the instance refused the link key: %s", reason)
	}
	out := map[string]any{}
	for _, key := range []string{"status", "fingerprint", "previous", "dropped"} {
		if value := col(row, key); value != "" {
			out[key] = value
		}
	}
	return out, nil
}

// EmailLinks sets the host an organization's email links open on, sending the
// account, the site and the host as they were typed: the instance takes only
// a host that serves the organization's live site. It prints the account and
// the site bare, the host as the instance stored it, and whether anything was
// saved. A refusal is the instance's sentence, or names its reason when the
// instance gave none.
func EmailLinks(ctx context.Context, c Call, account, site, hostname string) (map[string]any, error) {
	row, err := single(ctx, c, "builtin campaignSetLinkHost", map[string]any{"accountId": account, "siteId": site, "hostname": hostname})
	if err != nil {
		return nil, err
	}
	if reason := col(row, "reason"); reason != "ok" {
		if message := col(row, "message"); message != "" {
			return nil, errors.New(message)
		}
		return nil, fmt.Errorf("the instance refused the link host: %s", reason)
	}
	return map[string]any{"accountId": col(row, "accountId"), "siteId": col(row, "siteId"), "hostname": col(row, "hostname"), "saved": row["saved"] == true}, nil
}

// Newsletter binds a site's sign-up form to an audience of the site's
// organization, with the consent sentence the form shows as it is given, and
// turns its sign-ups on or off. testingAudienceID, when given, names the
// audience sign-ups on the site's testing address join instead; left empty,
// none is sent, and the binding has none. It saves at the revision it reads
// first, so the same binding again changes nothing; it leaves the site's
// switch to ShopperForms. It answers the site, the binding, the revision the
// form sends as consentRevision, whether it takes sign-ups, and the testing
// list, empty for none.
func Newsletter(ctx context.Context, c Call, siteID, audienceID, testingAudienceID, consentText string, on bool) (map[string]any, error) {
	sid := normalizeID(siteType, siteID)
	if sid == "" {
		return nil, errors.New("expected a site ID")
	}
	aid := normalizeID("v1:campaigns:audience:", audienceID)
	if aid == "" {
		return nil, errors.New("expected an audience ID")
	}
	var tid string
	if testingAudienceID != "" {
		if tid = normalizeID("v1:campaigns:audience:", testingAudienceID); tid == "" {
			return nil, errors.New("expected an audience ID")
		}
	}
	rows, err := c(ctx, "query newsletterForSite", map[string]any{"siteId": sid})
	if err != nil {
		return nil, err
	}
	args := map[string]any{"siteId": sid, "audienceId": aid, "consentText": consentText, "enabled": on}
	if tid != "" {
		args["testingAudienceId"] = tid
	}
	if len(rows) > 0 && rows[0] != nil {
		args["expectedRevision"] = col(rows[0], "createdAt")
	}
	receipt, err := single(ctx, c, "builtin campaignConfigureNewsletter", args)
	if err != nil {
		return nil, err
	}
	return map[string]any{"siteId": strings.TrimPrefix(sid, siteType), "newsletterId": col(receipt, "newsletterId"),
		"revision": col(receipt, "revision"), "enabled": receipt["enabled"] == true, "testingAudienceId": col(receipt, "testingAudienceId")}, nil
}

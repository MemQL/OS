package deploycmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// TestEmailConnectionSendsTheKeyOnlyToItsBuiltin: the access key goes to the
// instance in one call, as the accessKey of builtin emailSetConnection, and
// comes back in no result and no error. A connection prints the endpoint and
// the key's fingerprint; each refusal, and a reason it does not know, is a
// fixed error of its own.
func TestEmailConnectionSendsTheKeyOnlyToItsBuiltin(t *testing.T) {
	const (
		endpoint    = "https://x.communication.azure.com"
		key         = "fixture-access-key-from-environment"
		fingerprint = "...ment"
	)
	// answering is the instance answering reason, with the key beside it;
	// calls are the calls it received, and carried those that held the key.
	answering := func(t *testing.T, reason string) (call Call, calls, carried *[]string) {
		calls, carried = new([]string), new([]string)
		return func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			*calls = append(*calls, op)
			sent, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(op+string(sent), key) {
				*carried = append(*carried, op)
			}
			if want := map[string]any{"endpoint": endpoint, "accessKey": key}; op != "builtin emailSetConnection" || !maps.Equal(args, want) {
				t.Errorf("the command called %s with %d arguments, want builtin emailSetConnection with the endpoint and the key", op, len(args))
			}
			row := map[string]any{"reason": reason, "private": key}
			if reason == "ok" {
				row["endpoint"], row["fingerprint"] = endpoint, fingerprint
			}
			return []map[string]any{row}, nil
		}, calls, carried
	}

	call, calls, carried := answering(t, "ok")
	result, err := EmailConnection(t.Context(), call, endpoint, key)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"endpoint": endpoint, "status": "connected", "fingerprint": fingerprint}; !maps.Equal(result, want) {
		printed, _ := json.Marshal(result)
		if strings.Contains(string(printed), key) {
			t.Fatal("the connection's result holds the key")
		}
		t.Errorf("the connection returned %s, want %v", printed, want)
	}
	if want := []string{"builtin emailSetConnection"}; !slices.Equal(*calls, want) || !slices.Equal(*carried, want) {
		t.Errorf("the command made the calls %v, and the key went in %v, want both %v", *calls, *carried, want)
	}

	refusals := map[string]string{}
	for _, reason := range []string{"endpoint_invalid", "access_key_invalid", "connection_refused", "secret_name_ambiguous", "a reason it does not know", key} {
		call, _, carried := answering(t, reason)
		result, err := EmailConnection(t.Context(), call, endpoint, key)
		switch {
		case err == nil || result != nil:
			t.Errorf("the refusal %d answered %v (%v), want an error", len(refusals), result, err)
		case strings.Contains(err.Error(), key):
			t.Errorf("the refusal %d's error holds the key", len(refusals))
		case len(*carried) != 1:
			t.Errorf("the key went in %d calls, want 1", len(*carried))
		default:
			refusals[reason] = err.Error()
		}
	}
	unknown := refusals["a reason it does not know"]
	if refusals[key] != unknown {
		t.Errorf("two reasons the command does not know were told apart")
	}
	told := map[string]bool{unknown: true}
	for _, reason := range []string{"endpoint_invalid", "access_key_invalid", "connection_refused", "secret_name_ambiguous"} {
		if told[refusals[reason]] {
			t.Errorf("the refusal %s is not an error of its own: %q", reason, refusals[reason])
		}
		told[refusals[reason]] = true
	}
}

// emailRefused is what os-deploy's call answers for a builtin the instance
// refused: a reference, never the instance's sentence.
var emailRefused = errors.New("the instance refused or could not complete the operation; reference ERR-0123456789abcdef0123456789abcdef")

// emailInstance stands in for the instance behind the email commands. It
// keeps the senders, audiences, templates and journeys the save builtins
// write, by concept and bare id, and answers a read as the client hands it
// over: a row's id and account canonical, its revision (createdAt) as text,
// every number as JSON carries it, and a builtin's answer beside the node's
// own id, concept and createdAt. Each save keeps the rules of the instance's
// builtin that the commands depend on: a sender or audience writes only what
// differs; a template's content save leaves it a draft and publishing needs
// its exact revision and content; a journey step names only its kind's
// fields, a confirmation waits 7 days when it names none, the same journey
// again answers saved false, and a journey changes only at its exact revision
// and never while it is on or archived. Every call is kept, in order; refuse
// makes the instance refuse a call.
type emailInstance struct {
	t     *testing.T
	rows  map[string]map[string]any
	calls []recorded
	clock int
	// counts answers the count queries, by "<query>:<id>", and for
	// journeyEnrollmentCounts by "journeyEnrollmentCounts:<id>:<status>";
	// atLeast marks, by the same keys, a count past the engine's window.
	counts    map[string]int
	atLeast   map[string]bool
	readiness map[string]any
	retried   int
	refuse    func(op string, args map[string]any) bool
	// unsaved makes every save answer saved: false, whatever it wrote.
	unsaved bool
	// unconfirmed is how many failed runs a retry leaves, their email may
	// have gone.
	unconfirmed int
}

func newEmailInstance(t *testing.T) *emailInstance {
	return &emailInstance{t: t, rows: map[string]map[string]any{}, counts: map[string]int{}, atLeast: map[string]bool{}, readiness: map[string]any{
		"accountId": "self", "ready": false, "reason": "Connect this instance to ACS with os-deploy email-connection.", "senderRefusal": "",
		"connection": map[string]any{"connected": false, "fingerprint": ""},
		"linkKey":    map[string]any{"made": true, "fingerprint": "...lnk1", "previous": "...lnk0", "readable": true},
		"links":      map[string]any{"hostname": "shop.example.test", "siteId": "s1", "serving": true},
	}}
}

// emailJSON is v as the client hands it over: through JSON.
func emailJSON(v any) any {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		panic(err)
	}
	return out
}

func emailText(m map[string]any, key string) string { s, _ := m[key].(string); return s }

// next is a revision later than every one before it.
func (e *emailInstance) next() string {
	e.clock++
	return time.Date(2026, 12, 15, 9, 0, e.clock, 123456000, time.UTC).Format(time.RFC3339Nano)
}

func (e *emailInstance) call(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
	sent, _ := emailJSON(args).(map[string]any)
	e.calls = append(e.calls, recorded{op, sent})
	if e.refuse != nil && e.refuse(op, sent) {
		return nil, emailRefused
	}
	rows, err := e.respond(op, sent)
	if e.unsaved && err == nil && strings.HasPrefix(op, "builtin campaignSave") {
		rows[0]["saved"] = false
	}
	return rows, err
}

func (e *emailInstance) respond(op string, sent map[string]any) ([]map[string]any, error) {
	switch op {
	case "query senderIdentityById":
		return e.byID("senderIdentity", sent["senderIdentityId"])
	case "query audienceById":
		return e.byID("audience", sent["audienceId"])
	case "query templateById":
		return e.byID("template", sent["templateId"])
	case "query journeyById":
		return e.byID("journey", sent["journeyId"])
	case "query audiences":
		return e.list("audience", sent["accountId"])
	case "query journeys":
		return e.list("journey", sent["accountId"])
	case "query newsletters":
		return e.list("newsletter", sent["accountId"])
	case "query audienceRosterSize", "query audienceSubscriberCount":
		return e.count(strings.TrimPrefix(op, "query ") + ":" + emailText(sent, "audienceId"))
	case "query journeyEnrollmentCounts":
		return e.count("journeyEnrollmentCounts:" + emailText(sent, "journeyId") + ":" + emailText(sent, "status"))
	case "builtin campaignSaveSender":
		return e.saveSender(sent)
	case "builtin campaignSaveAudience":
		return e.saveAudience(sent)
	case "builtin campaignSaveTemplate":
		return e.saveTemplate(sent)
	case "builtin campaignSaveJourney":
		return e.saveJourney(sent)
	case "builtin campaignSetJourneyState":
		return e.setJourneyState(sent)
	case "builtin campaignRetryEnrollments":
		return e.answer("campaignRetryEnrollments", map[string]any{"retried": e.retried, "unconfirmed": e.unconfirmed})
	case "builtin campaignSendingReadiness":
		return e.answer("campaignSendingReadiness", e.readiness)
	}
	e.t.Errorf("the instance was asked %s", op)
	return nil, errors.New("unexpected " + op)
}

func (e *emailInstance) byID(concept string, id any) ([]map[string]any, error) {
	row, ok := e.rows[concept+":"+fmt.Sprint(id)]
	if !ok {
		return nil, nil
	}
	return []map[string]any{emailJSON(row).(map[string]any)}, nil
}

// list answers the rows of one concept in an account, by id: one page of
// 50 at most, as the list queries page.
func (e *emailInstance) list(concept string, account any) ([]map[string]any, error) {
	var rows []map[string]any
	for _, key := range slices.Sorted(maps.Keys(e.rows)) {
		row := e.rows[key]
		if strings.HasPrefix(key, concept+":") && strings.TrimPrefix(emailText(row, "accountId"), "v1:accounts:account:") == fmt.Sprint(account) && len(rows) < 50 {
			rows = append(rows, emailJSON(row).(map[string]any))
		}
	}
	return rows, nil
}

func (e *emailInstance) count(key string) ([]map[string]any, error) {
	answer := map[string]any{"count": e.counts[key]}
	if e.atLeast[key] {
		answer["atLeast"] = true
	}
	return []map[string]any{emailJSON(answer).(map[string]any)}, nil
}

// answer is a builtin's answer as the client hands it over.
func (e *emailInstance) answer(kind string, payload map[string]any) ([]map[string]any, error) {
	row := map[string]any{"id": kind, "concept": "integration:campaigns:" + kind, "createdAt": "2026-12-15T09:00:00Z"}
	maps.Copy(row, payload)
	return []map[string]any{emailJSON(row).(map[string]any)}, nil
}

// stored is a new row of concept in the account a save names.
func (e *emailInstance) stored(concept, id string, args map[string]any) map[string]any {
	row := map[string]any{"id": "v1:campaigns:" + concept + ":" + id, "createdAt": e.next(),
		"accountId": "v1:accounts:account:" + strings.TrimPrefix(emailText(args, "accountId"), "v1:accounts:account:")}
	e.rows[concept+":"+id] = row
	return row
}

func (e *emailInstance) saveSender(args map[string]any) ([]map[string]any, error) {
	id, status := emailText(args, "senderIdentityId"), emailText(args, "status")
	fields := map[string]any{
		"address": strings.ToLower(strings.TrimSpace(emailText(args, "address"))), "fromName": strings.TrimSpace(emailText(args, "fromName")),
		"replyTo": strings.TrimSpace(emailText(args, "replyTo")), "notes": strings.TrimSpace(emailText(args, "notes")),
	}
	row, saved := e.rows["senderIdentity:"+id], true
	if row == nil {
		row = e.stored("senderIdentity", id, args)
		row["status"] = "active"
	} else {
		saved = !reflect.DeepEqual(fields, map[string]any{"address": row["address"], "fromName": row["fromName"], "replyTo": row["replyTo"], "notes": row["notes"]})
	}
	maps.Copy(row, fields)
	if status != "" && status != row["status"] {
		row["status"], saved = status, true
	}
	return e.answer("campaignSenderSaved", map[string]any{"senderIdentityId": id, "status": row["status"], "saved": saved})
}

func (e *emailInstance) saveAudience(args map[string]any) ([]map[string]any, error) {
	id := emailText(args, "audienceId")
	fields := map[string]any{"name": strings.TrimSpace(emailText(args, "name")), "description": strings.TrimSpace(emailText(args, "description"))}
	row, saved := e.rows["audience:"+id], true
	if row == nil {
		row = e.stored("audience", id, args)
		row["status"], row["confirmation"] = "active", "none"
	} else {
		saved = row["name"] != fields["name"] || row["description"] != fields["description"]
	}
	maps.Copy(row, fields)
	for _, key := range []string{"confirmation", "status"} {
		if value := emailText(args, key); value != "" && value != row[key] {
			row[key], saved = value, true
		}
	}
	return e.answer("campaignAudienceSaved", map[string]any{"audienceId": id, "status": row["status"], "saved": saved})
}

func (e *emailInstance) saveTemplate(args map[string]any) ([]map[string]any, error) {
	id, action := emailText(args, "templateId"), emailText(args, "action")
	if action == "" {
		action = "save"
	}
	content, _ := args["content"].(map[string]any)
	fields := map[string]any{"name": strings.TrimSpace(emailText(args, "name")), "purpose": emailText(args, "purpose"),
		"subject": content["subject"], "preheader": content["preheader"], "textBody": content["textBody"], "htmlBody": content["htmlBody"]}
	target := map[string]string{"save": "draft", "publish": "ready", "archive": "archived"}[action]
	row := e.rows["template:"+id]
	receipt := func() ([]map[string]any, error) {
		return e.answer("campaignTemplateSaved", map[string]any{"templateId": id, "revision": row["createdAt"], "status": row["status"], "saved": true, "issues": []any{}})
	}
	switch {
	case target == "":
		return nil, emailRefused
	case row == nil:
		if action != "save" || emailText(args, "expectedRevision") != "" {
			return nil, emailRefused
		}
		row = e.stored("template", id, args)
		maps.Copy(row, fields)
		row["status"] = "draft"
		return receipt()
	}
	same := true
	for key, value := range fields {
		same = same && row[key] == value
	}
	switch {
	case row["status"] == target && (same || action == "archive"):
		return receipt()
	case args["expectedRevision"] != row["createdAt"], action == "publish" && !same:
		return nil, emailRefused
	}
	if action == "save" {
		maps.Copy(row, fields)
	}
	row["status"], row["createdAt"] = target, e.next()
	return receipt()
}

// emailStoredStep is a journey step as the instance stores it: zeros and
// what the step does not use left out.
type emailStoredStep struct {
	ID               string `json:"id"`
	Kind             string `json:"kind"`
	TemplateID       string `json:"templateId,omitempty"`
	SenderIdentityID string `json:"senderIdentityId,omitempty"`
	Days             int    `json:"days,omitempty"`
	Hours            int    `json:"hours,omitempty"`
	Minutes          int    `json:"minutes,omitempty"`
	TimeoutDays      int    `json:"timeoutDays,omitempty"`
}

func (e *emailInstance) saveJourney(args map[string]any) ([]map[string]any, error) {
	id := emailText(args, "journeyId")
	raw, _ := args["steps"].([]any)
	steps := make([]emailStoredStep, 0, len(raw))
	for i, r := range raw {
		step, _ := r.(map[string]any)
		uses := map[string][]string{"send": {"templateId", "senderIdentityId"}, "confirm": {"templateId", "senderIdentityId", "timeoutDays"},
			"wait": {"days", "hours", "minutes"}}[emailText(step, "kind")]
		for key := range step {
			if key != "id" && key != "kind" && !slices.Contains(uses, key) {
				e.t.Logf("step %d of the journey %s has a field it does not use: %s", i+1, id, key)
				return nil, emailRefused
			}
		}
		var stored emailStoredStep
		if err := json.Unmarshal(emailMust(json.Marshal(step)), &stored); err != nil {
			return nil, emailRefused
		}
		if _, named := step["timeoutDays"]; stored.Kind == "confirm" && !named {
			stored.TimeoutDays = 7
		}
		steps = append(steps, stored)
	}
	journey := map[string]any{"name": strings.TrimSpace(emailText(args, "name")), "description": strings.TrimSpace(emailText(args, "description")),
		"trigger": args["trigger"], "steps": emailJSON(steps)}
	row := e.rows["journey:"+id]
	receipt := func(saved bool) ([]map[string]any, error) {
		return e.answer("campaignJourneySaved", map[string]any{"journeyId": id, "revision": row["createdAt"], "status": row["status"], "saved": saved, "issues": []any{}})
	}
	if row == nil {
		if _, named := args["expectedRevision"]; named {
			return nil, emailRefused
		}
		row = e.stored("journey", id, args)
		maps.Copy(row, journey)
		row["status"], row["lastError"] = "draft", ""
		return receipt(true)
	}
	same := true
	for key, value := range journey {
		same = same && reflect.DeepEqual(row[key], value)
	}
	switch {
	case same:
		return receipt(false)
	case row["status"] == "active", row["status"] == "archived", args["expectedRevision"] != row["createdAt"]:
		return nil, emailRefused
	}
	maps.Copy(row, journey)
	row["createdAt"] = e.next()
	return receipt(true)
}

func (e *emailInstance) setJourneyState(args map[string]any) ([]map[string]any, error) {
	id := emailText(args, "journeyId")
	row := e.rows["journey:"+id]
	if row == nil || args["expectedRevision"] != row["createdAt"] {
		return nil, emailRefused
	}
	switch status := row["status"]; {
	case args["action"] == "activate" && (status == "draft" || status == "paused"):
		row["status"] = "active"
	case args["action"] == "pause" && status == "active":
		row["status"] = "paused"
	case args["action"] == "archive" && status != "archived":
		row["status"] = "archived"
	default:
		return nil, emailRefused
	}
	row["createdAt"] = e.next()
	return e.answer("campaignJourneySaved", map[string]any{"journeyId": id, "revision": row["createdAt"], "status": row["status"], "saved": true, "issues": []any{}})
}

func emailMust(data []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return data
}

// since is every call from the mark'th on.
func (e *emailInstance) since(mark int) []recorded { return slices.Clone(e.calls[mark:]) }

// emailBuiltins are the builtins among calls, in order.
func emailBuiltins(calls []recorded) []recorded {
	var builtins []recorded
	for _, c := range calls {
		if strings.HasPrefix(c.op, "builtin ") {
			builtins = append(builtins, c)
		}
	}
	return builtins
}

// The ids email-apply gives emailFiles' items in self.
var (
	newsID    = stableID("self", "sender", "news")
	membersID = stableID("self", "audience", "members")
	confirmID = stableID("self", "template", "confirm")
	welcomeID = stableID("self", "template", "welcome")
	joinID    = stableID("self", "journey", "join")
)

// emailFiles are an owner's email files: the sender news; the audience
// members, which asks people to confirm; the ready templates confirm, which
// asks it, and welcome, which has no HTML; and the journey join: when
// somebody joins members, ask them to confirm, leaving how long to wait for it
// to the default, wait three days, then send welcome. more adds files, or
// replaces them.
func emailFiles(more fstest.MapFS) fstest.MapFS {
	files := fstest.MapFS{
		"senders.json":           {Data: []byte(`[{"slug": "news", "address": "News@Example.test", "fromName": "Example News", "replyTo": "reply@example.test"}]`)},
		"audiences.json":         {Data: []byte(`[{"slug": "members", "name": "Members", "confirmation": "required"}]`)},
		"templates/confirm.json": {Data: []byte(`{"name": "Confirm", "subject": "Please confirm", "status": "ready"}`)},
		"templates/confirm.txt":  {Data: []byte("Confirm: {{confirmUrl}}\n")},
		"templates/confirm.html": {Data: []byte(`<p><a href="{{confirmUrl}}">Confirm</a></p>`)},
		"templates/welcome.json": {Data: []byte(`{"name": "Welcome", "subject": "Welcome", "preheader": "Glad you are here", "status": "ready"}`)},
		"templates/welcome.txt":  {Data: []byte("Welcome.\n")},
		"journeys/join.json": {Data: []byte(`{"name": "Join", "trigger": {"kind": "joined", "audience": "members"}, "steps": [
			{"id": "ask", "kind": "confirm", "template": "confirm", "sender": "news"},
			{"id": "rest", "kind": "wait", "days": 3},
			{"id": "hello", "kind": "send", "template": "welcome", "sender": "news"}]}`)},
	}
	maps.Copy(files, more)
	return files
}

// emailApplied runs EmailApply in self, which must succeed, and answers what it
// says of each item: its kind, slug and id, and what became of it. Every
// item's issues are a list, empty here.
func emailApplied(t *testing.T, e *emailInstance, files fstest.MapFS) []string {
	t.Helper()
	out, err := EmailApply(t.Context(), e.call, "self", files)
	if err != nil {
		t.Fatalf("email-apply: %v", err)
	}
	items, _ := out["items"].([]map[string]any)
	if out["accountId"] != "self" || len(items) == 0 {
		t.Fatalf("email-apply answered %v", out)
	}
	said := make([]string, 0, len(items))
	for _, item := range items {
		if issues, ok := item["issues"].([]any); !ok || len(issues) != 0 || len(item) != 5 {
			t.Errorf("the item %v has the issues %#v, want an empty list", item, item["issues"])
		}
		said = append(said, fmt.Sprintf("%v %v %v %v", item["kind"], item["slug"], item["id"], item["result"]))
	}
	return said
}

// emailItems are what emailApplied says of emailFiles' items, each with its
// result.
func emailItems(sender, audience, confirm, welcome, join string) []string {
	return []string{
		"sender news " + newsID + " " + sender,
		"audience members " + membersID + " " + audience,
		"template confirm " + confirmID + " " + confirm,
		"template welcome " + welcomeID + " " + welcome,
		"journey join " + joinID + " " + join,
	}
}

// TestEmailApplyTwiceChangesNothing: a first run creates every item, a ready
// template saved and then published, and sends each journey step only its
// kind's fields, slugs as ids. The same files again change nothing and call
// no builtin, a sender's address in another case and a confirmation that
// leaves its wait to the default included. A ready template whose subject
// changes is saved and published again, at the revision its save answered.
func TestEmailApplyTwiceChangesNothing(t *testing.T) {
	instance := newEmailInstance(t)
	files := emailFiles(nil)
	if got, want := emailApplied(t, instance, files), emailItems("created", "created", "created", "created", "created"); !slices.Equal(got, want) {
		t.Fatalf("the first run said %v, want %v", got, want)
	}
	var ops []string
	for _, c := range emailBuiltins(instance.calls) {
		ops = append(ops, fmt.Sprintf("%s %v", c.op, c.args["action"]))
	}
	if want := []string{
		"builtin campaignSaveSender <nil>", "builtin campaignSaveAudience <nil>",
		"builtin campaignSaveTemplate save", "builtin campaignSaveTemplate publish",
		"builtin campaignSaveTemplate save", "builtin campaignSaveTemplate publish",
		"builtin campaignSaveJourney <nil>",
	}; !slices.Equal(ops, want) {
		t.Fatalf("the first run called %v, want %v", ops, want)
	}
	builtins := emailBuiltins(instance.calls)
	if want := map[string]any{"senderIdentityId": newsID, "accountId": "self", "address": "news@example.test", "fromName": "Example News",
		"replyTo": "reply@example.test", "status": "active", "notes": ""}; !reflect.DeepEqual(builtins[0].args, want) {
		t.Errorf("the sender's save was sent %v, want %v", builtins[0].args, want)
	}
	if want := map[string]any{"audienceId": membersID, "accountId": "self", "name": "Members", "description": "", "confirmation": "required",
		"status": "active"}; !reflect.DeepEqual(builtins[1].args, want) {
		t.Errorf("the audience's save was sent %v, want %v", builtins[1].args, want)
	}
	if want := map[string]any{"templateId": welcomeID, "accountId": "self", "name": "Welcome", "purpose": "marketing", "action": "save",
		"content": map[string]any{"subject": "Welcome", "preheader": "Glad you are here", "textBody": "Welcome.\n", "htmlBody": ""}}; !reflect.DeepEqual(builtins[4].args, want) {
		t.Errorf("welcome's save was sent %v, want %v", builtins[4].args, want)
	}
	if want := map[string]any{"journeyId": joinID, "accountId": "self", "name": "Join", "description": "",
		"trigger": map[string]any{"kind": "joined", "audienceId": membersID},
		"steps": []any{
			map[string]any{"id": "ask", "kind": "confirm", "templateId": confirmID, "senderIdentityId": newsID, "timeoutDays": float64(7)},
			map[string]any{"id": "rest", "kind": "wait", "days": float64(3), "hours": float64(0), "minutes": float64(0)},
			map[string]any{"id": "hello", "kind": "send", "templateId": welcomeID, "senderIdentityId": newsID},
		}}; !reflect.DeepEqual(builtins[6].args, want) {
		t.Errorf("the journey's save was sent %v, want %v", builtins[6].args, want)
	}
	for _, id := range []string{confirmID, welcomeID} {
		if status := instance.rows["template:"+id]["status"]; status != "ready" {
			t.Errorf("the template %s is %v after the first run, want ready", id, status)
		}
	}

	mark := len(instance.calls)
	if got, want := emailApplied(t, instance, files), emailItems("unchanged", "unchanged", "unchanged", "unchanged", "unchanged"); !slices.Equal(got, want) {
		t.Errorf("the second run said %v, want %v", got, want)
	}
	if calls := emailBuiltins(instance.since(mark)); len(calls) != 0 {
		t.Errorf("the second run called %v, want no builtin", calls)
	}

	files["templates/welcome.json"] = &fstest.MapFile{Data: []byte(`{"name": "Welcome", "subject": "Welcome aboard", "preheader": "Glad you are here", "status": "ready"}`)}
	mark = len(instance.calls)
	if got, want := emailApplied(t, instance, files), emailItems("unchanged", "unchanged", "unchanged", "updated", "unchanged"); !slices.Equal(got, want) {
		t.Errorf("the run with a new subject said %v, want %v", got, want)
	}
	ops = nil
	for _, c := range emailBuiltins(instance.since(mark)) {
		ops = append(ops, fmt.Sprintf("%s %v %v", c.op, c.args["templateId"], c.args["action"]))
	}
	if want := []string{"builtin campaignSaveTemplate " + welcomeID + " save", "builtin campaignSaveTemplate " + welcomeID + " publish"}; !slices.Equal(ops, want) {
		t.Errorf("the run with a new subject called %v, want %v", ops, want)
	}
	if row := instance.rows["template:"+welcomeID]; row["subject"] != "Welcome aboard" || row["status"] != "ready" {
		t.Errorf("welcome is %v after its new subject, want it ready with the new subject", row)
	}
}

// TestEmailApplyNeverActivates: no run turns a journey on. A journey that is
// on and whose file is unchanged reads unchanged; one whose file changes, or
// one that is archived, stops the run before any builtin is called.
func TestEmailApplyNeverActivates(t *testing.T) {
	instance := newEmailInstance(t)
	files := emailFiles(nil)
	emailApplied(t, instance, files)
	journey := instance.rows["journey:"+joinID]
	journey["status"] = "active"
	revision := journey["createdAt"]
	if got, want := emailApplied(t, instance, files), emailItems("unchanged", "unchanged", "unchanged", "unchanged", "unchanged"); !slices.Equal(got, want) {
		t.Errorf("with the journey on and its file unchanged, the run said %v, want %v", got, want)
	}

	changed := emailFiles(fstest.MapFS{
		"senders.json": {Data: []byte(`[{"slug": "news", "address": "news@example.test", "fromName": "The News"}]`)},
		"journeys/join.json": {Data: []byte(`{"name": "Join us", "trigger": {"kind": "joined", "audience": "members"}, "steps": [
			{"id": "ask", "kind": "confirm", "template": "confirm", "sender": "news"},
			{"id": "rest", "kind": "wait", "days": 3},
			{"id": "hello", "kind": "send", "template": "welcome", "sender": "news"}]}`)},
	})
	for status, want := range map[string]string{
		"active":   "journeys/join.json changes a journey that is on; pause it first with email-journey --id " + joinID + " --state paused",
		"archived": "journeys/join.json changes a journey that is archived, which never changes; give it another slug",
	} {
		journey["status"] = status
		mark := len(instance.calls)
		if out, err := EmailApply(t.Context(), instance.call, "self", changed); err == nil || err.Error() != want {
			t.Errorf("a changed journey that is %s: %v %v, want %q", status, out, err, want)
		}
		if calls := emailBuiltins(instance.since(mark)); len(calls) != 0 {
			t.Errorf("a changed journey that is %s: the run called %v, want no builtin", status, calls)
		}
	}
	if journey["createdAt"] != revision || instance.rows["senderIdentity:"+newsID]["fromName"] != "Example News" {
		t.Errorf("the refused runs changed the journey %v or the sender %v", journey, instance.rows["senderIdentity:"+newsID])
	}
	for _, c := range instance.calls {
		if c.op == "builtin campaignSetJourneyState" {
			t.Errorf("email-apply called %s %v", c.op, c.args)
		}
	}
}

// TestEmailApplyNamesWhereARefusalStoppedIt: the instance's refusal reaches
// the command as a reference, so the run stops with an error naming the item
// it was applying and the items it applied before it.
func TestEmailApplyNamesWhereARefusalStoppedIt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		refuse func(op string, args map[string]any) bool
		want   string
	}{
		{"the first save", func(op string, _ map[string]any) bool { return op == "builtin campaignSaveSender" },
			"sender news (senders.json): save: " + emailRefused.Error() + "; nothing was applied before it"},
		{"a publish", func(op string, args map[string]any) bool {
			return op == "builtin campaignSaveTemplate" && args["templateId"] == welcomeID && args["action"] == "publish"
		}, "template welcome (templates/welcome.json): publish: " + emailRefused.Error() +
			"; its content was saved as a draft; applied before it: sender news (created), audience members (created), template confirm (created)"},
		{"a journey's save", func(op string, _ map[string]any) bool { return op == "builtin campaignSaveJourney" },
			"journey join (journeys/join.json): save: " + emailRefused.Error() +
				"; applied before it: sender news (created), audience members (created), template confirm (created), template welcome (created)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instance := newEmailInstance(t)
			instance.refuse = tc.refuse
			if out, err := EmailApply(t.Context(), instance.call, "self", emailFiles(nil)); err == nil || err.Error() != tc.want {
				t.Errorf("answered %v, %v; want the error %q", out, err, tc.want)
			}
		})
	}
}

// TestEmailApplyRefusesFilesItCannotResolve: a file that does not decode,
// strictly, or names what the files do not hold, is refused with an error
// naming it, before anything is asked of the instance.
func TestEmailApplyRefusesFilesItCannotResolve(t *testing.T) {
	file := func(data string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(data)} }
	join := func(steps string) *fstest.MapFile {
		return file(`{"name": "Join", "trigger": {"kind": "joined", "audience": "members"}, "steps": [` + steps + `]}`)
	}
	without := func(name string) fstest.MapFS {
		files := emailFiles(nil)
		delete(files, name)
		return files
	}
	for _, tc := range []struct {
		name  string
		files fstest.MapFS
		says  string
	}{
		{"an unknown field in senders.json", emailFiles(fstest.MapFS{"senders.json": file(`[{"slug": "news", "address": "news@example.test", "fromName": "News", "from": "x"}]`)}),
			`senders.json: json: unknown field "from"`},
		{"an unknown field in audiences.json", emailFiles(fstest.MapFS{"audiences.json": file(`[{"slug": "members", "name": "Members", "confirm": "required"}]`)}),
			`audiences.json: json: unknown field "confirm"`},
		{"an unknown field in a template", emailFiles(fstest.MapFS{"templates/welcome.json": file(`{"name": "Welcome", "subjet": "Welcome"}`)}),
			`templates/welcome.json: json: unknown field "subjet"`},
		{"an unknown field in a trigger", emailFiles(fstest.MapFS{"journeys/join.json": file(`{"name": "Join", "trigger": {"kind": "joined", "audienceId": "members"}, "steps": []}`)}),
			`journeys/join.json: json: unknown field "audienceId"`},
		{"a step naming its template by id", emailFiles(fstest.MapFS{"journeys/join.json": join(`{"id": "hello", "kind": "send", "templateId": "welcome", "sender": "news"}`)}),
			`journeys/join.json: json: unknown field "templateId"`},
		{"a file that is not JSON", emailFiles(fstest.MapFS{"senders.json": file(`[{"slug": "news"`)}), "senders.json: "},
		{"two values in a file", emailFiles(fstest.MapFS{"audiences.json": file(`[] []`)}), "audiences.json: "},
		{"a bad sender slug", emailFiles(fstest.MapFS{"senders.json": file(`[{"slug": "News", "address": "news@example.test", "fromName": "News"}]`)}),
			`senders.json: the slug "News" is not`},
		{"a slug given twice", emailFiles(fstest.MapFS{"audiences.json": file(`[{"slug": "members", "name": "Members"}, {"slug": "members", "name": "More"}]`)}),
			`audiences.json: the slug "members" is given twice`},
		{"a bad template slug", emailFiles(fstest.MapFS{"templates/Farewell.json": file(`{"name": "Farewell", "subject": "Bye"}`), "templates/Farewell.txt": file("Bye.")}),
			`templates/Farewell.json: the slug "Farewell" is not`},
		{"a bad journey slug", emailFiles(fstest.MapFS{"journeys/join_now.json": join(`{"id": "hello", "kind": "send", "template": "welcome", "sender": "news"}`)}),
			`journeys/join_now.json: the slug "join_now" is not`},
		{"a template status", emailFiles(fstest.MapFS{"templates/welcome.json": file(`{"name": "Welcome", "subject": "Welcome", "status": "published"}`)}),
			`templates/welcome.json: the status "published" is not one of draft, ready, archived`},
		{"a sender status", emailFiles(fstest.MapFS{"senders.json": file(`[{"slug": "news", "address": "news@example.test", "fromName": "News", "status": "on"}]`)}),
			`senders.json: news: the status "on" is not one of active, disabled`},
		{"an audience confirmation", emailFiles(fstest.MapFS{"audiences.json": file(`[{"slug": "members", "name": "Members", "confirmation": "yes"}]`)}),
			`audiences.json: members: the confirmation "yes" is not one of none, required`},
		{"a template purpose", emailFiles(fstest.MapFS{"templates/welcome.json": file(`{"name": "Welcome", "subject": "Welcome", "purpose": "news"}`)}),
			`templates/welcome.json: the purpose "news" is not one of marketing, transactional`},
		{"a trigger kind", emailFiles(fstest.MapFS{"journeys/join.json": file(`{"name": "Join", "trigger": {"kind": "left", "audience": "members"}, "steps": []}`)}),
			`journeys/join.json: the trigger kind "left" is not one of joined, confirmed`},
		{"a step kind", emailFiles(fstest.MapFS{"journeys/join.json": join(`{"id": "hello", "kind": "mail", "template": "welcome", "sender": "news"}`)}),
			`journeys/join.json: step hello: the kind "mail" is not one of send, confirm, wait`},
		{"a field of another kind's step", emailFiles(fstest.MapFS{"journeys/join.json": join(`{"id": "hello", "kind": "send", "template": "welcome", "sender": "news", "days": 0}`)}),
			"journeys/join.json: step hello sends an email and takes no days"},
		{"a template without its text", without("templates/welcome.txt"), "templates/welcome.json has no templates/welcome.txt"},
		{"a text without its template", emailFiles(fstest.MapFS{"templates/farewell.txt": file("Bye.")}), "templates/farewell.txt has no templates/farewell.json"},
		{"an absent template", emailFiles(fstest.MapFS{"journeys/join.json": join(`{"id": "hello", "kind": "send", "template": "farewell", "sender": "news"}`)}),
			`journeys/join.json: step hello names template "farewell", which templates/ does not hold`},
		{"an absent sender", emailFiles(fstest.MapFS{"journeys/join.json": join(`{"id": "ask", "kind": "confirm", "template": "confirm", "sender": "office"}`)}),
			`journeys/join.json: step ask names sender "office", which senders.json does not hold`},
		{"an absent audience", without("audiences.json"),
			`journeys/join.json: the trigger names audience "members", which audiences.json does not hold`},
		{"no email files", fstest.MapFS{"notes.md": file("nothing here")}, "the directory holds none of senders.json, audiences.json, templates/ or journeys/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instance := newEmailInstance(t)
			out, err := EmailApply(t.Context(), instance.call, "self", tc.files)
			if err == nil || !strings.Contains(err.Error(), tc.says) {
				t.Errorf("answered %v, %v; want an error saying %q", out, err, tc.says)
			}
			if len(instance.calls) != 0 {
				t.Errorf("the instance was asked %v", instance.calls)
			}
		})
	}
	for _, account := range []string{"", " self", "v1:accounts:account:", "a/b"} {
		instance := newEmailInstance(t)
		if out, err := EmailApply(t.Context(), instance.call, account, emailFiles(nil)); err == nil || len(instance.calls) != 0 {
			t.Errorf("the account %q: answered %v, %v, and asked %v", account, out, err, instance.calls)
		}
	}
}

// TestEmailApplyTakesAnyOfItsFilesAlone: every file and folder is optional,
// so audiences.json alone applies its audiences.
func TestEmailApplyTakesAnyOfItsFilesAlone(t *testing.T) {
	instance := newEmailInstance(t)
	files := fstest.MapFS{"audiences.json": {Data: []byte(`[{"slug": "members", "name": "Members", "confirmation": "required"}]`)}}
	if got, want := emailApplied(t, instance, files), []string{"audience members " + membersID + " created"}; !slices.Equal(got, want) {
		t.Errorf("audiences.json alone: %v, want %v", got, want)
	}
}

// TestStableIDsAreLegalAndPerAccount: an item's id is the first 32 hex
// characters of the SHA-256 of the bare account, the kind and the slug, a
// legal id for every kind, one for either spelling of an account, and another
// for another account or kind.
func TestStableIDsAreLegalAndPerAccount(t *testing.T) {
	legal, hex32 := regexp.MustCompile(`^[A-Za-z0-9_-]{1,160}$`), regexp.MustCompile(`^[0-9a-f]{32}$`)
	sum := sha256.Sum256([]byte("self\x00template\x00welcome"))
	if got, want := stableID("self", "template", "welcome"), hex.EncodeToString(sum[:])[:32]; got != want {
		t.Errorf("stableID(self, template, welcome) = %s, want %s", got, want)
	}
	seen := map[string]string{}
	for _, account := range []string{"self", "client-b"} {
		for _, kind := range []string{"sender", "audience", "template", "journey"} {
			id := stableID(account, kind, "welcome")
			if !hex32.MatchString(id) || !legal.MatchString(id) {
				t.Errorf("stableID(%s, %s, welcome) = %q, want 32 lower-case hex characters", account, kind, id)
			}
			if other, taken := seen[id]; taken {
				t.Errorf("%s %s has the id of %s", account, kind, other)
			}
			seen[id] = account + " " + kind
			if canonical := stableID("v1:accounts:account:"+account, kind, "welcome"); canonical != id {
				t.Errorf("%s %s: the canonical account gives %s, the bare one %s", account, kind, canonical, id)
			}
		}
	}
}

// TestJourneyOnRefusesShortWaits: turning a journey on reads its waits, and
// one under an hour refuses it with no builtin called, unless short waits are
// asked for; then it is turned on at its stored revision. Pausing and
// archiving never ask about waits. Every answer lists the waits in minutes,
// in order, and an empty list for a journey with none.
func TestJourneyOnRefusesShortWaits(t *testing.T) {
	instance := newEmailInstance(t)
	hourlyID, directID := stableID("self", "journey", "hourly"), stableID("self", "journey", "direct")
	emailApplied(t, instance, emailFiles(fstest.MapFS{
		"journeys/join.json": {Data: []byte(`{"name": "Join", "trigger": {"kind": "joined", "audience": "members"}, "steps": [
			{"id": "ask", "kind": "confirm", "template": "confirm", "sender": "news"},
			{"id": "rest", "kind": "wait", "days": 2},
			{"id": "soon", "kind": "wait", "minutes": 30},
			{"id": "later", "kind": "wait", "minutes": 20},
			{"id": "hello", "kind": "send", "template": "welcome", "sender": "news"}]}`)},
		"journeys/hourly.json": {Data: []byte(`{"name": "Hourly", "trigger": {"kind": "confirmed", "audience": "members"}, "steps": [
			{"id": "rest", "kind": "wait", "hours": 1},
			{"id": "hello", "kind": "send", "template": "welcome", "sender": "news"}]}`)},
		"journeys/direct.json": {Data: []byte(`{"name": "Direct", "trigger": {"kind": "confirmed", "audience": "members"}, "steps": [
			{"id": "hello", "kind": "send", "template": "welcome", "sender": "news"}]}`)},
	}))
	revision := instance.rows["journey:"+joinID]["createdAt"]
	waits := []map[string]any{{"step": "rest", "minutes": 2880}, {"step": "soon", "minutes": 30}, {"step": "later", "minutes": 20}}

	mark := len(instance.calls)
	want := "journey " + joinID + " waits 30 minutes at step soon; a wait under one hour needs --short-waits"
	if out, err := EmailJourney(t.Context(), instance.call, joinID, "on", "", false); err == nil || err.Error() != want {
		t.Errorf("on with a wait of 30 minutes: %v, %v; want %q", out, err, want)
	}
	if calls := instance.since(mark); len(calls) != 1 || calls[0].op != "query journeyById" || emailText(calls[0].args, "journeyId") != joinID {
		t.Errorf("the refused on asked %v, want journeyById alone", calls)
	}

	for _, tc := range []struct {
		state, action, status string
		shortWaits            bool
	}{
		{"on", "activate", "active", true},
		{"paused", "pause", "paused", false},
		{"on", "activate", "active", true},
		{"archived", "archive", "archived", false},
	} {
		mark := len(instance.calls)
		out, err := EmailJourney(t.Context(), instance.call, joinID, tc.state, "", tc.shortWaits)
		calls := instance.since(mark)
		if err != nil || len(calls) != 2 {
			t.Fatalf("%s: %v, %v; asked %v", tc.state, out, err, calls)
		}
		if want := (recorded{"builtin campaignSetJourneyState", map[string]any{"journeyId": joinID, "action": tc.action, "expectedRevision": revision}}); !reflect.DeepEqual(calls[1], want) {
			t.Errorf("%s: called %v, want %v", tc.state, calls[1], want)
		}
		revision = instance.rows["journey:"+joinID]["createdAt"]
		if want := map[string]any{"journeyId": joinID, "status": tc.status, "revision": revision, "waits": waits}; !reflect.DeepEqual(out, want) {
			t.Errorf("%s: answered %v, want %v", tc.state, out, want)
		}
	}

	// A newsletter that says first how many it still goes to is not on yet.
	asked := func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
		if op == "query journeyById" {
			return []map[string]any{{"id": joinID, "createdAt": "2026-01-02T03:04:05Z", "steps": []any{}}}, nil
		}
		if args["goesTo"] == "3" {
			return []map[string]any{{"status": "active", "revision": "2026-01-02T03:04:06Z"}}, nil
		}
		return []map[string]any{{"status": "paused", "revision": "2026-01-02T03:04:05Z", "goesTo": "3"}}, nil
	}
	if out, err := EmailJourney(t.Context(), asked, joinID, "on", "", false); err != nil || out["status"] != "paused" || out["goesTo"] != "3" || !strings.Contains(out["next"].(string), "--goes-to 3") {
		t.Errorf("a newsletter asks first: %v, %v", out, err)
	}
	if out, err := EmailJourney(t.Context(), asked, joinID, "on", "3", false); err != nil || out["status"] != "active" || out["next"] != nil {
		t.Errorf("a newsletter that was told: %v, %v", out, err)
	}

	for id, waits := range map[string][]map[string]any{hourlyID: {{"step": "rest", "minutes": 60}}, directID: {}} {
		out, err := EmailJourney(t.Context(), instance.call, id, "on", "", false)
		if err != nil || out["status"] != "active" || !reflect.DeepEqual(out["waits"], waits) {
			t.Errorf("on for %s: %v, %v; want it active with the waits %v", id, out, err, waits)
		}
	}

	for _, tc := range []struct{ id, state string }{{stableID("self", "journey", "nobody"), "on"}, {joinID, "live"}, {"", "paused"}} {
		mark := len(instance.calls)
		if out, err := EmailJourney(t.Context(), instance.call, tc.id, tc.state, "", true); err == nil || len(emailBuiltins(instance.since(mark))) != 0 {
			t.Errorf("%q %s: %v, %v, and called %v", tc.id, tc.state, out, err, emailBuiltins(instance.since(mark)))
		}
	}
}

// TestEmailRetryRestartsTheNamedRuns: a retry names the journey, and the run
// when one is given, and answers how many were started again and how many it
// left because their email may have gone.
func TestEmailRetryRestartsTheNamedRuns(t *testing.T) {
	instance := newEmailInstance(t)
	instance.retried, instance.unconfirmed = 2, 1
	for _, tc := range []struct {
		enrollment string
		want       map[string]any
	}{
		{"", map[string]any{"journeyId": joinID}},
		{"e1", map[string]any{"journeyId": joinID, "enrollmentIds": []any{"e1"}}},
		{"v1:campaigns:journeyEnrollment:e1", map[string]any{"journeyId": joinID, "enrollmentIds": []any{"e1"}}},
	} {
		mark := len(instance.calls)
		out, err := EmailRetry(t.Context(), instance.call, joinID, tc.enrollment)
		if err != nil || !reflect.DeepEqual(out, map[string]any{"retried": 2, "unconfirmed": 1}) {
			t.Errorf("%q: answered %v, %v", tc.enrollment, out, err)
		}
		if calls := instance.since(mark); len(calls) != 1 || !reflect.DeepEqual(calls[0], recorded{"builtin campaignRetryEnrollments", tc.want}) {
			t.Errorf("%q: called %v, want %v", tc.enrollment, calls, tc.want)
		}
	}
	for _, tc := range [][2]string{{"", ""}, {"a/b", ""}, {joinID, "a:b"}} {
		mark := len(instance.calls)
		if out, err := EmailRetry(t.Context(), instance.call, tc[0], tc[1]); err == nil || len(instance.since(mark)) != 0 {
			t.Errorf("%q %q: %v, %v", tc[0], tc[1], out, err)
		}
	}
}

// TestEmailStatusOnlyReads: the status asks readiness and reads the account's
// audiences and journeys with their counts, and calls nothing that writes.
func TestEmailStatusOnlyReads(t *testing.T) {
	instance := newEmailInstance(t)
	emailApplied(t, instance, emailFiles(nil))
	const held = "The sender news@example.test is turned off. Turn it on to send this email."
	instance.rows["journey:"+joinID]["lastError"] = held
	instance.rows["newsletter:n1"] = map[string]any{"id": "v1:campaigns:journey:n1", "accountId": "v1:accounts:account:self", "name": "December",
		"status": "paused", "activatedAt": "2026-12-15T09:00:00Z", "lastError": ""}
	instance.counts = map[string]int{
		"audienceRosterSize:" + membersID: 3, "audienceSubscriberCount:" + membersID: 1,
		"journeyEnrollmentCounts:" + joinID + ":active": 2, "journeyEnrollmentCounts:" + joinID + ":waiting": 1,
		"journeyEnrollmentCounts:" + joinID + ":completed": 5, "journeyEnrollmentCounts:" + joinID + ":failed": 1,
	}
	mark := len(instance.calls)
	out, err := EmailStatus(t.Context(), instance.call, "v1:accounts:account:self")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range instance.since(mark) {
		if !strings.HasPrefix(c.op, "query ") && c.op != "builtin campaignSendingReadiness" {
			t.Errorf("the status called %s %v", c.op, c.args)
		}
	}
	want := map[string]any{
		"accountId": "self",
		"readiness": map[string]any{"accountId": "self", "ready": false, "reason": "Connect this instance to ACS with os-deploy email-connection.",
			"senderRefusal": "", "connection": map[string]any{"connected": false, "fingerprint": ""},
			"linkKey": map[string]any{"made": true, "fingerprint": "...lnk1", "previous": "...lnk0", "readable": true},
			"links":   map[string]any{"hostname": "shop.example.test", "siteId": "s1", "serving": true}},
		"more":      map[string]any{"audiences": false, "journeys": false, "newsletters": false},
		"audiences": []any{map[string]any{"id": membersID, "name": "Members", "status": "active", "confirmation": "required", "recipients": 3, "subscribers": 1}},
		"journeys": []any{map[string]any{"id": joinID, "name": "Join", "status": "draft", "lastError": held,
			"enrollments": map[string]any{"active": 2, "waiting": 1, "completed": 5, "exited": 0, "failed": 1}}},
		"newsletters": []any{map[string]any{"id": "n1", "name": "December", "status": "stopped", "started": "2026-12-15T09:00:00Z", "lastError": ""}},
	}
	if got, wanted := string(emailMust(json.Marshal(out))), string(emailMust(json.Marshal(want))); got != wanted {
		t.Errorf("the status is\n%s\nwant\n%s", got, wanted)
	}
	if calls := instance.since(mark); len(calls) == 0 || !reflect.DeepEqual(calls[0], recorded{"builtin campaignSendingReadiness", map[string]any{"accountId": "self"}}) {
		t.Errorf("the status asked first %v, want readiness for self", calls)
	}
	for _, c := range instance.since(mark) {
		if (c.op == "query audiences" || c.op == "query journeys" || c.op == "query newsletters") && !reflect.DeepEqual(c.args, map[string]any{"accountId": "self"}) {
			t.Errorf("%s was asked %v, want self's", c.op, c.args)
		}
	}
	for _, account := range []string{"", "a/b"} {
		mark := len(instance.calls)
		if out, err := EmailStatus(t.Context(), instance.call, account); err == nil || len(instance.since(mark)) != 0 {
			t.Errorf("the account %q: %v, %v", account, out, err)
		}
	}
}

// TestEmailApplyResultIsItsOwnComparison: what became of an item is what its
// comparison with its row found, never what a receipt says: an item its file
// changes is updated even when its save answers saved: false.
func TestEmailApplyResultIsItsOwnComparison(t *testing.T) {
	instance := newEmailInstance(t)
	emailApplied(t, instance, emailFiles(nil))
	instance.unsaved = true
	changed := emailFiles(fstest.MapFS{
		"senders.json": {Data: []byte(`[{"slug": "news", "address": "news@example.test", "fromName": "The News", "replyTo": "reply@example.test"}]`)},
		"journeys/join.json": {Data: []byte(`{"name": "Join us", "trigger": {"kind": "joined", "audience": "members"}, "steps": [
			{"id": "ask", "kind": "confirm", "template": "confirm", "sender": "news"},
			{"id": "rest", "kind": "wait", "days": 3},
			{"id": "hello", "kind": "send", "template": "welcome", "sender": "news"}]}`)},
	})
	if got, want := emailApplied(t, instance, changed), emailItems("updated", "unchanged", "unchanged", "unchanged", "updated"); !slices.Equal(got, want) {
		t.Errorf("with every save answering saved: false, the run said %v, want %v", got, want)
	}
}

// TestEmailApplyUpdatesWhatAFileChanges: a file that changes one field of one
// item makes that item updated, with one call for it and none for any other
// item. A template's status is its file's: a draft is published, a ready
// template archived, and a ready or archived one saved back to a draft when
// its file says draft or says nothing. A change the item's save does away
// with (an address's case, spaces it trims, a default named) is no change,
// and calls nothing.
func TestEmailApplyUpdatesWhatAFileChanges(t *testing.T) {
	file := func(data string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(data)} }
	const (
		news    = `{"slug": "news", "address": "News@Example.test", "fromName": "Example News", "replyTo": "reply@example.test"}`
		members = `{"slug": "members", "name": "Members", "confirmation": "required"}`
		welcome = `{"name": "Welcome", "subject": "Welcome", "preheader": "Glad you are here"}`
		rest    = `{"id": "rest", "kind": "wait", "days": 3}`
		hello   = `{"id": "hello", "kind": "send", "template": "welcome", "sender": "news"}`
		join    = `{"name": "Join", "trigger": {"kind": "joined", "audience": "members"}, "steps": [
			{"id": "ask", "kind": "confirm", "template": "confirm", "sender": "news"},
			` + rest + `,
			` + hello + `]}`
	)
	sender := func(pairs ...string) fstest.MapFS {
		return fstest.MapFS{"senders.json": file(`[` + strings.NewReplacer(pairs...).Replace(news) +
			`, {"slug": "office", "address": "office@example.test", "fromName": "Example Office"}]`)}
	}
	audience := func(pairs ...string) fstest.MapFS {
		return fstest.MapFS{"audiences.json": file(`[` + strings.NewReplacer(pairs...).Replace(members) + `, {"slug": "others", "name": "Others"}]`)}
	}
	template := func(pairs ...string) fstest.MapFS {
		return fstest.MapFS{"templates/welcome.json": file(strings.NewReplacer(pairs...).Replace(welcome))}
	}
	confirm := func(status string) fstest.MapFS {
		return fstest.MapFS{"templates/confirm.json": file(`{"name": "Confirm", "subject": "Please confirm"` + status + `}`)}
	}
	journey := func(pairs ...string) fstest.MapFS {
		return fstest.MapFS{"journeys/join.json": file(strings.NewReplacer(pairs...).Replace(join))}
	}
	// base is emailFiles' files with a second sender and a second audience,
	// for the journey to name, and welcome a draft.
	base := func(more ...fstest.MapFS) fstest.MapFS {
		files := emailFiles(nil)
		for _, m := range append([]fstest.MapFS{sender(), audience(), template(), journey()}, more...) {
			maps.Copy(files, m)
		}
		return files
	}
	for _, tc := range []struct {
		name, item    string
		before, after fstest.MapFS
		calls         []string // the second run's builtin calls, a template's with its action
	}{
		{"a sender's address", "sender news", nil, sender(`News@Example.test`, `desk@example.test`), []string{"campaignSaveSender"}},
		{"a sender's name", "sender news", nil, sender(`"Example News"`, `"Example Desk"`), []string{"campaignSaveSender"}},
		{"a sender's reply-to", "sender news", nil, sender(`reply@example.test`, `desk@example.test`), []string{"campaignSaveSender"}},
		{"a sender's status", "sender news", nil, sender(`"reply@example.test"`, `"reply@example.test", "status": "disabled"`), []string{"campaignSaveSender"}},
		{"a sender's notes", "sender news", nil, sender(`"reply@example.test"`, `"reply@example.test", "notes": "For the letters"`), []string{"campaignSaveSender"}},
		{"an audience's name", "audience members", nil, audience(`"Members"`, `"Members list"`), []string{"campaignSaveAudience"}},
		{"an audience's description", "audience members", nil, audience(`"Members"`, `"Members", "description": "Who joined"`), []string{"campaignSaveAudience"}},
		{"an audience's confirmation", "audience members", nil, audience(`"required"`, `"none"`), []string{"campaignSaveAudience"}},
		{"an audience's status", "audience members", nil, audience(`"required"`, `"required", "status": "archived"`), []string{"campaignSaveAudience"}},
		{"a template's name", "template welcome", nil, template(`"name": "Welcome"`, `"name": "Welcome note"`), []string{"campaignSaveTemplate save"}},
		{"a template's subject", "template welcome", nil, template(`"subject": "Welcome"`, `"subject": "Welcome aboard"`), []string{"campaignSaveTemplate save"}},
		{"a template's preheader", "template welcome", nil, template(`"Glad you are here"`, `"Good to see you"`), []string{"campaignSaveTemplate save"}},
		{"a template's purpose", "template welcome", nil, template(`"Glad you are here"`, `"Glad you are here", "purpose": "transactional"`), []string{"campaignSaveTemplate save"}},
		{"a template's text", "template welcome", nil, fstest.MapFS{"templates/welcome.txt": file("Welcome, and thanks.\n")}, []string{"campaignSaveTemplate save"}},
		{"a template's HTML", "template welcome", nil, fstest.MapFS{"templates/welcome.html": file("<p>Welcome.</p>")}, []string{"campaignSaveTemplate save"}},
		{"a draft made ready", "template welcome", nil, template(`"Glad you are here"`, `"Glad you are here", "status": "ready"`), []string{"campaignSaveTemplate publish"}},
		{"a ready template made a draft", "template confirm", nil, confirm(`, "status": "draft"`), []string{"campaignSaveTemplate save"}},
		{"a ready template whose file says no status", "template confirm", nil, confirm(``), []string{"campaignSaveTemplate save"}},
		{"a ready template archived", "template confirm", nil, confirm(`, "status": "archived"`), []string{"campaignSaveTemplate archive"}},
		{"an archived template made a draft", "template confirm", confirm(`, "status": "archived"`), confirm(`, "status": "draft"`), []string{"campaignSaveTemplate save"}},
		{"a journey's name", "journey join", nil, journey(`"name": "Join"`, `"name": "Join us"`), []string{"campaignSaveJourney"}},
		{"a journey's description", "journey join", nil, journey(`"name": "Join"`, `"name": "Join", "description": "For new members"`), []string{"campaignSaveJourney"}},
		{"a trigger's kind", "journey join", nil, journey(`"joined"`, `"confirmed"`), []string{"campaignSaveJourney"}},
		{"a trigger's audience", "journey join", nil, journey(`"audience": "members"`, `"audience": "others"`), []string{"campaignSaveJourney"}},
		{"a step's template", "journey join", nil, journey(`"template": "welcome"`, `"template": "confirm"`), []string{"campaignSaveJourney"}},
		{"a step's sender", "journey join", nil, journey(hello, strings.Replace(hello, `"news"`, `"office"`, 1)), []string{"campaignSaveJourney"}},
		{"a wait's days", "journey join", nil, journey(`"days": 3`, `"days": 4`), []string{"campaignSaveJourney"}},
		{"a wait's hours", "journey join", nil, journey(`"days": 3`, `"days": 3, "hours": 2`), []string{"campaignSaveJourney"}},
		{"a wait's minutes", "journey join", nil, journey(`"days": 3`, `"days": 3, "minutes": 15`), []string{"campaignSaveJourney"}},
		{"a confirmation's wait", "journey join", nil, journey(`"sender": "news"},`, `"sender": "news", "timeoutDays": 14},`), []string{"campaignSaveJourney"}},
		{"two steps swapped", "journey join", nil, journey(rest, hello, hello, rest), []string{"campaignSaveJourney"}},

		{"an address in another case", "", nil, sender(`News@Example.test`, `NEWS@example.TEST`), nil},
		{"spaces around a sender's fields", "", nil, sender(`"Example News"`, `"  Example News  "`, `"reply@example.test"`, `" reply@example.test ", "notes": "  "`), nil},
		{"spaces around an audience's name and description", "", nil, audience(`"Members"`, `"  Members ", "description": "  "`), nil},
		{"spaces around a template's name", "", nil, template(`"name": "Welcome"`, `"name": " Welcome "`), nil},
		{"spaces around a journey's name and description", "", nil, journey(`"name": "Join"`, `"name": " Join ", "description": "   "`), nil},
		{"a wait's zeros named", "", nil, journey(`"days": 3`, `"days": 3, "hours": 0, "minutes": 0`), nil},
		{"a confirmation's default named", "", nil, journey(`"sender": "news"},`, `"sender": "news", "timeoutDays": 7},`), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instance := newEmailInstance(t)
			created := emailApplied(t, instance, base(tc.before))
			mark := len(instance.calls)
			got := emailApplied(t, instance, base(tc.before, tc.after))
			want, id := make([]string, len(created)), ""
			for i, line := range created {
				result := "unchanged"
				if tc.item != "" && strings.HasPrefix(line, tc.item+" ") {
					result, id = "updated", strings.Fields(line)[2]
				}
				want[i] = strings.TrimSuffix(line, "created") + result
			}
			if !slices.Equal(got, want) {
				t.Errorf("the run said %v, want %v", got, want)
			}
			calls := []string{}
			for _, c := range emailBuiltins(instance.since(mark)) {
				call := strings.TrimPrefix(c.op, "builtin ")
				if action, ok := c.args["action"].(string); ok {
					call += " " + action
				}
				calls = append(calls, call)
				if !slices.Contains(slices.Collect(maps.Values(c.args)), any(id)) {
					t.Errorf("%s was called for %v, want %s", call, c.args, tc.item)
				}
			}
			if !slices.Equal(calls, append([]string{}, tc.calls...)) {
				t.Errorf("the run called %v, want %v", calls, tc.calls)
			}
		})
	}
}

// TestEmailApplyRefusesAStoredJourneyItCannotRead: a journey whose stored
// trigger or steps do not read is an error naming its file and id, before
// anything is written: not a change, and so, for a journey that is on, not a
// file that changes it.
func TestEmailApplyRefusesAStoredJourneyItCannotRead(t *testing.T) {
	for field, value := range map[string]any{"steps": "three steps", "trigger": []any{"joined", "members"}} {
		instance := newEmailInstance(t)
		emailApplied(t, instance, emailFiles(nil))
		journey := instance.rows["journey:"+joinID]
		journey["status"], journey[field] = "active", value
		mark := len(instance.calls)
		want := "journeys/join.json: the stored journey " + joinID + " does not read: "
		if out, err := EmailApply(t.Context(), instance.call, "self", emailFiles(nil)); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("stored %s %v: answered %v, %v; want an error starting %q", field, value, out, err, want)
		}
		if calls := emailBuiltins(instance.since(mark)); len(calls) != 0 {
			t.Errorf("stored %s %v: the run called %v", field, value, calls)
		}
	}
}

// TestEmailStatusSaysWhenAListMayBeCutShort: a list that fills its page of 50
// may have more after it, and a count past the engine's window is a lower
// bound. The status says so where it is so, and only there.
func TestEmailStatusSaysWhenAListMayBeCutShort(t *testing.T) {
	instance := newEmailInstance(t)
	emailApplied(t, instance, emailFiles(nil))
	status := func() map[string]any {
		t.Helper()
		out, err := EmailStatus(t.Context(), instance.call, "self")
		if err != nil {
			t.Fatal(err)
		}
		return emailJSON(out).(map[string]any)
	}
	// atLeast is, for each audience and each journey's runs, whether the
	// status says their counts are lower bounds; the key is there only then.
	atLeast := func(out map[string]any) map[string]any {
		said := map[string]any{}
		for _, entry := range out["audiences"].([]any) {
			fields := entry.(map[string]any)
			if value, ok := fields["atLeast"]; ok {
				said[fmt.Sprint(fields["id"])] = value
			}
		}
		for _, entry := range out["journeys"].([]any) {
			fields := entry.(map[string]any)
			if value, ok := fields["enrollments"].(map[string]any)["atLeast"]; ok {
				said[fmt.Sprint(fields["id"])] = value
			}
		}
		return said
	}
	out := status()
	if fmt.Sprint(out["more"]) != "map[audiences:false journeys:false newsletters:false]" || len(atLeast(out)) != 0 {
		t.Errorf("one audience and one journey, no count past the window: more %v, lower bounds %v", out["more"], atLeast(out))
	}

	for i := range 49 {
		id := fmt.Sprintf("more-%02d", i)
		instance.rows["audience:"+id] = map[string]any{"id": "v1:campaigns:audience:" + id, "accountId": "v1:accounts:account:self",
			"name": "More", "status": "active", "confirmation": "none", "createdAt": instance.next()}
	}
	instance.atLeast["audienceRosterSize:"+membersID] = true
	instance.atLeast["audienceSubscriberCount:more-07"] = true
	instance.atLeast["journeyEnrollmentCounts:"+joinID+":completed"] = true
	out = status()
	if audiences := out["audiences"].([]any); len(audiences) != 50 || fmt.Sprint(out["more"]) != "map[audiences:true journeys:false newsletters:false]" {
		t.Errorf("a full page of audiences: %d of them, more %v", len(audiences), out["more"])
	}
	if got, want := atLeast(out), map[string]any{membersID: true, "more-07": true, joinID: true}; !reflect.DeepEqual(got, want) {
		t.Errorf("the lower bounds are %v, want %v", got, want)
	}
}

// TestEmailStatusNeedsTheConnectionInItsReadiness: a readiness answer without
// its connection, or whose connection does not say whether it is connected,
// is an error, not a connection that is off.
func TestEmailStatusNeedsTheConnectionInItsReadiness(t *testing.T) {
	for name, connection := range map[string]any{
		"no connection":                        nil,
		"a connection that is not an object":   "connected",
		"a connection that says nothing":       map[string]any{"fingerprint": ""},
		"a connection that is not a yes or no": map[string]any{"connected": "no", "fingerprint": ""},
	} {
		instance := newEmailInstance(t)
		instance.readiness = map[string]any{"accountId": "self", "ready": false, "reason": "", "senderRefusal": ""}
		if connection != nil {
			instance.readiness["connection"] = connection
		}
		if out, err := EmailStatus(t.Context(), instance.call, "self"); err == nil {
			t.Errorf("%s: answered %v", name, out)
		}
	}
}

// TestEmailStatusNeedsTheLinkKeyInItsReadiness: a readiness answer without its
// link key, or whose link key does not say whether it is made and whether the
// node reads it, is an error, not a key that is not made.
func TestEmailStatusNeedsTheLinkKeyInItsReadiness(t *testing.T) {
	for name, linkKey := range map[string]any{
		"no link key":                      nil,
		"a link key that is not an object": "made",
		"a link key that says nothing":     map[string]any{"fingerprint": "...lnk1", "previous": ""},
		"a link key not made or not":       map[string]any{"made": "yes", "fingerprint": "...lnk1", "previous": "", "readable": true},
		"a link key not read or not":       map[string]any{"made": true, "fingerprint": "...lnk1", "previous": "", "readable": "yes"},
	} {
		instance := newEmailInstance(t)
		delete(instance.readiness, "linkKey")
		if linkKey != nil {
			instance.readiness["linkKey"] = linkKey
		}
		if out, err := EmailStatus(t.Context(), instance.call, "self"); err == nil {
			t.Errorf("%s: answered %v", name, out)
		}
	}
}

// TestEmailLinkKeyNeverCarriesAKey: email-link-key sends the instance its one
// switch and nothing else: no key goes in, and none comes out. A key made or
// rotated prints the status and the fingerprints the instance answered,
// leaving out the empty ones; a refusal is its own sentence, and a reason
// with no sentence names the reason.
func TestEmailLinkKeyNeverCarriesAKey(t *testing.T) {
	const key = "a-key-the-instance-should-never-answer-1234"
	var calls []recorded
	answering := func(row map[string]any) Call {
		return func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			calls = append(calls, recorded{op, maps.Clone(args)})
			answer := map[string]any{"id": "campaignLinkKey", "concept": "integration:campaigns:campaignLinkKey", "createdAt": "2026-12-15T09:00:00Z", "private": key}
			maps.Copy(answer, row)
			return []map[string]any{emailJSON(answer).(map[string]any)}, nil
		}
	}
	for _, tc := range []struct {
		rotate    bool
		row, want map[string]any
	}{
		{false, map[string]any{"reason": "ok", "status": "made", "fingerprint": "...lnk1", "previous": "", "dropped": ""},
			map[string]any{"status": "made", "fingerprint": "...lnk1"}},
		{true, map[string]any{"reason": "ok", "status": "rotated", "fingerprint": "...lnk2", "previous": "...lnk1", "dropped": ""},
			map[string]any{"status": "rotated", "fingerprint": "...lnk2", "previous": "...lnk1"}},
		{true, map[string]any{"reason": "ok", "status": "rotated", "fingerprint": "...lnk3", "previous": "...lnk2", "dropped": "...lnk1"},
			map[string]any{"status": "rotated", "fingerprint": "...lnk3", "previous": "...lnk2", "dropped": "...lnk1"}},
	} {
		out, err := EmailLinkKey(t.Context(), answering(tc.row), tc.rotate)
		if err != nil || !maps.Equal(out, tc.want) {
			t.Errorf("rotate %v printed %v (%v), want %v", tc.rotate, out, err, tc.want)
		}
		if printed, _ := json.Marshal(out); strings.Contains(string(printed), key) {
			t.Error("the command printed what the instance answered beside the fingerprints")
		}
	}
	want := []recorded{
		{"builtin campaignLinkKey", map[string]any{"rotate": false}},
		{"builtin campaignLinkKey", map[string]any{"rotate": true}},
		{"builtin campaignLinkKey", map[string]any{"rotate": true}},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("the command made the calls %v, want %v", calls, want)
	}

	const exists = "This instance already has a link key (...lnk1). Use --rotate to replace it; the current key is kept as the previous one."
	for _, tc := range []struct {
		row  map[string]any
		want string
	}{
		{map[string]any{"reason": "link_key_exists", "message": exists}, exists},
		{map[string]any{"reason": "a_reason_it_does_not_know"}, "the instance refused the link key: a_reason_it_does_not_know"},
	} {
		out, err := EmailLinkKey(t.Context(), answering(tc.row), false)
		if err == nil || err.Error() != tc.want || out != nil {
			t.Errorf("the reason %v printed %v (%v), want the error %q", tc.row["reason"], out, err, tc.want)
		}
	}
	refused := func(context.Context, string, map[string]any) ([]map[string]any, error) { return nil, emailRefused }
	if out, err := EmailLinkKey(t.Context(), refused, false); !errors.Is(err, emailRefused) || out != nil {
		t.Errorf("a call the instance refused printed %v (%v), want its error", out, err)
	}
}

// TestEmailStatusNeedsTheLinkHostInItsReadiness: a readiness answer without
// its link host, or whose link host does not say whether it serves, is an
// error, not a host that does not serve.
func TestEmailStatusNeedsTheLinkHostInItsReadiness(t *testing.T) {
	for name, links := range map[string]any{
		"no link host":                      nil,
		"a link host that is not an object": "shop.example.test",
		"a link host that says nothing":     map[string]any{"hostname": "shop.example.test", "siteId": "s1"},
		"a link host serving or not":        map[string]any{"hostname": "shop.example.test", "siteId": "s1", "serving": "yes"},
	} {
		instance := newEmailInstance(t)
		delete(instance.readiness, "links")
		if links != nil {
			instance.readiness["links"] = links
		}
		if out, err := EmailStatus(t.Context(), instance.call, "self"); err == nil {
			t.Errorf("%s: answered %v", name, out)
		}
	}
}

// TestEmailLinksSaysWhyAHostIsRefused: email-links sends the instance the
// account, the site and the host as they were typed, in one call, and prints
// the account, the site and the host the instance stored, and whether it
// saved anything. A refusal is the instance's sentence, and a reason with no
// sentence names the reason.
func TestEmailLinksSaysWhyAHostIsRefused(t *testing.T) {
	var calls []recorded
	answering := func(row map[string]any) Call {
		return func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			calls = append(calls, recorded{op, maps.Clone(args)})
			answer := map[string]any{"id": "campaignLinkHostSet", "concept": "integration:campaigns:campaignLinkHostSet", "createdAt": "2026-12-15T09:00:00Z"}
			maps.Copy(answer, row)
			return []map[string]any{emailJSON(answer).(map[string]any)}, nil
		}
	}
	for _, tc := range []struct {
		account, site, hostname string
		row, want               map[string]any
	}{
		{"v1:accounts:account:self", "s1", "WWW.Shop.Example.",
			map[string]any{"reason": "ok", "accountId": "self", "siteId": "s1", "hostname": "www.shop.example", "saved": true},
			map[string]any{"accountId": "self", "siteId": "s1", "hostname": "www.shop.example", "saved": true}},
		{"self", "v1:deployables:site:s1", "shop.example.test",
			map[string]any{"reason": "ok", "accountId": "self", "siteId": "s1", "hostname": "shop.example.test", "saved": false},
			map[string]any{"accountId": "self", "siteId": "s1", "hostname": "shop.example.test", "saved": false}},
	} {
		calls = nil
		out, err := EmailLinks(t.Context(), answering(tc.row), tc.account, tc.site, tc.hostname)
		if err != nil || !maps.Equal(out, tc.want) {
			t.Errorf("%s on %s printed %v (%v), want %v", tc.hostname, tc.site, out, err, tc.want)
		}
		want := []recorded{{"builtin campaignSetLinkHost", map[string]any{"accountId": tc.account, "siteId": tc.site, "hostname": tc.hostname}}}
		if !reflect.DeepEqual(calls, want) {
			t.Errorf("%s on %s made the calls %v, want %v", tc.hostname, tc.site, calls, want)
		}
	}

	const sandbox = "test--shop.example.test is a site's private sandbox. Email links open on the site's production hostname or one of its live custom domains."
	for _, tc := range []struct {
		row  map[string]any
		want string
	}{
		{map[string]any{"reason": "sandbox_host", "message": sandbox}, sandbox},
		{map[string]any{"reason": "a_reason_it_does_not_know"}, "the instance refused the link host: a_reason_it_does_not_know"},
	} {
		out, err := EmailLinks(t.Context(), answering(tc.row), "self", "s1", "test--shop.example.test")
		if err == nil || err.Error() != tc.want || out != nil {
			t.Errorf("the reason %v printed %v (%v), want the error %q", tc.row["reason"], out, err, tc.want)
		}
	}
	refused := func(context.Context, string, map[string]any) ([]map[string]any, error) { return nil, emailRefused }
	if out, err := EmailLinks(t.Context(), refused, "self", "s1", "shop.example.test"); !errors.Is(err, emailRefused) || out != nil {
		t.Errorf("a call the instance refused printed %v (%v), want its error", out, err)
	}
}

// newsletterCalls answers the newsletter command as an instance would: the
// site's stored binding when there is one, and the builtin's receipt, enabled
// as asked, with the testing list asked for, bare, or none. It records each
// call.
func newsletterCalls(stored map[string]any, seen *[]recorded) Call {
	return func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
		*seen = append(*seen, recorded{op, maps.Clone(args)})
		switch op {
		case "query newsletterForSite":
			if stored == nil {
				return nil, nil
			}
			return []map[string]any{stored}, nil
		case "builtin campaignConfigureNewsletter":
			testing, _ := args["testingAudienceId"].(string)
			return []map[string]any{{"saved": true, "newsletterId": "n-1", "revision": "2026-12-15T09:30:00.000002Z", "enabled": args["enabled"],
				"testingAudienceId": strings.TrimPrefix(testing, "v1:campaigns:audience:")}}, nil
		}
		return nil, errors.New("unexpected " + op)
	}
}

// TestNewsletterSendsTheBindingAndPrintsItsRevision: newsletter reads the
// site's binding, then saves it at the revision it read, with the sentence as
// it was given; it prints the site, the binding, the revision and whether it
// takes sign-ups. An id that is not one is refused before any call.
func TestNewsletterSendsTheBindingAndPrintsItsRevision(t *testing.T) {
	const sentence = "Yes, email me news and offers. I can unsubscribe anytime."
	var seen []recorded
	out, err := Newsletter(t.Context(), newsletterCalls(nil, &seen), "s1", "aud-1", "", sentence, true)
	if err != nil {
		t.Fatal(err)
	}
	want := []recorded{
		{"query newsletterForSite", map[string]any{"siteId": "v1:deployables:site:s1"}},
		{"builtin campaignConfigureNewsletter", map[string]any{
			"siteId": "v1:deployables:site:s1", "audienceId": "v1:campaigns:audience:aud-1", "consentText": sentence, "enabled": true,
		}},
	}
	if !reflect.DeepEqual(seen, want) {
		t.Errorf("calls %v, want %v", seen, want)
	}
	if want := map[string]any{"siteId": "s1", "newsletterId": "n-1", "revision": "2026-12-15T09:30:00.000002Z", "enabled": true, "testingAudienceId": ""}; !reflect.DeepEqual(out, want) {
		t.Errorf("printed %v, want %v", out, want)
	}

	// A stored binding: its createdAt is the revision the save is made at.
	seen = nil
	stored := map[string]any{"id": "v1:campaigns:newsletterBinding:n-1", "siteId": "v1:deployables:site:s1", "createdAt": "2026-12-15T09:00:00.000001Z"}
	out, err = Newsletter(t.Context(), newsletterCalls(stored, &seen), "v1:deployables:site:s1", "v1:campaigns:audience:aud-1", "", "  "+sentence+"\n", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || !reflect.DeepEqual(seen[1].args, map[string]any{
		"siteId": "v1:deployables:site:s1", "audienceId": "v1:campaigns:audience:aud-1", "consentText": "  " + sentence + "\n",
		"enabled": false, "expectedRevision": "2026-12-15T09:00:00.000001Z",
	}) {
		t.Errorf("calls %v, want the save at the stored revision", seen)
	}
	if out["enabled"] != false || out["siteId"] != "s1" {
		t.Errorf("printed %v", out)
	}

	for _, tc := range []struct{ site, audience, refusal string }{
		{"a/b", "aud-1", "expected a site ID"},
		{"s1", "x:y", "expected an audience ID"},
	} {
		seen = nil
		if _, err := Newsletter(t.Context(), newsletterCalls(nil, &seen), tc.site, tc.audience, "", sentence, true); err == nil || err.Error() != tc.refusal || len(seen) != 0 {
			t.Errorf("--site %s --audience %s: %v after %d calls, want %q before any", tc.site, tc.audience, err, len(seen), tc.refusal)
		}
	}
}

// TestNewsletterSendsATestingListOnlyWhenGiven: --testing-audience names the
// list sign-ups on the site's testing address join. It is normalized as
// --audience is and sent as testingAudienceId; left out, none is sent, and the
// instance clears the one it holds. An id that is not one is refused before
// any call.
func TestNewsletterSendsATestingListOnlyWhenGiven(t *testing.T) {
	const sentence = "Yes, email me news and offers. I can unsubscribe anytime."
	for _, list := range []string{"aud-t", "v1:campaigns:audience:aud-t"} {
		var seen []recorded
		out, err := Newsletter(t.Context(), newsletterCalls(nil, &seen), "s1", "aud-1", list, sentence, true)
		if err != nil {
			t.Fatalf("--testing-audience %s: %v", list, err)
		}
		if len(seen) != 2 || !reflect.DeepEqual(seen[1].args, map[string]any{
			"siteId": "v1:deployables:site:s1", "audienceId": "v1:campaigns:audience:aud-1", "testingAudienceId": "v1:campaigns:audience:aud-t",
			"consentText": sentence, "enabled": true,
		}) {
			t.Errorf("--testing-audience %s: calls %v, want the testing list sent", list, seen)
		}
		want := map[string]any{"siteId": "s1", "newsletterId": "n-1", "revision": "2026-12-15T09:30:00.000002Z", "enabled": true, "testingAudienceId": "aud-t"}
		if !reflect.DeepEqual(out, want) {
			t.Errorf("--testing-audience %s: printed %v, want %v", list, out, want)
		}
	}

	var seen []recorded
	if _, err := Newsletter(t.Context(), newsletterCalls(nil, &seen), "s1", "aud-1", "", sentence, true); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("calls %v, want the read and the save", seen)
	}
	if _, sent := seen[1].args["testingAudienceId"]; sent {
		t.Errorf("no --testing-audience sent %v", seen[1].args)
	}

	for _, list := range []string{"x:y", "a/b", " aud-t", "v1:campaigns:audience:"} {
		seen = nil
		if _, err := Newsletter(t.Context(), newsletterCalls(nil, &seen), "s1", "aud-1", list, sentence, true); err == nil || err.Error() != "expected an audience ID" || len(seen) != 0 {
			t.Errorf("--testing-audience %q: %v after %d calls, want %q before any", list, err, len(seen), "expected an audience ID")
		}
	}
}

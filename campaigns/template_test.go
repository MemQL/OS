package campaigns

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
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
	"github.com/MemQL/OS/discovery/discoverytest"
)

// template_test.go -- campaignSaveTemplate: an organization's email templates,
// saved, published, archived and restored, and their purpose changed.
//
// What a fake engine can prove is the handler's own rules: what a save writes
// and with which permit, which lock it holds, what it reads fresh, which
// sentences a person gets and in which order. What it cannot is the part that
// needs the instance: the exact revision across two nodes, the guard on a real
// write. Those are steps of TestCampaignsLive.
//
// The engine here keeps what the handler writes (savingEngine), so a flow that
// saves, publishes, archives and restores reads back what it wrote, with the
// revision it was given. It applies a write the way the concept's mutations
// do: a field the call names replaces the stored one and the rest stay as
// stored.

const (
	// The sentences a person reads, spelled out here and not taken from the
	// handler so that a change of wording is a change of a test.
	chooseTemplate   = "choose an organization and a template name (up to 200 characters)"
	unknownAction    = "unknown template action"
	templateChanged  = "this template changed; compare the latest revision before saving or publishing"
	unsavedTemplate  = "save and review this revision before publishing"
	templateMissing  = "template not found; create and save it before publishing"
	templateMoved    = "a template cannot move between organizations; create a copy instead"
	templateNeeds    = "template write permission is required in this organization"
	templateLocked   = "Someone else is saving this template. Try again in a moment."
	notAccessible    = "organization is not active or accessible"
	tooLargeToSend   = "This email is larger than 2 MiB once its pictures are embedded. Use fewer or smaller pictures."
	unsendable       = "A picture in this email cannot be sent: email contains an unresolved image asset"
	noUnsubscribe    = "A message about one person's own request carries no unsubscribe link. Remove it."
	noWebCopy        = "A message about one person's own request has no web copy. Remove the view-in-browser link."
	nothingToConfirm = "A message about one person's own request has nothing to confirm. Remove the confirmation link."
)

var (
	// templateNow is the worker's clock, and templateStored the createdAt of a
	// row already saved: a revision, as templateById hands it to a caller.
	templateNow    = time.Date(2029, 1, 1, 0, 0, 0, 0, time.UTC)
	templateStored = time.Date(2028, 6, 1, 12, 0, 0, 123456000, time.UTC)
)

// savingEngine stands in for the engine behind the Store of an owner's save.
// It knows two active organizations, self and client-b, and keeps the
// templates, senders, audiences, journeys and journey runs written to it,
// answering a read of one by its id (byID) and the scan of a journey's failed
// runs (failedEnrollments). A write is checked as the engine checks it before
// anything is kept: its arguments against the mutation's in mutations.memql,
// then the app's guard over the row as it will be stored, with the stored one
// as its prior, reading the rows it names by their ids and asking holds for the
// parts a person holds. Every statement is recorded with the context it ran on,
// and must parse.
type savingEngine struct {
	mu       sync.Mutex
	calls    []engineCall
	accounts map[string]map[string]any // by bare id, as clientAccountById answers
	rows     map[string]map[string]any // by canonical id
	declared map[string]map[string]bool
	// refuse answers a mutation, by name, with an error, and keeps nothing.
	refuse map[string]error
	// unread answers a query, by name, with an error.
	unread map[string]error
	// unreadAsInstance is unread for the instance alone.
	unreadAsInstance map[string]error
	// hidden are the rows, by canonical id, that no person is shown. The instance
	// is shown every row.
	hidden map[string]bool
	// holds answers the guard whether a person holds a part in an account; nil
	// holds every part. The instance holds every part, as holdsFor answers.
	holds func(account, part string) bool
}

func newSavingEngine(t *testing.T) *savingEngine {
	t.Helper()
	return &savingEngine{
		accounts: map[string]map[string]any{
			"self":     {"id": "v1:accounts:account:self", "name": "Self", "status": "active"},
			"client-b": {"id": "v1:accounts:account:client-b", "name": "Client B", "status": "active"},
		},
		rows:     map[string]map[string]any{},
		declared: declaredMutationArgs(t),
	}
}

// declaredMutationArgs reads, for every mutation of mutations.memql, the
// arguments it declares and whether each is required.
func declaredMutationArgs(t *testing.T) map[string]map[string]bool {
	t.Helper()
	data, err := tree.ReadFile("mutations.memql")
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]map[string]bool{}
	var current map[string]bool
	inArgs := false
	for line := range strings.SplitSeq(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "mutation "):
			fields := strings.Fields(trimmed)
			current, inArgs = map[string]bool{}, false
			declared[fields[2]] = current
		case current == nil:
		case trimmed == "args {":
			inArgs = true
		case inArgs && trimmed == "}":
			current, inArgs = nil, false
		case inArgs && trimmed != "":
			code, _, _ := strings.Cut(trimmed, "@")
			fields := strings.Fields(code)
			current[fields[0]] = strings.HasSuffix(fields[len(fields)-1], "!")
		}
	}
	if len(declared["createTemplate"]) == 0 {
		t.Fatal("mutations.memql: no arguments read for createTemplate")
	}
	return declared
}

// savedWrites are the writes of an owner's save: for each, the concept of the
// row it writes, the argument naming the row, whether it creates the row, and
// what it stamps.
var savedWrites = map[string]struct {
	concept, id string
	creates     bool
	stamp       map[string]any
}{
	"createTemplate":          {"template", "templateId", true, map[string]any{"status": "draft"}},
	"updateTemplate":          {"template", "templateId", false, nil},
	"createSenderIdentity":    {"senderIdentity", "senderIdentityId", true, map[string]any{"status": "active"}},
	"updateSenderIdentity":    {"senderIdentity", "senderIdentityId", false, nil},
	"setSenderIdentityStatus": {"senderIdentity", "senderIdentityId", false, nil},
	"createAudience":          {"audience", "audienceId", true, map[string]any{"status": "active", "confirmation": "none"}},
	"updateAudience":          {"audience", "audienceId", false, nil},
	"setAudienceConfirmation": {"audience", "audienceId", false, nil},
	"archiveAudience":         {"audience", "audienceId", false, map[string]any{"status": "archived"}},
	"restoreAudience":         {"audience", "audienceId", false, map[string]any{"status": "active"}},

	// A journey's save and change of state, and the retry's writes.
	"createJourney":            {"journey", "journeyId", true, map[string]any{"status": "draft"}},
	"updateJourney":            {"journey", "journeyId", false, nil},
	"setJourneyStatus":         {"journey", "journeyId", false, nil},
	"recordJourneyDrain":       {"journey", "journeyId", false, nil},
	"advanceJourneyEnrollment": {"journeyEnrollment", "enrollmentId", false, nil},
}

func (e *savingEngine) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, engineCall{ctx: ctx, statement: statement})
	if _, err := parser.ParseExpression(statement); err != nil {
		return nil, fmt.Errorf("the statement does not parse: %w", err)
	}
	kind, name, args := parseRenderedCall(statement)
	if kind == "mutation" {
		return memql.NewResultWithOutput(nil), e.keep(ctx, name, args)
	}
	if err := e.unread[name]; err != nil {
		return nil, err
	}
	if err := e.unreadAsInstance[name]; err != nil && runsAsInstance(ctx) {
		return nil, err
	}
	var rows []any
	switch name {
	case "activeJourneys":
		for id, row := range e.rows {
			if strings.HasPrefix(id, "v1:campaigns:journey:") && row["status"] == "active" {
				rows = append(rows, maps.Clone(row))
			}
		}
	case "clientAccountById":
		if row, ok := e.accounts[bare(str(args, "accountId"))]; ok {
			rows = append(rows, maps.Clone(row))
		}
	case "templateById", "senderIdentityById", "audienceById", "journeyById", "recipientById", "journeyEnrollmentById":
		for _, row := range e.byID(name, args) {
			if !e.hidden[str(row, "id")] || runsAsInstance(ctx) {
				rows = append(rows, row)
			}
		}
	case "failedEnrollmentsForJourney":
		rows = e.failedEnrollments(args)
	}
	return memql.NewResultWithOutput(rows), nil
}

// keep checks one write and keeps it, as the engine would.
func (e *savingEngine) keep(ctx context.Context, mutation string, args map[string]any) error {
	if err := e.refuse[mutation]; err != nil {
		return err
	}
	write, known := savedWrites[mutation]
	if !known {
		return fmt.Errorf("the fake engine keeps no %s", mutation)
	}
	declared := e.declared[mutation]
	for name := range args {
		if _, ok := declared[name]; !ok {
			return fmt.Errorf("%w: %s takes no argument %s", memql.ErrInvalidArgument, mutation, name)
		}
	}
	for name, required := range declared {
		if _, given := args[name]; required && !given {
			return fmt.Errorf("%w: %s needs its argument %s", memql.ErrInvalidArgument, mutation, name)
		}
	}
	id := "v1:campaigns:" + write.concept + ":" + str(args, write.id)
	prior := e.rows[id]
	// The app's own insert onto a stored row writes over it, as in the engine.
	if !write.creates && prior == nil {
		return fmt.Errorf("%s: no %s to update", mutation, id)
	}
	row := maps.Clone(prior)
	if row == nil {
		row = map[string]any{"id": id, "ownerUserId": "v1:identity:user:" + callerUserID(ctx)}
	}
	maps.Copy(row, write.stamp)
	for name, value := range args {
		switch name {
		case write.id:
		case "versionTime":
			row["createdAt"] = value
		default:
			row[name] = value
		}
	}
	p, permitted := ctx.Value(permitKey{}).(permit)
	ac, _ := auth.AccessFromContext(ctx)
	if err := checkWrite(ctx, guarded{
		Concept: "v1:campaigns:" + write.concept, Mutation: mutation, ID: id, Prior: prior, Row: row,
		Permit: p, Permitted: permitted, Internal: auth.OriginFromContext(ctx).IsInternal(), Instance: ac != nil && ac.Synthetic,
		Holds: func(account, part string) bool {
			return (ac != nil && ac.Synthetic) || e.holds == nil || e.holds(account, part)
		},
		Read: func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			return e.byID(op, args), nil
		},
	}); err != nil {
		return err
	}
	e.rows[id] = row
	return nil
}

// statements are the statements e was given that start with prefix, in order.
func (e *savingEngine) statements(prefix string) []engineCall {
	e.mu.Lock()
	defer e.mu.Unlock()
	var found []engineCall
	for _, c := range e.calls {
		if strings.HasPrefix(c.statement, prefix) {
			found = append(found, c)
		}
	}
	return found
}

// writes are every mutation e was given, in order, refused or kept.
func (e *savingEngine) writes() []engineCall { return e.statements("mutation ") }

// row is the stored row of one concept by its bare id, nil when there is none.
func (e *savingEngine) row(concept, id string) map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.rows["v1:campaigns:"+concept+":"+id]
}

// setRow stores a row as it is, as a save of some earlier day left it.
func (e *savingEngine) setRow(row map[string]any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rows[str(row, "id")] = row
}

// setAccountStatus changes an organization's status, or forgets the
// organization when status is "".
func (e *savingEngine) setAccountStatus(account, status string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if status == "" {
		delete(e.accounts, account)
		return
	}
	e.accounts[account]["status"] = status
}

// parseRenderedCall reads a statement parser.RenderCall wrote back into its
// kind, name and arguments. Every value of such a call is JSON.
func parseRenderedCall(statement string) (kind, name string, args map[string]any) {
	open := strings.IndexByte(statement, '(')
	kind, name, _ = strings.Cut(statement[:open], " ")
	rest := statement[open+1:]
	args = map[string]any{}
	for {
		rest = strings.TrimLeft(rest, " ")
		if rest == "" || strings.HasPrefix(rest, ")") {
			return kind, name, args
		}
		colon := strings.Index(rest, ": ")
		key := rest[:colon]
		decoder := json.NewDecoder(strings.NewReader(rest[colon+2:]))
		var value any
		if err := decoder.Decode(&value); err != nil {
			panic(fmt.Sprintf("the argument %q of %s does not read as JSON: %v", key, name, err))
		}
		args[key] = value
		rest = strings.TrimPrefix(rest[colon+2+int(decoder.InputOffset()):], ",")
	}
}

// holdLog stands in for the gate pool: it records each key taken, and holds it
// until its hold is given back. A test can make every take fail (err), a hold
// say its locks are gone (lost), or something happen just as a lock is taken
// (taking): the moment after which the save decides. verifying, when set, is
// told the context and the keys of every check of a hold (Verify).
type holdLog struct {
	mu        sync.Mutex
	taken     []string
	held      map[string]int
	err       error
	lost      bool
	taking    func()
	verifying func(ctx context.Context, keys []string)
}

func (g *holdLog) hold(_ context.Context, keys ...string) (gateHold, error) {
	g.mu.Lock()
	if g.err != nil {
		defer g.mu.Unlock()
		return nil, g.err
	}
	if g.held == nil {
		g.held = map[string]int{}
	}
	for _, key := range keys {
		g.taken = append(g.taken, key)
		g.held[key]++
	}
	taking := g.taking
	g.mu.Unlock()
	if taking != nil {
		taking()
	}
	return &loggedHold{log: g, keys: keys}, nil
}

// snapshot answers every key ever taken, in order, and how many are held now.
func (g *holdLog) snapshot() ([]string, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	held := 0
	for _, n := range g.held {
		held += n
	}
	return slices.Clone(g.taken), held
}

// loggedHold is one hold of a holdLog.
type loggedHold struct {
	log  *holdLog
	keys []string
	once sync.Once
}

func (h *loggedHold) Release() {
	h.once.Do(func() {
		h.log.mu.Lock()
		defer h.log.mu.Unlock()
		for _, key := range h.keys {
			if h.log.held[key]--; h.log.held[key] == 0 {
				delete(h.log.held, key)
			}
		}
	})
}

func (h *loggedHold) Verify(ctx context.Context) error {
	h.log.mu.Lock()
	defer h.log.mu.Unlock()
	if h.log.verifying != nil {
		h.log.verifying(ctx, h.keys)
	}
	if h.log.lost {
		return memql.ErrWriteGateLost
	}
	return nil
}

// lockingGates is the gate pool as the instance makes it, for one key a call:
// a key is held by one caller at a time, and another waits for it until its own
// context ends, which it answers as memql.AcquireGateHold does.
type lockingGates struct {
	mu   sync.Mutex
	held map[string]chan struct{}
}

func (g *lockingGates) hold(ctx context.Context, keys ...string) (gateHold, error) {
	if len(keys) != 1 {
		return nil, fmt.Errorf("lockingGates takes one key a call, not %v", keys)
	}
	key := keys[0]
	for {
		g.mu.Lock()
		if g.held == nil {
			g.held = map[string]chan struct{}{}
		}
		wait, busy := g.held[key]
		if !busy {
			release := make(chan struct{})
			g.held[key] = release
			g.mu.Unlock()
			return &lockedKey{gates: g, key: key, release: release}, nil
		}
		g.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %w", memql.ErrWriteGateBusy, ctx.Err())
		}
	}
}

// lockedKey is one key a lockingGates holds.
type lockedKey struct {
	gates   *lockingGates
	key     string
	release chan struct{}
	once    sync.Once
}

func (k *lockedKey) Release() {
	k.once.Do(func() {
		k.gates.mu.Lock()
		delete(k.gates.held, k.key)
		k.gates.mu.Unlock()
		close(k.release)
	})
}

func (*lockedKey) Verify(context.Context) error { return nil }

// capabilityAsk is one question the worker asked of the caller's rights.
type capabilityAsk struct{ account, verb, resource string }

// saveWorld is a worker over a savingEngine, with a recording gate pool, a
// fixed clock, and a caller who may do anything unless the test says
// otherwise (capable).
type saveWorld struct {
	t       *testing.T
	w       *Worker
	engine  *savingEngine
	gate    *holdLog
	asked   []capabilityAsk
	capable func(account, verb, resource string) bool // nil allows everything
}

func newSaveWorld(t *testing.T) *saveWorld {
	t.Helper()
	sw := &saveWorld{t: t, engine: newSavingEngine(t), gate: &holdLog{}}
	sw.w = &Worker{
		store: NewStore(sw.engine),
		capable: func(_ context.Context, account, verb, resource string) bool {
			sw.asked = append(sw.asked, capabilityAsk{account, verb, resource})
			return sw.capable == nil || sw.capable(account, verb, resource)
		},
		hold: sw.gate.hold,
		now:  func() time.Time { return templateNow },
	}
	// The guard asks the parts a person holds of what the world allows them.
	sw.engine.holds = func(account, part string) bool {
		return sw.capable == nil || sw.capable(account, auth.VerbExecute, part)
	}
	return sw
}

// ownerCall is the context of a call by the instance's owner.
func ownerCall() context.Context {
	return auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "owner-1", Role: auth.RoleOwner})
}

// save runs campaignSaveTemplate as the owner.
func (sw *saveWorld) save(args map[string]any) ([]memorynodes.MemoryNode, error) {
	sw.t.Helper()
	return sw.w.handleSaveTemplate(ownerCall(), args, 0)
}

// saved is save for a call that must succeed, and answers its receipt.
func (sw *saveWorld) saved(args map[string]any) savedTemplate {
	sw.t.Helper()
	nodes, err := sw.save(args)
	if err != nil {
		sw.t.Fatalf("campaignSaveTemplate: %v", err)
	}
	return decodeSaved(sw.t, nodes)
}

// savedTemplate is the receipt a caller reads.
type savedTemplate struct {
	TemplateID string  `json:"templateId"`
	Revision   string  `json:"revision"`
	Status     string  `json:"status"`
	Saved      bool    `json:"saved"`
	Issues     []Issue `json:"issues"`
	raw        map[string]json.RawMessage
}

func decodeSaved(t *testing.T, nodes []memorynodes.MemoryNode) savedTemplate {
	t.Helper()
	if len(nodes) != 1 || nodes[0].ID != "campaignTemplateSaved" {
		t.Fatalf("expected one campaignTemplateSaved node, got %+v", nodes)
	}
	var out savedTemplate
	if err := json.Unmarshal(nodes[0].Payload, &out); err != nil {
		t.Fatalf("decoding the receipt: %v", err)
	}
	if err := json.Unmarshal(nodes[0].Payload, &out.raw); err != nil {
		t.Fatalf("decoding the receipt: %v", err)
	}
	return out
}

// hasIssue reports whether the receipt lists an issue of the code.
func (s savedTemplate) hasIssue(code string) bool {
	return slices.ContainsFunc(s.Issues, func(issue Issue) bool { return issue.Code == code })
}

// codes are the codes of the receipt's issues, in order.
func (s savedTemplate) codes() []string {
	codes := []string{}
	for _, issue := range s.Issues {
		codes = append(codes, issue.Code)
	}
	return codes
}

// saveTemplateArgs is a creation call; each mutate changes the arguments.
func saveTemplateArgs(content any, mutate ...func(map[string]any)) map[string]any {
	args := map[string]any{
		"templateId":       "t1",
		"accountId":        "self",
		"name":             "Welcome",
		"content":          content,
		"expectedRevision": "",
		"action":           "save",
	}
	for _, m := range mutate {
		m(args)
	}
	return args
}

// revised makes a call name the revision a caller holds and the action it takes.
func revised(revision, action string) func(map[string]any) {
	return func(a map[string]any) { a["expectedRevision"], a["action"] = revision, action }
}

// transactional makes a call name the transactional purpose.
func transactional(a map[string]any) { a["purpose"] = "transactional" }

// readyContent is an email nothing keeps from being published as marketing:
// its recipient link is where a send takes it, and every tag in it is one a
// send fills in.
func readyContent() map[string]any {
	return map[string]any{
		"subject":   "Welcome, {{displayName}}",
		"preheader": "Glad you are here.",
		"textBody":  "Hello {{displayName}}.\n\nUnsubscribe: {{unsubscribeUrl}}",
		"htmlBody":  `<p>Hello {{displayName}}.</p><p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`,
	}
}

// requestContent is an email about one person's own request, with no engine
// link in it: publishable for either purpose.
func requestContent() map[string]any {
	return map[string]any{"subject": "Your application", "textBody": "We have it.", "htmlBody": "<p>We have it.</p>"}
}

// pictureURI is a small picture a send can embed, as a data URI.
func pictureURI(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// storedTemplateRow is a stored template as templateById answers it: canonical
// ids and the version's createdAt, which is the revision a caller holds.
func storedTemplateRow(id, status string, more map[string]any) map[string]any {
	row := map[string]any{
		"id":          "v1:campaigns:template:" + id,
		"ownerUserId": "v1:identity:user:owner-1",
		"accountId":   "v1:accounts:account:self",
		"name":        "Welcome",
		"subject":     "Old subject",
		"textBody":    "Old text.",
		"htmlBody":    "<p>Old text.</p>",
		"status":      status,
		"createdAt":   templateStored.Format(time.RFC3339Nano),
	}
	maps.Copy(row, more)
	return row
}

// oldContent is the content of storedTemplateRow as a caller sends it.
func oldContent() map[string]any {
	return map[string]any{"subject": "Old subject", "textBody": "Old text.", "htmlBody": "<p>Old text.</p>"}
}

// sameJSON reports whether two values are the same JSON.
func sameJSON(t *testing.T, a, b any) bool {
	t.Helper()
	left, err := plainJSON(a)
	if err != nil {
		t.Fatal(err)
	}
	right, err := plainJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(left) == string(right)
}

func TestSaveTemplateKeepsCustomTemplatesWorking(t *testing.T) {
	sw := newSaveWorld(t)
	// What an owner's files hold: a subject and the two bodies, with markup and
	// merge tags in them.
	const html = `<p>Salt & <b>Pepper</b>, here is your {{fields.plan}} plan.</p>`
	content := map[string]any{"subject": "Hello {{displayName}}", "textBody": "Plain & simple.", "htmlBody": html}

	receipt := sw.saved(saveTemplateArgs(content))

	if receipt.TemplateID != "t1" || receipt.Status != "draft" || !receipt.Saved || len(receipt.Issues) != 0 || string(receipt.raw["issues"]) != "[]" {
		t.Errorf("receipt = %+v", receipt)
	}
	if receipt.Revision != templateNow.Format(time.RFC3339Nano) {
		t.Errorf("revision = %s, want the worker's clock", receipt.Revision)
	}
	writes := sw.engine.writes()
	if len(writes) != 1 {
		t.Fatalf("expected one write, got %v", writes)
	}
	q := writes[0].statement
	// The HTML is the author's, byte for byte, and written as it is.
	for _, want := range []string{`htmlBody: "` + html + `"`, `textBody: "Plain & simple."`, `preheader: ""`, `subject: "Hello {{displayName}}"`,
		`accountId: "v1:accounts:account:self"`, `templateId: "t1"`, `name: "Welcome"`} {
		if !strings.Contains(q, want) {
			t.Errorf("the write lacks %q:\n%.600s", want, q)
		}
	}
	if stored := sw.engine.row("template", "t1"); stored["htmlBody"] != html || stored["status"] != "draft" || stored["createdAt"] != receipt.Revision {
		t.Errorf("stored %v", stored)
	}
}

func TestPublishRefusesDocumentsWithIssues(t *testing.T) {
	sw := newSaveWorld(t)
	content := readyContent()
	content["htmlBody"] = `<p>Hello.</p><img src="memql-asset:hero" alt="Hero"><p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`

	saved := sw.saved(saveTemplateArgs(content))

	// A draft is a draft: it saves, and says what is left to do.
	if len(saved.Issues) != 1 || !saved.hasIssue("image_unavailable") || saved.Issues[0].Message != unsendable {
		t.Fatalf("issues = %+v, want the one for the picture", saved.Issues)
	}
	_, err := sw.save(saveTemplateArgs(content, revised(saved.Revision, "publish")))
	if err == nil || err.Error() != "fix these before publishing: "+unsendable {
		t.Fatalf("publishing error = %v", err)
	}
	if got := len(sw.engine.writes()); got != 1 {
		t.Fatalf("a refused publication wrote: %v", sw.engine.writes())
	}

	// Once the picture is one a send can embed, the same call publishes.
	content["htmlBody"] = `<p>Hello.</p><img src="` + pictureURI(t) + `" alt="Hero"><p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`
	saved = sw.saved(saveTemplateArgs(content, revised(saved.Revision, "save")))
	if len(saved.Issues) != 0 {
		t.Fatalf("issues = %+v", saved.Issues)
	}
	published := sw.saved(saveTemplateArgs(content, revised(saved.Revision, "publish")))
	if published.Status != "ready" || len(published.Issues) != 0 || string(published.raw["issues"]) != "[]" {
		t.Errorf("publication = %+v", published)
	}
}

// Every issue there is comes back in the receipt, and the refusal to publish
// names each of them.
func TestPublishNamesEveryIssueThereIs(t *testing.T) {
	sw := newSaveWorld(t)
	content := requestContent()
	content["htmlBody"] = `<p>We have it.</p><img src="cid:logo"><p><a href="{{viewUrl}}">View it online</a> or <a href="{{confirmUrl}}">confirm it</a>.</p>`

	saved := sw.saved(saveTemplateArgs(content, transactional))

	if want := []string{"image_unavailable", "view_link_present", "confirm_link_present"}; !slices.Equal(saved.codes(), want) {
		t.Fatalf("issues = %+v, want %v", saved.Issues, want)
	}
	_, err := sw.save(saveTemplateArgs(content, transactional, revised(saved.Revision, "publish")))
	if want := "fix these before publishing: " + unsendable + " " + noWebCopy + " " + nothingToConfirm; err == nil || err.Error() != want {
		t.Fatalf("publishing error = %v, want %q", err, want)
	}
}

func TestArchiveNeedsOnlyTheRevision(t *testing.T) {
	published := func(t *testing.T) (*saveWorld, savedTemplate) {
		sw := newSaveWorld(t)
		saved := sw.saved(saveTemplateArgs(readyContent()))
		return sw, sw.saved(saveTemplateArgs(readyContent(), revised(saved.Revision, "publish")))
	}
	other := map[string]any{"subject": "Other", "textBody": "Other {{nickname}}.", "htmlBody": `<img src="cid:x">`}

	for _, tc := range []struct {
		name    string
		content any
		mutate  func(map[string]any)
	}{
		{"different content", other, nil},
		{"content that could never be saved", map[string]any{"subject": ""}, nil},
		{"no content at all", nil, nil},
		{"no name either", other, func(a map[string]any) { delete(a, "name") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw, ready := published(t)
			before := len(sw.engine.writes())

			archived := sw.saved(saveTemplateArgs(tc.content, func(a map[string]any) {
				a["expectedRevision"], a["action"] = ready.Revision, "archive"
				if tc.mutate != nil {
					tc.mutate(a)
				}
			}))

			if archived.Status != "archived" || archived.Revision == ready.Revision || len(archived.Issues) != 0 || string(archived.raw["issues"]) != "[]" {
				t.Errorf("receipt = %+v", archived)
			}
			writes := sw.engine.writes()
			if len(writes) != before+1 {
				t.Fatalf("writes = %d, want one more than %d", len(writes), before)
			}
			// The stored content is written back as it is.
			_, _, was := parseRenderedCall(writes[before-1].statement)
			_, name, args := parseRenderedCall(writes[before].statement)
			if name != "updateTemplate" || args["status"] != "archived" {
				t.Fatalf("the write is %s with status %v", name, args["status"])
			}
			for _, field := range []string{"name", "subject", "textBody", "htmlBody", "preheader", "purpose"} {
				if !sameJSON(t, args[field], was[field]) {
					t.Errorf("%s was changed by archiving: %v, was %v", field, args[field], was[field])
				}
			}
		})
	}

	t.Run("it still needs the exact revision", func(t *testing.T) {
		sw, _ := published(t)
		before := len(sw.engine.writes())
		for name, revision := range map[string]string{
			"an old one": templateStored.Format(time.RFC3339Nano), "none": "", "not a time": "yesterday",
		} {
			_, err := sw.save(saveTemplateArgs(nil, revised(revision, "archive")))
			if err == nil || err.Error() != templateChanged {
				t.Errorf("archiving with %s: %v", name, err)
			}
		}
		if got := len(sw.engine.writes()); got != before {
			t.Errorf("a refused archive wrote: %v", sw.engine.writes()[before:])
		}
	})
}

func TestRestoreReturnsATemplateToDraft(t *testing.T) {
	archived := func(t *testing.T) (*saveWorld, savedTemplate) {
		sw := newSaveWorld(t)
		saved := sw.saved(saveTemplateArgs(readyContent()))
		ready := sw.saved(saveTemplateArgs(readyContent(), revised(saved.Revision, "publish")))
		return sw, sw.saved(saveTemplateArgs(nil, revised(ready.Revision, "archive")))
	}

	t.Run("an archived template is a draft again, with the content it had", func(t *testing.T) {
		sw, away := archived(t)
		before := len(sw.engine.writes())
		back := sw.saved(saveTemplateArgs(map[string]any{"ignored": true}, revised(away.Revision, "restore")))
		if back.Status != "draft" || back.Revision == away.Revision || string(back.raw["issues"]) != "[]" {
			t.Errorf("receipt = %+v", back)
		}
		writes := sw.engine.writes()
		_, _, was := parseRenderedCall(writes[before-1].statement)
		_, _, args := parseRenderedCall(writes[before].statement)
		if args["status"] != "draft" || args["subject"] != was["subject"] || args["htmlBody"] != was["htmlBody"] || args["textBody"] != was["textBody"] {
			t.Errorf("restoring changed the content or did not draft it: %v", args)
		}
		// It is a draft, so it must be published again.
		if _, err := sw.save(saveTemplateArgs(readyContent(), revised(back.Revision, "publish"))); err != nil {
			t.Errorf("publishing a restored template: %v", err)
		}
	})

	t.Run("it needs the exact revision", func(t *testing.T) {
		sw, _ := archived(t)
		_, err := sw.save(saveTemplateArgs(nil, revised(templateStored.Format(time.RFC3339Nano), "restore")))
		if err == nil || err.Error() != templateChanged {
			t.Errorf("error = %v", err)
		}
	})

	t.Run("a retry of what is already done answers with the receipt it already has", func(t *testing.T) {
		sw, away := archived(t)
		back := sw.saved(saveTemplateArgs(nil, revised(away.Revision, "restore")))
		before := len(sw.engine.writes())
		// The same call again, and a call with no revision at all: neither writes.
		again := sw.saved(saveTemplateArgs(nil, revised(away.Revision, "restore")))
		blind := sw.saved(saveTemplateArgs(nil, revised("", "restore")))
		for _, got := range []savedTemplate{again, blind} {
			if got.Revision != back.Revision || got.Status != "draft" {
				t.Errorf("retry receipt = %+v, want %+v", got, back)
			}
		}
		if got := len(sw.engine.writes()); got != before {
			t.Errorf("a retry wrote %d more times", got-before)
		}
		// The same goes for archiving what is archived.
		gone := sw.saved(saveTemplateArgs(nil, revised(back.Revision, "archive")))
		before = len(sw.engine.writes())
		for _, revision := range []string{back.Revision, gone.Revision, ""} {
			got := sw.saved(saveTemplateArgs(nil, revised(revision, "archive")))
			if got.Revision != gone.Revision || got.Status != "archived" {
				t.Errorf("archive retry with %q = %+v, want %+v", revision, got, gone)
			}
		}
		if got := len(sw.engine.writes()); got != before {
			t.Errorf("an archive retry wrote %d more times", got-before)
		}
	})

	t.Run("a template that is not archived is as restored as it can be", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.engine.setRow(storedTemplateRow("t1", "ready", nil))
		got := sw.saved(saveTemplateArgs(nil, revised("", "restore")))
		if got.Status != "ready" || got.Revision != templateStored.Format(time.RFC3339Nano) || len(sw.engine.writes()) != 0 {
			t.Errorf("receipt = %+v, writes %v: restoring must not unpublish a template", got, sw.engine.writes())
		}
	})
}

func TestEditingAnArchivedTemplateReturnsItToDraft(t *testing.T) {
	sw := newSaveWorld(t)
	sw.engine.setRow(storedTemplateRow("t1", "archived", nil))
	saved := sw.saved(saveTemplateArgs(oldContent(), func(a map[string]any) {
		a["expectedRevision"] = templateStored.Format(time.RFC3339Nano)
		a["content"] = map[string]any{"subject": "Revived", "textBody": "Back again.", "htmlBody": ""}
	}))
	if saved.Status != "draft" {
		t.Errorf("status = %q, want draft: editing always returns a template to draft", saved.Status)
	}
}

func TestSavingTheSameContentAgainIsInert(t *testing.T) {
	sw := newSaveWorld(t)
	first := sw.saved(saveTemplateArgs(readyContent()))

	// An uncertain response is retried with the same call, and a save of
	// unchanged bytes is the same call again: neither writes another version,
	// and each says what the first one did.
	for name, revision := range map[string]string{"the same call": "", "the revision it was given": first.Revision, "a stale revision": "2020-01-01T00:00:00Z"} {
		again := sw.saved(saveTemplateArgs(readyContent(), func(a map[string]any) { a["expectedRevision"] = revision }))
		if again.Revision != first.Revision || again.Status != "draft" || !again.Saved {
			t.Errorf("%s: receipt = %+v, want %+v", name, again, first)
		}
	}
	if got := len(sw.engine.writes()); got != 1 {
		t.Errorf("writes = %d, want the first alone", got)
	}

	// Publishing twice is the same: the second answers with the first's receipt.
	ready := sw.saved(saveTemplateArgs(readyContent(), revised(first.Revision, "publish")))
	again := sw.saved(saveTemplateArgs(readyContent(), revised(first.Revision, "publish")))
	if again.Revision != ready.Revision || again.Status != "ready" || len(sw.engine.writes()) != 2 {
		t.Errorf("second publication = %+v (first %+v), writes %d", again, ready, len(sw.engine.writes()))
	}

	// The receipt of an inert save still lists the issues of the email.
	draft := readyContent()
	draft["htmlBody"] = `<img src="memql-asset:hero"><p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`
	sw2 := newSaveWorld(t)
	one := sw2.saved(saveTemplateArgs(draft))
	two := sw2.saved(saveTemplateArgs(draft))
	if two.Revision != one.Revision || len(two.Issues) != 1 || !two.hasIssue("image_unavailable") || len(sw2.engine.writes()) != 1 {
		t.Errorf("an inert save lost its issues or wrote: %+v", two)
	}
}

func TestPublishNeedsTheExactRevisionAndTheExactContent(t *testing.T) {
	sw := newSaveWorld(t)
	saved := sw.saved(saveTemplateArgs(readyContent()))
	before := len(sw.engine.writes())

	// Stale, blank or unreadable revisions are all "changed".
	for name, revision := range map[string]string{
		"an old revision": templateStored.Format(time.RFC3339Nano), "no revision": "", "a revision that is not a time": "latest",
	} {
		_, err := sw.save(saveTemplateArgs(readyContent(), revised(revision, "publish")))
		if err == nil || err.Error() != templateChanged {
			t.Errorf("publishing with %s: %v", name, err)
		}
	}
	// The right revision is not enough for content nobody saved.
	edited := readyContent()
	edited["subject"] = "Not the subject that was reviewed"
	_, err := sw.save(saveTemplateArgs(edited, revised(saved.Revision, "publish")))
	if err == nil || err.Error() != unsavedTemplate {
		t.Errorf("publishing unsaved content: %v", err)
	}
	// Nor is changing only the preheader a way past it: a preheader is content.
	preheader := readyContent()
	preheader["preheader"] = "A different line"
	if _, err := sw.save(saveTemplateArgs(preheader, revised(saved.Revision, "publish"))); err == nil || err.Error() != unsavedTemplate {
		t.Errorf("publishing a changed preheader: %v", err)
	}
	if got := len(sw.engine.writes()); got != before {
		t.Fatalf("a refused publication wrote: %v", sw.engine.writes()[before:])
	}
	// Only the exact saved content, at the exact revision: a copy of what was
	// saved is it, wherever it came from.
	if ready := sw.saved(saveTemplateArgs(readyContent(), revised(saved.Revision, "publish"))); ready.Status != "ready" {
		t.Errorf("publication = %+v", ready)
	}
}

// Everything a template stores is content: a stored copy that differs from
// the call in any field is written again.
func TestAStoredCopyThatDiffersInAnyFieldIsRewritten(t *testing.T) {
	for _, field := range []string{"name", "subject", "textBody", "htmlBody", "preheader"} {
		t.Run(field, func(t *testing.T) {
			sw := newSaveWorld(t)
			first := sw.saved(saveTemplateArgs(readyContent()))
			stored := maps.Clone(sw.engine.row("template", "t1"))
			stored[field] = "older " + field
			sw.engine.setRow(stored)

			again := sw.saved(saveTemplateArgs(readyContent(), revised(first.Revision, "save")))

			if again.Revision == first.Revision || len(sw.engine.writes()) != 2 {
				t.Fatalf("a stored %s that differs was not rewritten: %+v", field, again)
			}
			_, _, was := parseRenderedCall(sw.engine.writes()[0].statement)
			_, _, now := parseRenderedCall(sw.engine.writes()[1].statement)
			if !sameJSON(t, now[field], was[field]) {
				t.Errorf("the rewritten %s is %v, not what the call makes (%v)", field, now[field], was[field])
			}
		})
	}
}

// A caller reads issues.length, so the receipt never says null, whatever hands
// it a list.
func TestTemplateReceiptIssuesAreNeverNull(t *testing.T) {
	for name, issues := range map[string][]Issue{"nil": nil, "empty": {}} {
		nodes, err := templateReceipt("t1", templateNow, "draft", issues)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(decodeSaved(t, nodes).raw["issues"]); got != "[]" {
			t.Errorf("%s: issues = %s, want []", name, got)
		}
	}
}

func TestAGateThatCannotBeTakenIsASentence(t *testing.T) {
	// What AcquireGateHold returns when the pool cancels the statement that waits.
	timeout := fmt.Errorf("%w: ERROR: canceling statement due to statement timeout (SQLSTATE=57014)", memql.ErrWriteGateBusy)

	t.Run("the lock", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.gate.err = timeout
		_, err := sw.save(saveTemplateArgs(readyContent()))
		if err == nil || err.Error() != templateLocked {
			t.Fatalf("error = %v, want %q", err, templateLocked)
		}
		if strings.Contains(err.Error(), "statement") {
			t.Error("the engine's own words reached the person")
		}
		if len(sw.engine.writes()) != 0 {
			t.Error("wrote without the lock")
		}
	})

	t.Run("a caller who stops waiting", func(t *testing.T) {
		sw := newSaveWorld(t)
		gates := &lockingGates{}
		sw.w.hold = gates.hold
		other, err := gates.hold(context.Background(), "campaign-template:t1") // somebody else's save of t1
		if err != nil {
			t.Fatal(err)
		}
		defer other.Release()
		waiting, cancel := context.WithTimeout(ownerCall(), 100*time.Millisecond)
		defer cancel()
		if _, err := sw.w.handleSaveTemplate(waiting, saveTemplateArgs(readyContent()), 0); err == nil || err.Error() != templateLocked {
			t.Fatalf("error = %v, want %q", err, templateLocked)
		}
		if len(sw.engine.writes()) != 0 {
			t.Error("wrote without the lock")
		}
	})
}

// The organization and the permission are looked at again under the lock. A
// save looks at them before it takes the lock (so that somebody who may not
// costs no lock), and what was true then may not be when the save decides.
// Archive and restore have no look before the lock at all, so the look under
// it is the only one they get.
func TestTheOrganizationAndPermissionAreCheckedAgainUnderTheLocks(t *testing.T) {
	discoverytest.BothWays(t, testTheOrganizationAndPermissionAreCheckedAgainUnderTheLocks)
}

func testTheOrganizationAndPermissionAreCheckedAgainUnderTheLocks(t *testing.T) {
	requireNoWrite := func(t *testing.T, sw *saveWorld, before int) {
		t.Helper()
		if got := len(sw.engine.writes()); got != before {
			t.Errorf("writes = %d, want the %d there were: the call was refused", got, before)
		}
		if _, held := sw.gate.snapshot(); held != 0 {
			t.Errorf("%d locks still held", held)
		}
	}

	t.Run("archive in an organization that has been archived", func(t *testing.T) {
		sw := newSaveWorld(t)
		first := sw.saved(saveTemplateArgs(readyContent()))
		before := len(sw.engine.writes())
		sw.engine.setAccountStatus("self", "archived")
		if _, err := sw.save(saveTemplateArgs(nil, revised(first.Revision, "archive"))); err == nil || err.Error() != notAccessible {
			t.Fatalf("archiving in an archived organization: %v, want %q", err, notAccessible)
		}
		requireNoWrite(t, sw, before)
	})

	t.Run("restore in an organization that has been archived", func(t *testing.T) {
		sw := newSaveWorld(t)
		first := sw.saved(saveTemplateArgs(readyContent()))
		away := sw.saved(saveTemplateArgs(nil, revised(first.Revision, "archive")))
		before := len(sw.engine.writes())
		sw.engine.setAccountStatus("self", "archived")
		if _, err := sw.save(saveTemplateArgs(nil, revised(away.Revision, "restore"))); err == nil || err.Error() != notAccessible {
			t.Fatalf("restoring in an archived organization: %v, want %q", err, notAccessible)
		}
		requireNoWrite(t, sw, before)
	})

	t.Run("an organization archived as the lock was taken", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.gate.taking = func() { sw.engine.setAccountStatus("self", "archived") }
		if _, err := sw.save(saveTemplateArgs(readyContent())); err == nil || err.Error() != notAccessible {
			t.Fatalf("a save into an organization archived before it decided: %v, want %q", err, notAccessible)
		}
		requireNoWrite(t, sw, 0)
	})

	t.Run("permission withdrawn as the lock was taken", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.gate.taking = func() { sw.capable = func(string, string, string) bool { return false } }
		if _, err := sw.save(saveTemplateArgs(readyContent())); !errors.Is(err, without(forbidden(templateNeeds), "see")) {
			t.Fatalf("a save by somebody whose permission went before it decided: %v, want %q", err, without(forbidden(templateNeeds), "see"))
		}
		requireNoWrite(t, sw, 0)
	})
}

// The sentence says somebody else is saving, so it is said only when that is
// what happened: the wait for the lock ended. A gate that fails for any other
// reason (no coordination configured, a transaction that cannot begin, a lost
// connection) is not somebody else's save, and telling a person to try again
// in a moment would send them to retry something that cannot work. Those come
// back as the engine reported them.
func TestAGateThatFailsForAnotherReasonIsNotSomeoneElsesSave(t *testing.T) {
	for name, failure := range map[string]error{
		"no coordination":                   errors.New("shared write coordination is unavailable"),
		"a transaction that cannot begin":   errors.New("sql: connection is already closed"),
		"a connection lost while waiting":   errors.New("FATAL: terminating connection due to administrator command (SQLSTATE=57P01)"),
		"a failure that mentions a timeout": errors.New("dial tcp 10.0.0.1:5432: connect: connection timed out"),
	} {
		t.Run(name, func(t *testing.T) {
			sw := newSaveWorld(t)
			sw.gate.err = failure
			_, err := sw.save(saveTemplateArgs(readyContent()))
			if err == nil || err.Error() != failure.Error() {
				t.Errorf("error = %v, want the gate's own: %q", err, failure)
			}
			if len(sw.engine.writes()) != 0 {
				t.Error("wrote without the lock")
			}
		})
	}

	t.Run("a lock lost before the write", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.gate.lost = true
		if _, err := sw.save(saveTemplateArgs(readyContent())); !errors.Is(err, memql.ErrWriteGateLost) {
			t.Errorf("error = %v, want %v", err, memql.ErrWriteGateLost)
		}
		if len(sw.engine.writes()) != 0 {
			t.Error("wrote after the lock was lost")
		}
		if _, held := sw.gate.snapshot(); held != 0 {
			t.Errorf("%d locks still held", held)
		}
	})
}

// A person who may not save here costs no lock, and nothing about the template
// is read for them: the organization and the permission are looked at first.
func TestSomeoneWhoMayNotSaveCostsNoRenderAndNoLock(t *testing.T) {
	for name, setup := range map[string]func(sw *saveWorld){
		"outside the organization":         func(sw *saveWorld) { sw.engine.setAccountStatus("self", "") },
		"an organization that is archived": func(sw *saveWorld) { sw.engine.setAccountStatus("self", "archived") },
		"no permission to write":           func(sw *saveWorld) { sw.capable = func(string, string, string) bool { return false } },
	} {
		t.Run(name, func(t *testing.T) {
			sw := newSaveWorld(t)
			setup(sw)
			if _, err := sw.save(saveTemplateArgs(readyContent())); err == nil {
				t.Fatal("saved")
			}
			if keys, _ := sw.gate.snapshot(); len(keys) != 0 {
				t.Errorf("took the locks %v", keys)
			}
			if got := sw.engine.statements("query templateById"); len(got) != 0 {
				t.Errorf("read the template: %v", got)
			}
		})
	}
}

func TestSaveTemplateRefusalsComeInOrder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		mutate func(map[string]any)
		want   string
	}{
		{"no template id", ownerCall(), func(a map[string]any) { a["templateId"] = "" }, chooseTemplate},
		{"an id with a space", ownerCall(), func(a map[string]any) { a["templateId"] = "my template" }, chooseTemplate},
		{"an id over 160 characters", ownerCall(), func(a map[string]any) { a["templateId"] = strings.Repeat("a", 161) }, chooseTemplate},
		{"no organization", ownerCall(), func(a map[string]any) { a["accountId"] = " " }, chooseTemplate},
		{"nobody is signed in", context.Background(), func(map[string]any) {}, chooseTemplate},
		{"no name", ownerCall(), func(a map[string]any) { a["name"] = "  " }, chooseTemplate},
		{"a name over 200 characters", ownerCall(), func(a map[string]any) { a["name"] = strings.Repeat("é", 201) }, chooseTemplate},
		{"a name with a line break", ownerCall(), func(a map[string]any) { a["name"] = "Two\nlines" }, chooseTemplate},
		{"no name when publishing", ownerCall(), func(a map[string]any) { a["name"] = ""; a["action"] = "publish" }, chooseTemplate},
		{"an unknown action", ownerCall(), func(a map[string]any) { a["action"] = "send" }, unknownAction},
		// The id and the organization come before the action.
		{"an unknown action without an organization", ownerCall(), func(a map[string]any) { a["action"] = "send"; a["accountId"] = "" }, chooseTemplate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newSaveWorld(t)
			_, err := sw.w.handleSaveTemplate(tc.ctx, saveTemplateArgs(readyContent(), tc.mutate), 0)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if keys, _ := sw.gate.snapshot(); len(keys) != 0 || len(sw.engine.calls) != 0 {
				t.Fatalf("a refusal before the lock still took it or called the engine: lock %v, calls %v", keys, sw.engine.calls)
			}
		})
	}

	t.Run("content the rules refuse, in their own words", func(t *testing.T) {
		for name, content := range map[string]any{
			"an empty subject":                   map[string]any{"subject": ""},
			"a field the content does not have":  map[string]any{"subject": "Hi", "textBody": "x", "blocks": []any{}},
			"no content":                         nil,
			"content that is not an object":      "just text",
			"a control character in the subject": map[string]any{"subject": "Hi\u0000there", "textBody": "x", "htmlBody": ""},
			"no text body":                       map[string]any{"subject": "Hi", "htmlBody": "<p>Hi</p>"},
		} {
			object, _ := content.(map[string]any)
			_, parseErr := parseContent(object)
			if parseErr == nil {
				t.Fatalf("%s: the rules took it", name)
			}
			sw := newSaveWorld(t)
			_, err := sw.save(saveTemplateArgs(content))
			if err == nil || err.Error() != "template: "+parseErr.Error() {
				t.Errorf("%s: error = %v, want template: %v", name, err, parseErr)
			}
			if keys, _ := sw.gate.snapshot(); len(keys) != 0 || len(sw.engine.calls) != 0 {
				t.Errorf("%s: content that could never be saved took the lock or reached the engine: %v %v", name, keys, sw.engine.calls)
			}
		}
	})

	t.Run("a name of 200 characters is 200 characters, whatever they weigh", func(t *testing.T) {
		sw := newSaveWorld(t)
		if _, err := sw.save(saveTemplateArgs(readyContent(), func(a map[string]any) { a["name"] = strings.Repeat("é", 200) })); err != nil {
			t.Fatalf("a name of 200 accented letters was refused: %v", err)
		}
	})

	t.Run("archiving and restoring need no name and no content", func(t *testing.T) {
		for _, action := range []string{"archive", "restore"} {
			sw := newSaveWorld(t)
			status := map[string]string{"archive": "ready", "restore": "archived"}[action]
			sw.engine.setRow(storedTemplateRow("t1", status, nil))
			_, err := sw.w.handleSaveTemplate(ownerCall(), map[string]any{
				"templateId": "t1", "accountId": "self", "action": action, "expectedRevision": templateStored.Format(time.RFC3339Nano),
			}, 0)
			if err != nil {
				t.Errorf("%s with only the revision: %v", action, err)
			}
		}
	})
}

// What decides a save is looked at again under the lock; the organization and
// the permission are looked at before it as well (see
// TestSomeoneWhoMayNotSaveCostsNoRenderAndNoLock).
func TestSaveTemplateRefusalsInsideTheGate(t *testing.T) {
	discoverytest.BothWays(t, testSaveTemplateRefusalsInsideTheGate)
}

func testSaveTemplateRefusalsInsideTheGate(t *testing.T) {
	t.Run("an inactive or unreadable organization", func(t *testing.T) {
		for name, status := range map[string]string{"unknown": "", "archived": "archived"} {
			sw := newSaveWorld(t)
			sw.engine.setAccountStatus("self", status)
			_, err := sw.save(saveTemplateArgs(readyContent()))
			if err == nil || err.Error() != notAccessible {
				t.Fatalf("%s: error = %v", name, err)
			}
			if len(sw.engine.writes()) != 0 {
				t.Fatalf("%s: wrote for an organization the caller cannot use", name)
			}
			if _, held := sw.gate.snapshot(); held != 0 {
				t.Fatalf("%s: the lock was not released", name)
			}
		}
	})

	// Before the lock it is not known whether the template is new, so somebody
	// who can neither create nor update is refused there. Which of the two a
	// save needs is asked under the lock, on organization data.
	t.Run("creating asks for create, editing asks for update, both on organization data", func(t *testing.T) {
		if auth.PlacesDecide() {
			t.Skip("the permission is all it takes there")
		}
		sw := newSaveWorld(t)
		// Somebody who manages the campaigns and may update but not create.
		sw.capable = func(_, verb, _ string) bool { return verb == auth.VerbUpdate || verb == auth.VerbExecute }
		if _, err := sw.save(saveTemplateArgs(readyContent())); !errors.Is(err, without(forbidden(templateNeeds), "see")) {
			t.Fatalf("create without permission: %v", err)
		}
		if last := sw.asked[len(sw.asked)-1]; last != (capabilityAsk{"self", auth.VerbCreate, auth.ResourceData}) {
			t.Errorf("a new template was decided on %+v, want create on organization data", last)
		}
		// Somebody who manages the campaigns and may create but not update.
		sw.asked = nil
		sw.capable = func(_, verb, _ string) bool { return verb == auth.VerbCreate || verb == auth.VerbExecute }
		sw.engine.setRow(storedTemplateRow("t1", "draft", nil))
		args := saveTemplateArgs(readyContent(), func(a map[string]any) { a["expectedRevision"] = templateStored.Format(time.RFC3339Nano) })
		if _, err := sw.save(args); !errors.Is(err, without(forbidden(templateNeeds), "see")) {
			t.Fatalf("edit without permission: %v", err)
		}
		if last := sw.asked[len(sw.asked)-1]; last != (capabilityAsk{"self", auth.VerbUpdate, auth.ResourceData}) {
			t.Errorf("an existing template was decided on %+v, want update on organization data", last)
		}
		if len(sw.engine.writes()) != 0 {
			t.Fatalf("a refused save wrote: %v", sw.engine.writes())
		}
	})

	t.Run("a reader cannot save", func(t *testing.T) {
		sw := newSaveWorld(t)
		reader := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "reader-1", Role: auth.RoleReader})
		sw.w.capable = func(ctx context.Context, _, verb, _ string) bool {
			ac, _ := auth.AccessFromContext(ctx)
			return ac != nil && ac.Role != auth.RoleReader
		}
		if _, err := sw.w.handleSaveTemplate(reader, saveTemplateArgs(readyContent()), 0); !errors.Is(err, without(forbidden(templateNeeds), "write")) {
			t.Fatalf("reader: %v", err)
		}
	})

	t.Run("a template cannot move between organizations", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.engine.setRow(storedTemplateRow("t1", "draft", map[string]any{"accountId": "v1:accounts:account:client-b"}))
		for _, action := range []string{"save", "archive"} {
			_, err := sw.save(saveTemplateArgs(readyContent(), revised(templateStored.Format(time.RFC3339Nano), action)))
			if err == nil || err.Error() != templateMoved {
				t.Errorf("%s: error = %v", action, err)
			}
		}
		if len(sw.engine.writes()) != 0 {
			t.Fatalf("wrote: %v", sw.engine.writes())
		}
	})

	t.Run("what was never saved cannot be revised, published, archived or restored", func(t *testing.T) {
		for _, tc := range []struct{ action, revision string }{
			{"save", templateStored.Format(time.RFC3339Nano)}, {"publish", ""}, {"archive", ""}, {"restore", ""},
		} {
			sw := newSaveWorld(t)
			_, err := sw.save(saveTemplateArgs(readyContent(), revised(tc.revision, tc.action)))
			if err == nil || err.Error() != templateMissing {
				t.Errorf("%s: error = %v", tc.action, err)
			}
			if len(sw.engine.writes()) != 0 {
				t.Errorf("%s: wrote", tc.action)
			}
		}
	})

	t.Run("the revision must be the stored one, to the microsecond", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.engine.setRow(storedTemplateRow("t1", "draft", nil))
		for name, revision := range map[string]string{
			"an earlier one":    templateStored.Add(-time.Second).Format(time.RFC3339Nano),
			"a microsecond off": templateStored.Add(time.Microsecond).Format(time.RFC3339Nano),
			"none":              "",
		} {
			if _, err := sw.save(saveTemplateArgs(readyContent(), revised(revision, "save"))); err == nil || err.Error() != templateChanged {
				t.Errorf("%s: error = %v", name, err)
			}
		}
		if _, err := sw.save(saveTemplateArgs(readyContent(), revised(templateStored.Format(time.RFC3339Nano), "save"))); err != nil {
			t.Errorf("the stored revision: %v", err)
		}
	})
}

func TestTemplateWritesAreServerOnlyAndReadsAreFresh(t *testing.T) {
	sw := newSaveWorld(t)
	first := sw.saved(saveTemplateArgs(readyContent()))
	sw.saved(saveTemplateArgs(readyContent(), revised(first.Revision, "publish")))

	writes := sw.engine.writes()
	if len(writes) != 2 {
		t.Fatalf("writes = %v, want the save and the publication", writes)
	}
	for i, w := range writes {
		if !auth.OriginFromContext(w.ctx).IsInternal() {
			t.Errorf("%.40s ran without internal origin", w.statement)
		}
		mutation := []string{"createTemplate", "updateTemplate"}[i]
		if p, ok := w.ctx.Value(permitKey{}).(permit); !ok || p != (permit{mutation: mutation, id: "t1", account: "self"}) {
			t.Errorf("%.40s carried the permit %+v (%v), want %s of t1 in self", w.statement, p, ok, mutation)
		}
	}
	for _, prefix := range []string{"query templateById", "query clientAccountById"} {
		reads := sw.engine.statements(prefix)
		if len(reads) == 0 {
			t.Errorf("%s was never read", prefix)
		}
		for _, r := range reads {
			if !memql.FreshReadFromContext(r.ctx) {
				t.Errorf("%s: the revision check must read fresh", prefix)
			}
			if auth.OriginFromContext(r.ctx).IsInternal() {
				t.Errorf("%s: read with internal origin, not as the caller", prefix)
			}
		}
	}
	// The lock is the template's, and it is released when the call is done,
	// whichever way it ends.
	if keys, held := sw.gate.snapshot(); held != 0 || !slices.Equal(slices.Compact(keys), []string{"campaign-template:t1"}) {
		t.Errorf("locks taken %v, %d still held", keys, held)
	}
	sw.gate.err = fmt.Errorf("%w: lock wait ended", memql.ErrWriteGateBusy)
	if _, err := sw.save(saveTemplateArgs(readyContent())); err == nil || err.Error() != templateLocked {
		t.Errorf("a gate whose wait ended: %v", err)
	}
	sw.gate.err = fmt.Errorf("gate unavailable")
	if _, err := sw.save(saveTemplateArgs(readyContent())); err == nil || err.Error() != "gate unavailable" {
		t.Errorf("a gate that failed for another reason: %v", err)
	}
	sw.w.hold = nil
	if _, err := sw.save(saveTemplateArgs(readyContent())); err == nil || err.Error() != "template write coordination is unavailable" {
		t.Errorf("no gate configured: %v", err)
	}
}

// The refusal to publish names the first problems and counts the rest; so
// does the refusal of an unknown tag.
func TestPublishRefusalNamesTheFirstProblemsAndCountsTheRest(t *testing.T) {
	issues := make([]Issue, 0, 13)
	want := "fix these before publishing:"
	for n := range 13 {
		issue := Issue{Code: "image_unavailable", Message: fmt.Sprintf("Problem %d.", n)}
		issues = append(issues, issue)
		if n < maxRefusalIssues {
			want += " " + issue.Message
		}
	}
	want += " And 3 more."
	if err := publishRefusal(issues); err == nil || err.Error() != want {
		t.Errorf("refusal = %v\nwant      %s", err, want)
	}
	if err := publishRefusal(issues[:2]); err == nil || err.Error() != "fix these before publishing: Problem 0. Problem 1." {
		t.Errorf("refusal of two = %v", err)
	}

	sw := newSaveWorld(t)
	content := readyContent()
	content["textBody"] = "Hello {{nickname}} of {{town}}, from {{team}}. Unsubscribe: {{unsubscribeUrl}}"
	saved := sw.saved(saveTemplateArgs(content))
	_, err := sw.save(saveTemplateArgs(content, revised(saved.Revision, "publish")))
	if err == nil || err.Error() != "{{nickname}} is not a tag this email can fill in. And 2 more." {
		t.Errorf("publishing error = %v", err)
	}
}

func TestPublishRefusesAnEmailTooLargeToSend(t *testing.T) {
	t.Run("too much markup", func(t *testing.T) {
		sw := newSaveWorld(t)
		content := readyContent()
		content["htmlBody"] = `<p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>` + strings.Repeat("a", 2<<20)

		saved := sw.saved(saveTemplateArgs(content))

		if len(saved.Issues) != 1 || !saved.hasIssue("email_too_large") || saved.Issues[0].Message != tooLargeToSend {
			t.Fatalf("issues = %+v, want the one that says the email is too large", saved.Issues)
		}
		_, err := sw.save(saveTemplateArgs(content, revised(saved.Revision, "publish")))
		if err == nil || err.Error() != "fix these before publishing: "+tooLargeToSend {
			t.Fatalf("publishing error = %v", err)
		}
	})

	// The check is on the whole of the markup, the link included: one byte
	// over the limit in total is too large, whatever the link's own length.
	t.Run("one byte more than a send takes, link included", func(t *testing.T) {
		sw := newSaveWorld(t)
		content := readyContent()
		link := `<p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`
		content["htmlBody"] = link + strings.Repeat("a", sendLimit+1-len(link))
		if len(content["htmlBody"].(string)) != sendLimit+1 {
			t.Fatalf("the markup is %d bytes, want %d", len(content["htmlBody"].(string)), sendLimit+1)
		}

		saved := sw.saved(saveTemplateArgs(content))

		if len(saved.Issues) != 1 || !saved.hasIssue("email_too_large") {
			t.Fatalf("issues = %+v, want the one that says the email is too large", saved.Issues)
		}
	})

	t.Run("as much markup as a send takes", func(t *testing.T) {
		sw := newSaveWorld(t)
		content := readyContent()
		link := `<p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>`
		content["htmlBody"] = link + strings.Repeat("a", 2<<20-len(link))

		saved := sw.saved(saveTemplateArgs(content))

		if len(saved.Issues) != 0 {
			t.Fatalf("issues = %+v, want none for an email of exactly 2 MiB", saved.Issues)
		}
	})
}

func TestPublishRefusesAnUnknownMergeTag(t *testing.T) {
	sw := newSaveWorld(t)
	content := map[string]any{"subject": "Hello {{firstName}}", "textBody": "Plain.", "htmlBody": "<p>Plain.</p>"}

	saved := sw.saved(saveTemplateArgs(content))
	if saved.Status != "draft" {
		t.Fatalf("a draft with an unknown tag must still save: %+v", saved)
	}
	_, err := sw.save(saveTemplateArgs(content, revised(saved.Revision, "publish")))
	if err == nil || !strings.Contains(err.Error(), "{{firstName}} is not a tag this email can fill in.") {
		t.Fatalf("publishing error = %v", err)
	}
	if got := len(sw.engine.writes()); got != 1 {
		t.Fatalf("a refused publication wrote: %v", sw.engine.writes())
	}

	// The body counts too, and once the tag is right the same call publishes.
	content["subject"] = "Hello {{displayName}}"
	content["htmlBody"] = "<p>Hi {{ displayName }}</p>"
	saved = sw.saved(saveTemplateArgs(content, revised(saved.Revision, "save")))
	if _, err = sw.save(saveTemplateArgs(content, revised(saved.Revision, "publish"))); err == nil || !strings.Contains(err.Error(), "{{ displayName }} is not a tag") {
		t.Fatalf("publishing error = %v", err)
	}
	// A send fills fields.<key> with the key as written, so a space after the
	// dot is a tag that is never filled.
	content["htmlBody"] = "<p>Hi {{fields. plan}}</p>"
	saved = sw.saved(saveTemplateArgs(content, revised(saved.Revision, "save")))
	if _, err = sw.save(saveTemplateArgs(content, revised(saved.Revision, "publish"))); err == nil || !strings.Contains(err.Error(), "{{fields. plan}} is not a tag") {
		t.Fatalf("publishing error = %v", err)
	}
	content["htmlBody"] = "<p>Hi {{displayName}}</p>"
	saved = sw.saved(saveTemplateArgs(content, revised(saved.Revision, "save")))
	if published := sw.saved(saveTemplateArgs(content, revised(saved.Revision, "publish"))); published.Status != "ready" {
		t.Errorf("publication = %+v", published)
	}
}

func TestPublishAcceptsKnownTagsAndFieldTags(t *testing.T) {
	sw := newSaveWorld(t)
	tags := "{{displayName}} {{email}} {{campaignName}} {{accountName}} {{unsubscribeUrl}} {{preferencesUrl}} {{viewUrl}} {{confirmUrl}} {{fields.plan}} {{fields.Company Name}}"
	content := map[string]any{"subject": "Hello {{displayName}}", "textBody": tags, "htmlBody": "<p>" + tags + "</p>"}
	saved := sw.saved(saveTemplateArgs(content))
	if published := sw.saved(saveTemplateArgs(content, revised(saved.Revision, "publish"))); published.Status != "ready" {
		t.Errorf("publication = %+v", published)
	}
}

// A template says whether it is about one person's own request. One with no
// purpose is marketing: it reads so through the Store a send uses, and a save
// that names no purpose writes none.
func TestATemplateWithNoPurposeIsMarketing(t *testing.T) {
	for _, c := range []struct {
		purpose       string
		transactional bool
	}{{"", false}, {"marketing", false}, {"transactional", true}} {
		if got := (Template{Purpose: c.purpose}).Transactional(); got != c.transactional {
			t.Errorf("a template whose purpose is %q: transactional = %v, want %v", c.purpose, got, c.transactional)
		}
	}

	engine := &fakeEngine{answers: map[string]fakeAnswer{
		rendered(t, "query templateById", map[string]any{"templateId": "t1"}): {rows: []map[string]any{storedTemplateRow("t1", "ready", nil)}},
	}}
	tmpl, found, err := NewStore(engine).TemplateByID(context.Background(), "v1:campaigns:template:t1")
	if err != nil || !found {
		t.Fatalf("TemplateByID: %v %v", found, err)
	}
	if tmpl.Purpose != "" || tmpl.Transactional() {
		t.Errorf("a stored template with no purpose reads as %q (transactional %v), want marketing", tmpl.Purpose, tmpl.Transactional())
	}
	if want := (Template{Name: "Welcome", AccountID: "self", ID: "t1", Subject: "Old subject", TextBody: "Old text.", HTMLBody: "<p>Old text.</p>",
		Status: "ready", Revision: templateStored.Format(time.RFC3339Nano)}); tmpl != want {
		t.Errorf("TemplateByID = %+v, want %+v", tmpl, want)
	}
	if !memql.FreshReadFromContext(engine.calls[0].ctx) || auth.OriginFromContext(engine.calls[0].ctx).IsInternal() {
		t.Error("TemplateByID is not a fresh read as the caller")
	}

	sw := newSaveWorld(t)
	sw.saved(saveTemplateArgs(requestContent()))
	writes := sw.engine.writes()
	if len(writes) != 1 {
		t.Fatalf("expected one write, got %v", writes)
	}
	if _, _, args := parseRenderedCall(writes[0].statement); args["purpose"] != nil {
		t.Errorf("a save that names no purpose wrote purpose %v", args["purpose"])
	}
}

// A purpose is one of the two, or none: anything else is refused before
// anything is read or written.
func TestSaveTemplateRefusesAPurposeOutsideTheTwo(t *testing.T) {
	sw := newSaveWorld(t)
	for _, purpose := range []string{"newsletter", "Transactional", " marketing"} {
		_, err := sw.save(saveTemplateArgs(requestContent(), func(a map[string]any) { a["purpose"] = purpose }))
		if !errors.Is(err, errTemplatePurpose) {
			t.Errorf("purpose %q: err = %v, want %v", purpose, err, errTemplatePurpose)
		}
	}
	if len(sw.engine.calls) != 0 {
		t.Fatalf("a refused purpose reached the engine: %v", sw.engine.calls)
	}
	for _, purpose := range []string{"", "marketing", "transactional"} {
		sw := newSaveWorld(t)
		sw.saved(saveTemplateArgs(requestContent(), func(a map[string]any) { a["purpose"] = purpose }))
		_, _, args := parseRenderedCall(sw.engine.writes()[0].statement)
		if want := map[string]any{"": nil, "marketing": "marketing", "transactional": "transactional"}[purpose]; args["purpose"] != want {
			t.Errorf("purpose %q was written as %v, want %v", purpose, args["purpose"], want)
		}
	}
}

// A transactional template carries none of the engine's list links, and is
// judged by its purpose: the one the call names, else the stored one.
func TestATransactionalTemplateIsPublishableWithNoUnsubscribeLinkAndNotWithOne(t *testing.T) {
	sw := newSaveWorld(t)
	saved := sw.saved(saveTemplateArgs(requestContent(), transactional))
	if len(saved.Issues) != 0 {
		t.Fatalf("a transactional email with no unsubscribe link: issues %+v", saved.Issues)
	}
	published := sw.saved(saveTemplateArgs(requestContent(), transactional, revised(saved.Revision, "publish")))
	if published.Status != "ready" {
		t.Fatalf("publication = %+v", published)
	}
	// A save that names no purpose is judged by the template's stored one.
	withLink := requestContent()
	withLink["htmlBody"] = `<p>We have it. <a href="{{unsubscribeUrl}}">Leave</a></p>`
	saved = sw.saved(saveTemplateArgs(withLink, revised(published.Revision, "save")))
	if !saved.hasIssue("unsubscribe_present") {
		t.Fatalf("a save of the transactional template that named no purpose: issues %+v", saved.Issues)
	}

	for name, content := range map[string]map[string]any{
		"the unsubscribe link in HTML":  {"subject": "Your application", "textBody": "We have it.", "htmlBody": `<p>We have it. <a href="{{unsubscribeUrl}}">Leave</a></p>`},
		"the preferences link in HTML":  {"subject": "Your application", "textBody": "We have it.", "htmlBody": `<p>We have it. <a href="{{preferencesUrl}}">Settings</a></p>`},
		"the unsubscribe link in text":  {"subject": "Your application", "textBody": "We have it. Leave: {{unsubscribeUrl}}"},
		"a spaced tag in the preheader": {"subject": "Your application", "preheader": "Leave {{ unsubscribeUrl }}", "textBody": "We have it."},
	} {
		sw := newSaveWorld(t)
		saved := sw.saved(saveTemplateArgs(content, transactional))
		if !saved.hasIssue("unsubscribe_present") {
			t.Errorf("%s: issues %+v", name, saved.Issues)
			continue
		}
		_, err := sw.save(saveTemplateArgs(content, transactional, revised(saved.Revision, "publish")))
		if err == nil || !strings.Contains(err.Error(), noUnsubscribe) {
			t.Errorf("%s: publishing err = %v", name, err)
		}
		// The same email for a list is judged as before.
		if marketing := newSaveWorld(t).saved(saveTemplateArgs(content)); marketing.hasIssue("unsubscribe_present") {
			t.Errorf("%s, marketing: issues %+v", name, marketing.Issues)
		}
	}
}

// A transactional template has no web copy and nothing to confirm: a
// view-in-browser or confirmation link is an issue with its own sentence, and
// the template cannot be published. A marketing template with either is judged
// as before.
func TestATransactionalTemplateWithAViewOrConfirmLinkIsNotPublishable(t *testing.T) {
	for _, link := range []struct {
		tag, code, sentence string
	}{
		{"{{viewUrl}}", "view_link_present", noWebCopy},
		{"{{confirmUrl}}", "confirm_link_present", nothingToConfirm},
	} {
		for name, content := range map[string]map[string]any{
			"custom HTML": {"subject": "Your application", "textBody": "We have it.", "htmlBody": `<p>We have it. <a href="` + link.tag + `">Open</a></p>`},
			"plain text":  {"subject": "Your application", "textBody": "We have it. Open: " + link.tag},
		} {
			sw := newSaveWorld(t)
			saved := sw.saved(saveTemplateArgs(content, transactional))
			if !saved.hasIssue(link.code) {
				t.Errorf("%s with %s: issues %+v", name, link.tag, saved.Issues)
				continue
			}
			for _, issue := range saved.Issues {
				if issue.Code == link.code && issue.Message != link.sentence {
					t.Errorf("%s with %s: sentence %q", name, link.tag, issue.Message)
				}
			}
			if _, err := sw.save(saveTemplateArgs(content, transactional, revised(saved.Revision, "publish"))); err == nil || !strings.Contains(err.Error(), link.sentence) {
				t.Errorf("%s with %s: publishing err = %v", name, link.tag, err)
			}
			marketing := newSaveWorld(t).saved(saveTemplateArgs(content))
			if len(marketing.Issues) != 0 {
				t.Errorf("%s with %s, marketing: issues %+v", name, link.tag, marketing.Issues)
			}
		}
	}
}

// Changing a template's purpose is an act of its own, like archive and
// restore: it changes the purpose and nothing else of the template the engine
// holds, whatever content the call carries; it is fenced on the revision; it
// returns a published template to draft; and its receipt carries the issues
// the template has under its new purpose.
func TestClassifyChangesOnlyThePurpose(t *testing.T) {
	row := func() map[string]any {
		return storedTemplateRow("t1", "ready", map[string]any{
			"preheader": "As it was.", "htmlBody": `<p>As it was sent. <a href="{{unsubscribeUrl}}">Leave</a></p>`,
		})
	}
	classify := func(revision, purpose string) map[string]any {
		return saveTemplateArgs(map[string]any{"subject": "Planted", "textBody": "Planted.", "htmlBody": "<p>Planted.</p>"}, func(a map[string]any) {
			a["action"], a["expectedRevision"], a["purpose"] = "classify", revision, purpose
		})
	}

	sw := newSaveWorld(t)
	sw.engine.setRow(row())
	receipt := sw.saved(classify(templateStored.Format(time.RFC3339Nano), "transactional"))
	if receipt.Status != "draft" {
		t.Errorf("a published template changed purpose and is %q, want draft", receipt.Status)
	}
	if !receipt.hasIssue("unsubscribe_present") {
		t.Errorf("the receipt does not name the link the template now may not carry: %+v", receipt.Issues)
	}
	writes := sw.engine.writes()
	if len(writes) != 1 || !strings.HasPrefix(writes[0].statement, "mutation updateTemplate(") {
		t.Fatalf("writes = %v", writes)
	}
	after, before := sw.engine.row("template", "t1"), row()
	for _, field := range []string{"name", "subject", "textBody", "htmlBody", "preheader"} {
		if str(after, field) != str(before, field) {
			t.Errorf("%s changed: %q -> %q", field, str(before, field), str(after, field))
		}
	}
	if str(after, "purpose") != "transactional" || str(after, "status") != "draft" {
		t.Errorf("purpose %q status %q", str(after, "purpose"), str(after, "status"))
	}

	// A stale revision is refused as an archive's is, and nothing is written.
	stale := newSaveWorld(t)
	stale.engine.setRow(row())
	if _, err := stale.save(classify("2028-01-01T00:00:00Z", "transactional")); !errors.Is(err, errTemplateChanged) {
		t.Errorf("a stale revision: err = %v", err)
	}
	// A purpose outside the two, or none, is refused.
	for _, purpose := range []string{"", "newsletter"} {
		if _, err := stale.save(classify(templateStored.Format(time.RFC3339Nano), purpose)); !errors.Is(err, errTemplatePurpose) {
			t.Errorf("purpose %q: err = %v", purpose, err)
		}
	}
	if writes := stale.engine.writes(); len(writes) != 0 {
		t.Errorf("a refused change of purpose wrote: %v", writes)
	}

	// The purpose it already has is answered with the receipt it has.
	same := newSaveWorld(t)
	same.engine.setRow(row())
	if receipt := same.saved(classify(templateStored.Format(time.RFC3339Nano), "marketing")); receipt.Status != "ready" || len(same.engine.writes()) != 0 {
		t.Errorf("classifying a template as what it is: %+v, writes %v", receipt, same.engine.writes())
	}

	// An archived template stays archived.
	away := newSaveWorld(t)
	away.engine.setRow(storedTemplateRow("t1", "archived", nil))
	if receipt := away.saved(classify(templateStored.Format(time.RFC3339Nano), "transactional")); receipt.Status != "archived" {
		t.Errorf("an archived template changed purpose and is %q, want archived", receipt.Status)
	}
}

// TestPublishRefusesWhatTheSendWouldRefuse: a template a send would refuse is
// refused when it is published, so a template that is ready is one that can go
// out. Each is saved as a draft, and a refused publication writes nothing. Four
// of them are marketing templates whose HTML a send could not put its
// unsubscribe footer in, as the send judges it (render_placement_test.go). A
// transactional template is sent to no list and given no footer, so its HTML
// is not judged for one: the last four, the same HTML in transactional
// templates, are published, whether the publication names the purpose or the
// stored one judges it.
func TestPublishRefusesWhatTheSendWouldRefuse(t *testing.T) {
	big := readyContent()
	big["htmlBody"] = `<p><a href="{{unsubscribeUrl}}">Unsubscribe</a></p>` + strings.Repeat("a", 2<<20+1)
	for _, tc := range []struct {
		name    string
		content map[string]any
		purpose string
		want    string
	}{
		{"a tag no send fills in", map[string]any{"subject": "Hello", "textBody": "Hello {{nickname}}."}, "",
			"{{nickname}} is not a tag this email can fill in."},
		{"a recipient link in the subject", map[string]any{"subject": "Leave: {{unsubscribeUrl}}", "textBody": "Hello."}, "",
			"recipient links belong in the message body, not its subject"},
		{"a recipient link inside another address", map[string]any{"subject": "Hello", "textBody": "https://example.test/?u={{unsubscribeUrl}}"}, "",
			"{{unsubscribeUrl}} must be the whole link, never part of another address"},
		{"a picture no send can resolve", map[string]any{"subject": "Hello", "textBody": "Hello.", "htmlBody": `<img src="memql-asset:x">`}, "",
			"fix these before publishing: " + unsendable},
		{"HTML larger than a send takes", big, "",
			"fix these before publishing: " + tooLargeToSend},
		{"a view link in a transactional template", map[string]any{"subject": "Your order", "textBody": "Seen online: {{viewUrl}}"}, "transactional",
			"fix these before publishing: " + noWebCopy},
		{"HTML that ends inside a comment", map[string]any{"subject": "Hello", "textBody": "Hello.", "htmlBody": "<p>Hello.</p><!-- draft"}, "",
			wantEndsOpen},
		{"HTML in frames", map[string]any{"subject": "Hello", "textBody": "Hello.", "htmlBody": `<frameset><frame src="a.html"></frameset>`}, "",
			wantFrames},
		{"HTML that leaves an Outlook-only section open", map[string]any{"subject": "Hello", "textBody": "Hello.",
			"htmlBody": "<html><body><p>Hello.</p><![if !mso]><p>Not in Outlook.</p></body></html>"}, "",
			wantOutlookOpen},
		{"HTML whose footer a client would not show", map[string]any{"subject": "Hello", "textBody": "Hello.",
			"htmlBody": "<html><body><p>Hello.</p><svg><style><!--</style></svg></body></html>"}, "",
			wantEndsOpen},
		{"HTML that ends inside a comment, in a transactional template", map[string]any{"subject": "Hello", "textBody": "Hello.",
			"htmlBody": "<p>Hello.</p><!-- draft"}, "transactional",
			""},
		{"HTML in frames, in a transactional template", map[string]any{"subject": "Hello", "textBody": "Hello.",
			"htmlBody": `<frameset><frame src="a.html"></frameset>`}, "transactional",
			""},
		{"HTML that leaves an Outlook-only section open, in a transactional template", map[string]any{"subject": "Hello", "textBody": "Hello.",
			"htmlBody": "<html><body><p>Hello.</p><![if !mso]><p>Not in Outlook.</p></body></html>"}, "transactional",
			""},
		{"HTML whose footer a client would not show, in a transactional template", map[string]any{"subject": "Hello", "textBody": "Hello.",
			"htmlBody": "<html><body><p>Hello.</p><svg><style><!--</style></svg></body></html>"}, "transactional",
			""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newSaveWorld(t)
			purpose := func(a map[string]any) {
				if tc.purpose != "" {
					a["purpose"] = tc.purpose
				}
			}
			saved := sw.saved(saveTemplateArgs(tc.content, purpose))
			if saved.Status != "draft" {
				t.Fatalf("the draft was not saved: %+v", saved)
			}
			before := len(sw.engine.writes())
			nodes, err := sw.save(saveTemplateArgs(tc.content, purpose, revised(saved.Revision, "publish")))
			if tc.want == "" {
				if err != nil {
					t.Fatalf("publishing error = %v, want the template published", err)
				}
				if stored := sw.engine.row("template", "t1"); stored["status"] != "ready" {
					t.Errorf("the template is %v after its publication, want ready", stored["status"])
				}
				// A publication that names no purpose is judged by the stored one.
				published := decodeSaved(t, nodes)
				if _, err := sw.save(saveTemplateArgs(tc.content, revised(published.Revision, "publish"))); err != nil {
					t.Errorf("publishing it again, naming no purpose: %v", err)
				}
				return
			}
			if err == nil || err.Error() != tc.want {
				t.Fatalf("publishing error = %v, want %q", err, tc.want)
			}
			if got := len(sw.engine.writes()); got != before {
				t.Errorf("a refused publication wrote: %v", sw.engine.writes()[before:])
			}
			if stored := sw.engine.row("template", "t1"); stored["status"] != "draft" {
				t.Errorf("the template is %v after a refused publication", stored["status"])
			}
		})
	}
}

// TestTemplateAtRevisionReadsTheTemplateAsItWas: the message a delivery sent is
// the template as it stood at the delivery's revision, read fresh as the
// caller.
func TestTemplateAtRevisionReadsTheTemplateAsItWas(t *testing.T) {
	at := templateStored
	read := rendered(t, "query templateAtRevision", map[string]any{"templateId": "t1", "revision": at.Format(time.RFC3339Nano)})
	engine := &fakeEngine{answers: map[string]fakeAnswer{
		read: {rows: []map[string]any{storedTemplateRow("t1", "ready", map[string]any{"purpose": "transactional", "preheader": "Then."})}},
	}}
	store := NewStore(engine)

	tmpl, found, err := store.TemplateAtRevision(context.Background(), "v1:campaigns:template:t1", at.In(time.FixedZone("east", 3600)))
	if err != nil || !found {
		t.Fatalf("TemplateAtRevision: %v %v", found, err)
	}
	if want := (Template{Name: "Welcome", AccountID: "self", ID: "t1", Subject: "Old subject", TextBody: "Old text.", HTMLBody: "<p>Old text.</p>",
		Status: "ready", Revision: at.Format(time.RFC3339Nano), Purpose: "transactional", Preheader: "Then."}); tmpl != want {
		t.Errorf("TemplateAtRevision = %+v, want %+v", tmpl, want)
	}
	if len(engine.calls) != 1 || engine.calls[0].statement != read {
		t.Fatalf("sent %v, want %s", engine.calls, read)
	}
	if !memql.FreshReadFromContext(engine.calls[0].ctx) || auth.OriginFromContext(engine.calls[0].ctx).IsInternal() {
		t.Error("TemplateAtRevision is not a fresh read as the caller")
	}

	if _, found, err := store.TemplateAtRevision(context.Background(), "t2", at); err != nil || found {
		t.Errorf("a template with no version then: found %v, %v", found, err)
	}
	engine.answers = map[string]fakeAnswer{"query templateAtRevision(": {err: errors.New("engine not ready")}}
	if _, found, err := store.TemplateAtRevision(context.Background(), "t1", at); err == nil || found {
		t.Errorf("a failed read: found %v, %v", found, err)
	}
}

// TestTheSaveBuiltinsRefuseAsRefusals: the engine answers a builtin's error by
// its kind, never by its words. A refusal, for what a call sent or for what it
// found, is memql.ErrInvalidArgument to errors.Is, so the caller is told
// InvalidArgument and the node logs a refusal; a permission the caller does not
// hold is memql.ErrCapabilityNotHeld, PermissionDenied; anything else is the
// node's own failure, and logged as one. Each sentence keeps its words: the
// tests above read them.
func TestTheSaveBuiltinsRefuseAsRefusals(t *testing.T) {
	refused, forbidden := memql.ErrInvalidArgument, memql.ErrCapabilityNotHeld
	template := func(args map[string]any) func(*saveWorld) error {
		return func(sw *saveWorld) error { _, err := sw.save(args); return err }
	}
	sender := func(args map[string]any) func(*saveWorld) error {
		return func(sw *saveWorld) error { _, err := sw.saveSender(args); return err }
	}
	audience := func(args map[string]any) func(*saveWorld) error {
		return func(sw *saveWorld) error { _, err := sw.saveAudience(args); return err }
	}
	stored := func(sw *saveWorld) { sw.engine.setRow(storedTemplateRow("t1", "draft", nil)) }
	at := templateStored.Format(time.RFC3339Nano)
	content := func(mutate func(map[string]any)) map[string]any {
		c := readyContent()
		mutate(c)
		return c
	}
	for _, tc := range []struct {
		name  string
		setup func(*saveWorld)
		call  func(*saveWorld) error
		want  error // nil: the node's own failure
	}{
		{"a template id it cannot be", nil, template(saveTemplateArgs(readyContent(), func(a map[string]any) { a["templateId"] = "no spaces" })), refused},
		{"an action there is not", nil, template(saveTemplateArgs(readyContent(), revised("", "rename"))), refused},
		{"a purpose outside the two", nil, template(saveTemplateArgs(readyContent(), func(a map[string]any) { a["purpose"] = "newsletter" })), refused},
		{"content the rules refuse", nil, template(saveTemplateArgs(content(func(c map[string]any) { c["footer"] = "x" }))), refused},
		{"a stale revision", stored, template(saveTemplateArgs(readyContent(), revised("2028-01-01T00:00:00Z", "save"))), refused},
		{"a publication of what was not saved", stored, template(saveTemplateArgs(readyContent(), revised(at, "publish"))), refused},
		{"a publication with an issue", stored, template(saveTemplateArgs(content(func(c map[string]any) { c["htmlBody"] = `<img src="memql-asset:x">` }), revised(at, "publish"))), refused},
		{"a publication with a tag no send fills in", stored, template(saveTemplateArgs(content(func(c map[string]any) { c["subject"] = "Hi {{nickname}}" }), revised(at, "publish"))), refused},
		{"a publication with a recipient link in the subject", stored, template(saveTemplateArgs(content(func(c map[string]any) { c["subject"] = "Leave: {{unsubscribeUrl}}" }), revised(at, "publish"))), refused},
		{"a publication of HTML no footer can be placed in", stored, template(saveTemplateArgs(content(func(c map[string]any) { c["htmlBody"] = "<p>Hi</p><!--" }), revised(at, "publish"))), refused},
		{"another organization's template", func(sw *saveWorld) {
			sw.engine.setRow(storedTemplateRow("t1", "draft", map[string]any{"accountId": "v1:accounts:account:client-b"}))
		}, template(saveTemplateArgs(readyContent(), revised(at, "save"))), refused},
		{"an archive of a template never saved", nil, template(saveTemplateArgs(nil, revised(at, "archive"))), refused},
		{"a template someone else is saving", func(sw *saveWorld) {
			sw.gate.err = fmt.Errorf("%w: lock wait ended", memql.ErrWriteGateBusy)
		}, template(saveTemplateArgs(readyContent())), refused},
		{"an organization that is archived", func(sw *saveWorld) { sw.engine.setAccountStatus("self", "archived") }, template(saveTemplateArgs(readyContent())), refused},
		{"a template the caller may not write", func(sw *saveWorld) {
			sw.capable = func(string, string, string) bool { return false }
		}, template(saveTemplateArgs(readyContent())), forbidden},
		{"a classification of a template with no readable revision", func(sw *saveWorld) {
			sw.engine.setRow(storedTemplateRow("t1", "draft", map[string]any{"createdAt": ""}))
		}, template(saveTemplateArgs(nil, revised(at, "classify"), func(a map[string]any) { a["purpose"] = "transactional" })), nil},
		{"no write coordination", func(sw *saveWorld) { sw.w.hold = nil }, template(saveTemplateArgs(readyContent())), nil},
		{"a gate that fails for another reason", func(sw *saveWorld) { sw.gate.err = errors.New("gate unavailable") }, template(saveTemplateArgs(readyContent())), nil},
		{"a write the engine fails", func(sw *saveWorld) {
			sw.engine.refuse = map[string]error{"createTemplate": errors.New("connection reset")}
		}, template(saveTemplateArgs(readyContent())), nil},

		{"a sender address that is not one mailbox", nil, sender(saveSenderArgs(func(a map[string]any) { a["address"] = "news" })), refused},
		{"another organization's sender", func(sw *saveWorld) {
			sw.engine.setRow(senderRow("news", "client-b", "news@example.test", "Example News", "active"))
		}, sender(saveSenderArgs()), refused},
		{"a sender someone else is saving", func(sw *saveWorld) {
			sw.gate.err = fmt.Errorf("%w: lock wait ended", memql.ErrWriteGateBusy)
		}, sender(saveSenderArgs()), refused},
		{"a sender saved with no right to send", func(sw *saveWorld) {
			sw.capable = func(string, string, string) bool { return false }
		}, sender(saveSenderArgs()), forbidden},

		{"an audience with no name", nil, audience(saveAudienceArgs(func(a map[string]any) { a["name"] = " " })), refused},
		{"another organization's audience", func(sw *saveWorld) {
			sw.engine.setRow(map[string]any{"id": "v1:campaigns:audience:letters", "accountId": "v1:accounts:account:client-b", "name": "Letters", "status": "active"})
		}, audience(saveAudienceArgs()), refused},
		{"an audience saved with no right to send", func(sw *saveWorld) {
			sw.capable = func(string, string, string) bool { return false }
		}, audience(saveAudienceArgs()), forbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newSaveWorld(t)
			if tc.setup != nil {
				tc.setup(sw)
			}
			err := tc.call(sw)
			if err == nil {
				t.Fatal("the call was not refused")
			}
			if errors.Is(err, refused) != (tc.want == refused) || errors.Is(err, forbidden) != (tc.want == forbidden) {
				t.Errorf("%q: refusal %v, permission %v; want %v", err, errors.Is(err, refused), errors.Is(err, forbidden), tc.want)
			}
		})
	}
	if !errors.Is(errTransactionalTemplate, refused) {
		t.Error("the refusal of a transactional template where a list could be mailed is not a refusal")
	}
}

// TestTheirPartIsAskedBeforeEveryLock: the engine asks a builtin's part of the
// caller's session role alone, so a person who holds it in their own
// organization passes it for another's. Each save builtin asks it of the
// organization the call is for before its lock, for every action: the person
// costs no lock and writes nothing, and is told they lack the permission.
func TestTheirPartIsAskedBeforeEveryLock(t *testing.T) {
	// A caller who may do everything in every organization but for one part.
	lacks := func(part string) func(*saveWorld) {
		return func(sw *saveWorld) {
			sw.capable = func(_, verb, resource string) bool { return !(verb == auth.VerbExecute && resource == part) }
		}
	}
	noWriting := lacks(writePart)
	stored := func(sw *saveWorld) {
		noWriting(sw)
		sw.engine.setRow(storedTemplateRow("t1", "draft", nil))
	}
	at := templateStored.Format(time.RFC3339Nano)
	for _, tc := range []struct {
		name  string
		setup func(*saveWorld)
		call  func(*saveWorld) error
	}{
		{"a template save", noWriting, func(sw *saveWorld) error { _, err := sw.save(saveTemplateArgs(readyContent())); return err }},
		{"a template publication", func(sw *saveWorld) {
			noWriting(sw)
			sw.engine.setRow(storedTemplateRow("t1", "draft", map[string]any{"htmlBody": `<p>Old text. <a href="{{unsubscribeUrl}}">Leave</a></p>`}))
		}, func(sw *saveWorld) error {
			content := map[string]any{"subject": "Old subject", "textBody": "Old text.", "htmlBody": `<p>Old text. <a href="{{unsubscribeUrl}}">Leave</a></p>`}
			_, err := sw.save(saveTemplateArgs(content, revised(at, "publish")))
			return err
		}},
		{"a template archive", stored, func(sw *saveWorld) error {
			_, err := sw.save(saveTemplateArgs(nil, revised(at, "archive")))
			return err
		}},
		{"a template restore", func(sw *saveWorld) {
			noWriting(sw)
			sw.engine.setRow(storedTemplateRow("t1", "archived", nil))
		}, func(sw *saveWorld) error {
			_, err := sw.save(saveTemplateArgs(nil, revised(at, "restore")))
			return err
		}},
		{"a template classification", stored, func(sw *saveWorld) error {
			_, err := sw.save(saveTemplateArgs(nil, revised(at, "classify"), func(a map[string]any) { a["purpose"] = "transactional" }))
			return err
		}},
		{"a sender save", lacks(setUpPart), func(sw *saveWorld) error { _, err := sw.saveSender(saveSenderArgs()); return err }},
		{"an audience save", noWriting, func(sw *saveWorld) error { _, err := sw.saveAudience(saveAudienceArgs()); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newSaveWorld(t)
			tc.setup(sw)
			err := tc.call(sw)
			if err == nil || !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Fatalf("error = %v, want a permission the caller does not hold", err)
			}
			if keys, _ := sw.gate.snapshot(); len(keys) != 0 {
				t.Errorf("took the locks %v", keys)
			}
			if writes := sw.engine.writes(); len(writes) != 0 {
				t.Errorf("wrote %d statements: %v", len(writes), writes)
			}
		})
	}
}

// TestATemplateThatARunningSeriesSendsIsItsSendersToChange: a running series
// sends its template as it is now, and waits while it is not published, so every
// change of one is a change of what goes out or of whether it does. Whoever
// writes makes none of them without the right to send. It is asked of a
// newsletter too, which waits while its email is archived, and of a series that
// the writer cannot see. A series that is not on asks nothing: starting it asks
// for that right.
func TestATemplateThatARunningSeriesSendsIsItsSendersToChange(t *testing.T) {
	discoverytest.BothWays(t, testATemplateThatARunningSeriesSendsIsItsSendersToChange)
}

func testATemplateThatARunningSeriesSendsIsItsSendersToChange(t *testing.T) {
	at := templateStored.Format(time.RFC3339Nano)
	sends := func(id, account, status string, more map[string]any) map[string]any {
		return storedJourneyRow(id, account, status, maps.Collect(func(yield func(string, any) bool) {
			if yield("steps", []any{waitStep(map[string]any{"days": 1}), sendStep("hello", "t1", "news")}) {
				maps.All(more)(yield)
			}
		}))
	}
	changes := map[string]struct {
		status string
		args   map[string]any
	}{
		"a save":           {"ready", saveTemplateArgs(readyContent(), revised(at, "save"))},
		"a publication":    {"draft", saveTemplateArgs(readyContent(), revised(at, "publish"))},
		"an archive":       {"ready", saveTemplateArgs(nil, revised(at, "archive"))},
		"a restore":        {"archived", saveTemplateArgs(nil, revised(at, "restore"))},
		"a classification": {"ready", saveTemplateArgs(nil, revised(at, "classify"), transactional)},
	}
	for _, tc := range []struct {
		name    string
		series  map[string]any
		sending bool // the writer may send too
		refused bool
	}{
		{"a running series", sends("j1", "self", "active", nil), false, true},
		{"a running series confirms with it", sends("j1", "self", "active", map[string]any{"steps": []any{confirmStep("ask", "t1", "news")}}), false, true},
		{"a newsletter that is going out", sends("j1", "self", "active", map[string]any{"trigger": map[string]any{"kind": newsletterKind, "audienceId": "letters"}}), false, true},
		{"a running series, and they may send", sends("j1", "self", "active", nil), true, false},
		{"a paused series", sends("j1", "self", "paused", nil), false, false},
		{"a draft", sends("j1", "self", "draft", nil), false, false},
		{"a running series with another template", storedJourneyRow("j1", "self", "active", nil), false, false},
		{"no series", nil, false, false},
	} {
		for name, change := range changes {
			t.Run(tc.name+", "+name, func(t *testing.T) {
				sw := newSaveWorld(t)
				stored := map[string]any{}
				if name == "a publication" {
					stored = readyContent()
				}
				sw.engine.setRow(storedTemplateRow("t1", change.status, stored))
				if tc.series != nil {
					sw.engine.setRow(tc.series)
				}
				sw.capable = func(_, _, resource string) bool { return tc.sending || resource != sendPart }
				_, err := sw.save(change.args)
				if !tc.refused {
					if err != nil || len(sw.engine.writes()) != 1 {
						t.Fatalf("error = %v, %d writes", err, len(sw.engine.writes()))
					}
					return
				}
				if !errors.Is(err, alsoSends(errTemplateRunning)) || !errors.Is(err, memql.ErrCapabilityNotHeld) {
					t.Errorf("error = %v, want %q", err, alsoSends(errTemplateRunning))
				}
				if writes := sw.engine.writes(); len(writes) != 0 {
					t.Errorf("wrote %v", writes)
				}
				for _, scan := range sw.engine.statements("query activeJourneys") {
					if ac, _ := auth.AccessFromContext(scan.ctx); ac == nil || !ac.Synthetic {
						t.Errorf("the series were read as %+v, want the instance", ac)
					}
				}
				if _, held := sw.gate.snapshot(); held != 0 {
					t.Errorf("%d locks still held", held)
				}
			})
		}
	}

	t.Run("a series that cannot be read refuses", func(t *testing.T) {
		sw := newSaveWorld(t)
		sw.engine.setRow(storedTemplateRow("t1", "ready", nil))
		sw.engine.unread = map[string]error{"activeJourneys": errors.New("the database is unreachable")}
		sw.capable = func(_, _, resource string) bool { return resource != sendPart }
		if _, err := sw.save(saveTemplateArgs(readyContent(), revised(at, "save"))); err == nil || errors.Is(err, memql.ErrCapabilityNotHeld) || len(sw.engine.writes()) != 0 {
			t.Errorf("error = %v, %d writes, want the read's failure and none", err, len(sw.engine.writes()))
		}
	})
}

// inviteStore is the review policy's table: template t1 of organization self is
// the one invitations send while on, and failed is what reading it answers.
type inviteStore struct {
	on     bool
	failed error
}

func (s inviteStore) Connect(context.Context) (driver.Conn, error) { return s, nil }
func (s inviteStore) Driver() driver.Driver                        { return nil }
func (s inviteStore) Prepare(string) (driver.Stmt, error)          { return nil, driver.ErrSkip }
func (s inviteStore) Close() error                                 { return nil }
func (s inviteStore) Begin() (driver.Tx, error)                    { return nil, driver.ErrSkip }

func (s inviteStore) QueryContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Rows, error) {
	found := s.on && args[0].Value == "v1:accounts:account:self" && args[1].Value == "t1"
	return &inviteRows{found: found}, s.failed
}

type inviteRows struct{ found, read bool }

func (*inviteRows) Columns() []string { return []string{"exists"} }
func (*inviteRows) Close() error      { return nil }
func (r *inviteRows) Next(row []driver.Value) error {
	if r.read {
		return io.EOF
	}
	row[0], r.read = r.found, true
	return nil
}

// TestATemplateThatInvitationsSendIsItsSendersToChange: a store's review
// invitations send their template as it is now, so while they are on only
// somebody who may send changes it.
func TestATemplateThatInvitationsSendIsItsSendersToChange(t *testing.T) {
	discoverytest.BothWays(t, testATemplateThatInvitationsSendIsItsSendersToChange)
}

func testATemplateThatInvitationsSendIsItsSendersToChange(t *testing.T) {
	t.Setenv("MEMQL_PRODUCT_REVIEWS", "on")
	broken := errors.New("the database is unreachable")
	notTheirs := error(errTemplateInviting)
	if auth.PlacesDecide() {
		notTheirs = memql.ErrCapabilityNotHeld // which names the permission
	}
	for _, tc := range []struct {
		name    string
		store   inviteStore
		sending bool // the writer may send too
		want    error
	}{
		{"invitations on", inviteStore{on: true}, false, notTheirs},
		{"invitations on, and they may send", inviteStore{on: true}, true, nil},
		{"invitations off", inviteStore{}, false, nil},
		{"invitations that cannot be read", inviteStore{failed: broken}, false, broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newSaveWorld(t)
			sw.engine.setRow(storedTemplateRow("t1", "ready", nil))
			db := sql.OpenDB(tc.store)
			defer db.Close()
			sw.w.reviewDB = func() *sql.DB { return db }
			sw.capable = func(_, _, resource string) bool { return tc.sending || resource != sendPart }
			_, err := sw.save(saveTemplateArgs(readyContent(), revised(templateStored.Format(time.RFC3339Nano), "save")))
			writes := 0
			if tc.want == nil {
				writes = 1
			}
			if !errors.Is(err, tc.want) || len(sw.engine.writes()) != writes {
				t.Errorf("error = %v, %d writes, want %v and %d", err, len(sw.engine.writes()), tc.want, writes)
			}
		})
	}
}

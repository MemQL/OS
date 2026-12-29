package campaigns

// store.go -- the Store, through which the app reads and writes its rows, and
// the helpers its readers share.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/num"
	"github.com/MemQL/OS/discovery"
)

// Engine is what the Store needs of the engine: it runs one statement.
type Engine interface {
	Execute(ctx context.Context, query string) (*memql.ExecuteResult, error)
}

// Store issues the domain's named constructs.
type Store struct{ engine Engine }

// NewStore wraps an engine.
func NewStore(e Engine) *Store { return &Store{engine: e} }

// rows runs one query on a fresh read, as the caller, and answers what the
// caller is shown of it (shown).
func (s *Store) rows(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
	res, err := s.query(memql.ContextWithFreshRead(ctx), op, args)
	if err != nil {
		// The catalogue asks through here, and must not take this for "no".
		discovery.NoteReadFailure(ctx, err)
		return nil, err
	}
	return shown(ctx, memql.MaterializeRows(res)), nil
}

// serverRows runs one of the app's server-only queries on a fresh read, with
// internal origin on the context of its one Execute and on nothing else.
func (s *Store) serverRows(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
	res, err := s.query(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(ctx)), op, args)
	if err != nil {
		return nil, err
	}
	return shown(ctx, memql.MaterializeRows(res)), nil
}

// sendReceipt reads one send's receipt as a step's work, fresh, and nil when
// there is none. Its id is made of the owner and the request, so a row under it
// that names another owner, or another organization, than the work's is an error
// and is never taken for none: with none, the email would go out again.
func (s *Store) sendReceipt(ctx context.Context, receiptID string) (map[string]any, error) {
	const read = "campaignSingleSendById"
	res, err := s.query(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(ctx)), read, map[string]any{"receiptId": receiptID})
	if err != nil {
		return nil, err
	}
	rows := memql.MaterializeRows(res)
	if len(rows) == 0 {
		return nil, nil
	}
	w, _ := workOf(ctx)
	if bare(str(rows[0], "ownerUserId")) != bare(w.owner) || !sameOrganization(str(rows[0], "accountId"), w.account) {
		return nil, fmt.Errorf("campaigns: query %s: the receipt names another owner or organization than the send does", read)
	}
	return rows[0], nil
}

// serverPage runs one page of a server-only query, from cursor ("" for the
// first page), and answers the cursor of the next page, "" when no more follow.
// The cursor rides the context, as the engine reads it: a query declares its
// page size, and a cursor spelled into a statement would be a caller's choice
// of where a scan starts.
//
// A full page says more may follow, but the engine names where they start only
// for a sort it can key, so a page that says more follow with no cursor is
// refused: taking it for the last page would cut a scan short. A read of one
// row, such as the newest by a field of the row, goes through serverRows.
func (s *Store) serverPage(ctx context.Context, op string, args map[string]any, cursor string) ([]map[string]any, string, error) {
	ctx = memql.ContextWithCursor(memql.ContextWithFreshRead(ctx), cursor)
	res, err := s.query(auth.ContextWithInternalOrigin(ctx), op, args)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if meta := res.GetMeta(); meta != nil && meta.HasMore {
		if strings.TrimSpace(meta.Cursor) == "" {
			return nil, "", fmt.Errorf("campaigns: query %s: an incomplete page has no continuation cursor", op)
		}
		next = meta.Cursor
	}
	return shown(ctx, memql.MaterializeRows(res)), next, nil
}

// query runs one query. One of the app's own work fails when the engine noted that
// something could not be read (discovery.Unattended). A recipient who was not shown
// would pass for one who left, and their run would end for good. So the step is made
// again.
func (s *Store) query(ctx context.Context, op string, args map[string]any) (*memql.ExecuteResult, error) {
	asked, unread := discovery.Unattended(ctx)
	res, err := s.execute(asked, "query "+op, args)
	if missing := unread(); err == nil && missing != nil {
		return nil, fmt.Errorf("campaigns: query %s: %w", op, missing)
	}
	return res, err
}

// write runs one of the app's mutations with a permit for that mutation, row
// and account, and with internal origin, both on the context of its one Execute
// and on nothing else: a permit that flowed on would let a later write pass as
// the app's. id and account may be bare or canonical. The actor is the
// caller's, untouched; the app's own work is held to what it writes (ofWork).
func (s *Store) write(ctx context.Context, mutation, id, account string, args map[string]any) error {
	args, err := ofWork(ctx, mutation, account, args)
	if err != nil {
		return err
	}
	_, err = s.execute(auth.ContextWithInternalOrigin(context.WithValue(ctx, permitKey{}, permit{mutation: mutation, id: bare(id), account: bare(account)})), "mutation "+mutation, args)
	return err
}

// execute renders one call and runs it. An error names the construct and not
// its arguments, which can carry an address.
func (s *Store) execute(ctx context.Context, construct string, args map[string]any) (*memql.ExecuteResult, error) {
	statement, err := parser.RenderCall(construct, args)
	if err != nil {
		return nil, fmt.Errorf("campaigns: %s: %w", construct, err)
	}
	res, err := s.engine.Execute(ctx, statement)
	if err != nil {
		return nil, fmt.Errorf("campaigns: %s: %w", construct, err)
	}
	return res, nil
}

// asInstance is the context of the instance's own work on one part of the app,
// such as reading the suppression list, under the actor system:campaigns:<part>.
// It is no one organization's, also when it is asked for within work that is
// (forOrganization).
func asInstance(ctx context.Context, part string) (context.Context, error) {
	return memql.ContextAsInstance(context.WithValue(ctx, workKey{}, nil), "system:campaigns:"+part)
}

// asInstanceByPlace is asInstance where places decide, for what a permission covers
// and a row's own rule keeps for the Instance Owner or for whoever sees another app.
// Whoever uses it has asked that permission. Elsewhere the caller goes on as they are.
func asInstanceByPlace(ctx context.Context, part string) (acting context.Context, err error) {
	discovery.ByPlace(func() bool { acting = ctx; return true }, func() bool {
		acting, err = discovery.InstanceFor(context.WithValue(ctx, workKey{}, nil), "system:campaigns:"+part)
		return err == nil
	})
	return acting, err
}

// secretRow is one of the instance's secret rows: its bare id, the value it
// seals, as sealed, and that value's fingerprint. Nothing here opens the
// sealed value: a rotation of the link key copies it, as it is, to another
// name.
type secretRow struct{ ID, EncryptedValue, Fingerprint string }

// secretRows are the instance's secret rows named name, read as the instance
// for part (the rows are the cluster owner's), each once. The secrets are a
// table other apps write too: a raw read may bring related nodes along with
// the match, and a deleted row holds nothing, so neither is a row of the
// secret. The filter is deployables/storefront's secretIDs, as email's copy
// of it is, answering the rows rather than their ids: readiness reads the
// access key row's fingerprint.
func (s *Store) secretRows(ctx context.Context, part, name string) ([]secretRow, error) {
	instance, err := asInstance(ctx, part)
	if err != nil {
		return nil, err
	}
	res, err := s.engine.Execute(instance, "concept==v1:platform:globalSecret&&payload.name=="+parser.QuoteString(name))
	if err != nil {
		return nil, fmt.Errorf("campaigns: the secret %s: %w", name, err)
	}
	const prefix = "v1:platform:globalSecret:"
	seen := map[string]bool{}
	var rows []secretRow
	for _, row := range memql.MaterializeRows(res) {
		id, ok := strings.CutPrefix(strings.TrimSpace(str(row, "id")), prefix)
		if !ok || id == "" || seen[id] || row["deleted"] == true {
			continue
		}
		payload, _ := row["payload"].(map[string]any)
		if payload == nil {
			payload = row
		}
		if strings.TrimSpace(str(payload, "name")) != name || payload["deleted"] == true {
			continue
		}
		seen[id] = true
		rows = append(rows, secretRow{ID: id, EncryptedValue: str(payload, "encryptedValue"), Fingerprint: str(payload, "fingerprint")})
	}
	return rows, nil
}

// accountRef is an account id as the app writes it, canonical. alpha.6 writes
// a person's account id in this form and leaves the instance's as given, so the
// app writes it so itself.
func accountRef(id string) string {
	if strings.TrimSpace(id) == "" {
		return ""
	}
	return "v1:accounts:account:" + bare(id)
}

// bare is an id without its concept: the form a query argument takes, and the
// form two ids are compared in.
func bare(v string) string { return memql.BareShortId(v) }

func str(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

// integer reads a row's numeric field. It saturates out of range: every value
// read through here is a count, and a wrapped negative would read as none.
func integer(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case int:
		return v
	case int64:
		return num.ClampInt64(v)
	case float64:
		return num.ClampFloat64(v)
	case string:
		var n int
		_, _ = fmt.Sscanf(v, "%d", &n)
		return n
	default:
		return 0
	}
}

func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// templateTime is a row's time field, such as its revision (createdAt), as read
// in process or from text.
func templateTime(value any) time.Time {
	if instant, ok := value.(time.Time); ok {
		return instant
	}
	instant, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(value))
	return instant
}

// lockedWriteLimit is how long one write made under a gate's locks is waited
// for. Such a write runs on a context its phase's deadline does not reach
// (detachedWrite), and this keeps the wait from being for ever. It is above the
// request pool's statement timeout, so a single slow statement is ended by the
// server before the wait is, and its answer is read while the locks are still
// held.
//
// IT IS A WAIT, NOT A CANCEL. A write still running when it ends is abandoned by
// its client, which gives the locks back; the server may go on and commit it
// afterwards, beside whichever writer has taken the locks since. That takes a
// write that outlasts the limit without the server ending it: several
// statements, a stalled network, a server that has stopped answering.
var lockedWriteLimit = 10 * time.Second

// detachedWrite makes one write the locks protect, on a context neither the
// phase's deadline nor the caller's cancellation reaches, bounded by
// lockedWriteLimit. A write cut mid-flight is not a write that did not happen:
// its client stops waiting and the server goes on and commits it, after the
// locks were given back. Started, a write is waited for, and in the ordinary
// case it commits while the locks are held; the caller asks before starting it
// whether the phase, and the locks, are still there. The one case that is not
// ordinary is a write still running at lockedWriteLimit: it is reported as
// failed, and it may yet commit.
func detachedWrite(phase context.Context, write func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(phase), lockedWriteLimit)
	defer cancel()
	return write(ctx)
}

// visitorMessage is an error whose text is written for the person at a form. It
// is a type rather than an errors.New because the sentence is capitalised and
// ends with a full stop, which is right for a person and not for an error
// string.
type visitorMessage string

func (m visitorMessage) Error() string { return string(m) }

// Recipient is one address in an audience.
type Recipient struct {
	JoinedAt, ConfirmedAt time.Time
	AudienceID            string
	AccountID             string
	ID                    string
	// CanonicalID is the id as stored, `v1:campaigns:recipient:<short>`, kept
	// beside the bare id for a caller that compares stored ids, such as a read
	// given a list of them.
	CanonicalID        string
	Email              string
	DisplayName        string
	SubscriptionStatus string
	// UnsubscribedAt is when the person left the subscribed state, and Source
	// how the address got here: signup, import or manual.
	UnsubscribedAt time.Time
	Source         string

	// Fields is the recipient's merge data: every column an import carried that
	// was not the address or a display name, verbatim, reachable from a template
	// as {{fields.<key>}}.
	//
	// Enumerable and nothing more. The renderer walks these keys to build a
	// replacer; it never evaluates a path, so a key that is not present leaves
	// its tag in the body as literal text rather than resolving to something.
	// That is the whole reason this is a map rather than an expression context.
	Fields map[string]any
}

// recipientFromRow projects one recipientFull row. Every reader of a recipient
// shares it: two projections would come to disagree about a field, and a merge
// tag would resolve on one path and render empty on the other, with nothing
// anywhere saying why.
func recipientFromRow(r map[string]any) Recipient {
	canonical := str(r, "id")
	fields, _ := r["fields"].(map[string]any)
	return Recipient{
		AccountID:          bare(str(r, "accountId")),
		AudienceID:         bare(str(r, "audienceId")),
		JoinedAt:           templateTime(r["joinedAt"]),
		ConfirmedAt:        templateTime(r["confirmedAt"]),
		ID:                 bare(canonical),
		CanonicalID:        canonical,
		Email:              str(r, "email"),
		DisplayName:        str(r, "displayName"),
		SubscriptionStatus: str(r, "subscriptionStatus"),
		UnsubscribedAt:     templateTime(r["unsubscribedAt"]),
		Source:             str(r, "source"),
		Fields:             fields,
	}
}

func recipientsFromRows(rows []map[string]any) []Recipient {
	out := make([]Recipient, 0, len(rows))
	for _, r := range rows {
		out = append(out, recipientFromRow(r))
	}
	return out
}

// RecipientByID reads one recipient as the caller. A recipient outside the
// caller's authorized organizations is not found, so false means both "no such
// row" and "not yours", which is the right answer for both.
func (s *Store) RecipientByID(ctx context.Context, recipientID string) (Recipient, bool, error) {
	rows, err := s.rows(ctx, "recipientById", map[string]any{"recipientId": recipientID})
	if err != nil || len(rows) == 0 {
		return Recipient{}, false, err
	}
	return recipientFromRow(rows[0]), true, nil
}

// RecipientsInAudienceByDigest returns, as the caller reads them, the
// memberships of one audience that carry the digest of one address (EmailDigest,
// which addRecipient stamps on every recipient it writes as emailDigest), oldest
// first and in any subscription state.
//
// Every match comes back, not the first. A mailbox can hold more than one row
// (a manual add beside an earlier row, a race), one of them can have opted out
// while another has not, and a caller that looked at one row would act for the
// mailbox on the strength of the wrong one. The digest is a key, not proof: a
// caller compares each row's own address before it believes the match, as
// MailboxMembers does.
//
// A full page returns ErrMailboxUndecidable: an opted-out duplicate may follow
// it. A digest of "" matches nothing and is not sent: EmailDigest answers "" for
// an address that cannot be a mailbox.
func (s *Store) RecipientsInAudienceByDigest(ctx context.Context, audienceID, digest string) ([]Recipient, error) {
	if digest == "" {
		return nil, nil
	}
	rows, err := s.rows(ctx, "recipientInAudienceByDigest", map[string]any{"audienceId": audienceID, "emailDigest": digest})
	if err != nil {
		return nil, err
	}
	// This read also runs under a sign-up's lock, so an incomplete answer is
	// refused rather than walked on while the lock is held.
	if len(rows) >= digestWindow {
		return nil, fmt.Errorf("%w: the mailbox filled the digest lookup's %d-row window", ErrMailboxUndecidable, digestWindow)
	}
	return recipientsFromRows(rows), nil
}

// AddRecipient writes one address into an audience, as the caller and on their
// record, or, for the app's own work, on its owner's (ofWork). The account is the
// audience's, which the caller holds, since a mutation body cannot join; it is
// required, and a recipient without one is refused before the engine. A status is
// sent only when one is given: the mutation's default is subscribed.
//
// fields carries every column of an import that was not the address or a
// display name, verbatim. Its keys are quoted in the rendered call, because a
// spreadsheet header is "Company Name" or "2026 spend" far more often than it
// is an identifier.
func (s *Store) AddRecipient(ctx context.Context, recipientID, audienceID, email, displayName, source, accountID, status string, fields map[string]string) error {
	account := accountRef(accountID)
	if account == "" {
		return errors.New("campaigns: a recipient needs its organization")
	}
	args := map[string]any{"recipientId": recipientID, "audienceId": audienceID, "email": email, "accountId": account}
	if status != "" {
		args["subscriptionStatus"] = status
	}
	if displayName != "" {
		args["displayName"] = displayName
	}
	if source != "" {
		args["source"] = source
	}
	if len(fields) > 0 {
		args["fields"] = fields
	}
	return s.write(ctx, "addRecipient", recipientID, accountID, args)
}

// statedAccount is the account the call states (auth.ContextWithCallAccount),
// bare. An update of a recipient names no account of its own, so it is
// permitted in the account the call states, and the guard refuses it on a
// recipient of any other: a caller stating one organization never changes
// another's recipient. A call that states none is refused before anything is
// read or written. The call's account is not an authorization input, and nothing
// here treats it as one: it only narrows. A call stating another account is
// refused by the guard, and nothing is admitted because of what it states.
func statedAccount(ctx context.Context) (string, error) {
	account, ok := auth.CallAccountFromContext(ctx)
	if !ok {
		return "", errors.New("campaigns: the call states no organization for this recipient")
	}
	return account, nil
}

// SetRecipientSubscription sets one recipient's subscription state, in the
// account the call states, as of at when at is not zero.
func (s *Store) SetRecipientSubscription(ctx context.Context, recipientID, status string, at time.Time) error {
	account, err := statedAccount(ctx)
	if err != nil {
		return err
	}
	args := map[string]any{"recipientId": recipientID, "subscriptionStatus": status}
	if !at.IsZero() {
		args["unsubscribedAt"] = at.UTC().Format(time.RFC3339)
	}
	return s.write(ctx, "setRecipientSubscription", recipientID, account, args)
}

// ConfirmRecipient confirms one recipient's subscription, in the account the
// call states, once the mailed token was verified.
func (s *Store) ConfirmRecipient(ctx context.Context, id string, at time.Time) error {
	account, err := statedAccount(ctx)
	if err != nil {
		return err
	}
	return s.write(ctx, "confirmRecipientSubscription", id, account, map[string]any{
		"recipientId": bare(id), "confirmedAt": at.UTC().Format(time.RFC3339Nano),
	})
}

// RejoinRecipient starts a new membership after an explicit renewed opt-in, in
// the account the call states. Its caller holds the recipient's and the
// mailbox's locks and has checked consent.
func (s *Store) RejoinRecipient(ctx context.Context, id, status string, at time.Time) error {
	if status != "pending" && status != "subscribed" {
		return errors.New("invalid renewed subscription status")
	}
	account, err := statedAccount(ctx)
	if err != nil {
		return err
	}
	confirmed := ""
	if status == "subscribed" {
		confirmed = at.UTC().Format(time.RFC3339Nano)
	}
	return s.write(ctx, "restartRecipientMembership", id, account, map[string]any{
		"recipientId": bare(id), "subscriptionStatus": status, "joinedAt": at.UTC().Format(time.RFC3339Nano), "confirmedAt": confirmed,
	})
}

// ConsentRecord is one append-only consent event. AccountID is the
// organization it is for, copied from its recipient's audience by the caller.
type ConsentRecord struct {
	EventID, EmailDigest, Source, Reason, RecipientID, AccountID string
	OccurredAt                                                   time.Time
}

// RecordConsent appends one consent event of the given kind: grant, withdraw or
// suppress. It stays on the record of the caller, or, for the app's own work, of
// the owner of the send or the form the consent belongs to (ofWork).
//
// One method over three mutations rather than three methods, because the
// argument list is identical apart from reason and the kind is a value the
// caller already holds.
func (s *Store) RecordConsent(ctx context.Context, kind string, c ConsentRecord) error {
	mutation, ok := consentMutations[kind]
	if !ok {
		return fmt.Errorf("campaigns: %q is not a consent kind", kind)
	}
	if SuppressReasonRequired(kind, c.Reason) {
		// The mutation declares reason as required, so this would be refused
		// at the engine anyway. Refusing here names the caller instead of the
		// construct, which is what the operator reading the log needs.
		return fmt.Errorf("campaigns: a %q consent event needs a reason", kind)
	}
	args := map[string]any{"eventId": c.EventID, "emailDigest": c.EmailDigest, "source": c.Source}
	if c.Reason != "" {
		args["reason"] = c.Reason
	}
	if c.RecipientID != "" {
		args["recipientId"] = c.RecipientID
	}
	if !c.OccurredAt.IsZero() {
		args["occurredAt"] = c.OccurredAt.UTC().Format(time.RFC3339)
	}
	if account := accountRef(c.AccountID); account != "" {
		args["accountId"] = account
	}
	return s.write(ctx, mutation, c.EventID, c.AccountID, args)
}

// consentMutations maps a kind onto its writer. They are separate mutations
// rather than one taking a kind argument, because each STAMPS its kind -- so a
// caller cannot write an event claiming to be something it is not, and the
// append-only stream stays trustworthy without a validation step. A provider's
// bounce and complaint have no writer here.
var consentMutations = map[string]string{
	ConsentGrant:    "recordConsentGrant",
	ConsentWithdraw: "recordConsentWithdraw",
	ConsentSuppress: "recordConsentSuppress",
}

// Suppression is a row of a do-not-mail list.
type Suppression struct {
	Digest, Reason string
	SuppressedAt   time.Time
}

// SuppressionByDigest asks the list every organization shares about one
// address, as the instance and never as the caller: no organization's
// authority decides whether the list applies to it.
func (s *Store) SuppressionByDigest(ctx context.Context, digest string) (Suppression, bool, error) {
	if digest == "" {
		return Suppression{}, false, nil
	}
	instance, err := asInstance(ctx, "suppression")
	if err != nil {
		return Suppression{}, false, err
	}
	rows, err := s.serverRows(instance, "suppressionByDigest", map[string]any{"emailDigest": digest})
	if err != nil || len(rows) == 0 {
		return Suppression{}, false, err
	}
	r := rows[len(rows)-1]
	return Suppression{Digest: bare(str(r, "id")), Reason: str(r, "reason"), SuppressedAt: parseTime(str(r, "suppressedAt"))}, true, nil
}

// strOr is a row's text field, or fallback when the field is absent or blank:
// for a field whose absence means a value other than the empty string.
func strOr(m map[string]any, key, fallback string) string {
	if v := strings.TrimSpace(str(m, key)); v != "" {
		return v
	}
	return fallback
}

// SenderIdentity is a declared sending mailbox. It holds no secret: the row is
// the owner's statement that the mailbox exists and may be used.
type SenderIdentity struct {
	ID          string
	OwnerUserID string
	Address     string
	FromName    string
	ReplyTo     string
	AccountID   string
	Status      string
	Notes       string
}

// Disabled reports whether this identity has been retired. Retiring is a
// status change and never a delete, because past deliveries name the row.
func (s SenderIdentity) Disabled() bool { return s.Status == "disabled" }

// SenderIdentityByID reads one sending identity as the caller. An identity the
// caller cannot read is one a send refuses to use, which is the same answer as
// it not existing: a send never reaches a mailbox declaration its own owner
// cannot see.
func (s *Store) SenderIdentityByID(ctx context.Context, id string) (SenderIdentity, bool, error) {
	rows, err := s.rows(ctx, "senderIdentityById", map[string]any{"senderIdentityId": bare(id)})
	if err != nil || len(rows) == 0 {
		return SenderIdentity{}, false, err
	}
	r := rows[0]
	return SenderIdentity{
		ID:          bare(str(r, "id")),
		OwnerUserID: bare(str(r, "ownerUserId")),
		Address:     str(r, "address"),
		FromName:    str(r, "fromName"),
		ReplyTo:     str(r, "replyTo"),
		AccountID:   bare(str(r, "accountId")),
		// No default is applied on insert, so an identity row written without
		// a status is active, the value the concept promises. Reading "unknown"
		// as disabled would refuse every send naming it, and terminally.
		Status: strOr(r, "status", "active"),
		Notes:  str(r, "notes"),
	}, true, nil
}

// Template is an organization's email as a send uses it, and where it stands.
type Template struct {
	Name      string
	AccountID string
	ID        string
	Subject   string
	TextBody  string
	HTMLBody  string
	Status    string
	// Revision is the version's createdAt, in UTC: the exact revision a save
	// names.
	Revision string
	// Purpose is "transactional" for a template about one person's own
	// request, which carries no unsubscribe and is never sent to a list;
	// "marketing", or nothing at all, is marketing.
	Purpose string
	// Preheader is the line an inbox shows after the subject, kept so that
	// every part a person sees can be judged.
	Preheader string
}

// Transactional says the template is about one person's own request: it has no
// unsubscribe, so nothing that sends to a list may use it. A template with no
// purpose is marketing.
func (t Template) Transactional() bool { return t.Purpose == purposeTransactional }

// TemplateByID reads a template as the caller.
func (s *Store) TemplateByID(ctx context.Context, id string) (Template, bool, error) {
	rows, err := s.rows(ctx, "templateById", map[string]any{"templateId": bare(id)})
	if err != nil || len(rows) == 0 {
		return Template{}, false, err
	}
	return templateFromRow(rows[0]), true, nil
}

// TemplateAtRevision reads a template as it stood at one revision, as the
// caller: the message a delivery sent. It reports false when the template had
// no version then.
func (s *Store) TemplateAtRevision(ctx context.Context, id string, revision time.Time) (Template, bool, error) {
	rows, err := s.rows(ctx, "templateAtRevision", map[string]any{"templateId": bare(id), "revision": revision.UTC().Format(time.RFC3339Nano)})
	if err != nil || len(rows) == 0 {
		return Template{}, false, err
	}
	return templateFromRow(rows[0]), true, nil
}

// templateFromRow projects one templateFull row.
func templateFromRow(r map[string]any) Template {
	return Template{
		Name:      str(r, "name"),
		AccountID: bare(str(r, "accountId")),
		ID:        bare(str(r, "id")),
		Subject:   str(r, "subject"),
		TextBody:  str(r, "textBody"),
		HTMLBody:  str(r, "htmlBody"),
		Status:    str(r, "status"),
		Revision:  templateTime(r["createdAt"]).UTC().Format(time.RFC3339Nano),
		Purpose:   str(r, "purpose"),
		Preheader: str(r, "preheader"),
	}
}

// Audience is a list an organization mails.
type Audience struct{ ID, AccountID, Name, Description, Status, Confirmation string }

// AudienceByID reads one audience as the caller.
func (s *Store) AudienceByID(ctx context.Context, id string) (Audience, bool, error) {
	rows, err := s.rows(ctx, "audienceById", map[string]any{"audienceId": bare(id)})
	if err != nil || len(rows) == 0 {
		return Audience{}, false, err
	}
	r := rows[0]
	return Audience{
		ID: bare(str(r, "id")), AccountID: bare(str(r, "accountId")), Name: str(r, "name"), Description: str(r, "description"),
		Status: str(r, "status"), Confirmation: str(r, "confirmation"),
	}, true, nil
}

// writeLinkKey writes the row of a link key's secret, name, sealed as row
// holds it, over row.ID: an id the instance holds is the row it replaces. It
// runs on the context linkKeyOwner gave, since the row is the instance owner's to
// write (@rowAuthz(clusterOwner)), and names who added it.
func (s *Store) writeLinkKey(ctx context.Context, row secretRow, name, addedBy string) error {
	_, err := s.execute(ctx, "mutation setGlobalSecret", map[string]any{
		"id": row.ID, "name": name, "encryptedValue": row.EncryptedValue, "fingerprint": row.Fingerprint,
		"kind": "signing_key", "addedBy": addedBy,
	})
	return err
}

// EmailLinksFor reads the host an organization's email links open on, as the
// instance, fresh: its one row, with bare ids, and false when it has none.
// It says nothing of whether the host still serves the site (linkHost).
func (s *Store) EmailLinksFor(ctx context.Context, accountID string) (EmailLinks, bool, error) {
	instance, err := asInstance(ctx, "links")
	if err != nil {
		return EmailLinks{}, false, err
	}
	rows, err := s.serverRows(instance, "emailLinksForAccount", map[string]any{"accountId": bare(accountID)})
	if err != nil || len(rows) == 0 {
		return EmailLinks{}, false, err
	}
	r := rows[0]
	return EmailLinks{ID: bare(str(r, "id")), AccountID: bare(str(r, "accountId")), SiteID: bare(str(r, "siteId")), Hostname: str(r, "hostname")}, true, nil
}

// booleanOr reads a row's yes-or-no field: a bool as it is, the text true or
// false as it says, and an absent field, or anything else, as fallback. A
// field written before it existed is absent from the row, which is not the
// same answer as false.
func booleanOr(m map[string]any, key string, fallback bool) bool {
	switch v := m[key].(type) {
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true":
			return true
		case "false":
			return false
		}
	}
	return fallback
}

// objectField reads a row's nested object, nil for anything that is not one.
// Nothing is decoded: text that looks like an object is not one.
func objectField(m map[string]any, key string) map[string]any {
	if v, ok := m[key].(map[string]any); ok {
		return v
	}
	return nil
}

// count runs a count query and answers its count, and whether that count is
// only a floor: the engine says atLeast when the rows it counted reached its
// read window. The read is fresh.
func (s *Store) count(ctx context.Context, op string, args map[string]any) (n int, atLeast bool, err error) {
	res, err := s.query(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(ctx)), op, args)
	if err != nil {
		return 0, false, err
	}
	for _, row := range memql.MaterializeRows(res) {
		if _, ok := row["count"]; ok {
			atLeast, _ = row["atLeast"].(bool)
			return integer(row, "count"), atLeast, nil
		}
	}
	return 0, false, fmt.Errorf("campaigns: query %s answered no count", op)
}

// RosterPage reads one page of an audience's people, oldest first, in every
// subscription state, and the cursor of the next page, "" after the last.
func (s *Store) RosterPage(ctx context.Context, audienceID, cursor string) ([]Recipient, string, error) {
	rows, next, err := s.serverPage(ctx, "audienceRosterForSend", map[string]any{"audienceId": bare(audienceID)}, cursor)
	if err != nil {
		return nil, "", err
	}
	return recipientsFromRows(rows), next, nil
}

// RosterSize is how many people an audience holds, exactly: its count, and
// where the count is only a floor, the length of a walk of the whole roster.
// A floor would let an audience past its ceiling.
func (s *Store) RosterSize(ctx context.Context, audienceID string) (int, error) {
	n, atLeast, err := s.count(ctx, "audienceRosterSize", map[string]any{"audienceId": bare(audienceID)})
	if err != nil || !atLeast {
		return n, err
	}
	total, cursor := 0, ""
	seen := map[string]bool{}
	for {
		page, next, err := s.RosterPage(ctx, audienceID, cursor)
		if err != nil {
			return 0, err
		}
		total += len(page)
		if next == "" {
			return total, nil
		}
		if seen[next] {
			return 0, errors.New("campaigns: audience count pagination repeated a cursor")
		}
		seen[next] = true
		cursor = next
	}
}

// Delivery is what became of one step's email to one person: a row of the
// ledger, under the request the step sent it under. Status is sent, failed or
// skipped; SkipReason says why it was skipped, and LastError what the sender
// said of a failure.
type Delivery struct {
	RequestID, RecipientID, Email, AccountID       string
	TemplateID, TemplateRevision, SenderIdentityID string
	JourneyID, Status, SkipReason, LastError       string
	Attempts                                       int
	SentAt                                         time.Time
}

// RecordDelivery writes one delivery row as the caller, whom the row keeps as
// its writer: the owner the step sends for. Its id is the one the mutation
// derives from the request and the person (singleDeliveryRowID), which is the
// write's permit. The organization is written canonical, a field that is not
// set is not written, and the sender's error is cut to lastErrorCap.
func (s *Store) RecordDelivery(ctx context.Context, d Delivery) error {
	args := map[string]any{
		"requestId": d.RequestID, "recipientId": bare(d.RecipientID), "email": d.Email, "status": d.Status,
		"attempts": d.Attempts, "accountId": accountRef(d.AccountID),
	}
	for key, value := range map[string]string{
		"templateId": bare(d.TemplateID), "templateRevision": d.TemplateRevision, "senderIdentityId": bare(d.SenderIdentityID),
		"skipReason": d.SkipReason, "lastError": truncateError(d.LastError), "journeyId": bare(d.JourneyID),
	} {
		if value != "" {
			args[key] = value
		}
	}
	if !d.SentAt.IsZero() {
		args["sentAt"] = d.SentAt.UTC().Format(time.RFC3339Nano)
	}
	return s.write(ctx, "recordCampaignDelivery", singleDeliveryRowID(d.RequestID, d.RecipientID), d.AccountID, args)
}

// lastErrorCap is the most bytes of a sender's error a delivery row keeps.
const lastErrorCap = 4096

// truncateError is a sender's error as a delivery row keeps it: each NUL
// replaced, since a row's text cannot hold one and the write that fails would
// be the one recording the failure, then cut to lastErrorCap, never inside a
// character.
func truncateError(msg string) string {
	msg = strings.ReplaceAll(msg, "\x00", "\uFFFD")
	if len(msg) <= lastErrorCap {
		return msg
	}
	cut := lastErrorCap
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut]
}

// AccountName is an organization's name, read as the instance, fresh: what
// {{accountName}} says, and who the footer names when the sender has no name.
// An organization that does not resolve answers "", so the tag renders empty
// and the send goes on.
func (s *Store) AccountName(ctx context.Context, accountID string) (string, error) {
	if strings.TrimSpace(accountID) == "" {
		return "", nil
	}
	instance, err := asInstance(ctx, "accounts")
	if err != nil {
		return "", err
	}
	rows, err := s.rows(instance, "clientAccountById", map[string]any{"accountId": accountRef(accountID)})
	if err != nil || len(rows) == 0 {
		return "", err
	}
	return str(rows[0], "name"), nil
}

// providerDelivery reads one delivery row by id as the instance's deliveries
// work, fresh, whoever wrote it: the row a step's settle changes. nil when
// there is none.
func (s *Store) providerDelivery(ctx context.Context, id string) (map[string]any, error) {
	instance, err := asInstance(ctx, "deliveries")
	if err != nil {
		return nil, err
	}
	rows, err := s.serverRows(instance, "providerDeliveryById", map[string]any{"deliveryId": id})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// reportedDeliveryByID reads one delivery row by id as the instance's
// deliveries work, fresh, whoever wrote it: the row a provider's delivery
// report records its outcome on. nil when there is none.
func (s *Store) reportedDeliveryByID(ctx context.Context, id string) (map[string]any, error) {
	instance, err := asInstance(ctx, "deliveries")
	if err != nil {
		return nil, err
	}
	rows, err := s.serverRows(instance, "reportedDeliveryById", map[string]any{"deliveryId": id})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// settleDelivery writes the outcome of one delivery row as the instance's
// deliveries work (settleDeferredSingleSend), with the row's id and
// organization as the permit.
func (s *Store) settleDelivery(ctx context.Context, id, account string, values map[string]any) error {
	instance, err := asInstance(ctx, "deliveries")
	if err != nil {
		return err
	}
	return s.write(instance, "settleDeferredSingleSend", id, account, values)
}

// recordProviderDelivery writes what the provider's delivery reports settled
// of one delivery row as the instance's deliveries work
// (recordProviderDelivery), with the row's id and organization as the permit.
func (s *Store) recordProviderDelivery(ctx context.Context, id, account string, values map[string]any) error {
	instance, err := asInstance(ctx, "deliveries")
	if err != nil {
		return err
	}
	return s.write(instance, "recordProviderDelivery", id, account, values)
}

// consentExists reports whether the consent event of one id is stored, read
// as the caller, fresh: a page writes a grant or a withdraw once, under an id
// its decision derives, and a repeat finds it.
func (s *Store) consentExists(ctx context.Context, eventID string) (bool, error) {
	rows, err := s.rows(ctx, "newsletterConsentById", map[string]any{"eventId": eventID})
	return len(rows) > 0, err
}

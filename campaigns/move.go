package campaigns

// move.go -- campaignMovePerson: whoever may (mayMovePeople) moves one person
// of another instance's newsletter into a site's newsletter, as that instance
// held them: the membership with its status and times, the sign-up with the
// sentence and revision they agreed to, their consent events, an opt-out, and
// their runs of the newsletter's automations at the steps and due times they
// had. The rows take the ids the form and the scan compute
// (newsletterSignupID, newsletterRecipientID, journeyEnrollmentID), so the
// form finds a moved sign-up and the scan a moved run where each looks. A
// person who confirmed after an automation a confirmation starts was turned
// on, but before its scan now looks back from, is enrolled in it besides, as
// the scan would have enrolled them: it can no longer reach them.
//
// Everything is checked before any key. Under the keys C4 and C5 take (the
// automations' whose runs the move may write, the site's, the audience's, the
// person's and the mailbox's) the newsletter and the automations are read
// again, the person is decided again, fresh, and each row is written only once
// the hold says the keys are still held. Nothing the move answers or logs
// names the address, its digest or an id made from them: a refusal names a
// field of the record, and a failure the kind of row it stopped at, logged
// with its class (errorClass).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// movedSubmission is a moved sign-up's submissionId: never minted by the
// server, so no post is mistaken for a retry of the moved sign-up.
const movedSubmission = "moved"

// movedInDoubtReason is what a run says that moved while a send of its step was
// in doubt on the other instance: it moves failed, and is not sent here.
const movedInDoubtReason = "Moved from another instance while a send of this step was in doubt there. Check it there before retrying."

// movePhase is the most a move spends under its keys, as signupLockedPhase is
// a sign-up's: past it no write starts, so no hold lives long enough for the
// engine to log its keys. A variable only so a test can shorten it.
var movePhase = 30 * time.Second

// journeysPage mirrors the paginate of the journeys query, through which a move
// reads an organization's automations: a full page can hide one a confirmation
// starts, so it stops the move, as a full window stops the read of a mailbox
// (digestWindow). Held to the query by a test.
const journeysPage = 50

var (
	errMoveOwner        = forbidden("moving people needs a signed-in instance owner")
	errMoveNoNewsletter = refusal("This site has no newsletter.")
	errMovingBusy       = refusal("Someone else is changing this newsletter. Try again in a moment.")
	errMoveChanged      = refusal("This newsletter changed while the person was moved; run the move again.")
)

// movedPerson is one person as the other instance held them, as its export
// writes them: their membership, the sign-up they made there (nil for a row
// added by hand), their consent events, their opt-out there (nil for none),
// and their runs of the newsletter's automations. Times are RFC 3339, empty
// for none.
type movedPerson struct {
	Email, Status, JoinedAt, ConfirmedAt, UnsubscribedAt string
	Signup                                               *movedSignup
	Consent                                              []movedConsent
	Suppression                                          *movedSuppression
	Runs                                                 []movedRun
}

type movedSignup struct {
	ConsentText     string `json:"consentText"`
	ConsentRevision string `json:"consentRevision"`
	RequestedAt     string `json:"requestedAt"`
	Status          string `json:"status"`
}

// movedConsent is a consent event: grant or withdraw.
type movedConsent struct {
	Kind       string `json:"kind"`
	OccurredAt string `json:"occurredAt"`
}

type movedSuppression struct {
	Reason string `json:"reason"`
	At     string `json:"at"`
}

type movedRun struct {
	JourneyID   string `json:"journeyId"`
	StepID      string `json:"stepId"`
	Status      string `json:"status"`
	NextAt      string `json:"nextAt"`
	ExitReason  string `json:"exitReason"`
	EnrolledAt  string `json:"enrolledAt"`
	TriggeredAt string `json:"triggeredAt"`
	CompletedAt string `json:"completedAt"`
	StepIndex   int    `json:"stepIndex"`
	Attempts    int    `json:"attempts"`
	InDoubt     bool   `json:"inDoubt"`
}

// moveCounts is what a move wrote of the record, or would: the rows of each
// kind, the runs among them still open and in doubt, whether an opt-out made
// there moved onto rows here, and whether the record's status differs from the
// person's row here for something done there since.
type moveCounts struct{ Recipients, Signups, Consents, Suppressions, Runs, Open, InDoubt, OptOuts, Differs int }

// The values a record's fields take.
var (
	movedStatuses     = []string{"subscribed", "pending", "unsubscribed", "bounced", "complained"}
	movedSignupStates = []string{"pending", "none", "suppressed", "blocked"}
	movedReasons      = []string{"unsubscribed", "hard_bounce", "complaint", "manual"}
	movedRunStates    = []string{"active", "waiting", "completed", "exited", "failed"}
)

// optedOutStatus reports whether a person in status left the newsletter.
func optedOutStatus(status string) bool {
	return status == "unsubscribed" || status == "bounced" || status == "complained"
}

// openRun reports whether a run in status still has a step to take.
func openRun(status string) bool { return status == "active" || status == "waiting" }

// parseMovedPerson reads the call's person: a JSON round trip, each object
// read on its own, so that a refusal names the path of what failed and never
// the record's own words. A field the record should not have is refused, and a
// sign-up or a suppression of null is none.
func parseMovedPerson(raw any) (movedPerson, error) {
	var record struct {
		Email          string            `json:"email"`
		Status         string            `json:"status"`
		JoinedAt       string            `json:"joinedAt"`
		ConfirmedAt    string            `json:"confirmedAt"`
		UnsubscribedAt string            `json:"unsubscribedAt"`
		Signup         json.RawMessage   `json:"signup"`
		Consent        []json.RawMessage `json:"consent"`
		Suppression    json.RawMessage   `json:"suppression"`
		Runs           []json.RawMessage `json:"runs"`
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return movedPerson{}, refusal("person does not read")
	}
	if err := decodeMoved(data, "person", &record); err != nil {
		return movedPerson{}, err
	}
	p := movedPerson{Email: record.Email, Status: record.Status, JoinedAt: record.JoinedAt, ConfirmedAt: record.ConfirmedAt, UnsubscribedAt: record.UnsubscribedAt}
	if err := decodeMoved(record.Signup, "person.signup", &p.Signup); err != nil {
		return movedPerson{}, err
	}
	if err := decodeMoved(record.Suppression, "person.suppression", &p.Suppression); err != nil {
		return movedPerson{}, err
	}
	p.Consent = make([]movedConsent, len(record.Consent))
	for i, consent := range record.Consent {
		if err := decodeMoved(consent, fmt.Sprintf("person.consent[%d]", i), &p.Consent[i]); err != nil {
			return movedPerson{}, err
		}
	}
	p.Runs = make([]movedRun, len(record.Runs))
	for i, run := range record.Runs {
		if err := decodeMoved(run, fmt.Sprintf("person.runs[%d]", i), &p.Runs[i]); err != nil {
			return movedPerson{}, err
		}
	}
	if err := p.check(); err != nil {
		return movedPerson{}, err
	}
	return p, nil
}

// decodeMoved reads data, the value of the record at path, into out, and an
// absent value as none. A value that does not read is refused by its path: a
// type error adds the name of the field of out it met, one of out's own; any
// other error, an unknown field among them, can quote the record, and adds
// nothing.
func decodeMoved(data []byte, path string, out any) error {
	if len(data) == 0 {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		var typed *json.UnmarshalTypeError
		if errors.As(err, &typed) && typed.Field != "" {
			path += "." + typed.Field
		}
		return refusal(path + " does not read")
	}
	return nil
}

// movedTime reports whether a time of the record reads: RFC 3339, or empty
// where it is not required.
func movedTime(value string, required bool) bool {
	if value == "" {
		return !required
	}
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}

// check holds the record to what a person moved must be, and refuses the
// first field that is not by its path: an address; a status; a join time not
// after now; the time a person who left left; a sign-up's sentence, revision,
// time and status; each consent event's kind and time; a suppression's
// reason and time; and each run's automation (one run of each), status, step
// index, attempts and times, with a due time for one still open.
func (p movedPerson) check() error {
	refuse := func(path string) error { return refusal(path + " does not read") }
	switch {
	case NormalizeEmail(p.Email) == "":
		return refuse("person.email")
	case !slices.Contains(movedStatuses, p.Status):
		return refuse("person.status")
	case !movedTime(p.JoinedAt, true) || parseTime(p.JoinedAt).After(time.Now()):
		return refuse("person.joinedAt")
	case !movedTime(p.ConfirmedAt, false):
		return refuse("person.confirmedAt")
	case !movedTime(p.UnsubscribedAt, optedOutStatus(p.Status)):
		return refuse("person.unsubscribedAt")
	}
	if s := p.Signup; s != nil {
		switch {
		case strings.TrimSpace(s.ConsentText) == "":
			return refuse("person.signup.consentText")
		case !movedTime(s.ConsentRevision, true):
			return refuse("person.signup.consentRevision")
		case !movedTime(s.RequestedAt, true):
			return refuse("person.signup.requestedAt")
		case !slices.Contains(movedSignupStates, s.Status):
			return refuse("person.signup.status")
		}
	}
	for i, c := range p.Consent {
		path := fmt.Sprintf("person.consent[%d]", i)
		if c.Kind != ConsentGrant && c.Kind != ConsentWithdraw {
			return refuse(path + ".kind")
		}
		if !movedTime(c.OccurredAt, true) {
			return refuse(path + ".occurredAt")
		}
	}
	if s := p.Suppression; s != nil {
		if !slices.Contains(movedReasons, s.Reason) {
			return refuse("person.suppression.reason")
		}
		if !movedTime(s.At, true) {
			return refuse("person.suppression.at")
		}
	}
	journeys := map[string]bool{}
	for i, r := range p.Runs {
		path := fmt.Sprintf("person.runs[%d]", i)
		journey := bare(r.JourneyID)
		switch {
		case !templateIDPattern.MatchString(journey) || journeys[journey]:
			return refuse(path + ".journeyId")
		case !slices.Contains(movedRunStates, r.Status):
			return refuse(path + ".status")
		case r.StepIndex < 0:
			return refuse(path + ".stepIndex")
		case r.Attempts < 0:
			return refuse(path + ".attempts")
		case !movedTime(r.NextAt, openRun(r.Status)):
			return refuse(path + ".nextAt")
		case !movedTime(r.EnrolledAt, true):
			return refuse(path + ".enrolledAt")
		case !movedTime(r.TriggeredAt, true):
			return refuse(path + ".triggeredAt")
		case !movedTime(r.CompletedAt, false):
			return refuse(path + ".completedAt")
		}
		journeys[journey] = true
	}
	return nil
}

// movedStamp is a time of the record as a write gives it, in UTC; "" for none.
func movedStamp(value string) string {
	if value == "" {
		return ""
	}
	return parseTime(value).Format(time.RFC3339Nano)
}

// laterThan reports whether a is later than b by a microsecond or more: a time
// the instance stores may read back cut to the microsecond, and two times
// closer than that are one instant as it keeps them.
func laterThan(a, b time.Time) bool { return a.Sub(b) >= time.Microsecond }

// latest is the latest of times.
func latest(times ...time.Time) time.Time { return slices.MaxFunc(times, time.Time.Compare) }

// movedConsentID is the id of a consent event moved onto the person
// recipientID: its kind and when it happened there, so a second move finds it.
func movedConsentID(recipientID, kind string, at time.Time) string {
	return sha256Hex("moved-consent\x00" + bare(recipientID) + "\x00" + kind + "\x00" + at.UTC().Format(time.RFC3339Nano))
}

// personMove is one person's move as it goes: the record, the newsletter it
// moves into, the automations its runs name and those a confirmation starts,
// as last read, the ids the person takes there, and whether it has written a
// row yet.
type personMove struct {
	w                     *Worker
	p                     movedPerson
	site                  string                    // bare
	address               string                    // the record's, normalized
	binding               map[string]any            // newsletterForSite
	account, audience     string                    // the binding's, bare
	journeys              map[string]map[string]any // journeyFull, by bare id
	confirmed             []journeyRow              // the automations a confirmation starts that take runs
	signupID, recipientID string
	wrote                 bool
}

// mayMovePeople says whether the caller is somebody who can move people: a
// signed-in instance owner, as storefrontOwner asks, or where places decide
// anybody who is signed in, of whom the set-up part is then asked.
func mayMovePeople(ctx context.Context) bool {
	ac, ok := auth.AccessFromContext(ctx)
	return ok && ac != nil && !ac.Synthetic && strings.TrimSpace(ac.UserId) != "" &&
		discovery.ByPlace(ac.IsClusterOwner, func() bool { return true })
}

// handleMovePerson is campaignMovePerson. In order: the caller must be somebody
// who can move people (mayMovePeople), before anything is read;
// the record must read; the site must have a newsletter, in whose
// organization the caller may send and set email up; each run must be of an
// automation of the newsletter that takes runs, an open one at its step; and
// the automations a confirmation starts are read. Then the person is decided,
// fresh, and a dry run answers. The move takes its keys in one hold, and
// within movePhase reads the newsletter and the automations again, stops if
// the automations whose keys it holds are no longer those whose runs it may
// write, decides again and writes.
func (w *Worker) handleMovePerson(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	if !mayMovePeople(ctx) {
		return nil, discovery.Refusal(errMoveOwner, "campaigns/set-up")
	}
	p, err := parseMovedPerson(args["person"])
	if err != nil {
		return nil, err
	}
	m := &personMove{w: w, p: p, site: bare(argString(args, "siteId")), address: NormalizeEmail(p.Email)}
	if !templateIDPattern.MatchString(m.site) {
		return nil, errMoveNoNewsletter
	}
	if w.hold == nil {
		return nil, errors.New("campaigns: write coordination is unavailable")
	}
	ctx = memql.ContextWithFreshRead(ctx)
	if err := m.readNewsletter(ctx); err != nil {
		return nil, err
	}
	setUp := func(ctx context.Context, account string) error { return w.requirePart(ctx, account, setUpPart) }
	for _, require := range []func(context.Context, string) error{w.requireOrganization, w.requireSendAuthority, setUp} {
		if err := require(ctx, m.account); err != nil {
			return nil, m.moveFailed("organization", err)
		}
	}
	if err := m.readAutomations(ctx); err != nil {
		return nil, err
	}
	sees, err := w.seesPeople(ctx, m.account)
	if err != nil {
		return nil, m.moveFailed("organization", err)
	}
	d, err := m.decide(ctx)
	if err != nil {
		return nil, err
	}
	if dryRun, _ := args["dryRun"].(bool); dryRun {
		return d.answer(sees)
	}

	// The keys, taken directly: a gate that cannot take one would log it, and
	// two of them are made from the address.
	keys := m.keys()
	hold, err := w.hold(context.WithoutCancel(ctx), keys...)
	if errors.Is(err, memql.ErrWriteGateBusy) {
		return nil, errMovingBusy
	}
	if err != nil {
		return nil, m.moveFailed("keys", err)
	}
	defer hold.Release()
	phase, end := context.WithTimeout(ctx, movePhase)
	defer end()
	decided := m.binding
	if err := m.readNewsletter(phase); errors.Is(err, errMoveNoNewsletter) {
		return nil, errMoveChanged
	} else if err != nil {
		return nil, err
	}
	if !sameMoveNewsletter(decided, m.binding) {
		return nil, errMoveChanged
	}
	if err := m.readAutomations(phase); err != nil {
		return nil, err
	}
	if !slices.Equal(keys, m.keys()) {
		return nil, errMoveChanged
	}
	if d, err = m.decide(phase); err != nil {
		return nil, err
	}
	if err := m.write(phase, hold, d); err != nil {
		return nil, err
	}
	return d.answer(sees)
}

// moveFailed answers err, met at the row of kind. The app's own refusals say
// what the caller can do, and are answered as they are. Anything else stops
// the move with a sentence that names the row alone and says whether the move
// wrote anything before it: a failed read, and any failure of a dry run, come
// before any write. The node's log names that row, the failure's class and
// whether the move wrote anything: the failure's own text can carry the
// address, or a statement that does.
func (m *personMove) moveFailed(kind string, err error) error {
	switch err.(type) {
	case refusal, forbidden:
		return err
	}
	if m.w.logger != nil {
		m.w.logger.Warn("campaigns: moving a person stopped", "row", kind, "error", errorClass(err), "wrote", m.wrote)
	}
	if !m.wrote {
		return errors.New("campaigns: moving a person stopped at its " + kind + "; nothing is written")
	}
	return errors.New("campaigns: moving a person stopped at its " + kind + "; what came before it is written, nothing after it")
}

// readNewsletter reads the site's newsletter as the caller, fresh: the
// organization, the audience and the owner the person's rows are written for.
// A site with none, or a binding with no audience or owner, has no newsletter
// to move into.
func (m *personMove) readNewsletter(ctx context.Context) error {
	row, err := m.w.newsletterRow(ctx, "newsletterForSite", "siteId", m.site)
	if err != nil {
		return m.moveFailed("newsletter", err)
	}
	m.binding, m.account, m.audience = row, bare(str(row, "accountId")), bare(str(row, "audienceId"))
	if row == nil || m.account == "" || m.audience == "" || strings.TrimSpace(str(row, "ownerUserId")) == "" {
		return errMoveNoNewsletter
	}
	m.signupID = newsletterSignupID(m.audience, m.address)
	m.recipientID = newsletterRecipientID(m.signupID)
	return nil
}

// sameMoveNewsletter reports whether the binding read again under the keys is
// the one the move decided on: the same binding, organization, audience and
// owner, at the same revision, so the sign-up names the store in force.
func sameMoveNewsletter(decided, now map[string]any) bool {
	for _, key := range []string{"id", "accountId", "audienceId", "ownerUserId"} {
		if bare(str(decided, key)) != bare(str(now, key)) {
			return false
		}
	}
	return templateTime(decided["createdAt"]).Equal(templateTime(now["createdAt"]))
}

// readAutomations reads, as the caller and fresh, the automation each run
// names, and holds the run to it: an automation of the newsletter's
// organization, started by its audience, with an owner on whose record its runs go,
// that takes runs (draft, paused or active); and an open run at the step its
// index names there. Then, of the organization's automations, it keeps those a
// confirmation in the audience starts that C4's scan runs once they are on:
// turned on once, active or paused, with an owner and steps. A full page of
// them stops the move (journeysPage).
func (m *personMove) readAutomations(ctx context.Context) error {
	m.journeys = map[string]map[string]any{}
	for i, run := range m.p.Runs {
		id, path := bare(run.JourneyID), fmt.Sprintf("person.runs[%d]", i)
		row, err := m.w.journeyByID(ctx, id)
		if err != nil {
			return m.moveFailed("automation", err)
		}
		var j journeyRow
		if row != nil {
			if j, err = journeyFromRow(row); err != nil {
				return m.moveFailed("automation", err)
			}
		}
		if row == nil || j.newsletter() || j.OwnerUserID == "" || !sameOrganization(j.AccountID, m.account) || bare(j.Trigger.AudienceID) != m.audience ||
			(j.Status != "draft" && j.Status != "paused" && j.Status != "active") {
			return refusal(path + ".journeyId names no automation of this newsletter that takes runs")
		}
		if openRun(run.Status) && (run.StepIndex >= len(j.Steps) || j.Steps[run.StepIndex].ID != run.StepID) {
			return refusal(path + ".stepId is not that automation's step at stepIndex")
		}
		m.journeys[id] = row
	}
	rows, err := m.w.store.rows(ctx, "journeys", map[string]any{"accountId": m.account})
	if err == nil && len(rows) >= journeysPage {
		err = errors.New("campaigns: the organization's automations fill a page")
	}
	if err != nil {
		return m.moveFailed("automation", err)
	}
	m.confirmed = nil
	for _, row := range rows {
		j, err := journeyFromRow(row)
		if err != nil {
			return m.moveFailed("automation", err)
		}
		if j.Trigger.Kind != "confirmed" || bare(j.Trigger.AudienceID) != m.audience || (j.Status != "active" && j.Status != "paused") ||
			j.ActivatedAt.IsZero() || j.OwnerUserID == "" || len(j.Steps) == 0 {
			continue
		}
		m.journeys[j.ID] = row
		m.confirmed = append(m.confirmed, j)
	}
	return nil
}

// keys are the move's keys in the order it takes them: the automations' whose
// runs it may write (each its record names and each a confirmation starts),
// by bare id, then the site's, the audience's, the person's and the mailbox's.
// C4's step and retry and C6's nudge take an automation's before a person's;
// C4's enrollment and an owner's change of an automation, that one alone; C5's
// sign-up the site's and the audience's, its renewal those, the person's and
// the mailbox's; and C6's pages a person's before the mailbox's. None of them
// takes a second automation's, so no order among them cycles with this one.
// Holding the automations' keeps C4's enrollment from running between the
// person's write and their runs'.
func (m *personMove) keys() []string {
	var keys []string
	for _, id := range slices.Sorted(maps.Keys(m.journeys)) {
		keys = append(keys, journeyLock(id))
	}
	return append(keys, newsletterLock("site", m.site), newsletterLock("audience", m.audience), recipientLock(m.recipientID), mailboxLock(m.account, m.address))
}

// moveConsent is a consent event a move writes: about whom, its kind and time,
// and on whose record it goes.
type moveConsent struct {
	recipient, kind, owner string
	at                     time.Time
}

type confirmationWait struct {
	run     map[string]any
	journey journeyRow
}

func sameMoveInstant(a, b time.Time) bool {
	return !laterThan(a, b) && !laterThan(b, a)
}

// A late confirmation belongs only to the exact pending import, including
// the original sign-up and consent terms. Check the event time, not the
// replay time. A retry after the status write may still owe a waiting step.
func (m *personMove) lateConfirmation(ctx context.Context, own, signup map[string]any) (bool, error) {
	p, s := m.p, m.p.Signup
	joined, confirmed := parseTime(p.JoinedAt), parseTime(p.ConfirmedAt)
	digest := EmailDigest(m.address)
	if own == nil || signup == nil || s == nil || p.Status != "subscribed" || p.UnsubscribedAt != "" || p.Suppression != nil ||
		!confirmed.After(joined) || !confirmed.Before(joined.Add(confirmLinkLifetime)) || confirmed.After(m.w.nowUTC()) ||
		!templateTime(own["unsubscribedAt"]).IsZero() || str(own, "emailDigest") != digest {
		return false, nil
	}
	if bare(str(signup, "newsletterId")) != bare(str(m.binding, "id")) || bare(str(signup, "storeId")) != bare(str(m.binding, "storeId")) ||
		(s.Status != "none" && s.Status != "pending") || str(signup, "status") != s.Status || str(signup, "submissionId") != movedSubmission ||
		bare(str(signup, "recipientId")) != m.recipientID || str(signup, "emailDigest") != digest ||
		bare(str(signup, "audienceId")) != m.audience || bare(str(signup, "siteId")) != m.site ||
		!sameOrganization(str(signup, "accountId"), m.account) || str(signup, "consentText") != s.ConsentText ||
		!sameMoveInstant(templateTime(signup["requestedAt"]), parseTime(s.RequestedAt)) ||
		!sameMoveInstant(templateTime(signup["consentRevision"]), parseTime(s.ConsentRevision)) {
		return false, nil
	}
	existing := templateTime(own["confirmedAt"])
	switch str(own, "subscriptionStatus") {
	case "pending":
		if !existing.IsZero() {
			return false, nil
		}
	case "subscribed":
		if !sameMoveInstant(existing, confirmed) {
			return false, nil
		}
	default:
		return false, nil
	}
	granted := false
	for _, c := range p.Consent {
		at := parseTime(c.OccurredAt)
		if c.Kind == ConsentWithdraw && !at.Before(joined) {
			return false, nil
		}
		if c.Kind == ConsentGrant && !at.Before(joined) && !at.After(confirmed) {
			granted = true
		}
	}
	if !granted {
		return false, nil
	}
	_, blocked, err := m.w.store.SuppressionForSend(ctx, m.account, digest)
	return !blocked, err
}

// moveDecision is what a move writes, and what it answers.
type moveDecision struct {
	outcome string
	counts  moveCounts
	// own is the person's own row here, moved before; nil when it is not here.
	own       map[string]any
	confirmAt time.Time
	resume    []confirmationWait
	// suppress is the reason of the organization's opt-out the move writes,
	// "" for none.
	suppress string
	signup   bool
	consents []moveConsent
	runs     []movedRun
	// enroll are the automations a confirmation starts that the person enters
	// at their first step, as C4's enrollment enters people.
	enroll []journeyRow
	// optOut are the rows here the record's opt-out moves onto, at optedOutAt,
	// each left in optedOutAs.
	optOut     []map[string]any
	optedOutAt time.Time
	optedOutAs string
}

// decide reads, fresh and as the caller (where places decide as the instance, for the
// caller may not be shown the people), what the newsletter holds of the
// mailbox -- its rows in the audience, each read again by its id, the sign-up
// under the record's id, the organization's opt-out of the address -- and
// decides what the move writes:
//
//   - nothing here, no row and no sign-up: every row of the record, moved;
//   - the person's own row, moved before (their id, source import), whatever
//     else is here: what of the record is still missing, completed, else
//     unchanged. Their runs move only while the row's join time is the
//     record's: a membership started again here is newer. An exact pending
//     import may receive a later confirmation with its grant (lateConfirmation);
//   - any other row, or a sign-up with no row: nothing, present.
//
// In the first two, the person also enters each automation a confirmation
// starts, at its first step, as C4's scan would have entered them had its
// look-back reached their confirmation: when the person as stored here (or,
// moved now, as the record stores them) is subscribed and not opted out by
// this move, confirmed no earlier than the automation was turned on and before
// its scan now looks back from (enrollSince), so the scan can no longer reach
// them, and holds no run of it under the id the scan computes, neither moving
// nor here. That run is counted among the runs, open. A person the scan still
// reaches is left to it.
//
// Besides, an opt-out the record made (its status left, or a suppression)
// moves onto each row here that is subscribed or pending and joined before it,
// as C6's unsubscribe writes one: the organization's opt-out unless an
// unlifted one is there, a withdrawal at its time, and the row's status. It is
// counted in optOuts and not among the rows, and the person's own row it
// reaches takes it instead of the record's own withdrawal and opt-out.
func (m *personMove) decide(ctx context.Context) (moveDecision, error) {
	w, p := m.w, m.p
	// The queries of a run show it to the instance owner and the instance alone, and
	// where places decide the caller need not be that owner, nor see who gets the
	// emails. What is read here is of the newsletter and the automations that the
	// caller's own reads named (readNewsletter, readAutomations).
	ctx, err := asInstanceByPlace(ctx, "moves")
	if err != nil {
		return moveDecision{}, m.moveFailed("run", err)
	}
	members, err := w.store.MailboxMembers(ctx, m.audience, m.address)
	if err != nil {
		return moveDecision{}, m.moveFailed("mailbox", err)
	}
	var rows []map[string]any
	for _, member := range members {
		read, err := w.store.rows(ctx, "recipientById", map[string]any{"recipientId": member.ID})
		if err != nil {
			return moveDecision{}, m.moveFailed("mailbox", err)
		}
		rows = append(rows, read...)
	}
	signup, err := w.newsletterRow(ctx, "newsletterSignupById", "signupId", m.signupID)
	if err != nil {
		return moveDecision{}, m.moveFailed("sign-up", err)
	}
	d := moveDecision{outcome: "present"}
	for _, row := range rows {
		if bare(str(row, "id")) == m.recipientID && str(row, "source") == "import" {
			d.own = row
		}
	}
	switch {
	case len(members) == 0 && signup == nil:
		d.outcome = "moved"
	case d.own != nil:
		d.outcome = "unchanged"
	}

	optedOut := optedOutStatus(p.Status) || p.Suppression != nil
	reason := map[string]string{"unsubscribed": "unsubscribed", "bounced": "hard_bounce", "complained": "complaint"}[p.Status]
	var stored map[string]any
	ownReached := false
	if optedOut {
		d.optedOutAt, d.optedOutAs = parseTime(p.UnsubscribedAt), p.Status
		if p.Suppression != nil {
			reason, d.optedOutAt = p.Suppression.Reason, latest(d.optedOutAt, parseTime(p.Suppression.At))
		}
		if !optedOutStatus(p.Status) {
			d.optedOutAs = "unsubscribed"
		}
		if stored, err = w.store.organizationSuppression(ctx, m.account, EmailDigest(m.address)); err != nil {
			return moveDecision{}, m.moveFailed("suppression", err)
		}
		for _, row := range rows {
			status := strOr(row, "subscriptionStatus", "subscribed")
			if (status == "subscribed" || status == "pending") && laterThan(d.optedOutAt, templateTime(row["joinedAt"])) {
				d.optOut = append(d.optOut, row)
				ownReached = ownReached || (d.own != nil && bare(str(row, "id")) == m.recipientID)
			}
		}
	}
	unlifted := stored != nil && str(stored, "liftedAt") == ""
	withdrawn := slices.ContainsFunc(p.Consent, func(c movedConsent) bool {
		return c.Kind == ConsentWithdraw && !parseTime(c.OccurredAt).Before(d.optedOutAt)
	})

	// consent plans one event, once, unless a move wrote it before.
	planned := map[string]bool{}
	consent := func(recipient, kind, owner string, at time.Time, counted bool) error {
		id := movedConsentID(recipient, kind, at)
		if planned[id] {
			return nil
		}
		planned[id] = true
		if d.outcome != "moved" {
			exists, err := w.store.consentExists(ctx, id)
			if err != nil {
				return m.moveFailed("consent", err)
			}
			if exists {
				return nil
			}
		}
		d.consents = append(d.consents, moveConsent{recipient: recipient, kind: kind, owner: owner, at: at})
		if counted {
			d.counts.Consents++
		}
		return nil
	}
	owner := strings.TrimSpace(str(m.binding, "ownerUserId"))
	if d.outcome == "moved" || d.own != nil {
		recordJoined := parseTime(p.JoinedAt)
		joined := recordJoined
		if d.own != nil {
			joined = templateTime(d.own["joinedAt"])
		}
		// The record's own opt-out rows, the organization's opt-out and a
		// withdrawal at its time: a person moved now gets them with the rest of
		// the record. A row moved before gets those still missing, as after a
		// move cut short, while the opt-out came after its membership began and
		// is not one the opt-out of the rows here makes instead.
		ownOptOut := optedOut && (d.own == nil || (!ownReached && laterThan(d.optedOutAt, joined)))
		if d.own == nil {
			d.counts.Recipients = 1
		}
		if ownOptOut && ((d.own == nil && !unlifted) || (d.own != nil && stored == nil)) {
			d.suppress = reason
			d.counts.Suppressions++
		}
		if p.Signup != nil && signup == nil {
			d.signup = true
			d.counts.Signups++
		}
		for _, c := range p.Consent {
			if err := consent(m.recipientID, c.Kind, owner, parseTime(c.OccurredAt), true); err != nil {
				return moveDecision{}, err
			}
		}
		if ownOptOut && !withdrawn {
			if err := consent(m.recipientID, ConsentWithdraw, owner, d.optedOutAt, true); err != nil {
				return moveDecision{}, err
			}
		}
		// The runs are the membership's the record describes: a row whose
		// membership started again here keeps the runs of its own.
		sameMembership := sameMoveInstant(joined, recordJoined)
		reconcile := false
		if sameMembership && len(members) == 1 && !optedOut {
			reconcile, err = m.lateConfirmation(ctx, d.own, signup)
			if err != nil {
				return moveDecision{}, m.moveFailed("suppression", err)
			}
			if reconcile && str(d.own, "subscriptionStatus") == "pending" {
				d.confirmAt = parseTime(p.ConfirmedAt)
			}
		}
		for _, run := range p.Runs {
			if !sameMembership {
				break
			}
			if d.own != nil {
				existing, err := w.store.serverRows(ctx, "journeyEnrollmentById", map[string]any{"enrollmentId": journeyEnrollmentID(run.JourneyID, m.recipientID, joined)})
				if err != nil {
					return moveDecision{}, m.moveFailed("run", err)
				}
				if len(existing) > 0 {
					if reconcile && run.Status == "waiting" && !run.InDoubt {
						current := existing[0]
						j, err := journeyFromRow(m.journeys[bare(run.JourneyID)])
						if err != nil {
							return moveDecision{}, m.moveFailed("automation", err)
						}
						waiting := str(current, "status") == "waiting" && laterThan(templateTime(current["nextAt"]), parseTime(p.ConfirmedAt))
						expired := str(current, "status") == "exited" && str(current, "exitReason") == "not confirmed"
						if (waiting || expired) && bare(str(current, "id")) == journeyEnrollmentID(j.ID, m.recipientID, joined) &&
							j.Steps[run.StepIndex].Kind == "confirm" && str(current, "stepId") == run.StepID &&
							bare(str(current, "ownerUserId")) == j.OwnerUserID && sameOrganization(str(current, "accountId"), m.account) &&
							bare(str(current, "journeyId")) == j.ID && bare(str(current, "recipientId")) == m.recipientID &&
							str(current, "emailDigest") == EmailDigest(m.address) {
							d.resume = append(d.resume, confirmationWait{current, j})
						}
					}
					continue
				}
			}
			d.runs = append(d.runs, run)
			d.counts.Runs++
			switch {
			case run.InDoubt:
				d.counts.InDoubt++
			case openRun(run.Status):
				d.counts.Open++
			}
		}
		// Use the stored membership except for a verified late confirmation.
		status, confirmed := p.Status, parseTime(p.ConfirmedAt)
		if d.own != nil {
			status, confirmed = strOr(d.own, "subscriptionStatus", "subscribed"), templateTime(d.own["confirmedAt"])
		}
		if !d.confirmAt.IsZero() {
			status, confirmed = "subscribed", d.confirmAt
		}
		for _, j := range m.confirmed {
			if status != "subscribed" || ownReached || confirmed.Before(j.ActivatedAt) ||
				(sameMembership && slices.ContainsFunc(p.Runs, func(run movedRun) bool { return bare(run.JourneyID) == j.ID })) {
				continue
			}
			// A person confirmed where the scan still looks is the scan's (C9-F-6a):
			// a run triggered at their confirmation could become the automation's
			// newest, and carry its look-back past someone who confirmed here
			// before them and waits for a pass. A run triggered before the look-back
			// never becomes the newest. The automation's key is held, so no
			// enrollment moves the look-back meanwhile.
			since, err := w.enrollSince(ctx, j)
			if err != nil {
				return moveDecision{}, m.moveFailed("run", err)
			}
			if !confirmed.Before(since) {
				continue
			}
			if d.own != nil {
				existing, err := w.store.serverRows(ctx, "journeyEnrollmentById", map[string]any{"enrollmentId": journeyEnrollmentID(j.ID, m.recipientID, joined)})
				if err != nil {
					return moveDecision{}, m.moveFailed("run", err)
				}
				if len(existing) > 0 {
					continue
				}
			}
			d.enroll = append(d.enroll, j)
			d.counts.Runs++
			d.counts.Open++
		}
	}
	if len(d.optOut) > 0 {
		d.counts.OptOuts = 1
		if !unlifted && d.suppress == "" {
			d.suppress = reason
		}
		for _, row := range d.optOut {
			id := bare(str(row, "id"))
			// The person's own row takes the record's own withdrawal instead,
			// when it holds one since the opt-out.
			if d.own != nil && id == m.recipientID && withdrawn {
				continue
			}
			if err := consent(id, ConsentWithdraw, strings.TrimSpace(str(row, "ownerUserId")), d.optedOutAt, false); err != nil {
				return moveDecision{}, err
			}
		}
	}
	if d.outcome == "unchanged" && (!d.confirmAt.IsZero() || len(d.resume)+d.counts.Signups+d.counts.Consents+d.counts.Suppressions+d.counts.Runs > 0) {
		d.outcome = "completed"
	}
	// A status that differs counts only when the record's newest time is later
	// than the row's: a later row is something done here, which moves nothing.
	if d.own != nil {
		status := strOr(d.own, "subscriptionStatus", "subscribed")
		newest := latest(templateTime(d.own["joinedAt"]), templateTime(d.own["confirmedAt"]), templateTime(d.own["unsubscribedAt"]))
		if ownReached {
			status, newest = d.optedOutAs, latest(newest, d.optedOutAt)
		}
		if d.confirmAt.IsZero() && status != p.Status && laterThan(latest(parseTime(p.JoinedAt), parseTime(p.ConfirmedAt), parseTime(p.UnsubscribedAt)), newest) {
			d.counts.Differs = 1
		}
	}
	return d, nil
}

// write makes what d decided, in its order, each write only once the hold says
// the keys are still held, and on a context the phase's end does not cut
// (lockedWrite, and pageGateEngine's store for the rest): the organization's
// opt-out first, as the instance, so nothing here holds the person
// unprotected; then, as the app's own work for the organization
// (forOrganization), the person, on the newsletter's owner's record, read back,
// fresh, for the join time and digest the instance stored; the sign-up and the
// consent events; the runs, on each automation's owner's record, under the ids
// the scan computes from the stored join time, first each a confirmation starts,
// with C4's enrollment, at the confirmation the instance stored, then the
// record's; then the status of each row the opt-out reaches. At the first
// failure the move stops, saying whether a write before it was made (m.wrote).
func (m *personMove) write(phase context.Context, hold gateHold, d moveDecision) error {
	w, p := m.w, m.p
	held := NewStore(pageGateEngine{Engine: w.store.engine, hold: hold})
	owner := forOrganization(phase, "moves", str(m.binding, "ownerUserId"), m.account)
	digest := EmailDigest(m.address)
	if d.suppress != "" {
		if err := held.RecordOrganizationSuppression(phase, m.account, digest, d.suppress, EmailDomain(m.address), "moved"); err != nil {
			return m.moveFailed("suppression", err)
		}
		m.wrote = true
	}
	// The person is written before their sign-up, consent and runs. A move cut
	// short after this write and before their runs leaves the person to C4's
	// scan, which enrolls them afresh unless the newsletter's automations are
	// paused: so moves are run with the automations paused, and a stopped move
	// is run again before they are turned on.
	person := d.own
	if d.outcome == "moved" {
		values := map[string]any{
			"recipientId": m.recipientID, "audienceId": m.audience, "accountId": accountRef(m.account), "email": p.Email,
			"subscriptionStatus": p.Status, "joinedAt": movedStamp(p.JoinedAt),
		}
		for key, value := range map[string]string{"confirmedAt": movedStamp(p.ConfirmedAt), "unsubscribedAt": movedStamp(p.UnsubscribedAt)} {
			if value != "" {
				values[key] = value
			}
		}
		if err := held.write(owner, "moveRecipient", m.recipientID, m.account, values); err != nil {
			return m.moveFailed("recipient", err)
		}
		m.wrote = true
		reading, err := asInstanceByPlace(phase, "moves")
		if err != nil {
			return m.moveFailed("recipient", err)
		}
		rows, err := w.store.rows(reading, "recipientById", map[string]any{"recipientId": m.recipientID})
		if err == nil && (len(rows) == 0 || str(rows[0], "emailDigest") == "" || templateTime(rows[0]["joinedAt"]).IsZero()) {
			err = errors.New("campaigns: a moved person does not read back")
		}
		if err != nil {
			return m.moveFailed("recipient", err)
		}
		person = rows[0]
	}
	if d.signup {
		s := p.Signup
		if err := held.write(owner, "recordNewsletterSignup", m.signupID, m.account, map[string]any{
			"status": s.Status, "signupId": m.signupID, "newsletterId": bare(str(m.binding, "id")), "siteId": m.site,
			"storeId": bare(str(m.binding, "storeId")), "accountId": accountRef(m.account), "audienceId": m.audience,
			"recipientId": m.recipientID, "emailDigest": digest, "email": p.Email, "submissionId": movedSubmission,
			"consentText": s.ConsentText, "consentRevision": movedStamp(s.ConsentRevision), "requestedAt": movedStamp(s.RequestedAt),
		}); err != nil {
			return m.moveFailed("sign-up", err)
		}
		m.wrote = true
	}
	for _, c := range d.consents {
		if err := held.RecordConsent(forOrganization(phase, "moves", c.owner, m.account), c.kind, ConsentRecord{
			EventID: movedConsentID(c.recipient, c.kind, c.at), EmailDigest: digest, Source: "import", RecipientID: c.recipient,
			AccountID: m.account, OccurredAt: c.at,
		}); err != nil {
			return m.moveFailed("consent", err)
		}
		m.wrote = true
	}
	confirmed := templateTime(person["confirmedAt"])
	if !d.confirmAt.IsZero() {
		if err := held.ConfirmRecipient(owner, m.recipientID, d.confirmAt); err != nil {
			return m.moveFailed("recipient", err)
		}
		m.wrote = true
		confirmed = d.confirmAt
	}
	for _, wait := range d.resume {
		system, err := asInstance(phase, "journeys")
		if err != nil {
			return m.moveFailed("run", err)
		}
		if err := w.resumeConfirmation(system, hold, wait.run, wait.journey, confirmed); err != nil {
			return m.moveFailed("run", err)
		}
		m.wrote = true
	}
	joined := templateTime(person["joinedAt"])
	for _, j := range d.enroll {
		id := journeyEnrollmentID(j.ID, m.recipientID, joined)
		journeyOwner := strings.TrimSpace(str(m.journeys[j.ID], "ownerUserId"))
		if err := w.lockedWrite(forOrganization(phase, "moves", journeyOwner, m.account), hold, "enrollJourneyRecipient", id, m.account, map[string]any{
			"enrollmentId": id, "accountId": accountRef(m.account), "journeyId": j.ID, "recipientId": m.recipientID,
			"emailDigest": str(person, "emailDigest"), "stepId": j.Steps[0].ID, "enrolledAt": w.nowUTC().Format(time.RFC3339Nano),
			"triggeredAt": confirmed.UTC().Format(time.RFC3339Nano),
		}); err != nil {
			return m.moveFailed("run", err)
		}
		m.wrote = true
	}
	for _, run := range d.runs {
		id := journeyEnrollmentID(run.JourneyID, m.recipientID, joined)
		values := map[string]any{
			"enrollmentId": id, "accountId": accountRef(m.account), "journeyId": bare(run.JourneyID), "recipientId": m.recipientID,
			"emailDigest": str(person, "emailDigest"), "stepIndex": run.StepIndex, "status": run.Status, "attempts": run.Attempts,
			"enrolledAt": movedStamp(run.EnrolledAt), "triggeredAt": movedStamp(run.TriggeredAt),
		}
		if run.InDoubt {
			values["status"], values["lastError"] = "failed", movedInDoubtReason
		}
		for key, value := range map[string]string{"stepId": run.StepID, "nextAt": movedStamp(run.NextAt), "exitReason": run.ExitReason, "completedAt": movedStamp(run.CompletedAt)} {
			if value != "" {
				values[key] = value
			}
		}
		journeyOwner := strings.TrimSpace(str(m.journeys[bare(run.JourneyID)], "ownerUserId"))
		if err := w.lockedWrite(forOrganization(phase, "moves", journeyOwner, m.account), hold, "moveJourneyEnrollment", id, m.account, values); err != nil {
			return m.moveFailed("run", err)
		}
		m.wrote = true
	}
	for _, row := range d.optOut {
		rowOwner := forOrganization(phase, "moves", str(row, "ownerUserId"), m.account)
		if err := held.SetRecipientSubscription(rowOwner, bare(str(row, "id")), d.optedOutAs, d.optedOutAt); err != nil {
			return m.moveFailed("opt-out", err)
		}
		m.wrote = true
	}
	return nil
}

// answer is a move's answer: its outcome and counts, never an address or an
// id. They say whether somebody was here already, so whoever may not see who gets
// the emails is told only that the person was taken.
func (d moveDecision) answer(sees bool) ([]memorynodes.MemoryNode, error) {
	if !sees {
		return resultNode("campaignMovePerson", map[string]any{"outcome": "taken"})
	}
	c := d.counts
	return resultNode("campaignMovePerson", map[string]any{
		"outcome": d.outcome, "recipients": c.Recipients, "signups": c.Signups, "consents": c.Consents, "suppressions": c.Suppressions,
		"runs": c.Runs, "open": c.Open, "inDoubt": c.InDoubt, "optOuts": c.OptOuts, "differs": c.Differs,
	})
}

package campaigns

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables"
	"github.com/MemQL/OS/discovery"
)

// template.go -- saving, publishing, archiving and restoring an organization's
// email templates, and changing their purpose (the campaignSaveTemplate
// builtin).
//
// # The email is its four parts
//
// What a caller sends as content is the email as it is sent: a subject, a
// preheader, a plain-text body and an HTML body (parseContent). The HTML is
// the author's, stored byte for byte as written.
//
// # Issues
//
// What keeps an email from being sent as it is (contentIssues): a picture a
// send cannot embed, an email too large to send, and for a template about one
// person's own request, a link only a list's email carries. Saving never
// refuses for them: a draft is a draft, and the answer lists them (issues) so
// an editor can show where. Publishing refuses while any remains, with their
// sentences, then for a recipient link where a send would not put it, then for
// a merge tag no send fills in (publishCheck), so a template that is ready is
// one that can go out.
//
// # Revisions
//
// As for every shared write here: one cross-replica lock, the stored row read
// FRESH, the caller held to the exact revision they read (the row's createdAt),
// and a write stamped newer than it through the app's own write (Store.write).
//
// Archive and restore take the revision and nothing else: putting a template
// away is not an edit, and a caller that holds only the card has no content to
// send. The content in the call is not even read, and the stored content is
// written back as it is. A change of purpose (classify) is an act of its own
// in the same way. Publishing takes the revision AND the exact content the
// person reviewed, so the bytes that go live are the bytes they saw.
//
// # Look first, and again under the lock
//
// The organization and the permission are looked at before the lock, so that
// somebody who may not save costs no lock, and again under it, where the save
// decides: the wait for the lock takes time. What runs under the lock is short:
// read the template fresh, compare, check the revision, write. A lock that
// cannot be taken is a sentence for a person, not the engine's words.

var templateIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,160}$`)

const (
	maxTemplateNameChars = 200

	// maxRefusalIssues is how many problems the refusal to publish spells out.
	// The answer to a save lists every issue; a sentence is for a person to
	// read.
	maxRefusalIssues = 10
)

// A save's refusals (see refusal). A stored template with no readable
// revision is no fault of the caller's, and is the node's own failure.
var (
	errChooseTemplate     = refusal("choose an organization and a template name (up to 200 characters)")
	errUnknownAction      = refusal("unknown template action")
	errTemplateLocked     = refusal("Someone else is saving this template. Try again in a moment.")
	errTemplateNeedsWrite = forbidden("template write permission is required in this organization")
	errTemplateNotFound   = refusal("template not found; create and save it before publishing")
	errTemplateChanged    = refusal("this template changed; compare the latest revision before saving or publishing")
	errUnsavedTemplate    = refusal("save and review this revision before publishing")
	errTemplateOrgMoved   = refusal("a template cannot move between organizations; create a copy instead")
	errTemplateNoRevision = errors.New("template has no readable revision")
	errTemplatePurpose    = refusal("choose the template's purpose: marketing or transactional")

	// errTemplateRunning refuses a change of what a running series sends to
	// whoever may write and not send.
	errTemplateRunning = forbidden("a series that is on sends this template, so changing it also needs the campaign send permission in this organization")

	// errTemplateInviting is the same refusal for the template a store's review
	// invitations send.
	errTemplateInviting = forbidden("a store's review invitations send this template, so changing it also needs the campaign send permission in this organization")

	// errTransactionalTemplate refuses a template about one person's own request
	// wherever a send could reach more than that one person: a journey step
	// saved or turned on, a single send to a list's member.
	errTransactionalTemplate = refusal("This template is about one person's own request and has no unsubscribe, so it cannot be sent to a list.")
)

// The two purposes a template has; none at all is marketing.
const (
	purposeMarketing     = "marketing"
	purposeTransactional = "transactional"
)

// templateStatus is the status each action leaves a template in: editing always
// returns it to draft, and so does restoring it. A change of purpose (classify)
// returns it to draft too: what makes a template publishable depends on its
// purpose.
var templateStatus = map[string]string{"save": "draft", "publish": "ready", "archive": "archived", "restore": "draft", "classify": "draft"}

// templateRequest is a call to campaignSaveTemplate once its arguments have been
// read: the ids are bare and the action is one of the five.
type templateRequest struct {
	templateID string
	accountID  string
	name       string
	expected   string // the revision the caller read, or empty when creating
	action     string
	purpose    string          // marketing, transactional, or empty to keep the template's
	content    templateContent // the parsed content for save and publish; the stored one for classify
	// storedPurpose is the template's purpose as it was read before the lock,
	// for a save that names none: the email is judged by it. A change of it
	// since moves the revision, which the save is then refused on.
	storedPurpose string
}

// templateFields are what a template holds and a write replaces: its name, its
// content and its purpose. An empty purpose is not named in the write, so the
// stored one stays.
type templateFields struct {
	name    string
	content templateContent
	purpose string
}

// handleSaveTemplate implements integration.campaigns.saveTemplate.
func (w *Worker) handleSaveTemplate(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ctx = memql.ContextWithFreshRead(ctx)
	req := templateRequest{
		templateID: bare(argString(args, "templateId")),
		accountID:  bare(argString(args, "accountId")),
		name:       strings.TrimSpace(argString(args, "name")),
		expected:   argString(args, "expectedRevision"),
		action:     argString(args, "action"),
		purpose:    argString(args, "purpose"),
	}
	if req.action == "" {
		req.action = "save"
	}
	// Only a save or a publish brings content. Archive and restore ignore
	// whatever else the call carries.
	writing := req.action == "save" || req.action == "publish"
	badName := req.name == "" || utf8.RuneCountInString(req.name) > maxTemplateNameChars || strings.IndexFunc(req.name, unicode.IsControl) >= 0
	if !templateIDPattern.MatchString(req.templateID) || req.accountID == "" || callerUserID(ctx) == "" || writing && badName {
		return nil, errChooseTemplate
	}
	if _, known := templateStatus[req.action]; !known {
		return nil, errUnknownAction
	}
	// A purpose is one of the two or none; a change of purpose names one.
	// Archive and restore do not read it, as they do not read the content.
	classifying := req.action == "classify"
	if (writing || classifying) && !validPurpose(req.purpose, classifying) {
		return nil, errTemplatePurpose
	}
	if writing {
		content, _ := args["content"].(map[string]any)
		var err error
		if req.content, err = parseContent(content); err != nil {
			return nil, fmt.Errorf("template: %w", err)
		}
	}

	if w.hold == nil {
		return nil, errors.New("template write coordination is unavailable")
	}

	// Before any lock, the caller must be able to save in the organization and
	// hold the write part there, for every action, so that somebody who may
	// not costs no lock. The engine asks that part of the caller's session
	// role alone, so a person who holds it in their own organization passes it
	// for another's. Archive and restore have no content to judge.
	var issues []Issue
	if writing || classifying {
		if err := w.requireOrganization(ctx, req.accountID); err != nil {
			return nil, err
		}
		if !w.mayWriteTemplates(ctx, req.accountID) {
			return nil, errTemplateNeedsWrite
		}
	}
	if err := w.requirePart(ctx, req.accountID, writePart); err != nil {
		return nil, err
	}
	if writing || classifying {
		// What judges the email: the purpose named, else the stored one; and for
		// a change of purpose, the email the engine holds, at the revision the
		// caller read. Whatever content the call carries is never read for it.
		if classifying || req.purpose == "" {
			rows, err := w.store.rows(ctx, "templateById", map[string]any{"templateId": req.templateID})
			if err != nil {
				return nil, err
			}
			switch {
			case classifying && len(rows) == 0:
				return nil, errTemplateNotFound
			case classifying:
				prior := templateTime(rows[0]["createdAt"])
				if prior.IsZero() {
					return nil, errTemplateNoRevision
				}
				if wanted, parseErr := time.Parse(time.RFC3339Nano, req.expected); parseErr != nil || !prior.Equal(wanted) {
					return nil, errTemplateChanged
				}
				req.content = storedFields(rows[0]).content
			case len(rows) > 0:
				req.storedPurpose = str(rows[0], "purpose")
			}
		}
		issues = contentIssues(req.content, req.judgedPurpose())
	}
	return w.saveUnderLock(ctx, req, issues)
}

// judgedPurpose is the purpose a save's email is judged by: the one the call
// names, else the one stored. Its issues and its publication are judged by it.
func (r templateRequest) judgedPurpose() string {
	if r.purpose != "" {
		return r.purpose
	}
	return r.storedPurpose
}

// saveUnderLock is what decides a save, and all of it is short: the lock, the
// organization and the template as they are now, the permission for what is to
// be done, the comparison with what is stored, the revision, the write. issues
// is nil for archive and restore.
func (w *Worker) saveUnderLock(ctx context.Context, req templateRequest, issues []Issue) ([]memorynodes.MemoryNode, error) {
	hold, err := w.lockTemplate(ctx, req.templateID)
	if err != nil {
		return nil, err
	}
	defer hold.Release()
	if err := w.requireOrganization(ctx, req.accountID); err != nil {
		return nil, err
	}
	rows, err := w.store.rows(ctx, "templateById", map[string]any{"templateId": req.templateID})
	if err != nil {
		return nil, err
	}
	verb := auth.VerbCreate
	if len(rows) > 0 {
		verb = auth.VerbUpdate
	}
	if !w.holdsDataRight(ctx, req.accountID, verb) {
		return nil, errTemplateNeedsWrite
	}
	if len(rows) == 0 {
		return w.createTemplate(ctx, hold, req, issues)
	}
	return w.changeTemplate(ctx, hold, req, rows[0], issues)
}

// lockTemplate takes the template's lock. A wait for it that ended without the
// lock is errTemplateLocked (see takeGate).
func (w *Worker) lockTemplate(ctx context.Context, templateID string) (gateHold, error) {
	return w.takeGate(ctx, templateLock(templateID), errTemplateLocked)
}

// mayWriteTemplates is the check made before the lock, when it is not known
// whether the template is new: somebody who can neither create nor update on
// the organization's data cannot save any template in it. Which of the two it
// is decides under the lock.
func (w *Worker) mayWriteTemplates(ctx context.Context, accountID string) bool {
	return w.holdsDataRight(ctx, accountID, auth.VerbCreate, auth.VerbUpdate)
}

// createTemplate saves a template nobody has saved yet, as a draft.
func (w *Worker) createTemplate(ctx context.Context, hold gateHold, req templateRequest, issues []Issue) ([]memorynodes.MemoryNode, error) {
	if req.expected != "" || req.action != "save" {
		return nil, errTemplateNotFound
	}
	if err := w.requireNew(ctx, req.accountID, "templateById", "templateId", req.templateID); err != nil {
		return nil, err
	}
	revision := w.revisionAfter(time.Time{})
	values := templateFields{name: req.name, content: req.content, purpose: req.purpose}.values(req.templateID, revision)
	values["accountId"] = accountRef(req.accountID)
	if err := w.lockedWrite(ctx, hold, "createTemplate", req.templateID, req.accountID, values); err != nil {
		return nil, err
	}
	return templateReceipt(req.templateID, revision, "draft", issues)
}

// changeTemplate saves, publishes, archives, restores or reclassifies a
// template that is stored. row is the stored version, read fresh under the
// template's lock.
func (w *Worker) changeTemplate(ctx context.Context, hold gateHold, req templateRequest, row map[string]any, issues []Issue) ([]memorynodes.MemoryNode, error) {
	if !sameOrganization(req.accountID, str(row, "accountId")) {
		return nil, errTemplateOrgMoved
	}
	prior := templateTime(row["createdAt"])
	if prior.IsZero() {
		return nil, errTemplateNoRevision
	}
	current, target := str(row, "status"), templateStatus[req.action]

	var (
		fields templateFields
		same   bool
	)
	switch req.action {
	case "classify":
		// The purpose and nothing else: the email the engine holds is written
		// back as it is, and the issues are its own under the new purpose. A
		// template that already has it answers with the receipt it has. A
		// template put away stays put away.
		fields = storedFields(row)
		if purposeOf(fields.purpose) == req.purpose {
			return templateReceipt(req.templateID, prior, current, issues)
		}
		fields.purpose = req.purpose
		if current == "archived" {
			target = current
		}
	case "archive", "restore":
		// An uncertain response can be retried without writing another version:
		// what was asked is already so, whatever revision the retry carries. A
		// template that is not archived is as restored as it can be.
		if req.action == "archive" && current == "archived" || req.action == "restore" && current != "archived" {
			return templateReceipt(req.templateID, prior, current, issues)
		}
		fields = storedFields(row)
	default:
		fields = templateFields{name: req.name, content: req.content, purpose: req.purpose}
		if req.action == "publish" {
			// Publishing gates what goes out; a template already published is
			// not judged again here.
			if err := publishCheck(fields.content, req.judgedPurpose(), issues); err != nil {
				return nil, err
			}
		}
		// A call that names no purpose keeps the template's.
		if fields.purpose == "" {
			fields.purpose = str(row, "purpose")
		}
		same = sameTemplate(row, fields)
		// The same content already saved, or published, answers with the receipt
		// it already has. This also makes a save of unchanged bytes inert.
		if same && current == target {
			return templateReceipt(req.templateID, prior, target, issues)
		}
	}

	wanted, parseErr := time.Parse(time.RFC3339Nano, req.expected)
	if parseErr != nil || !prior.Equal(wanted) {
		return nil, errTemplateChanged
	}
	if req.action == "publish" && !same {
		return nil, errUnsavedTemplate
	}
	if err := w.requireTemplateChange(ctx, req.accountID, req.templateID); err != nil {
		return nil, err
	}
	revision := w.revisionAfter(prior)
	values := fields.values(req.templateID, revision)
	values["status"] = target
	if err := w.lockedWrite(ctx, hold, "updateTemplate", req.templateID, req.accountID, values); err != nil {
		return nil, err
	}
	return templateReceipt(req.templateID, revision, target, issues)
}

// requireTemplateChange asks for sendPart too when a series that is on sends the
// template. Such a series sends the template as it is now, and holds its emails
// while the template is not published, so each action changes what goes out or
// whether it does. A newsletter keeps the words it was confirmed with, and holds
// its emails too while the template is archived or transactional. A store's
// review invitations that are on send it as it is now too.
//
// A series is turned on under the template's lock too (switchLocks), so one that is
// not on here is not turned on before the change is written. The switch of a store's
// invitations takes no lock.
func (w *Worker) requireTemplateChange(ctx context.Context, account, templateID string) error {
	err := w.requireRunningChange(ctx, account, errTemplateRunning, func(j journeyRow) bool {
		return slices.ContainsFunc(j.Steps, func(s journeyStep) bool { return bare(s.TemplateID) == templateID })
	})
	if err != nil || w.reviewDB == nil || w.requirePart(ctx, account, sendPart) == nil {
		return err
	}
	inviting, err := deployables.InvitationsSend(ctx, w.reviewDB(), accountRef(account), templateID)
	if err == nil && inviting {
		if discovery.NeedsDataRight() {
			return errTemplateInviting
		}
		return named(errTemplateInviting, "send").(forbidden) + ", since a store's review invitations use it"
	}
	return err
}

// requireRunningChange answers refused when a series of the organization that is
// on uses what is about to change, unless the caller holds sendPart. The series
// are read as the instance, every page of them: one that the caller cannot see
// counts, and one that cannot be read refuses the change with the read's failure.
func (w *Worker) requireRunningChange(ctx context.Context, account string, refused forbidden, uses func(journeyRow) bool) error {
	if w.requirePart(ctx, account, sendPart) == nil {
		return nil
	}
	instance, err := asInstance(ctx, "journeys")
	if err != nil {
		return err
	}
	return w.scanPages(instance, "activeJourneys", nil, 0, func(row map[string]any) error {
		if !sameOrganization(account, str(row, "accountId")) {
			return nil
		}
		j, err := journeyFromRow(row)
		if err != nil {
			return err
		}
		if uses(j) {
			return alsoSends(refused)
		}
		return nil
	})
}

// storedFields are the fields of a stored version, to write back as they are.
func storedFields(row map[string]any) templateFields {
	return templateFields{
		name: str(row, "name"),
		content: templateContent{
			Subject: str(row, "subject"), Preheader: str(row, "preheader"), TextBody: str(row, "textBody"), HTMLBody: str(row, "htmlBody"),
		},
		purpose: str(row, "purpose"),
	}
}

// values are the arguments of the write that replaces a template's fields.
// The content is always named whole, so a save that leaves out the preheader
// clears it instead of keeping the stale one.
func (f templateFields) values(templateID string, revision time.Time) map[string]any {
	values := map[string]any{
		"templateId": templateID, "name": f.name,
		"subject": f.content.Subject, "preheader": f.content.Preheader, "textBody": f.content.TextBody, "htmlBody": f.content.HTMLBody,
		"versionTime": revision.UTC().Format(time.RFC3339Nano),
	}
	if f.purpose != "" {
		values["purpose"] = f.purpose
	}
	return values
}

// validPurpose says whether a call's purpose is one it may name: marketing or
// transactional, or none, except for a change of purpose, which names one.
func validPurpose(purpose string, required bool) bool {
	return purpose == purposeMarketing || purpose == purposeTransactional || (purpose == "" && !required)
}

// purposeOf is the purpose a template has: none is marketing.
func purposeOf(purpose string) string {
	if purpose == "" {
		return purposeMarketing
	}
	return purpose
}

// sameTemplate reports whether saving the fields would write what is already
// stored: the name, the four parts and the purpose, where none is marketing.
func sameTemplate(row map[string]any, f templateFields) bool {
	stored := storedFields(row)
	return f.name == stored.name && f.content == stored.content && purposeOf(f.purpose) == purposeOf(stored.purpose)
}

// revisionAfter is the revision a write is stamped with: newer than the one it
// read, even if this node's clock lags.
func (w *Worker) revisionAfter(prior time.Time) time.Time {
	now := time.Now()
	if w.now != nil {
		now = w.now()
	}
	return memql.VersionTimeAfter(prior, now)
}

// publishCheck is what keeps content from going live: an issue (judged by
// purpose, the purpose the template will have), then a recipient link where a
// send would not put it, then a merge tag no send fills in, which would go out
// literally to everyone, then, in a marketing template, HTML a send could not
// place its unsubscribe footer in (a templateFault), judged by the send's own
// check on the HTML merged with probeLinks. A transactional template is sent to
// no list and given no footer, so its HTML is not judged for one. Each is
// refused when the template is published, so a send never meets one in a
// template that is ready.
func publishCheck(c templateContent, purpose string, issues []Issue) error {
	if len(issues) > 0 {
		return publishRefusal(issues)
	}
	if err := validateRecipientLinkLocations(Template{Subject: c.Subject, Preheader: c.Preheader, TextBody: c.TextBody, HTMLBody: c.HTMLBody}); err != nil {
		return refusal(err.Error())
	}
	if unknown := UnknownMergeTags(c.Subject, c.Preheader, c.TextBody, c.HTMLBody); len(unknown) > 0 {
		return unknownTagRefusal(unknown)
	}
	if purposeOf(purpose) == purposeMarketing && strings.TrimSpace(c.HTMLBody) != "" {
		_, merged := mergeReplacers(Recipient{}, c.Subject, "", probeLinks)
		if _, err := completeHTML(merged.Replace(c.HTMLBody), RenderOptions{Links: probeLinks}); err != nil {
			var fault templateFault
			if errors.As(err, &fault) {
				return refusal(fault)
			}
			return err
		}
	}
	return nil
}

// probeLinks are the links publishCheck merges into a template's HTML, so that
// an href of {{unsubscribeUrl}} is the template's own link there as it is in a
// message, and publishing and sending judge one template on one tree. They are
// never sent. The unsubscribe link is not probeUnsubscribeURL, the address of
// the footer checkShown tries: the template's own link and the probe footer's
// have to be told apart, as a message's are.
var probeLinks = MessageLinks{
	Unsubscribe: "https://probe.invalid" + UnsubscribePath + "?token=probe",
	Preferences: "https://probe.invalid" + PreferencesPath + "?token=probe",
	View:        "https://probe.invalid" + ViewPath + "?token=probe",
	Confirm:     "https://probe.invalid" + ConfirmPath + "?token=probe",
}

// publishRefusal is the refusal to publish a template that has issues: their
// sentences, so a person sees what to fix. It names the first few; the answer to
// the save they just made lists them all.
func publishRefusal(issues []Issue) error {
	shown := issues
	if len(shown) > maxRefusalIssues {
		shown = shown[:maxRefusalIssues]
	}
	messages := make([]string, 0, len(shown))
	for _, issue := range shown {
		messages = append(messages, issue.Message)
	}
	text := "fix these before publishing: " + strings.Join(messages, " ")
	if more := len(issues) - len(shown); more > 0 {
		text += fmt.Sprintf(" And %d more.", more)
	}
	return refusal(text)
}

// unknownTagRefusal names the first mistyped merge tag, and counts the rest.
func unknownTagRefusal(tags []string) error {
	text := tags[0] + " is not a tag this email can fill in."
	if more := len(tags) - 1; more > 0 {
		text += fmt.Sprintf(" And %d more.", more)
	}
	return refusal(text)
}

// templateReceipt is the answer to a save: the template, its revision and
// status, and the issues of the email (an empty list when there are none, never
// null, since a caller reads issues.length).
func templateReceipt(templateID string, revision time.Time, status string, issues []Issue) ([]memorynodes.MemoryNode, error) {
	if issues == nil {
		issues = []Issue{}
	}
	return resultNode("campaignTemplateSaved", map[string]any{
		"templateId": templateID, "revision": revision.UTC().Format(time.RFC3339Nano), "status": status, "saved": true, "issues": issues,
	})
}

// takeGate takes the lock of one key. A wait for it that ended without the
// lock (the pool cancels a statement that has waited too long, or the caller
// stops waiting: memql.ErrWriteGateBusy) is busy, a sentence that says what to
// do; the cause is logged. A gate that fails for any other reason (no
// coordination configured, a transaction that cannot begin, a lost connection)
// is not somebody else's save, and comes back as the engine reported it.
func (w *Worker) takeGate(ctx context.Context, key string, busy error) (gateHold, error) {
	return w.takeGates(ctx, busy, key)
}

// takeGates is takeGate for several keys, taken in the order given.
func (w *Worker) takeGates(ctx context.Context, busy error, keys ...string) (gateHold, error) {
	if w.hold == nil {
		return nil, errors.New("campaigns: write coordination is unavailable")
	}
	hold, err := w.hold(ctx, keys...)
	if err != nil {
		if !errors.Is(err, memql.ErrWriteGateBusy) {
			return nil, err
		}
		if w.logger != nil {
			w.logger.Warn("campaigns: a gate could not be taken", "gate", strings.Join(keys, " "), "error", errorClass(err))
		}
		return nil, busy
	}
	return hold, nil
}

// lockedWrite makes one write a held lock protects: it asks first whether the
// lock is still held, then writes on a context the call's deadline does not
// reach (detachedWrite), with the app's permit for the mutation, the row and
// the account.
func (w *Worker) lockedWrite(ctx context.Context, hold gateHold, mutation, id, account string, values map[string]any) error {
	if err := hold.Verify(ctx); err != nil {
		return err
	}
	return detachedWrite(ctx, func(write context.Context) error {
		return w.store.write(write, mutation, id, account, values)
	})
}

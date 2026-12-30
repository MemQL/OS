package campaigns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// journey_save.go -- an organization's email automations (journeys): the rules
// a saved one keeps, what still blocks turning one on, and the owner's save of
// one and change of its state, each under the journey's one lock. Running a
// journey is the drain's.

// journeyTrigger is when a journey starts: when somebody joins its audience,
// or when they confirm. A newsletter's is newsletterKind: it starts once, for
// the people it was confirmed for (newsletter_send.go).
type journeyTrigger struct {
	Kind       string `json:"kind"`
	AudienceID string `json:"audienceId"`
}

// journeyStep is one step of a journey: an email sent, a confirmation asked,
// or a wait.
type journeyStep struct {
	ID               string `json:"id"`
	Kind             string `json:"kind"`
	TemplateID       string `json:"templateId,omitempty"`
	SenderIdentityID string `json:"senderIdentityId,omitempty"`
	Days             int    `json:"days,omitempty"`
	Hours            int    `json:"hours,omitempty"`
	// Minutes (0-59) lets a tester turn a days-long wait into minutes to walk
	// an automation end to end, then turn it back. The OS's Days / Minutes
	// switch saves a minutes total split into days, hours and minutes, so each
	// field stays in its own range.
	Minutes     int `json:"minutes,omitempty"`
	TimeoutDays int `json:"timeoutDays,omitempty"`
	// A newsletter's step alone keeps the revision of its template and the
	// sender as they were confirmed; an automation's save refuses both.
	TemplateRevision string `json:"templateRevision,omitempty"`
	SentAs           string `json:"sentAs,omitempty"`
	Tracked          bool   `json:"tracked,omitempty"`
}

// wait is how long a wait step holds a person before their next step.
func (s journeyStep) wait() time.Duration {
	return time.Duration(s.Days)*24*time.Hour + time.Duration(s.Hours)*time.Hour + time.Duration(s.Minutes)*time.Minute
}

// journeyDraft is a journey as an owner saves it.
type journeyDraft struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Trigger     journeyTrigger `json:"trigger"`
	Steps       []journeyStep  `json:"steps"`
}

// JourneyIssue is one thing that keeps a journey from being turned on: the
// step it is about ("" for the journey as a whole) and a sentence for the
// owner.
type JourneyIssue struct {
	StepID string `json:"stepId"`
	Text   string `json:"text"`
}

// journeyRow is a stored journey, its ids bare and its revision its
// createdAt.
type journeyRow struct {
	ID, OwnerUserID, AccountID, Name, Description, Status, LastError string
	Trigger                                                          journeyTrigger
	Steps                                                            []journeyStep
	ActivatedAt, ClosedAt, RetiredAt, Revision                       time.Time
}

var journeyStepIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// The refusals of a journey's save and change of state that more than one
// place gives.
var (
	errJourneyArchived = refusal("An archived automation can't be changed.")
	errJourneyChanged  = refusal("This automation changed; reload before saving.")
	errJourneyLocked   = refusal("Someone else is changing this automation. Try again in a moment.")
	errNoJourney       = refusal("automation is not readable")
)

// selectAutomation is the sentence for a call that names no automation, and
// for a node with no write coordination: a refusal for the first, the node's
// own failure for the second.
const selectAutomation = "select an automation while connected to the cluster"

// journeyLock is the one lock of an automation. Turning it on, pausing,
// editing, archiving, enrolling and every step's send take it, so a pause
// never lands between a step's check that the automation is on and its email
// going out.
func journeyLock(journeyID string) string { return "campaign-journey:journey:" + bare(journeyID) }

// The locks of a template, an audience and a sender, by bare id: a save of one
// takes it, and so does turning on a series that uses it (switchLocks).
func templateLock(id string) string { return "campaign-template:" + id }
func audienceLock(id string) string { return "campaign-audience:" + id }
func senderLock(id string) string   { return "campaign-sender:" + id }

// decodeJourneyValue reads a trigger or steps into out, refusing a field out
// does not have.
func decodeJourneyValue(v any, out any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(out)
}

// parseJourneyDraft is the journey a save names, held to the rules a saved one
// keeps: each broken rule is refused with its sentence.
func parseJourneyDraft(args map[string]any) (journeyDraft, error) {
	d := journeyDraft{Name: strings.TrimSpace(argString(args, "name")), Description: strings.TrimSpace(argString(args, "description"))}
	refuse := func(message string) (journeyDraft, error) { return journeyDraft{}, refusal(message) }
	if d.Name == "" || utf8.RuneCountInString(d.Name) > 200 || strings.IndexFunc(d.Name, unicode.IsControl) >= 0 {
		return refuse("Name the automation (up to 200 characters).")
	}
	if utf8.RuneCountInString(d.Description) > 1000 {
		return refuse("Keep the description under 1000 characters.")
	}
	if err := decodeJourneyValue(args["trigger"], &d.Trigger); err != nil {
		return refuse("The trigger names only its kind and audience.")
	}
	if d.Trigger.Kind != "joined" && d.Trigger.Kind != "confirmed" {
		return refuse("Choose when the automation starts: when someone joins or when someone confirms.")
	}
	d.Trigger.AudienceID = bare(strings.TrimSpace(d.Trigger.AudienceID))
	var raw []map[string]any
	if err := decodeJourneyValue(args["steps"], &raw); err != nil || len(raw) < 1 || len(raw) > 20 {
		return refuse("An automation has 1 to 20 steps.")
	}
	seen := map[string]bool{}
	for i, r := range raw {
		kind := str(r, "kind")
		allowed := map[string]bool{"id": true, "kind": true}
		switch kind {
		case "send":
			allowed["templateId"], allowed["senderIdentityId"] = true, true
		case "confirm":
			allowed["templateId"], allowed["senderIdentityId"], allowed["timeoutDays"] = true, true, true
		case "wait":
			allowed["days"], allowed["hours"], allowed["minutes"] = true, true, true
		default:
			return refuse("A step sends an email, asks for confirmation, or waits.")
		}
		// In the order of their names, so that a step with two fields it does
		// not use is told the same one every time.
		for _, key := range slices.Sorted(maps.Keys(r)) {
			if !allowed[key] {
				return refuse(fmt.Sprintf("Step %d has a field it does not use: %s.", i+1, key))
			}
		}
		var step journeyStep
		if err := decodeJourneyValue(r, &step); err != nil {
			return refuse("Use whole numbers for days, hours and minutes.")
		}
		if !journeyStepIDPattern.MatchString(step.ID) || seen[step.ID] {
			return refuse("Give each step a unique id of up to 40 letters, digits, hyphens or underscores.")
		}
		seen[step.ID] = true
		step.TemplateID, step.SenderIdentityID = bare(strings.TrimSpace(step.TemplateID)), bare(strings.TrimSpace(step.SenderIdentityID))
		if step.Kind == "wait" && (step.Days < 0 || step.Days > 365 || step.Hours < 0 || step.Hours > 23 || step.Minutes < 0 || step.Minutes > 59 || step.wait() < time.Minute || step.wait() > 365*24*time.Hour) {
			return refuse("A wait lasts from one minute to 365 days.")
		}
		if step.Kind == "confirm" {
			if _, exists := r["timeoutDays"]; !exists {
				step.TimeoutDays = 7
			}
			if step.TimeoutDays < 1 || step.TimeoutDays > 30 {
				return refuse("A confirmation waits 1 to 30 days.")
			}
		}
		d.Steps = append(d.Steps, step)
	}
	return d, nil
}

// journeyFromRow reads a journeyFull row. A trigger or steps that do not
// read are the node's error, not a refusal.
func journeyFromRow(row map[string]any) (journeyRow, error) {
	var trigger journeyTrigger
	var steps []journeyStep
	if err := decodeJourneyValue(row["trigger"], &trigger); err != nil {
		return journeyRow{}, err
	}
	if err := decodeJourneyValue(row["steps"], &steps); err != nil {
		return journeyRow{}, err
	}
	return journeyRow{ID: bare(str(row, "id")), OwnerUserID: bare(str(row, "ownerUserId")), AccountID: bare(str(row, "accountId")), Name: str(row, "name"), Description: str(row, "description"), Status: str(row, "status"), LastError: str(row, "lastError"), Trigger: trigger, Steps: steps, ActivatedAt: templateTime(row["activatedAt"]), ClosedAt: templateTime(row["closedAt"]), RetiredAt: templateTime(row["retiredAt"]), Revision: templateTime(row["createdAt"])}, nil
}

// journeyByID reads one journey, fresh, as ctx's actor: nil when there is
// none the actor can read.
func (w *Worker) journeyByID(ctx context.Context, id string) (map[string]any, error) {
	rows, err := w.store.rows(ctx, "journeyById", map[string]any{"journeyId": bare(id)})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// activationIssues is what keeps a stored journey from being turned on. A
// newsletter's draft is turned on by the call that confirms it, and its email
// and sender were judged there: each send asks again.
func (w *Worker) activationIssues(ctx context.Context, j journeyRow) ([]JourneyIssue, error) {
	if !j.newsletter() {
		return w.journeyIssues(ctx, j.AccountID, journeyDraft{Name: j.Name, Description: j.Description, Trigger: j.Trigger, Steps: j.Steps})
	}
	if j.Status == "draft" {
		return []JourneyIssue{{Text: newsletterNotSaved}}, nil
	}
	return []JourneyIssue{}, nil
}

// journeyIssues is what keeps a journey of the organization accountID from
// being turned on, read as the caller: never nil, empty when nothing does. A
// step naming a transactional template is refused (errTransactionalTemplate).
func (w *Worker) journeyIssues(ctx context.Context, accountID string, d journeyDraft) ([]JourneyIssue, error) {
	issues := []JourneyIssue{}
	add := func(id, text string) { issues = append(issues, JourneyIssue{StepID: id, Text: text}) }
	audience, found, err := w.store.AudienceByID(ctx, d.Trigger.AudienceID)
	if err != nil {
		return nil, err
	}
	if d.Trigger.AudienceID == "" {
		add("", "Choose an audience.")
	} else if !found || !sameOrganization(accountID, audience.AccountID) {
		add("", "Choose an audience in this organization.")
	} else if audience.Status == "archived" {
		add("", fmt.Sprintf("The audience “%s” is archived.", audience.Name))
	}
	emails, confirms := 0, 0
	for _, step := range d.Steps {
		if step.Kind == "wait" {
			continue
		}
		emails++
		if emails == 1 && d.Trigger.Kind == "joined" && audience.Confirmation == "required" && step.Kind != "confirm" {
			add(step.ID, "This audience asks people to confirm, so the first email must ask them to confirm.")
		}
		if step.Kind == "confirm" {
			confirms++
			if d.Trigger.Kind == "confirmed" {
				add(step.ID, "People in this automation have already confirmed. Remove this step.")
			}
			if confirms > 1 {
				add(step.ID, "An automation asks people to confirm once.")
			}
		}
		if step.TemplateID == "" {
			add(step.ID, "Choose a template.")
		} else {
			t, ok, err := w.store.TemplateByID(ctx, step.TemplateID)
			if err != nil {
				return nil, err
			}
			if !ok || !sameOrganization(accountID, t.AccountID) {
				add(step.ID, "Choose a template in this organization.")
			} else {
				// A journey mails everybody who joins its audience: a template
				// about one person's own request refuses the save itself, not a
				// line among its issues.
				if t.Transactional() {
					return nil, errTransactionalTemplate
				}
				name := t.Name
				if name == "" {
					name = t.Subject
				}
				if t.Status != "ready" {
					add(step.ID, fmt.Sprintf("Publish “%s” before turning this on.", name))
				}
				if step.Kind == "confirm" && !strings.Contains(t.TextBody, "{{confirmUrl}}") && !strings.Contains(t.HTMLBody, "{{confirmUrl}}") {
					add(step.ID, fmt.Sprintf("Add {{confirmUrl}} to “%s” so people can confirm.", name))
				}
			}
		}
		// The instance has no default sender: a step that names none is
		// told to choose one, in the instance's own organization as in any
		// other.
		if step.SenderIdentityID == "" {
			add(step.ID, "Choose a sender.")
		} else {
			sender, ok, err := w.store.SenderIdentityByID(ctx, step.SenderIdentityID)
			if err != nil {
				return nil, err
			}
			if !ok || !sameOrganization(accountID, sender.AccountID) {
				add(step.ID, "Choose a sender in this organization.")
			} else if sender.Disabled() {
				add(step.ID, fmt.Sprintf("The sender %s is turned off.", sender.Address))
			}
		}
	}
	if emails == 0 {
		add("", "Add at least one email.")
	}
	return issues, nil
}

// journeyDraftValues is a draft as a journey write's arguments, with its
// description written even when empty.
func journeyDraftValues(d journeyDraft) map[string]any {
	encoded, _ := json.Marshal(d)
	var values map[string]any
	_ = json.Unmarshal(encoded, &values)
	if _, ok := values["description"]; !ok {
		values["description"] = ""
	}
	return values
}

// handleSaveJourney is campaignSaveJourney: it creates a draft journey, or
// changes a draft or paused one at its exact revision, and answers what still
// blocks turning it on. The same journey again writes nothing.
func (w *Worker) handleSaveJourney(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ctx = memql.ContextWithFreshRead(ctx)
	id, account := bare(argString(args, "journeyId")), bare(argString(args, "accountId"))
	if !templateIDPattern.MatchString(id) || account == "" || callerUserID(ctx) == "" {
		return nil, refusal("choose an organization and an automation identifier")
	}
	d, err := parseJourneyDraft(args)
	if err != nil {
		return nil, err
	}
	if w.hold == nil {
		return nil, errors.New("automation coordination is unavailable")
	}
	// Before the lock, the caller must be able to send in the organization and
	// to write its automations, so that somebody who may not costs no lock: the
	// automation's lock is every drain step's. Under it both are asked again,
	// with whether the organization is active.
	if err = w.requireSendAuthority(ctx, account); err != nil {
		return nil, err
	}
	if err = w.requirePart(ctx, account, writePart); err != nil {
		return nil, err
	}
	hold, err := w.takeGate(context.WithoutCancel(ctx), journeyLock(id), errJourneyLocked)
	if err != nil {
		return nil, err
	}
	defer hold.Release()
	if err = w.requireJourneyOrganization(ctx, account); err != nil {
		return nil, err
	}
	if err = w.requirePart(ctx, account, writePart); err != nil {
		return nil, err
	}
	prior, err := w.journeyByID(ctx, id)
	if err != nil {
		return nil, err
	}
	values := journeyDraftValues(d)
	mutation := "createJourney"
	status := "draft"
	if prior != nil {
		if !sameOrganization(account, str(prior, "accountId")) {
			return nil, refusal("an automation cannot change organizations")
		}
		if isNewsletter(prior) {
			return nil, refusal(newsletterNotSaved)
		}
		status = str(prior, "status")
		if status == "active" {
			return nil, refusal("Pause the automation before editing it.")
		}
		if status == "archived" {
			return nil, errJourneyArchived
		}
		current, parseErr := journeyFromRow(prior)
		if parseErr != nil {
			return nil, parseErr
		}
		currentDraft := journeyDraft{Name: current.Name, Description: current.Description, Trigger: current.Trigger, Steps: current.Steps}
		a, _ := json.Marshal(currentDraft)
		b, _ := json.Marshal(d)
		if bytes.Equal(a, b) {
			issues, err := w.journeyIssues(ctx, account, d)
			if err != nil {
				return nil, err
			}
			return journeyReceipt(id, current.Revision, status, false, issues)
		}
		if !current.Revision.Equal(templateTime(args["expectedRevision"])) || current.Revision.IsZero() {
			return nil, errJourneyChanged
		}
		mutation = "updateJourney"
	} else if argString(args, "expectedRevision") != "" {
		return nil, errJourneyChanged
	} else if err = w.requireNew(ctx, account, "journeyById", "journeyId", id); err != nil {
		return nil, err
	}
	issues, err := w.journeyIssues(ctx, account, d)
	if err != nil {
		return nil, err
	}
	revision := w.revisionAfter(templateTime(prior["createdAt"]))
	values["journeyId"], values["versionTime"] = id, revision.Format(time.RFC3339Nano)
	if mutation == "createJourney" {
		values["accountId"] = accountRef(account)
	}
	if err = w.journeyWrite(ctx, hold, mutation, account, values); err != nil {
		return nil, err
	}
	return journeyReceipt(id, revision, status, true, issues)
}

// journeyReceipt is the answer of a journey's save or change of state: saved
// is false for a save that changed nothing.
func journeyReceipt(id string, revision time.Time, status string, saved bool, issues []JourneyIssue) ([]memorynodes.MemoryNode, error) {
	return resultNode("campaignJourneySaved", map[string]any{"saved": saved, "journeyId": id, "revision": revision.UTC().Format(time.RFC3339Nano), "status": status, "issues": issues})
}

// handleSetJourneyState is campaignSetJourneyState: it turns a journey on,
// pauses it or archives it, at its exact revision.
func (w *Worker) handleSetJourneyState(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ctx = memql.ContextWithFreshRead(ctx)
	id := bare(argString(args, "journeyId"))
	action := argString(args, "action")
	if !templateIDPattern.MatchString(id) {
		return nil, refusal(selectAutomation)
	}
	if w.hold == nil {
		return nil, errors.New(selectAutomation)
	}
	// The automation is read before its lock for its organization, where the
	// caller must hold the right and the part to send, so that somebody who
	// may not costs no lock: the automation's lock is every drain step's. Under
	// the lock it is read again, and what it is then decides, with both asked
	// again and whether the organization is active.
	row, err := w.journeyByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, errNoJourney
	}
	if err = w.requireSendAuthority(ctx, str(row, "accountId")); err != nil {
		return nil, err
	}
	if err = w.requirePart(ctx, str(row, "accountId"), sendPart); err != nil {
		return nil, err
	}
	// Turning it on also holds what it sends, to whom and from whom, as the
	// checks below read them. A pause waits for nobody who saves one of those.
	var checked []string
	if action == "activate" {
		before, err := journeyFromRow(row)
		if err != nil {
			return nil, err
		}
		checked = before.switchLocks()
	}
	hold, err := w.takeGates(context.WithoutCancel(ctx), errJourneyLocked, append([]string{journeyLock(id)}, checked...)...)
	if err != nil {
		return nil, err
	}
	defer hold.Release()
	if row, err = w.journeyByID(ctx, id); err != nil {
		return nil, err
	}
	if row == nil {
		return nil, errNoJourney
	}
	j, err := journeyFromRow(row)
	if err != nil {
		return nil, err
	}
	if err = w.requireJourneyOrganization(ctx, j.AccountID); err != nil {
		return nil, err
	}
	if err = w.requirePart(ctx, j.AccountID, sendPart); err != nil {
		return nil, err
	}
	if j.Status == "archived" {
		return nil, errJourneyArchived
	}
	if j.Revision.IsZero() || !j.Revision.Equal(templateTime(args["expectedRevision"])) {
		return nil, errJourneyChanged
	}
	target := ""
	issues := []JourneyIssue{}
	values := map[string]any{"journeyId": id}
	switch action {
	case "activate":
		if !journeyTransitionAllowed(j.Status, action) {
			return nil, refusal("Only a draft or paused automation can be turned on.")
		}
		// It changed while it waited for the locks: they are not its own.
		if !slices.Equal(checked, j.switchLocks()) {
			return nil, errJourneyChanged
		}
		if issues, err = w.activationIssues(ctx, j); err != nil {
			return nil, err
		}
		if len(issues) > 0 {
			text := []string{}
			for _, issue := range issues {
				text = append(text, issue.Text)
			}
			return nil, refusal(strings.Join(text, " "))
		}
		target = "active"
		// One that stopped with the app (closeJourney) begins anew: whoever joined
		// meanwhile is not sent it, and the next pass moves the waits of those in it
		// (moveWaits). A newsletter's people are all in it, and wait for nothing: whoever
		// turns it on says to how many it still goes, and hears that first.
		closed := !j.ClosedAt.IsZero()
		if closed && j.newsletter() {
			n, err := w.stillGoesTo(ctx, id)
			if err != nil {
				return nil, err
			}
			if argString(args, "goesTo") != n {
				return resultNode("campaignJourneySaved", map[string]any{"saved": false, "journeyId": id, "revision": j.Revision.UTC().Format(time.RFC3339Nano),
					"status": j.Status, "issues": issues, "goesTo": n})
			}
			values["closedAt"] = nil
		}
		if j.ActivatedAt.IsZero() || closed && !j.newsletter() {
			values["activatedAt"] = w.nowUTC().Format(time.RFC3339Nano)
		}
		values["lastError"] = ""
	case "pause":
		if !journeyTransitionAllowed(j.Status, action) {
			return nil, refusal("Only an active automation can be paused.")
		}
		target = "paused"
	case "archive":
		target = "archived"
	default:
		return nil, refusal("choose activate, pause or archive")
	}
	revision := w.revisionAfter(j.Revision)
	values["status"], values["versionTime"] = target, revision.Format(time.RFC3339Nano)
	if err = w.journeyWrite(ctx, hold, "setJourneyStatus", j.AccountID, values); err != nil {
		return nil, err
	}
	return journeyReceipt(id, revision, target, true, issues)
}

// stillGoesTo is how many runs of a newsletter are not done yet.
func (w *Worker) stillGoesTo(ctx context.Context, id string) (string, error) {
	instance, err := asInstanceByPlace(ctx, "counts")
	if err != nil {
		return "", err
	}
	all := 0
	for _, status := range []string{"active", "waiting"} {
		n, _, err := w.store.count(instance, "journeyEnrollmentCounts", map[string]any{"journeyId": id, "status": status})
		if err != nil {
			return "", err
		}
		all += n
	}
	return strconv.Itoa(all), nil
}

// switchLocks are the locks of what a series is judged by when it is turned on,
// taken after its own, in this order: its templates, its audience and its
// senders, each once. Whoever saves one of them holds that one lock alone, and a
// send, a move and a sign-up take none of them, so nobody waits in a circle.
func (j journeyRow) switchLocks() []string {
	var templates, senders []string
	for _, step := range j.Steps {
		if id := bare(step.TemplateID); id != "" {
			templates = append(templates, templateLock(id))
		}
		if id := bare(step.SenderIdentityID); id != "" {
			senders = append(senders, senderLock(id))
		}
	}
	slices.Sort(templates)
	slices.Sort(senders)
	keys := slices.Compact(templates)
	if id := bare(j.Trigger.AudienceID); id != "" {
		keys = append(keys, audienceLock(id))
	}
	return append(keys, slices.Compact(senders)...)
}

// A journey write keeps the shared lock through its bounded durable append even
// if the request leaves. Verify before every append; a lost lock permits none.
// account is the journey's organization, which the permit names.
func (w *Worker) journeyWrite(ctx context.Context, hold gateHold, mutation, account string, values map[string]any) error {
	return w.lockedWrite(ctx, hold, mutation, str(values, "journeyId"), account, values)
}

func journeyTransitionAllowed(status, action string) bool {
	switch action {
	case "activate":
		return status == "draft" || status == "paused"
	case "pause":
		return status == "active"
	case "archive":
		return status != "archived"
	}
	return false
}

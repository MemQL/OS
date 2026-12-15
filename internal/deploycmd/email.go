package deploycmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"regexp"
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

// emailSlug is how an owner's files name a sender, an audience, a template or
// a journey.
var emailSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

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

// The files an owner keeps an organization's email in. Each is decoded
// strictly: a field its type does not have is an error naming the file.
type (
	senderFile struct {
		Slug     string `json:"slug"`
		Address  string `json:"address"`
		FromName string `json:"fromName"`
		ReplyTo  string `json:"replyTo"`
		Status   string `json:"status"`
		Notes    string `json:"notes"`
	}
	audienceFile struct {
		Slug         string `json:"slug"`
		Name         string `json:"name"`
		Description  string `json:"description"`
		Confirmation string `json:"confirmation"`
		Status       string `json:"status"`
	}
	templateFile struct {
		Name      string `json:"name"`
		Subject   string `json:"subject"`
		Preheader string `json:"preheader"`
		Purpose   string `json:"purpose"`
		Status    string `json:"status"`
	}
	journeyFile struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Trigger     struct {
			Kind     string `json:"kind"`
			Audience string `json:"audience"`
		} `json:"trigger"`
		Steps []struct {
			ID          string  `json:"id"`
			Kind        string  `json:"kind"`
			Template    *string `json:"template"`
			Sender      *string `json:"sender"`
			Days        *int    `json:"days"`
			Hours       *int    `json:"hours"`
			Minutes     *int    `json:"minutes"`
			TimeoutDays *int    `json:"timeoutDays"`
		} `json:"steps"`
	}
)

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
// slug a journey names within them, then reads each item's row; a journey
// that is on, or archived, and whose file changes it stops the run before
// anything is written. Then, senders first, then audiences, templates and
// journeys, it saves each item that is new or differs from its row, and turns
// a template to its file's status. It never turns a journey on. A refusal
// stops the run with an error naming the item and the items applied before
// it.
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

// differs reports whether a save of the item would change its row: whether a
// field its file sets, after the defaults, differs from the stored one. A
// template's status is not among them.
func (it *emailItem) differs() bool {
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
	var trigger struct {
		Kind       string `json:"kind"`
		AudienceID string `json:"audienceId"`
	}
	var steps []emailStep
	if decodeStored(row["trigger"], &trigger) != nil || decodeStored(row["steps"], &steps) != nil {
		return true
	}
	want, _ := s["trigger"].(map[string]any)
	return s["name"] != col(row, "name") || s["description"] != col(row, "description") ||
		want["kind"] != trigger.Kind || want["audienceId"] != bareOf(trigger.AudienceID) || !slices.Equal(it.steps, steps)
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

// apply saves the item when it differs from its row, and then turns a
// template to its file's status: publish, archive, or a save, which leaves it
// a draft, each at the revision the call before answered. It answers what
// became of the item and the issues the instance answered.
func (it *emailItem) apply(ctx context.Context, c Call) (string, []any, error) {
	result, issues := "unchanged", []any{}
	revision, status := col(it.stored, "createdAt"), orDefault(col(it.stored, "status"), "draft")
	call := func(action string) (map[string]any, error) {
		args := maps.Clone(it.save)
		if revision != "" && (it.kind == "template" || it.kind == "journey") {
			args["expectedRevision"] = revision
		}
		if it.kind == "template" {
			args["action"] = action
		}
		receipt, err := single(ctx, c, emailOps[it.kind].save, args)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", action, err)
		}
		if list, ok := receipt["issues"].([]any); ok {
			issues = list
		}
		revision, status = col(receipt, "revision"), col(receipt, "status")
		result = "updated"
		if it.stored == nil {
			result = "created"
		} else if receipt["saved"] == false {
			result = "unchanged"
		}
		return receipt, nil
	}
	if it.differs() {
		if _, err := call("save"); err != nil {
			return "", nil, err
		}
	}
	if it.kind == "template" && it.status != status {
		saved := result != "unchanged"
		if _, err := call(map[string]string{"draft": "save", "ready": "publish", "archived": "archive"}[it.status]); err != nil {
			if saved {
				return "", nil, fmt.Errorf("%w; its content was saved as a draft", err)
			}
			return "", nil, err
		}
	}
	return result, issues, nil
}

// readEmailFiles reads an owner's email files: senders.json, audiences.json,
// templates/ and journeys/, each optional but not all. A template is
// templates/<slug>.json with templates/<slug>.txt, its text, and optionally
// templates/<slug>.html; a journey is journeys/<slug>.json. It answers the
// items in the order they are applied, each with its save's arguments, slugs
// resolved to ids.
func readEmailFiles(account string, files fs.FS) ([]*emailItem, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, fmt.Errorf("the email files: %w", err)
	}
	if !slices.ContainsFunc(entries, func(e fs.DirEntry) bool {
		return !e.IsDir() && (e.Name() == "senders.json" || e.Name() == "audiences.json") || e.IsDir() && (e.Name() == "templates" || e.Name() == "journeys")
	}) {
		return nil, errors.New("the directory holds none of senders.json, audiences.json, templates/ or journeys/")
	}
	var items []*emailItem
	slugs := map[string]map[string]bool{"sender": {}, "audience": {}, "template": {}}
	add := func(kind, slug, file string, save map[string]any) (*emailItem, error) {
		if !emailSlug.MatchString(slug) {
			return nil, fmt.Errorf("%s: the slug %q is not lower-case letters, digits and hyphens, up to 64, starting with a letter or digit", file, slug)
		}
		if slugs[kind][slug] {
			return nil, fmt.Errorf("%s: the slug %q is given twice", file, slug)
		}
		if slugs[kind] != nil {
			slugs[kind][slug] = true
		}
		id := stableID(account, kind, slug)
		save[emailOps[kind].id], save["accountId"] = id, account
		it := &emailItem{kind: kind, slug: slug, file: file, id: id, save: save}
		items = append(items, it)
		return it, nil
	}
	oneOf := func(file, field, value string, allowed ...string) error {
		if !slices.Contains(allowed, value) {
			return fmt.Errorf("%s: the %s %q is not one of %s", file, field, value, strings.Join(allowed, ", "))
		}
		return nil
	}

	var senders []senderFile
	if err := decodeEmailFile(files, "senders.json", &senders); err != nil {
		return nil, err
	}
	for _, f := range senders {
		status := orDefault(f.Status, "active")
		if err := oneOf("senders.json: "+f.Slug, "status", status, "active", "disabled"); err != nil {
			return nil, err
		}
		if _, err := add("sender", f.Slug, "senders.json", map[string]any{"address": strings.ToLower(strings.TrimSpace(f.Address)),
			"fromName": strings.TrimSpace(f.FromName), "replyTo": strings.TrimSpace(f.ReplyTo), "status": status, "notes": strings.TrimSpace(f.Notes)}); err != nil {
			return nil, err
		}
	}
	var audiences []audienceFile
	if err := decodeEmailFile(files, "audiences.json", &audiences); err != nil {
		return nil, err
	}
	for _, f := range audiences {
		confirmation, status := orDefault(f.Confirmation, "none"), orDefault(f.Status, "active")
		if err := oneOf("audiences.json: "+f.Slug, "confirmation", confirmation, "none", "required"); err != nil {
			return nil, err
		}
		if err := oneOf("audiences.json: "+f.Slug, "status", status, "active", "archived"); err != nil {
			return nil, err
		}
		if _, err := add("audience", f.Slug, "audiences.json", map[string]any{"name": strings.TrimSpace(f.Name),
			"description": strings.TrimSpace(f.Description), "confirmation": confirmation, "status": status}); err != nil {
			return nil, err
		}
	}

	templates, err := folder(files, "templates")
	if err != nil {
		return nil, err
	}
	for _, name := range templates {
		file, ext := "templates/"+name, path.Ext(name)
		slug := strings.TrimSuffix(name, ext)
		switch {
		case ext == ".txt" || ext == ".html":
			if !slices.Contains(templates, slug+".json") {
				return nil, fmt.Errorf("%s has no templates/%s.json", file, slug)
			}
			continue
		case ext != ".json":
			continue
		case !slices.Contains(templates, slug+".txt"):
			return nil, fmt.Errorf("%s has no templates/%s.txt", file, slug)
		}
		var f templateFile
		if err := decodeEmailFile(files, file, &f); err != nil {
			return nil, err
		}
		purpose, status := orDefault(f.Purpose, "marketing"), orDefault(f.Status, "draft")
		if err := oneOf(file, "purpose", purpose, "marketing", "transactional"); err != nil {
			return nil, err
		}
		if err := oneOf(file, "status", status, "draft", "ready", "archived"); err != nil {
			return nil, err
		}
		text, err := fs.ReadFile(files, "templates/"+slug+".txt")
		if err != nil {
			return nil, err
		}
		html, err := fs.ReadFile(files, "templates/"+slug+".html")
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		it, err := add("template", slug, file, map[string]any{"name": strings.TrimSpace(f.Name), "purpose": purpose,
			"content": map[string]any{"subject": f.Subject, "preheader": f.Preheader, "textBody": string(text), "htmlBody": string(html)}})
		if err != nil {
			return nil, err
		}
		it.status = status
	}

	journeys, err := folder(files, "journeys")
	if err != nil {
		return nil, err
	}
	for _, name := range journeys {
		if path.Ext(name) != ".json" {
			continue
		}
		file, slug := "journeys/"+name, strings.TrimSuffix(name, ".json")
		var f journeyFile
		if err := decodeEmailFile(files, file, &f); err != nil {
			return nil, err
		}
		if err := oneOf(file, "trigger kind", f.Trigger.Kind, "joined", "confirmed"); err != nil {
			return nil, err
		}
		resolve := func(kind, slug, where, holder string) (string, error) {
			if slug != "" && !slugs[kind][slug] {
				return "", fmt.Errorf("%s: %s names %s %q, which %s does not hold", file, where, kind, slug, holder)
			}
			if slug == "" {
				return "", nil
			}
			return stableID(account, kind, slug), nil
		}
		audience, err := resolve("audience", f.Trigger.Audience, "the trigger", "audiences.json")
		if err != nil {
			return nil, err
		}
		steps, args := []emailStep{}, []any{}
		for _, st := range f.Steps {
			step, uses := emailStep{ID: st.ID, Kind: st.Kind}, map[string]string{
				"send": "sends an email", "confirm": "asks for confirmation", "wait": "waits"}[st.Kind]
			if err := oneOf(file+": step "+st.ID, "kind", st.Kind, "send", "confirm", "wait"); err != nil {
				return nil, err
			}
			for _, field := range []struct {
				name  string
				named bool
				kinds []string
			}{
				{"template", st.Template != nil, []string{"send", "confirm"}}, {"sender", st.Sender != nil, []string{"send", "confirm"}},
				{"days", st.Days != nil, []string{"wait"}}, {"hours", st.Hours != nil, []string{"wait"}}, {"minutes", st.Minutes != nil, []string{"wait"}},
				{"timeoutDays", st.TimeoutDays != nil, []string{"confirm"}},
			} {
				if field.named && !slices.Contains(field.kinds, st.Kind) {
					return nil, fmt.Errorf("%s: step %s %s and takes no %s", file, st.ID, uses, field.name)
				}
			}
			arg := map[string]any{"id": st.ID, "kind": st.Kind}
			if st.Kind == "wait" {
				step.Days, step.Hours, step.Minutes = deref(st.Days, 0), deref(st.Hours, 0), deref(st.Minutes, 0)
				arg["days"], arg["hours"], arg["minutes"] = step.Days, step.Hours, step.Minutes
			} else {
				where := "step " + st.ID
				if step.TemplateID, err = resolve("template", derefText(st.Template), where, "templates/"); err != nil {
					return nil, err
				}
				if step.SenderIdentityID, err = resolve("sender", derefText(st.Sender), where, "senders.json"); err != nil {
					return nil, err
				}
				arg["templateId"], arg["senderIdentityId"] = step.TemplateID, step.SenderIdentityID
				if st.Kind == "confirm" {
					step.TimeoutDays = deref(st.TimeoutDays, 7)
					arg["timeoutDays"] = step.TimeoutDays
				}
			}
			steps, args = append(steps, step), append(args, arg)
		}
		it, err := add("journey", slug, file, map[string]any{"name": strings.TrimSpace(f.Name), "description": strings.TrimSpace(f.Description),
			"trigger": map[string]any{"kind": f.Trigger.Kind, "audienceId": audience}, "steps": args})
		if err != nil {
			return nil, err
		}
		it.steps = steps
	}
	return items, nil
}

func deref(n *int, fallback int) int {
	if n == nil {
		return fallback
	}
	return *n
}

func derefText(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// folder is the names of the files in one of the email folders, in order;
// none when there is no such folder.
func folder(files fs.FS, dir string) ([]string, error) {
	entries, err := fs.ReadDir(files, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s/: %w", dir, err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// decodeEmailFile reads the one JSON value of the file name into out, refusing
// a field out does not have; a file that is not there leaves out as it is.
func decodeEmailFile(files fs.FS, name string, out any) error {
	data, err := fs.ReadFile(files, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("%s: holds more than one JSON value", name)
	}
	return nil
}

// EmailJourney turns one of an organization's journeys on, pauses it or
// archives it, at the revision it reads first. A journey with a wait under one
// hour is turned on only with shortWaits: such a wait is for a trial. It
// answers the journey's status and revision and its waits, in minutes.
func EmailJourney(ctx context.Context, c Call, id, state string, shortWaits bool) (map[string]any, error) {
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
	receipt, err := single(ctx, c, "builtin campaignSetJourneyState", map[string]any{"journeyId": id, "action": action, "expectedRevision": col(rows[0], "createdAt")})
	if err != nil {
		return nil, err
	}
	return map[string]any{"journeyId": id, "status": col(receipt, "status"), "revision": col(receipt, "revision"), "waits": waits}, nil
}

// EmailRetry starts a journey's failed runs again: every one, or the one
// named.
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
	return map[string]any{"retried": retried}, nil
}

// EmailStatus reads, and only reads, where an organization's email stands:
// whether it can send, its audiences with how many people each holds and how
// many can be mailed, and its journeys with their runs in each status.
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
	readiness := map[string]any{"accountId": bareOf(col(ready, "accountId")), "ready": ready["ready"] == true, "reason": col(ready, "reason"),
		"senderRefusal": col(ready, "senderRefusal"),
		"connection":    map[string]any{"connected": connection["connected"] == true, "fingerprint": col(connection, "fingerprint")}}
	count := func(op string, args map[string]any) (int, error) {
		row, err := single(ctx, c, op, args)
		if err != nil {
			return 0, err
		}
		return number(row, "count")
	}
	rows, err := c(ctx, "query audiences", map[string]any{"accountId": account})
	if err != nil {
		return nil, err
	}
	audiences := []map[string]any{}
	for _, row := range rows {
		id := bareOf(col(row, "id"))
		recipients, err := count("query audienceRosterSize", map[string]any{"audienceId": id})
		if err != nil {
			return nil, err
		}
		subscribers, err := count("query audienceSubscriberCount", map[string]any{"audienceId": id})
		if err != nil {
			return nil, err
		}
		audiences = append(audiences, map[string]any{"id": id, "name": col(row, "name"), "status": orDefault(col(row, "status"), "active"),
			"confirmation": orDefault(col(row, "confirmation"), "none"), "recipients": recipients, "subscribers": subscribers})
	}
	if rows, err = c(ctx, "query journeys", map[string]any{"accountId": account}); err != nil {
		return nil, err
	}
	journeys := []map[string]any{}
	for _, row := range rows {
		id, enrollments := bareOf(col(row, "id")), map[string]any{}
		for _, status := range []string{"active", "waiting", "completed", "exited", "failed"} {
			if enrollments[status], err = count("query journeyEnrollmentCounts", map[string]any{"journeyId": id, "status": status}); err != nil {
				return nil, err
			}
		}
		journeys = append(journeys, map[string]any{"id": id, "name": col(row, "name"), "status": col(row, "status"), "lastError": col(row, "lastError"),
			"enrollments": enrollments})
	}
	return map[string]any{"accountId": account, "readiness": readiness, "audiences": audiences, "journeys": journeys}, nil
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

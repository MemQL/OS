package deploycmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

// emailSlug is how an owner's files name a sender, an audience, a template or
// a journey.
var emailSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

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

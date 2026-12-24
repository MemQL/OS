package assistantdoor

// catalogue.go: what the door knows of the apps. The person's own catalogue
// says which apps and tasks are theirs; the marks say which of those an
// assistant may use. Neither grants anything.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/MemQL/OS/discovery"
)

// myApps is the person's apps, as their own catalogue has them now.
func (d *door) myApps(r *http.Request) (discovery.Answer, error) {
	return d.catalogue(r, "myApps", nil)
}

// appForMe is one app as the person may use it now, and with record what they
// may do with that record. recordType is "" in an app that has no records.
func (d *door) appForMe(r *http.Request, app, record, recordType string) (discovery.Answer, error) {
	args := map[string]any{"app": app}
	if record != "" {
		args["recordId"] = record
		if recordType != "" {
			args["recordType"] = recordType
		}
	}
	return d.catalogue(r, "appForMe", args)
}

// catalogue runs one of the catalogue's reads, which answer one row. A row
// that is not an answer is a failure, never an empty catalogue.
func (d *door) catalogue(r *http.Request, operation string, args map[string]any) (discovery.Answer, error) {
	var none, answer discovery.Answer
	result, err := d.run.Run(r, operation, args, "")
	if err != nil {
		return none, err
	}
	if len(result.Rows) != 1 {
		return none, errors.New("the catalogue answered no one row")
	}
	data, err := json.Marshal(result.Rows[0])
	if err == nil {
		err = json.Unmarshal(data, &answer)
	}
	if err != nil {
		return none, fmt.Errorf("reading the catalogue's answer: %w", err)
	}
	if answer.Version != 1 {
		return none, errors.New("the row is not a catalogue answer of a version the door reads")
	}
	return answer, nil
}

// registeredApp says whether any app registered under id, and what kind of
// record it takes, if any.
func registeredApp(id string) (recordType string, ok bool) {
	_, _, ok = discovery.Registered(id)
	return discovery.RecordType(id), ok
}

// intents is every form a mark offers its task in, each with its words.
func intents(m discovery.Mark) []discovery.OfferedIntent {
	forms := []discovery.OfferedIntent{{Intent: m.Intent, Effect: m.Effect}}
	if m.Offered.Action != nil {
		forms = append(forms, m.Offered.Action.Intents...)
	}
	return forms
}

// mark is the offer of a task in an app's answer. An intent that no mark names
// was reviewed by nobody, and has none.
func (d *door) mark(app string, t discovery.Task) (discovery.Mark, bool) {
	for _, m := range d.marks {
		if m.App == app && m.Operation == t.Operation &&
			slices.ContainsFunc(intents(m), func(form discovery.OfferedIntent) bool { return form.Intent == t.Intent }) {
			return m, true
		}
	}
	return discovery.Mark{}, false
}

// revision names a task as it is offered now: 12 hex characters that change
// when anything of the task or of its mark does. It is not evidence of
// permission.
func revision(t discovery.Task, m discovery.Mark) string {
	// Both hold only what was read from JSON or written as constants, so
	// neither can fail to encode.
	data, _ := json.Marshal([]any{t, m})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:12]
}

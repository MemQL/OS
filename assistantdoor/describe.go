package assistantdoor

// describe.go: the two tools that say what there is. They answer with names,
// purposes, task names and the words of each task, and with no data of the
// person's beyond their name, their account's and the assistant's. Their size
// follows what the apps declare, not what anybody keeps in them.

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"unicode"
	"unicode/utf8"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Why a task is told by its title alone.
const (
	notOpen  = "not open to assistants"
	needsYou = "needs you, signed in"
	// for a task with a touch, where nobody can be asked for one. Its app need not have a
	// screen for it, so nobody is sent to one.
	notHere = "not possible here just now"
)

// maxRecordBytes is the longest record id the catalogue takes.
const maxRecordBytes = 128

var recordTypeName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type appEntry struct {
	App     string `json:"app"`
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	Offered bool   `json:"offered"`
}

type appsAnswer struct {
	Person    string     `json:"person"`
	Account   string     `json:"account"`
	Assistant string     `json:"assistant"`
	Apps      []appEntry `json:"apps"`
}

// inputEntry is an input the assistant supplies. The inputs the door fills are
// not shown.
type inputEntry struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
	Choices  []any  `json:"choices,omitempty"`
	Says     string `json:"says,omitempty"`
}

// fieldEntry is a value a read answers, and what the app says it is.
type fieldEntry struct {
	Name string `json:"name"`
	Says string `json:"says"`
}

type readEntry struct {
	Task             string       `json:"task"`
	Says             string       `json:"says"`
	Shape            string       `json:"shape"`
	Inputs           []inputEntry `json:"inputs"`
	Fields           []fieldEntry `json:"fields"`
	NeedsRecord      bool         `json:"needsRecord"`
	RecordType       string       `json:"recordType,omitempty"`
	Paged            bool         `json:"paged"`
	ReadAgainSeconds int          `json:"readAgainSeconds"`
	Revision         string       `json:"revision,omitempty"`
}

type actionEntry struct {
	Task        string       `json:"task"`
	Says        string       `json:"says"`
	NeedsRecord bool         `json:"needsRecord"`
	RecordType  string       `json:"recordType,omitempty"`
	Touch       bool         `json:"touch,omitempty"` // the person approves it first
	Inputs      []inputEntry `json:"inputs"`
	// Changes are the reads whose answers the action changes.
	Changes  []string `json:"changes"`
	Revision string   `json:"revision,omitempty"`
}

// heldBack is something an assistant cannot do, by its title and nothing else.
type heldBack struct {
	Title string `json:"title"`
	Why   string `json:"why"`
}

type appDescription struct {
	App        string        `json:"app"`
	Name       string        `json:"name"`
	Purpose    string        `json:"purpose"`
	Reads      []readEntry   `json:"reads"`
	Actions    []actionEntry `json:"actions"`
	NotOffered []heldBack    `json:"notOffered"`
}

// hold lists a title once for each reason, however many tasks read the same.
func (a *appDescription) hold(title, why string) {
	if entry := (heldBack{title, why}); !slices.Contains(a.NotOffered, entry) {
		a.NotOffered = append(a.NotOffered, entry)
	}
}

type describeInputs struct {
	App        string `json:"app"`
	Record     string `json:"record,omitempty"`
	RecordType string `json:"recordType,omitempty"`
}

// catalogueTools are list_apps and describe_app.
func (d *door) catalogueTools() []tool {
	reads := &mcp.ToolAnnotations{ReadOnlyHint: true}
	return []tool{
		newTool(mcp.Tool{
			Name: "list_apps", Title: "List apps", Annotations: reads,
			Description: "Lists the apps you can work in for the person who connected you, and whether anything in each is open to assistants. Call this first.",
		}, d.listApps),
		newTool(mcp.Tool{
			Name: "describe_app", Title: "Describe an app", Annotations: reads,
			Description: "Describes one app: what you can read, what you can change, and what the person must do themselves. An action with \"touch\" is one the person approves with their passkey. Pass a record to learn what can be done with that record. Use only the task names it returns.",
		}, d.describeApp),
	}
}

func (d *door) listApps(ctx context.Context, r *http.Request, who app.Assistant, _ struct{}) (any, error) {
	answer, err := d.myApps(r)
	if err != nil {
		return nil, catalogueFailure(ctx, err)
	}
	out := appsAnswer{Person: who.Name, Account: who.AccountName, Assistant: who.Label, Apps: []appEntry{}}
	for _, a := range answer.Apps {
		offered := slices.ContainsFunc(d.marks, func(m discovery.Mark) bool { return m.App == a.ID && d.open(m) })
		out.Apps = append(out.Apps, appEntry{App: a.ID, Name: a.Name, Purpose: a.Purpose, Offered: offered})
	}
	return out, nil
}

func (d *door) describeApp(ctx context.Context, r *http.Request, _ app.Assistant, in describeInputs) (any, error) {
	theirs, err := d.personsApp(ctx, r, in)
	if err != nil {
		return nil, err
	}
	return d.describe(theirs, in.Record != ""), nil
}

// personsApp is an app as the person has it now, with what they may do with
// the record when one is given. Whatever takes an app and a record from an
// assistant asks here, so that all refuse the same alike.
func (d *door) personsApp(ctx context.Context, r *http.Request, in describeInputs) (*discovery.Description, error) {
	own, registered := d.registered(in.App)
	if !registered {
		return nil, refuse("not_offered")
	}
	switch {
	case len(in.Record) > maxRecordBytes,
		in.Record == "" && in.RecordType != "",
		in.Record != "" && own == "":
		return nil, refuse("invalid_input", "record")
	case in.RecordType != "" && !recordTypeName.MatchString(in.RecordType):
		return nil, refuse("invalid_input", "recordType")
	}
	recordType := in.RecordType
	if recordType == "" {
		recordType = own
	}
	answer, err := d.appForMe(r, in.App, in.Record, recordType)
	var refused *app.QueryRefusal
	// The read refuses a record or a type its app does not take, which only
	// the app knows.
	if in.Record != "" && errors.As(err, &refused) && refused.Status == http.StatusBadRequest &&
		refused.Code != string(memql.ErrorCodeUnknownFunction) && refused.Code != memql.ErrNotLicensed.Code {
		wrong := []string{"record"}
		if in.RecordType != "" {
			wrong = append(wrong, "recordType")
		}
		return nil, refuse("invalid_input", wrong...)
	}
	if errors.As(err, &refused) && refused.Code == memql.ErrNotLicensed.Code && discovery.Ended(in.App) {
		gone := refuse("not_allowed")
		gone.Message = noLongerThere
		return nil, gone
	}
	if err != nil {
		return nil, catalogueFailure(ctx, err)
	}
	if answer.App == nil || answer.App.ID != in.App {
		return nil, refuse("not_allowed")
	}
	return answer.App, nil
}

// catalogueFailure is refusalOf for a read of the catalogue. Its arguments are
// the door's own, so one the Engine finds wrong is the door's own mistake.
func catalogueFailure(ctx context.Context, err error) error {
	var refused *app.QueryRefusal
	if errors.As(err, &refused) && refused.Status == http.StatusBadRequest && refused.Code != memql.ErrNotLicensed.Code {
		return err
	}
	return refusalOf(ctx, err)
}

// describe is one app's answer as an assistant is told it. The answer has the
// tasks the person may run as things are: without a record, none that needs
// one, so those are told from their marks, with no revision to hold a call to.
// Where places decide the answer says which of them are the person's.
func (d *door) describe(a *discovery.Description, withRecord bool) appDescription {
	out := appDescription{App: a.ID, Name: a.Name, Purpose: a.Purpose,
		Reads: []readEntry{}, Actions: []actionEntry{}, NotOffered: []heldBack{}}
	for _, t := range a.Tasks {
		m, offered := d.mark(a.ID, t)
		switch {
		case t.Confirm && touchOf(m) == "":
			out.hold(title(t), needsYou)
		case !d.open(m):
			out.hold(title(t), notHere)
		case !offered:
			out.hold(title(t), notOpen)
		default:
			d.offer(&out, m, t.ID, t.Effect, t.Shape, supplied(t.Inputs), revision(t, m))
		}
	}
	for _, w := range a.Workflows {
		out.hold(w.Title, needsYou)
	}
	if withRecord {
		return out
	}
	for _, m := range d.marks {
		if m.App != a.ID || !m.RequiresRecord || a.WithRecord != nil && !slices.Contains(a.WithRecord, m.Operation) {
			continue
		}
		for _, form := range intents(m) {
			if !d.open(m) {
				out.hold(title(discovery.Task{Intent: form.Intent, Subject: m.Subject}), notHere)
				continue
			}
			d.offer(&out, m, m.Operation+"."+form.Intent, form.Effect, m.Shape, []inputEntry{}, "")
		}
	}
	return out
}

// offer puts a marked task among the reads or the actions.
func (d *door) offer(out *appDescription, m discovery.Mark, task, says, shape string, inputs []inputEntry, revision string) {
	if read := m.Offered.Read; read != nil {
		fields := make([]fieldEntry, len(read.Fields))
		for i, field := range read.Fields {
			fields[i] = fieldEntry(field)
		}
		out.Reads = append(out.Reads, readEntry{Task: task, Says: says, Shape: shape, Inputs: inputs, Fields: fields,
			NeedsRecord: m.RequiresRecord, RecordType: m.RecordType, Paged: read.Next != "", ReadAgainSeconds: readAgain(read), Revision: revision})
		return
	}
	out.Actions = append(out.Actions, actionEntry{Task: task, Says: says, NeedsRecord: m.RequiresRecord, RecordType: m.RecordType,
		Touch: touchOf(m) != "", Inputs: inputs, Changes: d.changes(m), Revision: revision})
}

// changes are the offered reads of the operations an action affects.
func (d *door) changes(action discovery.Mark) []string {
	ids := []string{}
	for _, operation := range action.Affects {
		for _, m := range d.marks {
			if m.App == action.App && m.Operation == operation && m.Offered.Read != nil {
				ids = append(ids, m.Operation+"."+m.Intent)
			}
		}
	}
	return ids
}

// supplied is the inputs an assistant gives of its own.
func supplied(inputs []discovery.Input) []inputEntry {
	entries := []inputEntry{}
	for _, in := range inputs {
		if in.Source == discovery.Person {
			entries = append(entries, inputEntry{Name: in.Name, Type: in.Type, Required: in.Required, Choices: in.Choices, Says: in.Description})
		}
	}
	return entries
}

// title is a task's label, else its intent and subject, such as "Rename
// machine". The catalogue offers no task without both.
func title(t discovery.Task) string {
	if t.Label != "" {
		return t.Label
	}
	words := t.Intent + " " + t.Subject
	first, size := utf8.DecodeRuneInString(words)
	return string(unicode.ToUpper(first)) + words[size:]
}

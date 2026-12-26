package assistantdoor

// read.go: read_data, which runs a read an app opened to assistants. A
// provider answers an assistant as it answers the person, so what is kept from
// an assistant is kept here: an answer leaves with the fields the task's mark
// names and no other.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/OS/discovery"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type readDataInputs struct {
	App        string         `json:"app"`
	Task       string         `json:"task"`
	Inputs     map[string]any `json:"inputs,omitempty"`
	Record     string         `json:"record,omitempty"`
	RecordType string         `json:"recordType,omitempty"`
	After      string         `json:"after,omitempty"`
	Revision   string         `json:"revision,omitempty"`
}

// shownRow is one row of a read as an assistant is given it.
type shownRow struct {
	ID     string         `json:"id"`
	Fields map[string]any `json:"fields"`
}

type readResult struct {
	// Each row is written by itself, so that the answer can end after any.
	Rows []json.RawMessage `json:"rows"`
	Next string            `json:"next,omitempty"`
	// Cut says that there were more rows than the answer has room for. The next page has
	// them when there is one, and otherwise nothing does.
	Cut              bool   `json:"cut,omitempty"`
	ReadAt           string `json:"readAt"`
	ReadAgainSeconds int    `json:"readAgainSeconds"`
}

// readTools is read_data.
func (d *door) readTools() []tool {
	return []tool{
		newTool(mcp.Tool{
			Name: "read_data", Title: "Read data", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
			Description: "Runs one read task from describe_app as the person. Returns rows of safe fields, \"next\" when there is another page, which you pass as \"after\" to get it, and how soon to read again. When \"cut\" is true, not everything fitted.",
		}, d.readData),
	}
}

func (d *door) readData(ctx context.Context, r *http.Request, who app.Assistant, in readDataInputs) (any, error) {
	o, err := d.find(ctx, r, in.App, in.Task, in.Record, in.RecordType, in.Revision)
	if err != nil {
		return nil, err
	}
	read := o.Mark.Offered.Read
	if read == nil {
		return nil, refuse("invalid_input", "task")
	}
	args, err := compose(o, who.Account, in.After, in.Inputs)
	if err != nil {
		return nil, refusalOf(ctx, err)
	}
	// A marker of a next page is one of the arguments, so there is no cursor.
	result, err := d.run.Run(r, o.Mark.Operation, args, "")
	if err != nil {
		return nil, refusalOf(ctx, err)
	}
	out := readResult{ReadAt: d.now().UTC().Format(time.RFC3339), ReadAgainSeconds: readAgain(read)}
	out.Rows, out.Next, err = shown(*read, o.Record, result.Rows)
	if err != nil {
		return nil, refusalOf(ctx, fmt.Errorf("the answer of %s: %w", o.Mark.Operation, err))
	}
	// Whoever knows no next page learns of it by this.
	out.Cut = read.SaysCut && in.After == "" && out.Next != ""
	return cut(out), nil
}

// readAgain is how soon a read's answer is worth asking for again.
func readAgain(read *discovery.OfferedRead) int {
	if read.ReadAgainSeconds == 0 {
		return 30
	}
	return read.ReadAgainSeconds
}

// shown is what of a read's answer an assistant is given, each row written,
// and the marker of its next page. record is the one the read was asked about.
//
// An answer that is not what the mark says is an error, never fewer rows or
// fields. The error names what the mark names and holds nothing of the answer.
func shown(read discovery.OfferedRead, record string, answered []map[string]any) ([]json.RawMessage, string, error) {
	if len(answered) != 1 {
		return nil, "", fmt.Errorf("%d rows and not one", len(answered))
	}
	answer := answered[0]
	var rows []shownRow
	if read.Rows == "" {
		fields, err := marked(read.Fields, answer)
		if err != nil {
			return nil, "", err
		}
		rows = []shownRow{{record, fields}}
	} else {
		elements, ok := answer[read.Rows].([]any)
		if !ok {
			return nil, "", fmt.Errorf("no list of rows at %q", read.Rows)
		}
		seen := map[string]bool{}
		for _, element := range elements {
			values, ok := element.(map[string]any)
			if !ok {
				return nil, "", errors.New("a row that is no object")
			}
			id, ok := recordID(values, read.Key)
			if !ok || seen[id] {
				return nil, "", fmt.Errorf("a row without a record id of its own at %q", read.Key)
			}
			seen[id] = true
			fields, err := marked(read.Fields, values)
			if err != nil {
				return nil, "", err
			}
			rows = append(rows, shownRow{id, fields})
		}
	}
	written := make([]json.RawMessage, len(rows))
	for i, row := range rows {
		var err error
		if written[i], err = json.Marshal(row); err != nil {
			return nil, "", err
		}
	}
	// The last page has no marker.
	var next string
	if value := answer[read.Next]; read.Next != "" && value != nil {
		var ok bool
		if next, ok = value.(string); !ok {
			return nil, "", fmt.Errorf("a marker at %q that is no text", read.Next)
		}
	}
	return written, next, nil
}

var (
	// kindOfID is the name of its kind that an id may carry in front.
	kindOfID = regexp.MustCompile(`^v\d+:[a-z0-9/]+:[A-Za-z0-9_]+:`)
	idName   = regexp.MustCompile(`^[\w.-]{1,128}$`)
)

// recordID is a row's record id, found at a dot path and read as the generated
// screens read one, so that it names the same record when it is sent back.
func recordID(row map[string]any, path string) (string, bool) {
	var value any = row
	for _, name := range strings.Split(path, ".") {
		object, _ := value.(map[string]any)
		value = object[name]
	}
	text, _ := value.(string)
	id := kindOfID.ReplaceAllString(text, "")
	return id, idName.MatchString(id)
}

// marked is the fields a mark names, out of the values of a row or a record.
func marked(named []discovery.OfferedField, values map[string]any) (map[string]any, error) {
	fields := map[string]any{}
	for _, field := range named {
		value, has := values[field.Name]
		if !has {
			return nil, fmt.Errorf("no value for the field %q", field.Name)
		}
		fields[field.Name] = unset(value)
	}
	return fields, nil
}

// neverSet is how a time that was never set is written.
var neverSet = time.Time{}.Format(time.RFC3339)

// unset is a value with each time that was never set, at any depth, as nothing:
// an assistant would take it for a time long ago.
func unset(value any) any {
	switch v := value.(type) {
	case string:
		if v == neverSet {
			return nil
		}
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = unset(v[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for name := range v {
			out[name] = unset(v[name])
		}
		return out
	}
	return value
}

// cut is the answer with as many of its rows as keep it under maxResultBytes.
// One that lost rows says so, and has no marker: the next page would not begin
// where this one ends.
func cut(out readResult) readResult {
	// Neither can fail to encode: every row is written already.
	size := func(out readResult) int {
		data, _ := json.Marshal(out)
		return len(`{"value":}`) + len(data)
	}
	if size(out) < maxResultBytes {
		return out
	}
	rows := out.Rows
	out.Rows, out.Next, out.Cut = []json.RawMessage{}, "", true
	used, n := size(out), 0
	// Each row brings a comma, but for the first.
	for ; n < len(rows) && used+len(rows[n])+min(n, 1) < maxResultBytes; n++ {
		used += len(rows[n]) + min(n, 1)
	}
	out.Rows = rows[:n]
	return out
}

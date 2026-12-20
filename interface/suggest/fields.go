package suggest

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
)

// Field is the installed public documentation of one field in a view that
// discovery has already permitted. It is never a value or a prompt.
type Field struct {
	Name, Documentation string
	Choices             []string
}

// A reviewed field meaning. Match the whole installed description and its
// choices, then contribute only this constant text. A changed declaration
// withdraws the field until its new meaning has been reviewed.
type fieldClause struct {
	app, subject, field, documentation string
	kinds                              []string
	label, evidence, brief, detail     string
	values, meanings                   []string
}

var (
	allViews = []string{"table", "record", "form"}
	readOnly = []string{"table", "record"}
)

var fieldClauses = []fieldClause{
	{"campaigns", "audience", "name", "Choose a short name, such as Product updates.", allViews,
		"Name", "a short name people recognize", "A short name for the audience.", "A short name that people recognize when they choose an audience.", nil, nil},
	{"campaigns", "audience", "description", "Describe who belongs here and how they join.", allViews,
		"Description", "who belongs and how they join", "Who belongs and how they join.", "Explains who belongs in this audience and how people join it.", nil, nil},
	{"campaigns", "audience", "status", "Only active audiences are available for new journeys. Archiving keeps their history.", allViews,
		"Status", "only active audiences are available for new journeys and archiving keeps their history", "Whether new journeys can use it.", "Only active audiences can start new journeys. An archived audience keeps its history.",
		[]string{"active", "archived"}, []string{"Available for new journeys", "Kept with its history and not offered to new journeys"}},
	{"campaigns", "audience", "confirmation", "Choose Required to keep new members pending until they confirm by email.", allViews,
		"Confirmation", "whether new members stay pending until they confirm by email", "Whether new members confirm by email.", "With Required, new members stay pending until they confirm by email. With None, they join without confirming.",
		[]string{"none", "required"}, []string{"New members join without confirming", "New members wait until they confirm by email"}},
	{"campaigns", "template", "name", "Name for the template, e.g. 'August product update'. Distinct from the subject line, which is what the recipient sees.", readOnly,
		"Name", "an internal name distinct from the subject line recipients see", "An internal name.", "An internal name for the template. Recipients see the subject line instead.", nil, nil},
	{"campaigns", "template", "status", "'draft' is being written; 'ready' may be sent; 'archived' stays readable for what names it and is offered to nothing.", readOnly,
		"Status", "draft is being written, ready may be sent and archived is offered to nothing", "Whether it can be sent.", "A draft is still being written and a ready template can be sent. An archived template stays readable where it is used and is offered for nothing new.",
		[]string{"draft", "ready", "archived"}, []string{"Still being written", "Can be sent", "Readable where it is used and offered for nothing new"}},
	{"campaigns", "template", "purpose", "'transactional' is a message about one person's own request: it carries no unsubscribe and is sent only to that person, never to a list, so a journey step refuses it. 'marketing' is everything else, and absent reads as marketing.", readOnly,
		"Purpose", "transactional messages answer one person's own request and never go to a list or journey, marketing is everything else", "Who it can be sent to.", "A transactional message answers one person's own request and is never sent to a list or used in a journey. Marketing covers everything else.",
		[]string{"marketing", "transactional"}, []string{"Any message that is not transactional", "Only for one person's own request, never a list or journey"}},
	{"campaigns", "sender", "address", "The From address, stored lowercase. It becomes a header, so it is checked to be one bare mailbox before it is stored.", readOnly,
		"Address", "the From address, checked to be a single mailbox", "The sending address.", "The From address. It is stored in lowercase and must be a single mailbox.", nil, nil},
	{"campaigns", "sender", "fromName", "The display name on the From header, e.g. 'Example News'. At most 100 characters.", readOnly,
		"From name", "the display name on the From header", "The sender name people see.", "The display name recipients see in the From header, up to 100 characters.", nil, nil},
	{"campaigns", "sender", "replyTo", "The Reply-To of mail sent as this identity. Empty means replies go to the sending address itself.", readOnly,
		"Reply-to", "where replies go, or the sending address when empty", "Where replies go.", "Where replies to this identity go. When it is empty, replies go to the sending address.", nil, nil},
	{"campaigns", "sender", "status", "Whether this identity may be used. 'disabled' retires a mailbox without deleting the row past deliveries name. A send naming a disabled identity is refused, never sent from another mailbox.", readOnly,
		"Status", "whether this identity may be used, and a send naming a disabled one is refused", "Whether mail can be sent as it.", "Only an active identity can send. A disabled identity is retired but kept for the deliveries that name it, and a send that names it is refused.",
		[]string{"active", "disabled"}, []string{"Can be used to send", "Retired, and a send naming it is refused"}},
}

type fieldPassage struct {
	Field    string   `json:"field"`
	Label    string   `json:"label"`
	Evidence string   `json:"documentation"`
	Values   []string `json:"values,omitempty"`
	clause   *fieldClause
}

// View is the reviewed reading of one permitted table, record or form, in
// the order of the view's own fields. It never contains a field value.
type View struct {
	Kind   string         `json:"view"`
	Fields []fieldPassage `json:"fields"`
}

// The form compiler appends a reviewed length bound to a description.
var lengthNote = regexp.MustCompile(` \([1-9][0-9]{0,5} characters? max\)$`)

func NewView(app, kind, subject string, fields []Field) *View {
	if !slices.Contains(allViews, kind) || len(fields) < 2 || len(fields) > 32 {
		return nil
	}
	v := &View{Kind: kind}
	seen := map[string]bool{}
	for _, f := range fields {
		if seen[f.Name] {
			return nil
		}
		seen[f.Name] = true
		if len(f.Documentation) > 1024 {
			continue
		}
		text := strings.Join(strings.Fields(f.Documentation), " ")
		if kind == "form" {
			text = lengthNote.ReplaceAllString(text, "")
		}
		for i := range fieldClauses {
			c := &fieldClauses[i]
			if c.app == app && c.subject == subject && c.field == f.Name && slices.Contains(c.kinds, kind) && c.documentation == text && slices.Equal(c.values, f.Choices) {
				v.Fields = append(v.Fields, fieldPassage{Field: c.field, Label: c.label, Evidence: c.evidence, Values: c.values, clause: c})
				break
			}
		}
	}
	if len(v.Fields) < 2 {
		return nil
	}
	return v
}

var fieldEdits = map[string][]string{
	"explanation": {"brief", "detail"},
	"values":      {"each", "none"},
	"component":   {"notes", "facts"},
}

func (v *View) Question() (string, []byte, json.RawMessage) {
	if v == nil || len(v.Fields) < 2 {
		return "", nil, nil
	}
	prompt := "Help a newcomer read this documented " + v.Kind + ". Interpret the documentation for each permitted field. Choose how much to explain, whether to explain each listed value and where to show the explanations. Use notes for short guidance beside each field or facts for a separate reference list. Return only the three choices in the schema."
	body, _ := json.Marshal(v)
	properties := map[string]any{}
	for name, values := range fieldEdits {
		properties[name] = map[string]any{"type": "string", "enum": values}
	}
	schema, _ := json.Marshal(map[string]any{"type": "object", "additionalProperties": false, "required": []string{"explanation", "values", "component"}, "properties": properties})
	return prompt, body, schema
}

type Meaning struct {
	Value   string `json:"value"`
	Meaning string `json:"meaning"`
}
type FieldExplanation struct {
	Field       string    `json:"field"`
	Label       string    `json:"label"`
	Explanation string    `json:"explanation"`
	Values      []Meaning `json:"values,omitempty"`
}
type FieldPresentation struct {
	Kind      string             `json:"kind"`
	Component string             `json:"component"`
	Fields    []FieldExplanation `json:"fields"`
}

// The model chooses three reviewed codes. The server writes every word.
func (v *View) Resolve(data []byte) *FieldPresentation {
	if v == nil || len(v.Fields) < 2 {
		return nil
	}
	values, ok := closedChoices(data, fieldEdits)
	if !ok {
		return nil
	}
	out := &FieldPresentation{Kind: v.Kind, Component: values["component"]}
	for _, p := range v.Fields {
		e := FieldExplanation{Field: p.Field, Label: p.Label, Explanation: p.clause.brief}
		if values["explanation"] == "detail" {
			e.Explanation = p.clause.detail
		}
		if values["values"] == "each" {
			for i, value := range p.clause.values {
				e.Values = append(e.Values, Meaning{value, p.clause.meanings[i]})
			}
		}
		out.Fields = append(out.Fields, e)
	}
	return out
}

// Read exactly one assignment per axis. Reject duplicate or case-folded
// keys, trailing input, and anything outside the closed schema.
func closedChoices(data []byte, edits map[string][]string) (map[string]string, bool) {
	if len(data) > 256 {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	values := map[string]string{}
	for d.More() {
		k, err := d.Token()
		name, ok := k.(string)
		var v string
		if err != nil || !ok || values[name] != "" || d.Decode(&v) != nil || !slices.Contains(edits[name], v) {
			return nil, false
		}
		values[name] = v
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || len(values) != len(edits) || d.Decode(new(any)) != io.EOF {
		return nil, false
	}
	return values, true
}

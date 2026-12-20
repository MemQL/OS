package suggest

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
)

// Document is an installed function description after discovery has checked
// the binding, grants and variant. It is never a prompt or a browser value.
type Document struct{ Subject, Intent, Operation, Documentation string }

// The review unit is one meaning of an operation. In particular, the read
// variant of a mixed operation cannot advertise its write variants. Match a
// reviewed clause, then contribute only constant text, never its surroundings.
type clause struct {
	app, subject, intent, operation, start, evidence, topic, brief, detail string
}

var clauses = []clause{
	{"fleet", "machine", "list", "fleetMachines", "List the machines visible in the current account.", "machines visible in the current account", "Machines", "Visible machines", "Find the machines you can see in this account."},
	{"fleet", "fleet settings", "read", "fleetSettings", "Read or update model assignments and limits.", "model assignments and limits", "Models", "Model assignments and limits", "Review the current model assignments and limits."},
	{"campaigns", "template", "list", "templatesForAccount", "List the selected organization's template summaries without message bodies.", "template summaries without message bodies", "Messages", "Template summaries", "Browse template summaries without opening message bodies."},
	{"campaigns", "audience", "list", "audiences", "An organization's audiences, or every audience the caller may read{order}.", "audiences the caller may read", "People", "Recipient lists", "Find your audiences."},
	{"campaigns", "journey", "list", "journeys", "An organization's email automations, or every one the caller may read{order}.", "email automations", "Messages", "Email automations", "Browse email automations."},
	{"campaigns", "sender", "list", "senderIdentitiesForAccount", "The sending identities of one organization{order}.", "sending identities", "People", "Sending identities", "Find the organization's sending identities."},
	{"campaigns", "delivery", "check", "campaignSendingReadiness", "Say whether an organization can send email now,", "whether an organization can send email now", "Delivery", "Email readiness", "Check whether the organization can send email now."},
	{"branding", "brand kit", "list", "brandKitList", "List the active kits of one account, including its default.", "active kits including the default", "Kits", "Active brand kits", "Browse active kits, including the account default."},
	{"branding", "brand outputs", "list", "brandOutputList", "List the files made from a kit for each platform:", "files made from a kit for each platform", "Files", "Platform files", "Find the files made from a kit for each platform."},
	{"identity", "profile", "read", "currentUser", "Get the authenticated caller's own user record.", "the caller's own user record", "Profile", "Personal profile", "Review your own profile information."},
	{"identity", "preferences", "edit", "updateMyPreferences", "Update the CALLER's own v1:identity:user.preferences: language, notifications and timezone.", "personal language, notifications and time zone", "Preferences", "Personal preferences", "Choose your language, notifications and time zone."},
	{"interface", "preferences", "read", "interfaceLookRead", "Read the caller's own look in one account:", "the caller's own look in one account", "Appearance", "Your appearance", "Review your own display settings for this account."},
	{"interface", "account appearance", "read", "interfaceAppearanceRead", "Read the look, the way to draw and the room of one account's screens,", "the look and spacing of one account's screens", "Appearance", "Account defaults", "Review this account's default appearance and spacing."},
	{"interface", "screen", "list", "interfaceVersionList", "List the versions of one screen in one account:", "versions of one screen in one account", "Screens", "Screen versions", "Compare the available versions of a screen."},
}

type passage struct {
	Subject  string `json:"subject"`
	Evidence string `json:"documentation"`
	Topic    string `json:"topic"`
	Activity string `json:"activity"`
	Brief    string `json:"brief"`
	Detail   string `json:"detail"`
}
type Reading []passage

// Some list documentation describes the order of results. Keep this as
// a separate semantic fact. Never infer ordering from an operation name.
// Unknown qualifiers fail closed instead of retaining an obsolete hint.
func (c clause) interpret(text string) (passage, bool) {
	if len(text) > 4096 {
		return passage{}, false
	}
	text = strings.Join(strings.Fields(text), " ")
	p := passage{c.subject, c.evidence, c.topic, verbs[c.intent], c.brief, c.detail}
	stem, ordered := strings.CutSuffix(c.start, "{order}.")
	if !ordered {
		return p, strings.HasPrefix(text, stem)
	}
	collection := map[string]string{"audience": "audiences", "journey": "email automations", "sender": "sending identities"}[c.subject]
	sentence, _, end := strings.Cut(text, ".")
	if !end || collection == "" {
		return passage{}, false
	}
	for _, suffix := range []string{"", ", newest first", ", oldest first"} {
		if sentence == stem+suffix || sentence == "List the "+collection+" this person can read"+suffix {
			p.Evidence += suffix
			p.Brief += suffix
			p.Detail = strings.TrimSuffix(p.Detail, ".") + suffix + "."
			return p, true
		}
	}
	return passage{}, false
}

var verbs = map[string]string{"read": "Review", "list": "Browse", "check": "Check", "edit": "Personalize"}

func NewReading(app string, docs []Document) Reading {
	if len(docs) > 256 {
		return nil
	}
	var r Reading
	for _, c := range clauses {
		if c.app != app || !slices.Contains(topics[app], c.subject) {
			continue
		}
		for _, d := range docs {
			if d.Subject != c.subject || d.Operation != c.operation || d.Intent != c.intent {
				continue
			}
			if p, ok := c.interpret(d.Documentation); ok {
				r = append(r, p)
				break
			}
		}
	}
	if len(r) < 2 {
		return nil
	}
	return r
}

func (r Reading) heading(key string) string {
	var labels []string
	for _, p := range r {
		label := p.Topic
		if key == "actions" {
			label = p.Activity
		}
		if !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	switch len(labels) {
	case 0:
		return ""
	case 1:
		if key == "actions" {
			return labels[0] + " " + strings.ToLower(r.heading("topics"))
		}
		return labels[0] + " overview"
	case 2:
		return labels[0] + " and " + strings.ToLower(labels[1])
	default:
		return labels[0] + ", " + strings.ToLower(strings.Join(labels[1:len(labels)-1], ", ")) + " and " + strings.ToLower(labels[len(labels)-1])
	}
}

var edits = map[string][]string{
	"heading":     {"topics", "actions"},
	"explanation": {"brief", "detail"},
	"grouping":    {"topic", "activity"},
	"component":   {"notes", "facts"},
}

func (r Reading) Question() (string, []byte, json.RawMessage) {
	if len(r) < 2 {
		return "", nil, nil
	}
	prompt := "Help a newcomer understand this documented menu. Interpret the documentation for each permitted subject. Select the clearest heading, explanation length, grouping and component. Connect related subjects by topic or by similar activities. Prefer useful distinctions over repeating the labels. Use notes for short inline guidance or facts for a separate reference list. Return only the four choices in the schema."
	body, _ := json.Marshal(map[string]any{"subjects": r, "headings": map[string]string{"topics": r.heading("topics"), "actions": r.heading("actions")}})
	properties := map[string]any{}
	for name, values := range edits {
		properties[name] = map[string]any{"type": "string", "enum": values}
	}
	schema, _ := json.Marshal(map[string]any{"type": "object", "additionalProperties": false, "required": []string{"heading", "explanation", "grouping", "component"}, "properties": properties})
	return prompt, body, schema
}

type Explanation struct {
	Subject     string `json:"subject"`
	Group       string `json:"group"`
	Explanation string `json:"explanation"`
}
type Presentation struct {
	Heading   string        `json:"heading"`
	Component string        `json:"component"`
	Groups    []Explanation `json:"groups"`
}

// Read exactly one assignment per axis. Reject duplicate or case-folded
// keys, trailing input, and anything outside the closed schema.
func (r Reading) Resolve(data []byte) *Presentation {
	if len(r) < 2 || len(data) > 256 {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	values := map[string]string{}
	for d.More() {
		k, err := d.Token()
		name, ok := k.(string)
		var v string
		if err != nil || !ok || values[name] != "" || d.Decode(&v) != nil || !slices.Contains(edits[name], v) {
			return nil
		}
		values[name] = v
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || len(values) != len(edits) || d.Decode(new(any)) != io.EOF {
		return nil
	}
	out := &Presentation{Heading: r.heading(values["heading"]), Component: values["component"]}
	for _, p := range r {
		g := Explanation{p.Subject, p.Topic, p.Brief}
		if values["grouping"] == "activity" {
			g.Group = p.Activity
		}
		if values["explanation"] == "detail" {
			g.Explanation = p.Detail
		}
		out.Groups = append(out.Groups, g)
	}
	return out
}

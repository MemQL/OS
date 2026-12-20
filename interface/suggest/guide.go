package suggest

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
)

// Activity deliberately has no path for descriptions, input defaults, records,
// usage history or markup. Only reviewed words may reach a model.
type Activity struct{ Subject, Intent string }

type Guide struct{ byGoal map[string][]option }
type option struct {
	ID      string   `json:"id"`
	Group   string   `json:"group"`
	Actions []string `json:"actions"`
}

var priorities = []struct{ key, description string }{
	{"explore", "Get oriented by browsing existing items. Prefer the most useful overview for a newcomer."},
	{"prepare", "Start new work. Prefer the group that creates the foundational item other work depends on."},
	{"setup", "Check configuration first. Prefer a readiness check or personal settings over administrative changes."},
}

// A vocabulary, not a list of operations to grant. No value from a record,
// a new declaration or a protected flow is admitted by default.
var topics = map[string][]string{
	"campaigns": {"audience", "sender", "template", "journey", "delivery"},
	"branding":  {"brand kit", "brand outputs"},
	"fleet":     {"machine", "fleet settings"},
	"identity":  {"preferences", "profile"},
	"interface": {"preferences", "account appearance", "screen"},
}

func NewGuide(app string, tasks []Activity) Guide {
	if len(tasks) > 256 {
		return Guide{}
	}
	// The order a person sees is independent of the order in a prompt.
	// Keep candidate ids stable when providers enumerate the same tasks
	// differently. Never sort the original menu or the user's selection.
	tasks = slices.Clone(tasks)
	slices.SortFunc(tasks, func(a, b Activity) int {
		if c := strings.Compare(a.Subject, b.Subject); c != 0 {
			return c
		}
		return strings.Compare(a.Intent, b.Intent)
	})
	g := Guide{byGoal: map[string][]option{}}
	groups := map[string]bool{}
	for _, t := range tasks {
		if !slices.Contains(topics[app], t.Subject) {
			continue
		}
		var goals []string
		switch t.Intent {
		case "read", "list":
			goals = []string{"explore"}
		case "create":
			goals = []string{"prepare"}
		case "check":
			goals = []string{"setup"}
		case "edit":
			if t.Subject != "preferences" && t.Subject != "account appearance" {
				continue
			}
			goals = []string{"setup"}
		default:
			continue
		}
		if t.Intent == "read" && slices.Contains([]string{"preferences", "account appearance", "fleet settings"}, t.Subject) {
			goals = append(goals, "setup")
		}
		groups[t.Subject] = true
		for _, goal := range goals {
			options := g.byGoal[goal]
			i := slices.IndexFunc(options, func(o option) bool { return o.Group == t.Subject })
			if i < 0 {
				i = len(options)
				options = append(options, option{ID: "g" + strconv.Itoa(i), Group: t.Subject})
			}
			if !slices.Contains(options[i].Actions, t.Intent) {
				options[i].Actions = append(options[i].Actions, t.Intent)
			}
			g.byGoal[goal] = options
		}
	}
	if len(groups) < 2 {
		return Guide{}
	}
	return g
}

func (g Guide) Goals() []string {
	var ids []string
	for _, p := range priorities {
		if len(g.byGoal[p.key]) > 0 {
			ids = append(ids, p.key)
		}
	}
	return ids
}

// Candidates pins non-participating groups in their original slots.
func (g Guide) Candidates() map[string][]string {
	out := map[string][]string{}
	for goal, choices := range g.byGoal {
		for _, choice := range choices {
			out[goal] = append(out[goal], choice.Group)
		}
	}
	return out
}

func (g Guide) Question(goal string) (string, []byte, json.RawMessage) {
	options := g.byGoal[goal]
	if len(options) == 0 {
		return "", nil, nil
	}
	var priority string
	for _, p := range priorities {
		if p.key == goal {
			priority = p.description
		}
	}
	prompt := "Choose the best starting group for the goal in a menu. Consider the meaning of each group and the available actions. Return only JSON with edit set to the group's id. Use keep only if none fits. The options are candidates, not the current order. Never propose actions or text."
	body, _ := json.Marshal(map[string]any{"goal": priority, "options": options})
	ids := []string{"keep"}
	for _, o := range options {
		ids = append(ids, o.ID)
	}
	schema, _ := json.Marshal(map[string]any{"type": "object", "additionalProperties": false, "required": []string{"edit"}, "properties": map[string]any{"edit": map[string]any{"type": "string", "enum": ids}}})
	return prompt, body, schema
}

// Decode tokens to reject duplicates, extra properties and appended documents.
// The model's only influence is an index into this exact, freshly checked menu.
func (g Guide) Resolve(goal string, data []byte) (string, bool) {
	if len(data) > 256 {
		return "", false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	for _, expected := range []any{json.Delim('{'), "edit"} {
		v, err := d.Token()
		if err != nil || v != expected {
			return "", false
		}
	}
	token, err := d.Token()
	id, ok := token.(string)
	if err != nil || !ok {
		return "", false
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return "", false
	}
	for _, o := range g.byGoal[goal] {
		if id == o.ID {
			return o.Group, true
		}
	}
	return "", false
}

package catalogue

import (
	"encoding/json"
	"io/fs"
	"strings"

	"github.com/MemQL/OS/interface/screen"
	webapp "github.com/MemQL/OS/interface/web/app"
)

// A read model names operations and their public projections. The same
// description drives the browser. No row, grant or placement is embedded.
type readModel struct {
	Screen, Path, Label, Resource, Inventory, Details, Statistics, Record, Plural, Measure string
	Fields, Metrics                                                                        []screen.Fact
}

func init() {
	raw, err := fs.ReadFile(webapp.Source(), "src/builtin/apps.json")
	if err != nil {
		panic(err)
	}
	var apps []readModel
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(&apps); err != nil {
		panic(err)
	}
	for _, a := range apps {
		home := signedIn["os/home"]
		for i, step := range home.Steps {
			if step.ID != "home" {
				continue
			}
			app := screen.Action{ID: strings.Split(a.Screen, "/")[0], Label: a.Label, Weight: "secondary", Does: "openApp"}
			home.Steps[i].Actions = append([]screen.Action{app}, step.Actions...)
		}
		if err := home.Check(); err != nil {
			panic(err)
		}
		signedIn["os/home"] = home
		c := a.contents()
		if err := c.Check(); err != nil {
			panic(err)
		}
		if _, ok := Screen(c.Screen); ok || a.Inventory == "" || a.Details == "" || a.Statistics == "" || a.Resource == "" {
			panic("invalid app description")
		}
		signedIn[c.Screen] = c
		labels = append(labels, struct{ screen, label string }{c.Screen, a.Label})
	}
}

func (a readModel) contents() screen.Contents {
	action := func(id, label, weight string) screen.Action {
		return screen.Action{ID: id, Label: label, Weight: weight, Does: id}
	}
	home := action("home", "Home", "quiet")
	refresh := action("reload", "Refresh", "secondary")
	back := action("list", a.Plural, "secondary")
	var choices []screen.FieldOption
	for _, m := range a.Metrics {
		choices = append(choices, screen.FieldOption{ID: m.ID, Label: m.Label})
	}
	return screen.Contents{Format: 1, Screen: a.Screen, Words: map[string]string{
		"table": "Show data table", "when": "UTC", "period": "Period", "day": "24 hours", "week": "7 days", "month": "30 days",
		"quarter": "90 days", "twelve-months": "12 months", "before": "Previous period", "change": "Change", "reference": "Reference",
	}, Steps: []screen.Step{
		{ID: "loading", Title: "Loading", Busy: true},
		{ID: "inventory", Title: a.Label, Collection: &screen.Collection{ID: "records", Label: a.Plural, Empty: "Nothing available in this account.", Actions: []screen.Action{action("inspect", "Open", "secondary")}}, Actions: []screen.Action{action("next", "Next", "secondary"), action("first", "First page", "secondary"), refresh, home}},
		{ID: "details", Title: a.Record, Facts: a.Fields, Actions: []screen.Action{action("measure", a.Measure, "primary"), back, refresh, home}},
		{ID: "statistics", Title: a.Measure, Facts: []screen.Fact{{ID: "hostname", Label: a.Record}, {ID: "coverage", Label: "Coverage"}, {ID: "updated", Label: "Last reading (UTC)"}},
			Fields:  []screen.Field{{ID: "metric", Kind: "choice", Label: "Metric", Options: choices, Does: "selectMetric"}},
			Figures: &screen.Piece{ID: "history", Label: "History", Empty: "Measurements unavailable."}, Actions: []screen.Action{action("record", "Back to details", "secondary"), back, refresh, home}},
		{ID: "problem", Title: "Unable to load", Notices: []screen.Notice{{ID: "server", Tone: "problem", Text: "The data could not be read."}, {ID: "unreachable", Tone: "problem", Text: "Check your connection."}, {ID: "refused", Tone: "problem", Text: "Access is unavailable in this account."}}, Actions: []screen.Action{action("load", "Try again", "primary"), home}},
	}}
}

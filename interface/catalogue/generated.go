package catalogue

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"strings"

	"github.com/MemQL/OS/interface/screen"
	webapp "github.com/MemQL/OS/interface/web/app"
)

// A read model names operations and their public projections. The same
// description drives the browser. No row, grant or placement is embedded.
type readModel struct {
	Placement    struct{ Operation, Title, Section string }
	Registration struct {
		Operation, Title, Public, DefaultBranch, Effect string
	}
	Report struct {
		Title, Operation, Detail            string
		DetailMetrics                       []string
		Metrics, Ranks, Placements, Periods []screen.Fact
	}
	Editors []struct {
		ID   string
		Pair bool
	}
	Forms []struct {
		Sections, Operations []string
		Fields               []struct {
			screen.Field
			Argument string
		}
	}
	Downloads                   []struct{ Section, Operation, File, Format string }
	Section, Change, SearchHint string
	Sections                    []struct {
		ID, Label, Detail, RelatedSection  string
		OldestFirst, PriorityFirst, Search bool
		Groups                             []screen.Fact
		Stages                             []struct {
			ID, Label   string
			OldestFirst bool
		}
	}
	Screen, Path, Label, Resource, Inventory, Details, Statistics, Record, Plural, Measure string
	Fields, Metrics, Audience, Overview, Dimensions                                        []screen.Fact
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
		if _, ok := Screen(c.Screen); ok || a.Report.Operation == "" || a.Registration.Operation == "" || a.Placement.Operation == "" || a.Placement.Section == "" || a.Inventory == "" || a.Details == "" || a.Statistics == "" || a.Resource == "" || a.Section == "" || a.Change == "" || len(a.Sections) == 0 {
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
	options := func(m []screen.Fact) []screen.FieldOption {
		var opts []screen.FieldOption
		for _, f := range m {
			opts = append(opts, screen.FieldOption{ID: f.ID, Label: f.Label})
		}
		return opts
	}
	filters := []screen.FieldOption{{ID: "all", Label: "All websites"}, {ID: "measured", Label: "With observations"}}
	for _, d := range options(a.Dimensions) {
		if d.ID == "source-visitors" || d.ID == "countries" {
			filters = append(filters, d)
		}
	}
	reportFacts := []screen.Fact{{ID: "range", Label: "Period (UTC)"}, {ID: "comparison", Label: "Previous period"}, {ID: "coverage", Label: "Coverage"}, {ID: "updated", Label: "Last reading (UTC)"}, {ID: "refresh", Label: "Automatic refresh"}}
	siteFacts := append([]screen.Fact{{ID: "hostname", Label: a.Record}}, reportFacts...)
	source := screen.Field{ID: "source", Kind: "choice", Label: "Data source", Does: "selectSource", Options: []screen.FieldOption{{ID: "live", Label: "Current"}, {ID: "history", Label: "Legacy history"}}}
	var choices []screen.FieldOption
	for _, m := range a.Metrics {
		choices = append(choices, screen.FieldOption{ID: m.ID, Label: m.Label})
	}
	section := screen.Step{ID: "section", Title: a.Record, Facts: []screen.Fact{{ID: "hostname", Label: a.Record}, {ID: "category", Label: "Section"}}, Collection: &screen.Collection{ID: "entries", Label: "Details and actions", Empty: "No entries available.", Actions: []screen.Action{action("choose", "Review", "secondary")}}}
	backToParent := action("parent", "Back", "secondary")
	section.Actions = []screen.Action{backToParent, refresh, home}
	for _, part := range a.Sections {
		if part.Search {
			section.Fields = []screen.Field{{ID: "search", Kind: "text", Label: "Search", Validation: "search", Autofill: "off", Hint: a.SearchHint}}
			section.Actions = append([]screen.Action{action("search", "Search", "primary"), action("clear", "Clear search", "secondary")}, section.Actions...)
			break
		}
	}
	for _, part := range a.Sections {
		if len(part.Stages) > 0 {
			field := screen.Field{ID: "stage", Kind: "choice", Label: "Stage", Does: "selectStage"}
			for _, stage := range part.Stages {
				field.Options = append(field.Options, screen.FieldOption{ID: stage.ID, Label: stage.Label})
			}
			section.Fields = append(section.Fields, field)
			break
		}
	}
	section.Collection.Actions = append(section.Collection.Actions,
		action("older", "Older builds", "secondary"), action("newest", "Newest builds", "quiet"))
	var fields []screen.Field
	declared := map[string]screen.Field{}
	for _, form := range a.Forms {
		for _, field := range form.Fields {
			// An action may share a control, with the same validation and
			// presentation, but map it to another reviewed argument.
			if previous, ok := declared[field.ID]; ok {
				if !reflect.DeepEqual(field.Field, previous) {
					panic("conflicting form control: " + field.ID)
				}
				continue
			}
			declared[field.ID] = field.Field
			fields = append(fields, field.Field)
		}
	}
	var details []screen.Fact
	for _, id := range a.Report.DetailMetrics {
		for _, m := range a.Report.Metrics {
			if id == m.ID {
				details = append(details, m)
			}
		}
	}
	return screen.Contents{Format: 1, Screen: a.Screen, Words: map[string]string{
		"table": "Show data table", "when": "Time", "period": "Period", "day": "24 hours", "week": "7 days", "month": "30 days",
		"quarter": "90 days", "twelve-months": "12 months", "before": "Previous period", "change": "Change", "reference": "Reference",
	}, Steps: []screen.Step{
		{ID: "loading", Title: "Loading", Busy: true},
		{ID: "inventory", Title: a.Label,
			Notices: []screen.Notice{{ID: "registered", Tone: "success", Text: "Repository registered. New sources start with automatic builds off. Nothing was published."}},
			Fields: []screen.Field{{ID: "overview", Kind: "choice", Label: "Measure", Options: options(a.Overview), Does: "selectOverview"},
				{ID: "filter", Kind: "choice", Label: "Show", Options: filters, Does: "filterSites"}},
			Facts:      reportFacts,
			Figures:    &screen.Piece{ID: "overview-history", Label: "Website statistics", Empty: "Select a measure to compare websites."},
			Collection: &screen.Collection{ID: "records", Label: "Results", Empty: "No results for this selection.", Actions: []screen.Action{action("inspect", "Open", "secondary"), action("traffic", "Statistics", "secondary"), action("drill", "View trend", "secondary")}}, Actions: []screen.Action{action("register", "Repositories", "secondary"), action("next", "Next", "secondary"), action("first", "First page", "secondary"), refresh, home}},
		{ID: "repository", Title: "Repositories", Lead: "Choose Package placements for an existing repository. For a new one, enter its URL without credentials. Select a saved connection for private access. To add a connection, use os-deploy credential privately and reopen this form.",
			Facts: []screen.Fact{{ID: "account", Label: "Account"}},
			Fields: []screen.Field{
				{ID: "package", Label: "Package ID", Kind: "text", Required: true, Validation: "packageId", Autofill: "off", Hint: "Use up to 64 letters, numbers, dashes or underscores."},
				{ID: "url", Label: "GitHub repository URL", Kind: "text", Required: true, Validation: "repoUrl", Autofill: "off", Hint: "Use https://github.com/owner/repository without .git or a trailing slash."},
				{ID: "branch", Label: "Branch or tag", Kind: "text", Validation: "repoRef", Autofill: "off", Hint: "Leave blank to track the default branch."},
				{ID: "connection", Label: "Connection", Kind: "choice", Required: true},
			},
			Notices:    []screen.Notice{{ID: "invalid", Tone: "problem", Text: "Check the repository details and choose an available connection."}},
			Collection: &screen.Collection{ID: "registrations", Label: "Your recent sources", Empty: "No active repositories registered here."},
			Actions:    []screen.Action{action("prepare", "Review repository", "primary"), action("place", a.Placement.Title, "secondary"), action("cancel", "Cancel", "secondary")}},
		{ID: "details", Title: a.Record, Facts: a.Fields, Collection: &screen.Collection{ID: "sections", Label: "Explore", Empty: "No additional sections available.", Actions: []screen.Action{action("explore", "Open", "secondary")}}, Actions: []screen.Action{action("measure", a.Measure, "primary"), action("report", a.Report.Title, "secondary"), back, refresh, home}},
		section,
		{ID: "edit", Title: "Edit public settings", Facts: []screen.Fact{{ID: "hostname", Label: a.Record}, {ID: "change", Label: "Change"}, {ID: "effect", Label: "Effect"}}, Fields: []screen.Field{{ID: "mode", Kind: "choice", Label: "Operation", Does: "settingMode", Options: []screen.FieldOption{{ID: "set", Label: "Set value"}, {ID: "remove", Label: "Remove key"}}}, {ID: "field", Label: "Name", Kind: "text", Required: true, Validation: "settingName", Hint: "Start with a letter. Use letters, digits or underscores."}, {ID: "entry", Label: "Public value", Kind: "text", Required: true, Validation: "publicValue", Hint: "Up to 128 letters, digits, dots, dashes, underscores, colons or slashes."}}, Notices: []screen.Notice{{ID: "invalid", Tone: "problem", Text: "Use a different valid name for each change. Set a public value or choose Remove key."}}, Actions: []screen.Action{action("prepare", "Review", "primary"), action("cancel", "Cancel", "secondary")}},
		{ID: "form", Title: "Enter details", Facts: []screen.Fact{{ID: "hostname", Label: a.Record}, {ID: "subject", Label: "Selected record"}, {ID: "change", Label: "Change"}, {ID: "effect", Label: "Effect"}}, Fields: fields, Notices: []screen.Notice{{ID: "invalid", Tone: "problem", Text: "Check the highlighted fields."}}, Actions: []screen.Action{action("prepare", "Review", "primary"), action("cancel", "Cancel", "secondary")}},
		{ID: "value", Title: "Choose destination", Facts: []screen.Fact{{ID: "hostname", Label: a.Record}, {ID: "change", Label: "Change"}, {ID: "effect", Label: "Effect"}}, Fields: []screen.Field{{ID: "entry", Label: "Store", Kind: "choice", Required: true}}, Notices: []screen.Notice{{ID: "invalid", Tone: "problem", Text: "Choose a store from the list."}}, Actions: []screen.Action{action("prepare", "Review", "primary"), action("cancel", "Cancel", "secondary")}},
		{ID: "review", Title: "Review change", Lead: "Check the details and the effect before confirming.", Facts: []screen.Fact{{ID: "hostname", Label: a.Record}, {ID: "account", Label: "Account"}, {ID: "repository", Label: "Repository and branch"}, {ID: "connection", Label: "Connection"}, {ID: "subject", Label: "Selected record"}, {ID: "change", Label: "Change"}, {ID: "effect", Label: "Effect"}, {ID: "input", Label: "Proposed changes"}}, Actions: []screen.Action{action("apply", "Confirm change", "primary"), action("revise", "Edit details", "secondary"), action("another", "Add another setting", "secondary"), action("cancel", "Cancel", "secondary"), home}},
		{ID: "statistics", Title: a.Measure, Facts: siteFacts,
			Fields:  []screen.Field{{ID: "metric", Kind: "choice", Label: "Metric", Options: choices, Does: "selectMetric"}, source},
			Figures: &screen.Piece{ID: "history", Label: "History", Empty: "Measurements unavailable."}, Actions: []screen.Action{action("audience", "Visitor statistics", "primary"), action("record", "Back to details", "secondary"), refresh, home}},
		{ID: "audience", Title: "Visitor statistics", Facts: siteFacts,
			Fields:     []screen.Field{{ID: "metric", Kind: "choice", Label: "Metric", Options: options(a.Audience), Does: "selectMetric"}, {ID: "dimension", Kind: "choice", Label: "Breakdown", Options: options(a.Dimensions), Does: "selectDimension"}, source},
			Figures:    &screen.Piece{ID: "history", Label: "Trend", Empty: "No visitor measurements available."},
			Collection: &screen.Collection{ID: "rankings", Label: "Top results", Empty: "No breakdown for this period.", Actions: []screen.Action{action("drill", "View trend", "secondary"), action("pagesnext", "More pages", "secondary"), action("pagesfirst", "First page", "secondary")}},
			Actions:    []screen.Action{action("health", "Request health", "primary"), action("record", "Back to details", "secondary"), refresh, home}},
		{ID: "report", Title: a.Report.Title,
			Facts: []screen.Fact{{ID: "store", Label: "Store"}, {ID: "placement", Label: "Destination"}, {ID: "zone", Label: "Store time and currency"}, {ID: "range", Label: "Period"}, {ID: "comparison", Label: "Previous period"}, {ID: "coverage", Label: "Coverage"}, {ID: "updated", Label: "Last reading (UTC)"}, {ID: "refresh", Label: "Automatic refresh"}},
			Fields: []screen.Field{
				{ID: "placement", Kind: "choice", Label: "Destination", Does: "reportPlacement", Options: options(a.Report.Placements)},
				{ID: "interval", Kind: "choice", Label: "Period", Does: "reportPeriod", Options: options(a.Report.Periods)},
				{ID: "metric", Kind: "choice", Label: "Metric", Does: "reportMetric", Options: options(a.Report.Metrics)},
				{ID: "rank", Kind: "choice", Label: "Rank by", Does: "reportRank", Options: options(a.Report.Ranks)}},
			Figures:    &screen.Piece{ID: "history", Label: "Trend", Empty: "Sales readings unavailable."},
			Collection: &screen.Collection{ID: "leaders", Label: "Top products", Empty: "No product ranking available for this period.", Actions: []screen.Action{action("reportdetail", "View product", "secondary")}},
			Actions:    []screen.Action{action("reportbuyers", "Buyer breakdown", "secondary"), action("record", "Back to details", "primary"), refresh, home}},
		{ID: "reportbuyers", Title: "Buyer breakdown",
			Facts:   []screen.Fact{{ID: "store", Label: "Store"}, {ID: "range", Label: "Period"}, {ID: "comparison", Label: "Previous period"}, {ID: "buyerhistory", Label: "Buyer history"}, {ID: "newbuyers", Label: "New buyers"}, {ID: "returningbuyers", Label: "Returning buyers"}, {ID: "guestorders", Label: "Orders without a customer"}, {ID: "coverage", Label: "Coverage"}},
			Fields:  []screen.Field{{ID: "interval", Kind: "choice", Label: "Period", Does: "reportPeriod", Options: options(a.Report.Periods)}},
			Actions: []screen.Action{action("reportback", "Back to store statistics", "primary"), refresh, home}},
		{ID: "reportdetail", Title: a.Report.Detail,
			Facts:   []screen.Fact{{ID: "selection", Label: "Product"}, {ID: "store", Label: "Store"}, {ID: "placement", Label: "Destination"}, {ID: "zone", Label: "Store time and currency"}, {ID: "range", Label: "Period"}, {ID: "comparison", Label: "Previous period"}, {ID: "coverage", Label: "Coverage"}, {ID: "updated", Label: "Last reading (UTC)"}},
			Fields:  []screen.Field{{ID: "metric", Kind: "choice", Label: "Metric", Does: "reportMetric", Options: options(details)}},
			Figures: &screen.Piece{ID: "producttrend", Label: "Product trend", Empty: "Product readings unavailable."},
			Actions: []screen.Action{action("reportback", "Back to store statistics", "primary"), refresh, home}},
		{ID: "trend", Title: "Breakdown trend", Facts: []screen.Fact{{ID: "hostname", Label: a.Record}, {ID: "category", Label: "Breakdown"}, {ID: "result", Label: "Selection"}, {ID: "range", Label: "Period (UTC)"}, {ID: "comparison", Label: "Previous period"}, {ID: "coverage", Label: "Coverage"}}, Figures: &screen.Piece{ID: "trend-history", Label: "Trend", Empty: "No observations for this period."}, Actions: []screen.Action{action("breakdowns", "Back to statistics", "primary"), home}},
		{ID: "problem", Title: "Unable to load", Notices: []screen.Notice{{ID: "server", Tone: "problem", Text: "Check the current state before trying again."}, {ID: "unreachable", Tone: "problem", Text: "Check your connection."}, {ID: "refused", Tone: "problem", Text: "Access is unavailable in this account."},
			{ID: "address-not-shown", Tone: "problem", Text: "Sign in once by email or with your work account first: until then you can't change a " + strings.ToLower(a.Record) + "."}}, Actions: []screen.Action{action("load", "Try again", "primary"), home}},
	}}
}

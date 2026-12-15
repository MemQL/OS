package examples

import (
	"encoding/json"
	"maps"
)

// drafts returns every kind, in order: their contents, sample values and
// how each way is made. A new kind's draft goes at the end; it reaches the
// welcome only when its id joins the welcome's list. Each way begins from a
// starter and sets the options its label names; every other option it sets
// is the same in all the kind's ways, so the ways differ in what their
// labels say and not by accident.
func drafts() []draft {
	return []draft{
		{
			kind: Kind{ID: "signin", Name: "A sign-in", Group: "entry", Contents: contents("signin"),
				State: State{Step: "start"}},
			ways: ways(map[string]string{
				"width": "narrow", "actions": "full", "notices": "inline", "brand": "mark-and-name", "brandSize": "medium",
			},
				way{id: "panel", label: "In a panel, centred", starter: "centered-panel",
					options: map[string]string{"align": "center", "surface": "panel"}},
				way{id: "bare", label: "Bare, left-aligned", starter: "centered-panel",
					options: map[string]string{"align": "start", "surface": "plain"}},
				way{id: "split", label: "Split in two", starter: "split-brand",
					options: map[string]string{"align": "start", "surface": "plain"}},
				way{id: "backdrop", label: "On a backdrop", starter: "full-backdrop",
					options: map[string]string{"align": "start"}},
			),
		},
		{
			kind: Kind{ID: "form", Name: "A form", Group: "entry", Contents: contents("form"),
				State: State{Step: "new", Values: map[string]string{
					"name":       "Summer fair",
					"contact":    "catalogue@example.com",
					"visibility": "everyone",
				}}},
			ways: ways(map[string]string{
				"align": "start", "width": "narrow", "actions": "full", "notices": "inline", "brand": "mark-and-name", "brandSize": "medium",
			},
				way{id: "panel", label: "In a panel", starter: "centered-panel",
					options: map[string]string{"surface": "panel"}},
				way{id: "bare", label: "Bare", starter: "centered-panel",
					options: map[string]string{"surface": "plain"}},
				way{id: "split", label: "Beside the brand", starter: "split-brand",
					options: map[string]string{"surface": "plain"}},
				way{id: "bar", label: "Under a bar", starter: "top-bar",
					options: map[string]string{"surface": "plain"}},
			),
		},
		{
			kind: Kind{ID: "detail", Name: "One thing", Group: "things", Contents: contents("detail"),
				State: State{Step: "project", Facts: map[string]string{
					"status":  "On track",
					"owner":   "Design team",
					"started": "2 March",
					"due":     "24 April",
					"budget":  "62%",
					"changed": "8 April, by the print team",
				}}},
			ways: ways(map[string]string{
				"surface": "plain", "width": "medium", "actions": "full", "notices": "inline", "brand": "mark-and-name", "brandSize": "medium",
			},
				way{id: "centred", label: "Centred", starter: "centered-panel",
					options: map[string]string{"align": "center"}},
				way{id: "start", label: "Left-aligned", starter: "centered-panel",
					options: map[string]string{"align": "start"}},
				way{id: "split", label: "Beside the brand", starter: "split-brand",
					options: map[string]string{"align": "start"}},
				way{id: "bar", label: "Under a bar", starter: "top-bar",
					options: map[string]string{"align": "start"}},
			),
		},
		{
			kind: Kind{ID: "list", Name: "A list", Group: "things", Contents: contents("list"), Room: "rows",
				State: State{Step: "projects", Items: []Item{
					{ID: "spring-catalogue", Label: "Spring catalogue", Note: "The photos are in; the layout is next.", Marks: []string{"Active", "Due soon"}},
					{ID: "office-move", Label: "Office move", Note: "Movers are booked for the last week of May.", Marks: []string{"Active"}},
					{ID: "website-refresh", Label: "Website refresh", Note: "Waiting for the new photos.", Marks: []string{"Paused"}},
					{ID: "welcome-pack", Label: "Welcome pack", Note: "A box for the people who start this summer.", Marks: []string{"Active"}},
					{ID: "annual-report", Label: "Annual report", Note: "The figures are due from the finance team on Friday.", Marks: []string{"Active", "Due soon"}},
					{ID: "training-days", Label: "Training days", Note: "Two days in the autumn; the place is not chosen yet.", Marks: []string{"Paused"}},
				}}},
			ways: ways(map[string]string{"brand": "mark-and-name"},
				way{id: "cards", label: "Cards", starter: "top-bar", options: map[string]string{"collection": "cards"}},
				way{id: "tiles", label: "Small tiles", starter: "top-bar", options: map[string]string{"collection": "tiles"}},
				way{id: "rows", label: "Rows", starter: "top-bar", options: map[string]string{"collection": "rows"}},
			),
		},
		{
			kind: Kind{ID: "figures", Name: "Counters and charts", Group: "numbers", Contents: contents("figures"),
				State: State{Step: "overview", Pieces: map[string]json.RawMessage{"figures": sample("figures")}}},
			ways: ways(map[string]string{},
				way{id: "tiles", label: "Counters, then a chart", starter: "top-bar", options: map[string]string{"figures": "tiles"}},
				way{id: "hero", label: "One big number", starter: "top-bar", options: map[string]string{"figures": "hero"}},
				way{id: "grid", label: "Small charts", starter: "top-bar", options: map[string]string{"figures": "grid"}},
				way{id: "table", label: "A table", starter: "top-bar", options: map[string]string{"figures": "table"}},
			),
		},
		{
			kind: Kind{ID: "shares", Name: "Shares of a whole", Group: "numbers", Contents: contents("shares"),
				State: State{Step: "sources", Pieces: map[string]json.RawMessage{"shares": sample("shares")}}},
			ways: ways(map[string]string{},
				way{id: "pie", label: "A pie", starter: "top-bar", options: map[string]string{"shares": "pie"}},
				way{id: "bars", label: "Bars", starter: "top-bar", options: map[string]string{"shares": "bars"}},
				way{id: "parts", label: "One bar in parts", starter: "top-bar", options: map[string]string{"shares": "parts"}},
				way{id: "table", label: "A table", starter: "top-bar", options: map[string]string{"shares": "table"}},
			),
		},
		{
			kind: Kind{ID: "calendar", Name: "A calendar", Group: "time", Contents: contents("calendar"),
				State: State{Step: "schedule", Pieces: map[string]json.RawMessage{"calendar": sample("calendar")}}},
			ways: ways(map[string]string{},
				way{id: "month", label: "A month", starter: "top-bar", options: map[string]string{"calendar": "month"}},
				way{id: "week", label: "A week", starter: "top-bar", options: map[string]string{"calendar": "week"}},
				way{id: "agenda", label: "An agenda", starter: "top-bar", options: map[string]string{"calendar": "agenda"}},
				way{id: "line", label: "A timeline", starter: "top-bar", options: map[string]string{"calendar": "line"}},
			),
		},
		{
			kind: Kind{ID: "groups", Name: "People in groups", Group: "people", Contents: contents("groups"),
				State: State{Step: "people", Pieces: map[string]json.RawMessage{"groups": sample("groups")}}},
			ways: ways(map[string]string{},
				way{id: "board", label: "A board", starter: "top-bar", options: map[string]string{"groups": "board"}},
				way{id: "panes", label: "Panes", starter: "top-bar", options: map[string]string{"groups": "panes"}},
				way{id: "table", label: "A table", starter: "top-bar", options: map[string]string{"groups": "table"}},
			),
		},
	}
}

// ways gives each way the kind's common options, then its own.
func ways(common map[string]string, all ...way) []way {
	for i, w := range all {
		options := maps.Clone(common)
		maps.Copy(options, w.options)
		all[i].options = options
	}
	return all
}

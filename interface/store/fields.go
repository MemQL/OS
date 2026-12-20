package store

import (
	"slices"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/interface/suggest"
)

// A view offer names one permitted task, its kind and an opaque stamp. The
// reviewed reading stays on the server and is rebuilt for every request.
type viewOffer struct {
	Task     string `json:"task"`
	Kind     string `json:"kind"`
	Revision string `json:"revision"`
	view     *suggest.View
}

func (v viewOffer) offer() *guideOffer { return &guideOffer{Revision: v.Revision, view: v.view} }

// A table lists records, a record view reads the one selected record and a
// form is a reviewed write with person inputs. Dedicated handlers, Identity
// ceremonies and ownership keep their own presentation.
func viewKind(t discovery.Task) string {
	if t.Operation == "ownership" || t.Adapter != "" || t.Channel != "query" && t.Channel != "builtin" {
		return ""
	}
	selected := 0
	for _, in := range t.Inputs {
		if in.Source == discovery.Record {
			selected++
		}
	}
	switch {
	case !t.Confirm && t.Intent == "list" && t.Shape == "page":
		return "table"
	case !t.Confirm && t.Intent == "read" && t.Shape == "one" && selected == 1:
		return "record"
	case t.Confirm && t.Channel == "builtin" && (t.Intent == "create" || t.Intent == "edit"):
		return "form"
	}
	return ""
}

// A read explains only its permitted outputs. A form explains only the
// inputs a person supplies, never bound, fixed or account values.
func permittedFields(t discovery.Task, kind string) []suggest.Field {
	var out []suggest.Field
	if kind == "form" {
		for _, in := range t.Inputs {
			if in.Source != discovery.Person || in.Type != "string" {
				continue
			}
			f := suggest.Field{Name: in.Name, Documentation: in.Description}
			for _, c := range in.Choices {
				s, ok := c.(string)
				if !ok {
					return nil
				}
				f.Choices = append(f.Choices, s)
			}
			out = append(out, f)
		}
		return out
	}
	for _, d := range t.Fields {
		if slices.Contains(t.Outputs, d.Name) {
			out = append(out, suggest.Field{Name: d.Name, Documentation: d.Documentation, Choices: d.Choices})
		}
	}
	return out
}

func makeViews(a discovery.Answer, personal string) []viewOffer {
	if a.App == nil || a.Scope == "" || a.Revision == "" || personal == "" || len(a.App.Tasks) > 256 {
		return nil
	}
	// Variants of one operation can share a task ID. Never guess which.
	tasks := map[string]int{}
	for _, t := range a.App.Tasks {
		tasks[t.ID]++
	}
	var views []viewOffer
	for _, t := range a.App.Tasks {
		kind := viewKind(t)
		if kind == "" || tasks[t.ID] != 1 {
			continue
		}
		v := suggest.NewView(a.App.ID, kind, t.Subject, permittedFields(t, kind))
		if v == nil {
			continue
		}
		views = append(views, viewOffer{Task: t.ID, Kind: kind, view: v,
			Revision: fingerprint("fields-v1", a.App.ID, a.Scope, a.Revision, personal, t.ID, kind, v)})
	}
	return views
}

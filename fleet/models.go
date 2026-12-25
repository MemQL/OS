package fleet

import (
	"slices"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/fleet/queue"
)

// sizeNames are the sizes of work by the names that callers know, from small up.
var sizeNames = []string{"small", "medium", "large"}

type modelsRow struct {
	Size    string   `json:"size"`
	Models  []string `json:"models"`
	Offered []string `json:"offered"`
}

// models are the account's choices, one row for each size of work.
func (s *session) models(account string) any {
	chosen, offered := s.q.Settings(account).Models, s.q.Offered(account)
	rows := []modelsRow{}
	for _, name := range sizeNames {
		row := modelsRow{Size: name, Models: append([]string{}, chosen[sizes[name]]...), Offered: []string{}}
		for _, model := range offered {
			if !slices.Contains(row.Models, model) {
				row.Offered = append(row.Offered, model)
			}
		}
		rows = append(rows, row)
	}
	return map[string]any{"sizes": rows}
}

// useModel chooses a model for a size of work, or stops using it for that size.
// A model has one size, so choosing it for another moves it. The names are those
// that a machine offers: nobody finds out later that a choice was a slip of the
// pen.
func (s *session) useModel(a queue.Actor, args map[string]any) error {
	size, known := sizes[text(args, "size")]
	model := text(args, "model")
	use, told := args["chosen"].(bool)
	settings := s.q.Settings(a.Account)
	if !known || !told {
		return memql.ErrInvalidArgument
	}
	here := slices.Contains(settings.Models[size], model)
	if use && !here && !slices.Contains(s.q.Offered(a.Account), model) {
		return memql.ErrInvalidArgument
	}
	if use == here {
		return nil
	}
	for other, names := range settings.Models {
		if use || other == size {
			settings.Models[other] = slices.DeleteFunc(names, func(name string) bool { return name == model })
		}
	}
	if use {
		settings.Models[size] = append(settings.Models[size], model)
	}
	// The right to it was asked for before, so what is refused here is one more
	// name than a size can have.
	if !s.q.Configure(a, settings) {
		return memql.ErrInvalidArgument
	}
	return nil
}

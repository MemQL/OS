package store

import (
	"errors"

	"github.com/MemQL/Engine/app"
)

func init() {
	app.RegisterWiring("interface", wire)
}

// wire gives the store its reader: one row of a version, a choice or an
// appearance by its id, as the instance; and Branding, when the node has it.
// It registers no route.
func wire(w *app.Wiring) error {
	s, ok := w.Plugin(PluginName).(*service)
	if !ok {
		return errors.New("the interface store's provider is unavailable")
	}
	r, err := w.Reader(versionConcept, choiceConcept, appearanceConcept)
	if err != nil {
		return err
	}
	s.reader = r
	if b, ok := w.Plugin(brandingPlugin).(brands); ok {
		s.brands = b
	}
	return nil
}

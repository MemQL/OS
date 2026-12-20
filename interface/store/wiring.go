package store

import (
	"errors"
	"os"

	"github.com/MemQL/Engine/app"

	webapp "github.com/MemQL/OS/interface/web/app"
)

func init() {
	for _, name := range observedLists {
		app.WatchChanges(name)
	}
	app.RegisterWiring("interface", wire)
}

// wire gives the store its reader: one row of a version, a vote, a choice,
// an appearance, a person's look or a person's own choice by its id, as the
// instance; and Branding, when the node has it.
// On the sites node it serves the page people see, on its own host; on any
// other node, or with a setting it needs missing, it logs why it does not.
func wire(w *app.Wiring) error {
	s, ok := w.Plugin(PluginName).(*service)
	if !ok {
		return errors.New("the interface store's provider is unavailable")
	}
	r, err := w.Reader(versionConcept, voteConcept, choiceConcept, appearanceConcept, preferenceConcept, ownChoiceConcept)
	if err != nil {
		return err
	}
	s.reader = r
	if err := s.observe(w); err != nil {
		return err
	}
	s.bindFleet(w.Plugin, os.Getenv("MEMQL_FLEET") == "on" && os.Getenv("MEMQL_FLEET_PREVIEW") == "on")
	s.guides = os.Getenv("MEMQL_FLEET_GUIDE") == "on"
	if b, ok := w.Plugin(brandingPlugin).(brands); ok {
		s.brands = b
	}
	p, why := shellPlaceFor(w.NodeType(), os.Getenv("MEMQL_IDENTITY_BASE_URL"), os.Getenv("MEMQL_DOMAIN"))
	if why != "" {
		w.Logger().Info("interface: this node does not serve the page", "reason", why)
		return nil
	}
	w.Logger().Info("interface: the page is served", "host", p.host)
	return w.Handle(app.Route{
		Pattern: "GET " + p.host + "/", Surface: app.Public,
		Handler: newShell(p, s, webapp.Source(), w.Logger()),
	})
}

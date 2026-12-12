package deployables

import (
	"context"
	"strings"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/deployables/storefront"
)

func init() {
	app.RegisterNodeType("sites", "Serves published sites and private sandboxes by hostname.")
	app.RegisterWiring("sites", wireSites)
}

func wireSites(w *app.Wiring) error {
	if w.NodeType() != "sites" {
		return nil
	}
	reader, err := w.Reader(sites.SiteConcept)
	if err != nil {
		return err
	}
	files, err := w.Storage("sites/")
	if err != nil {
		return err
	}
	runtime, err := storefront.New(w)
	if err != nil {
		return err
	}
	gate, err := newSandboxGate(w)
	if err != nil {
		return err
	}
	names := w.Hostnames()
	h := sites.Handler{Files: files, Runtime: runtime.Serve, AuthorizeSandbox: gate, Lookup: func(ctx context.Context, host string) (app.Row, bool, error) {
		id, ok, err := names.Holder(ctx, host)
		if err != nil || !ok || !strings.HasPrefix(id, sites.SiteConcept+":") {
			return app.Row{}, false, err
		}
		row, found, err := reader.Get(ctx, sites.SiteConcept, id)
		return row, found && row.ID == id, err
	}}
	for _, pattern := range []string{"GET /", "POST " + sites.SystemPath, "POST " + sites.SystemPath + "/"} {
		if err := w.Handle(app.Route{Pattern: pattern, Surface: app.Public, Handler: h}); err != nil {
			return err
		}
	}
	return nil
}

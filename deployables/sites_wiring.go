package deployables

import (
	"context"
	"net/http"
	"strings"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/deployables/storefront"
)

func init() {
	app.RegisterNodeType("sites", "Serves published sites by hostname.")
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
	names := w.Hostnames()
	h := sites.Handler{Files: files, Runtime: runtime.Serve, Lookup: func(ctx context.Context, host string) (app.Row, bool, error) {
		id, ok, err := names.Holder(ctx, host)
		if err != nil || !ok || !strings.HasPrefix(id, sites.SiteConcept+":") {
			return app.Row{}, false, err
		}
		row, found, err := reader.Get(ctx, sites.SiteConcept, id)
		return row, found && row.ID == id, err
	}}
	return w.Handle(app.Route{Pattern: "GET /", Surface: app.Public, Handler: http.Handler(h)})
}

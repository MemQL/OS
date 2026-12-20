package deployables

import (
	"context"
	"net/http"
	"strings"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/deployables/siteaccess"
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
	reader, err := w.Reader(sites.SiteConcept, CustomDomainConcept)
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
	// The pages apps register are bound once, here.
	pages, err := shopper.BindPages(w)
	if err != nil {
		return err
	}
	// A site's forms and reads run on this node's own engine.
	surface := shopper.Handler{Engine: w.PluginContext().Engine, Limits: shopper.LimitsFromEnv(), Logger: w.Logger(), Pages: pages}
	names := w.Hostnames()
	h := sites.Handler{Files: files, Runtime: runtime.Serve, AuthorizeSandbox: gate, Shopper: shopperHook(surface.Serve), Lookup: func(ctx context.Context, host string) (app.Row, bool, error) {
		id, ok, err := names.Holder(ctx, host)
		if err != nil || !ok || !strings.HasPrefix(id, sites.SiteConcept+":") {
			return app.Row{}, false, err
		}
		row, found, err := reader.Get(ctx, sites.SiteConcept, id)
		return row, found && row.ID == id, err
	}, Alias: func(ctx context.Context, host string) (app.Row, bool, error) {
		return aliasSite(ctx, names.Holder, reader.Get, host)
	}}
	if siteaccess.Enabled() {
		plugin := w.PluginContext()
		engine, _ := plugin.Engine.(*memql.MemQLEngine)
		h.Access = func(out http.ResponseWriter, req *http.Request, row app.Row) {
			policy, err := siteaccess.Resolve(engine, row.ID, row.Fields)
			if err != nil || policy == nil || plugin.BunDB == nil || plugin.BunDB() == nil {
				http.NotFound(out, req)
				return
			}
			siteaccess.Handler{Store: siteaccess.Store{DB: plugin.BunDB().DB, Policy: policy}, Host: siteText(row.Fields, "hostname"), Owner: siteText(row.Fields, "ownerUserId"), Limits: surface.Limits, Engine: engine}.ServeHTTP(out, req)
		}
	}
	if err := wireHealth(w, nil, &h); err != nil {
		return err
	}
	for _, pattern := range []string{"GET /", "POST " + sites.SystemPath, "POST " + sites.SystemPath + "/"} {
		if err := w.Handle(app.Route{Pattern: pattern, Surface: app.Public, Handler: h}); err != nil {
			return err
		}
	}
	return nil
}

// shopperHook hands a request for a site's forms, reads or pages to serve,
// with the request as it arrived and the site as the sites node found it for
// the request's host. The store is the one the row's binding names, which on
// a sandbox host is the preview binding. The switch is on only when it is
// true. The host is the row's hostname, which the node checked against the
// request's: the site's own, a live custom domain (aliasRow) or its sandbox
// host (sandboxRow).
func shopperHook(serve func(http.ResponseWriter, *http.Request, shopper.Site)) func(http.ResponseWriter, *http.Request, app.Row, bool) {
	return func(w http.ResponseWriter, r *http.Request, row app.Row, sandbox bool) {
		binding, _ := row.Fields["binding"].(map[string]any)
		serve(w, r, shopper.Site{
			ID:          row.ID,
			OwnerUserID: siteText(row.Fields, "ownerUserId"),
			AccountID:   siteText(row.Fields, "accountId"),
			StoreID:     siteText(binding, "storeId"),
			Enabled:     row.Fields["shopperForms"] == true,
			Sandbox:     sandbox,
			Host:        siteText(row.Fields, "hostname"),
		})
	}
}

// aliasSite finds the site a live custom domain serves at host: the binding
// that holds host in the instance's register, while it is live, and the site
// it names.
func aliasSite(ctx context.Context, holder func(context.Context, string) (string, bool, error),
	get func(context.Context, string, string) (app.Row, bool, error), host string) (app.Row, bool, error) {
	id, ok, err := holder(ctx, host)
	if err != nil || !ok || !strings.HasPrefix(id, CustomDomainConcept+":") {
		return app.Row{}, false, err
	}
	binding, found, err := get(ctx, CustomDomainConcept, id)
	if err != nil || !found || binding.ID != id || binding.Fields["deleted"] == true ||
		binding.Fields["status"] != "live" || binding.Fields["hostname"] != host {
		return app.Row{}, false, err
	}
	siteID := siteText(binding.Fields, "siteId")
	if !strings.HasPrefix(siteID, sites.SiteConcept+":") {
		siteID = sites.SiteConcept + ":" + memql.BareShortId(siteID)
	}
	site, found, err := get(ctx, sites.SiteConcept, siteID)
	return site, found && site.ID == siteID, err
}

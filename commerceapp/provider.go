package commerce

import (
	"context"
	"embed"
	"encoding/json"
	"os"
	"slices"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/commerceapp/access"
	"github.com/MemQL/OS/discovery"
)

//go:embed *.memql memql.toml
var tree embed.FS

type provider struct{ engine *memql.MemQLEngine }

func init() {
	dsl.RegisterTree("commerceapp", tree)
	memql.RegisterPlugin("commerce", func(pc memql.PluginContext) (memql.IntegrationProvider, error) {
		e, ok := pc.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, unavailable
		}
		return &provider{e}, nil
	})
}
func (*provider) IntegrationName() string { return "commerce" }
func (p *provider) Capabilities() []memql.IntegrationCapability {
	return []memql.IntegrationCapability{{Name: "statistics", Handler: p.statistics}}
}

type lookup func(context.Context, string, map[string]any) (map[string]any, error)

func field(row map[string]any, key string) string { s, _ := row[key].(string); return s }

func resolve(ctx context.Context, read lookup, account, site, placement string) (Store, bool, error) {
	denied := memql.ErrCapabilityNotHeld
	if !idPattern.MatchString(site) || !idPattern.MatchString(account) || (placement != "production" && placement != "sandbox") {
		return Store{}, false, denied
	}
	full := "v1:deployables:site:" + site
	row, err := read(ctx, "siteById", map[string]any{"siteId": full})
	if err != nil || field(row, "id") != full || field(row, "accountId") != "v1:accounts:account:"+account || field(row, "kind") != "shopify_storefront" || field(row, "status") == "archived" {
		return Store{}, false, denied
	}
	bound := func(name string) string { b, _ := row[name].(map[string]any); return field(b, "storeId") }
	live, preview := bound("binding"), bound("previewBinding")
	id := live
	if placement == "sandbox" {
		id = preview
	}
	if id == "" {
		return Store{}, false, denied
	}
	st, err := read(ctx, "storeById", map[string]any{"storeId": id})
	owner, e := memql.BareAccountID(field(st, "accountId"))
	bare := memql.BareShortId(id)
	if err != nil || e != nil || owner != account || !idPattern.MatchString(bare) || memql.BareShortId(field(st, "id")) != bare {
		return Store{}, false, denied
	}
	dev, _ := st["isDevelopment"].(bool)
	return Store{account, bare, Binding{field(st, "domain"), dev}}, live != "" && preview != "" && memql.BareShortId(live) == memql.BareShortId(preview), nil
}

// CanReport resolves the same authorization and store as a report read.
// It returns no store details and never touches the sales snapshot.
func (p *provider) CanReport(ctx context.Context, account, site, placement string) bool {
	f, allowed := p.engine.DiscoverableFunction(ctx, "commerceStatistics")
	if !allowed || !salesEndpoint.Matches("commerce", f) {
		return false
	}
	_, _, err := p.authorizedReport(ctx, account, site, placement)
	return err == nil
}

func (p *provider) authorizedReport(ctx context.Context, raw, site, placement string) (Store, bool, error) {
	e := p.engine
	called := ctx
	ctx, failures := e.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	ctx = discovery.Asking(ctx)
	// Whoever asks for the report, or about it, hears of what was not read.
	defer func() { discovery.PassOn(called, discovery.Unread(ctx, failures)) }()
	deny := memql.ErrCapabilityNotHeld
	person, err := auth.RequirePersonSession(ctx)
	if err != nil || auth.IsRoleTestContext(ctx) {
		return Store{}, false, deny
	}
	account, err := memql.BareAccountID(raw)
	if err != nil {
		return Store{}, false, deny
	}
	if current, bound := auth.SessionAccountFromContext(ctx); bound && current.Account != account {
		return Store{}, false, deny
	}
	members, err := e.PersonAccounts(ctx, person)
	if err != nil {
		discovery.NoteReadFailure(ctx, err)
		return Store{}, false, deny
	}
	member := false
	for _, m := range members {
		if m.AccountID == account {
			member = true
			break
		}
	}
	full := "v1:accounts:account:" + account
	// Where places decide nobody needs to see websites for this.
	if !member || !access.Sees(ctx, e, account, person) || !e.MayAccessAccountContent(ctx, full) || discovery.NeedsDataRight() && !e.OrganizationCapable(ctx, full, "read", "app:deployables") || !e.OrganizationCapable(ctx, full, "execute", "app:deployables/sales") || failures.Err() != nil {
		return Store{}, false, deny
	}
	// The sales were asked for above, in this account, and reportTarget takes no website and
	// no store of another one.
	reading := ctx
	if !discovery.NeedsDataRight() {
		if reading, err = discovery.InstanceFor(ctx, "system:commerce:sales"); err != nil {
			return Store{}, false, deny
		}
	}
	store, shared, err := p.reportTarget(reading, account, site, placement)
	if err != nil || failures.Err() != nil {
		return Store{}, false, deny
	}
	return store, shared, nil
}

func (p *provider) statistics(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	site, placement := field(args, "siteId"), field(args, "placement")
	store, shared, err := p.authorizedReport(ctx, field(args, "accountId"), site, placement)
	if err != nil {
		return nil, err
	}
	period := field(args, "period")
	if !slices.Contains(intervals, period) {
		return nil, memql.ErrInvalidArgument
	}
	now := time.Now().UTC()
	data := map[string]any{"id": site, "placement": placement, "development": store.Development, "shared": shared, "domain": store.Domain, "state": "unavailable", "coverage": "No verified sales reading is available."}
	s, err := Read(os.Getenv("MEMQL_COMMERCE_DIR"), store, period, now)
	if err == nil {
		key := field(args, "product")
		if raw, present := args["product"]; present && (key == "" || raw != key) {
			return nil, memql.ErrInvalidArgument
		}
		w, err := s.Windows[period].Select(key)
		if err != nil {
			return nil, memql.ErrInvalidArgument
		}
		data["state"] = "ready"
		data["updated"] = stamp(s.AsOf)
		data["zone"] = s.Zone
		data["currency"] = s.Currency
		data["coverage"] = "Store-wide sales across channels."
		if key != "" {
			data["coverage"] = "Product activity across channels."
		}
		if w.Buyers == nil && key == "" {
			data["grouping"] = "Order titles"
		} else if key == "" {
			data["grouping"] = "Product references or order titles when unavailable"
		}
		if !w.Complete {
			data["coverage"] = "Partial history from " + stamp(s.Since) + ". Missing days and incomplete totals are blank."
		}
		data["summary"] = map[string]any{"windows": []Window{w}}
	} else if err == stale {
		data["state"] = "stale"
		data["coverage"] = "Recording overdue. Readings are hidden until the next successful update."
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return []memorynodes.MemoryNode{{ID: "commerce:" + site, Concept: "integration:commerce:result", Type: memorynodes.NodeTypeObject, Payload: raw, CreatedAt: now}}, nil
}

// A development-only reporting pin is independent of the older storefront
// flag. Both the collector and the published snapshot require a development
// shop. Changing any binding component invalidates the pin.
func reportStore(s Store) (Store, bool) {
	if pin := os.Getenv("MEMQL_COMMERCE_DEVELOPMENT_STORE"); pin != "" {
		if pin != s.Account+"/"+s.ID+"/"+s.Domain || !s.ValidDomain() {
			return Store{}, false
		}
		s.Development = true
	}
	return s, true
}

// reportTarget checks the selected site, account, binding and store pin.
// It never opens a collector snapshot or produces sales data.
func (p *provider) reportTarget(ctx context.Context, account, site, placement string) (Store, bool, error) {
	e := p.engine
	deny := memql.ErrCapabilityNotHeld
	read := func(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
		query, err := parser.RenderCall("query "+name, args)
		if err != nil {
			return nil, deny
		}
		r, err := e.Execute(ctx, query)
		// The error ends here: what is answered below is a refusal.
		discovery.NoteReadFailure(ctx, err)
		if err != nil || r == nil {
			return nil, deny
		}
		rows := memql.MaterializeRows(r.OutputPayload())
		if len(rows) != 1 {
			return nil, deny
		}
		return rows[0], nil
	}

	store, shared, err := resolve(ctx, read, account, site, placement)
	if err != nil {
		return Store{}, false, deny
	}
	store, ok := reportStore(store)
	if !ok {
		return Store{}, false, deny
	}
	return store, shared, nil
}

package deployables

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/id"
	"github.com/MemQL/OS/deployables/build"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/deployables/reviewdue"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/deployables/storefront"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/pipelines"
)

type publisher struct {
	reviewDB   func() *sql.DB
	overview   func(context.Context, string, []string, string) (map[string]any, error)
	health     func(context.Context, string, string, string, string) (map[string]any, error)
	build      build.BuildFunc
	engine     memql.IntegrationEngineAccess
	sources    *pipelines.Sources
	files      sites.ImmutableFiles
	readBundle func(context.Context, string, int64) ([]byte, error)
	names      memql.Hostnames
	gateDB     func() *sql.DB
	capable    func(context.Context, string, string, string) bool
	invites    reviewdue.Mailer // nil on an instance without the email app
	logger     *slog.Logger
	active     func(context.Context, string) error // whether the instance may work for an account now
}

func init() {
	memql.RegisterPlugin("packages", func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		e, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("deployables requires the instance engine")
		}
		return &publisher{reviewDB: func() *sql.DB {
			if p.BunDB == nil || p.BunDB() == nil {
				return nil
			}
			return p.BunDB().DB
		}, engine: e, capable: e.OrganizationCapable, gateDB: p.GateDB, logger: p.Logger}, nil
	})
	app.RegisterWiring("deployables-publisher", func(w *app.Wiring) error {
		p, ok := w.Plugin("packages").(*publisher)
		if !ok {
			return errors.New("deployables publisher unavailable")
		}
		s, ok := w.Plugin("pipelines").(*pipelines.Sources)
		if !ok {
			return errors.New("deployables source provider unavailable")
		}
		files, err := w.ImmutableStorage("sites/")
		if err != nil {
			return err
		}
		reader, err := w.Storage("sites/")
		if err != nil {
			return err
		}
		p.readBundle = reader.ReadWithLimit
		p.files, p.sources, p.names, p.active = files, s, w.Hostnames(), s.OrganizationActive
		p.invites, _ = w.Plugin("campaigns").(reviewdue.Mailer)
		var taken func() bool
		p.build, taken, err = build.BuilderFor(w)
		if err != nil {
			return err
		}
		s.SetPublisher(p.publish)
		s.SetTaken(taken)
		s.SetResolutionCheck(p.resolved)
		s.SetReconciler(p.reconcile)
		return wireHealth(w, p, nil)
	})
}

func (*publisher) IntegrationName() string { return "packages" }
func (p *publisher) Capabilities() []memql.IntegrationCapability {
	// A change can make an access code, which lets anybody who has it into a website's closed
	// part for up to a year. So the engine first asks whether its person may leave something
	// that lasts.
	return []memql.IntegrationCapability{{Name: "reviewDraft", Handler: shopper.AnswersVisitors(p.reviewLink(false))}, {Name: "reviewSubmit", Handler: p.reviewLink(true)}, {Name: "publishedReviews", Handler: shopper.AnswersVisitors(p.publishedReviews)}, {Name: "sendInvitations", Handler: p.sendInvitations}, {Name: "section", Handler: p.inventoryCall("section")}, {Name: "change", Outlasts: true, Handler: p.inventoryCall("change")}, {Name: "placement", Handler: p.inventoryCall("placement")}, {Name: "source", Handler: p.inventoryCall("source")}, {Name: "inventory", Handler: p.inventoryCall("inventory")}, {Name: "details", Handler: p.inventoryCall("details")}, {Name: "health", Handler: p.inventoryCall("health")}, {Name: "deploy", Handler: p.deploy}, {Name: "publishSiteVersion", Handler: p.publishVersionCall}, {Name: "archive", Handler: p.archive}, {Name: "restore", Handler: p.restore}, {Name: "settingsSet", Handler: p.setSettings}, {Name: "shopperFormsSet", Handler: p.setShopperForms}, {Name: "reconcileDeployedVersion", Handler: p.reconcileCall}}
}
func (p *publisher) deploy(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	if err := p.mayConfirm(ctx, args); err != nil {
		return nil, err
	}
	out, err := p.sources.Deploy(ctx, args, p.publish)
	if err != nil {
		return nil, err
	}
	return packageResult(out)
}
func (p *publisher) reconcileCall(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	if err := p.reconcile(ctx, siteText(args, "packageId")); err != nil {
		return nil, err
	}
	return packageResult(map[string]any{"packageId": args["packageId"]})
}
func packageResult(data any) ([]memorynodes.MemoryNode, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return []memorynodes.MemoryNode{{ID: "packages:" + id.NewShortId(), Concept: "integration:packages:result", Type: memorynodes.NodeTypeObject, CreatedAt: time.Now().UTC(), Payload: b}}, nil
}
func (p *publisher) write(ctx context.Context, name string, args map[string]any) error {
	if err := pipelines.WritesUnattended(ctx, name); err != nil {
		return err
	}
	q, err := parser.RenderCall("mutation "+name, args)
	if err != nil {
		return err
	}
	_, err = p.engine.Execute(auth.ContextWithInternalOrigin(ctx), q)
	return err
}
func (p *publisher) rows(ctx context.Context, name string, args map[string]any) ([]map[string]any, error) {
	q, err := parser.RenderCall("query "+name, args)
	if err != nil {
		return nil, err
	}
	ctx = memql.ContextWithFreshRead(ctx)
	var all []map[string]any
	seen := map[string]bool{}
	for {
		r, err := p.engine.Execute(ctx, q)
		if err != nil {
			return nil, err
		}
		if r == nil {
			return all, nil
		}
		rows := memql.MaterializeRows(r.OutputPayload())
		all = append(all, rows...)
		meta := r.GetMeta()
		if len(rows) == 0 || meta == nil || meta.Cursor == "" {
			return all, nil
		}
		if seen[meta.Cursor] {
			return nil, errors.New("deployment query repeated a cursor")
		}
		seen[meta.Cursor] = true
		ctx = memql.ContextWithCursor(ctx, meta.Cursor)
	}
}

// storeBinding is the store that a manifest names, for a site in this account that it is connected to
// by whoever may connect one.
func (p *publisher) storeBinding(ctx context.Context, account string, binding *packages.ManifestBinding) (map[string]any, string, error) {
	named, note, err := p.namedStore(ctx, account, binding)
	if named != nil && !p.capable(ctx, account, "execute", partPrefix+"store") {
		return nil, storeNotAttached, nil
	}
	return named, note, err
}

const storeNotAttached = "The named store could not be attached."

// namedStore is that store, whoever asks. One of another account is no store here, whoever can see
// it. Where places decide the instance reads it, for a run that may stage in this account.
func (p *publisher) namedStore(ctx context.Context, account string, binding *packages.ManifestBinding) (map[string]any, string, error) {
	if binding == nil || binding.Store == "" {
		return nil, "", nil
	}
	stores, err := asInstanceByPlace(ctx, "store")
	if err != nil {
		return nil, "", err
	}
	rows, err := p.rows(stores, "storeByDomain", map[string]any{"domain": binding.Store})
	if err != nil {
		return nil, "", err
	}
	rows = slices.DeleteFunc(rows, func(store map[string]any) bool {
		return !storefront.StoreInAccount(map[string]any{"accountId": account}, store)
	})
	if len(rows) != 1 || siteText(rows[0], "id") == "" {
		return nil, storeNotAttached, nil
	}
	return map[string]any{"storeId": memql.BareShortId(siteText(rows[0], "id"))}, "", nil
}

// bindStores finds the stores that the manifest names for a website, before anything is built.
func (p *publisher) bindStores(ctx context.Context, s *siteStage) (err error) {
	if s.placeServingStore {
		s.binding, s.note, err = p.storeBinding(ctx, s.account, s.plan.Binding)
		if err != nil {
			return err
		}
	}
	if s.plan.Testing == nil || s.reviewed && s.prior == nil {
		return nil
	}
	named, note, err := p.namedStore(ctx, s.account, s.plan.Testing.Binding)
	if err != nil {
		return err
	}
	// Where places decide a website keeps the store that it has without the permission for
	// stores. Another one takes it.
	current, _ := s.prior["previewBinding"].(map[string]any)
	kept := !discovery.NeedsDataRight() && sameSiteID(siteText(current, "storeId"), siteText(named, "storeId"))
	if named != nil && !kept && !p.capable(ctx, s.account, "execute", partPrefix+"store") {
		named, note = nil, storeNotAttached
	}
	if s.previewBinding = named; kept {
		s.previewBinding = nil
	}
	if s.reviewed && s.plan.Testing.Binding != nil && s.plan.Testing.Binding.Store != "" {
		// A separate reviewed store action owns binding changes. Recheck
		// the provider lookup before the first build, including ambiguity.
		if note != "" || !sameSiteID(siteText(current, "storeId"), siteText(named, "storeId")) {
			return errors.New("review the sandbox store before staging")
		}
		s.previewBinding = nil
	}
	if note != "" {
		s.note = note
	}
	return nil
}

func (p *publisher) publish(ctx context.Context, run pipelines.Run) ([]map[string]any, error) {
	if run.Snapshot == nil || run.Snapshot.Tree == nil || run.Snapshot.Report == nil || !run.Snapshot.Report.OK {
		return nil, errors.New("a verified deployment plan is required")
	}
	byPkg := map[string]any{"packageId": run.PackageID}
	existing, err := p.rows(ctx, "sitesForPackage", byPkg)
	if err != nil {
		return nil, err
	}
	var closed error
	stages, err := prepareStages(run.PackageID, run.AccountID, siteDomain(), run.Automatic, run.Snapshot.Report.Deployables, run.Placements, existing, func(account, part string) bool {
		refused := p.mayStage(ctx, run, account, part)
		if run.Automatic {
			closed = refused
		}
		return refused == nil
	})
	if err = cmp.Or(closed, err); err != nil {
		return nil, err
	}
	for i := range stages {
		s := &stages[i]
		if s.skip {
			continue
		}
		if err := p.mayPlace(ctx, run, *s); err != nil {
			return nil, err
		}
		holder, busy, err := p.names.Holder(ctx, s.hostname)
		if err != nil {
			return nil, err
		}
		if busy && holder != sites.SiteConcept+":"+memql.BareShortId(s.siteID) {
			return nil, errors.New("deployment hostname unavailable")
		}
		if err := p.bindStores(ctx, s); err != nil {
			return nil, err
		}
	}
	// A later failing build or asset download can leave only unreferenced,
	// immutable files. No site pointer has been changed at this point.
	for i := range stages {
		s := &stages[i]
		if s.skip {
			continue
		}
		packages.Note(ctx, "build")
		files, err := p.build(ctx, run.DeploymentID, run.Snapshot.Tree, s.plan)
		if err != nil {
			return nil, err
		}
		packages.Note(ctx, "built")
		for _, asset := range s.plan.Assets {
			data, err := p.sources.ReadReleaseAsset(ctx, run.PackageID, asset)
			if err != nil {
				return nil, err
			}
			if err = addReleaseAsset(files, asset.Path, data); err != nil {
				return nil, err
			}
		}
		s.ref, err = sites.UploadBundle(ctx, p.files, s.siteID, files)
		if err != nil {
			return nil, err
		}
		packages.Note(ctx, "uploaded")
	}
	if ctx, err = run.Publishing(ctx); err != nil {
		return nil, err
	}
	return p.stageAll(ctx, run, stages)
}

// mayStage is whether a run may stage in an account. Of a person their right there is asked. A run
// that began by itself is the instance's own. It stages wherever the source has a website, for as
// long as that account is active.
func (p *publisher) mayStage(ctx context.Context, run pipelines.Run, account, part string) error {
	if run.Automatic {
		return p.active(ctx, account)
	}
	if !p.capable(ctx, account, "execute", partPrefix+part) {
		return memql.ErrCapabilityNotHeld
	}
	return nil
}

// mayPlace refuses to make a new website of a repository for whoever may not connect one, where
// places decide. That takes both permissions, and mayStage asks for the other. A run that began by
// itself is nobody's, and does only what somebody has confirmed before.
func (p *publisher) mayPlace(ctx context.Context, run pipelines.Run, s siteStage) error {
	if discovery.NeedsDataRight() || run.Automatic || s.prior != nil {
		return nil
	}
	for _, account := range []string{run.AccountID, s.account} {
		if !discovery.Permitted(ctx, asks(p.capable), account, "pipelines/connect") {
			return discovery.NotPermitted("pipelines/connect")
		}
	}
	return nil
}

// mayConfirm asks mayPlace of an analysis that waits before the run takes it up, so that a refusal
// leaves it waiting.
func (p *publisher) mayConfirm(ctx context.Context, args map[string]any) error {
	id := siteText(args, "deploymentId")
	if discovery.NeedsDataRight() || id == "" {
		return nil
	}
	runs, err := p.rows(ctx, "packageDeploymentById", map[string]any{"deploymentId": "v1:deployables:packageDeployment:" + memql.BareShortId(id)})
	if err != nil || len(runs) != 1 {
		return err
	}
	existing, err := p.rows(ctx, "sitesForPackage", map[string]any{"packageId": runs[0]["packageId"]})
	if err != nil {
		return err
	}
	report, _ := runs[0]["report"].(map[string]any)
	apps, _ := report["deployables"].([]any)
	placements, _ := args["placements"].(map[string]any)
	account := siteText(runs[0], "accountId")
	for _, app := range apps {
		app, _ := app.(map[string]any)
		name := siteText(app, "name")
		placement, _ := placements[name].(map[string]any)
		if placement["skip"] == true || slices.ContainsFunc(existing, func(s map[string]any) bool { return siteText(s, "packageDeployableName") == name }) {
			continue
		}
		if err := p.mayPlace(ctx, pipelines.Run{AccountID: account}, siteStage{account: cmp.Or(siteText(placement, "accountId"), account)}); err != nil {
			return err
		}
	}
	return nil
}

// stageAll stages what was built. Whether the run may is asked again, since the builds took a while.
func (p *publisher) stageAll(ctx context.Context, run pipelines.Run, stages []siteStage) ([]map[string]any, error) {
	if err := p.mayStage(ctx, run, run.AccountID, "deploy"); err != nil {
		return nil, fmt.Errorf("deployment authority changed during build: %w", err)
	}
	out := make([]map[string]any, 0, len(stages))
	staged, shelved := false, ""
	for i, s := range stages {
		if s.archived {
			out = append(out, s.leftOut())
			continue
		}
		result := map[string]any{"name": s.plan.Name}
		if s.skip {
			result["refusal"] = packages.Problem{Code: "deployable_skipped", Scope: s.plan.Name, Message: "Skipped in this deployment."}
			out = append(out, result)
			continue
		}
		if err := cmp.Or(p.mayStage(ctx, run, s.account, "deploy"), p.mayStage(ctx, run, s.account, "preview"), p.mayPlace(ctx, run, s)); err != nil {
			return failedStages(out, stages, run.AccountID, true), fmt.Errorf("site authority changed during deployment: %w", err)
		}
		if err := p.stage(ctx, run, s); err != nil {
			// The guard of the row refuses a website that has changed. One that was archived
			// meanwhile stops none of the others.
			if p.archivedSince(ctx, run, s) {
				stages[i].archived, shelved = true, s.plan.Name
				out = append(out, s.leftOut())
				continue
			}
			return failedStages(out, stages, run.AccountID, false), err
		}
		staged = true
		packages.Note(ctx, "staged")
		result["siteId"], result["hostname"], result["candidateRef"] = s.siteID, s.hostname, s.ref
		result["version"] = path.Base(strings.TrimSuffix(s.ref, "/"))
		if s.prior == nil {
			result["created"], result["accountId"] = true, s.account
		}
		if s.note != "" {
			result["refusal"] = packages.Problem{Code: "deployable_store_unknown", Scope: s.plan.Name, Message: s.note}
		}
		out = append(out, result)
	}
	if shelved != "" && !staged {
		return out, fmt.Errorf("placement does not match existing site for %q", shelved)
	}
	return out, nil
}

// archivedSince is whether a website that a run was to stage is in the archive by now.
func (p *publisher) archivedSince(ctx context.Context, run pipelines.Run, s siteStage) bool {
	if s.prior == nil {
		return false
	}
	now, err := p.rows(ctx, "sitesForPackage", map[string]any{"packageId": run.PackageID})
	return err == nil && slices.ContainsFunc(now, func(row map[string]any) bool {
		return sameSiteID(siteText(row, "id"), s.siteID) && siteText(row, "status") == "archived"
	})
}

func (p *publisher) stage(ctx context.Context, run pipelines.Run, s siteStage) error {
	args := map[string]any{"siteId": s.siteID, "candidateRef": s.ref}
	name := "setSiteCandidate"
	if s.prior == nil {
		name = "stagePackageSite"
		args["hostname"], args["accountId"], args["kind"] = s.hostname, s.account, s.plan.Kind
		args["packageId"], args["packageDeployableName"] = run.PackageID, s.plan.Name
		if run.Automatic {
			// Nobody made it. It is on the record of whoever added the source.
			args["ownerUserId"] = run.Owner
		}
		if s.plan.ResolutionTail != "" {
			args["resolutionTail"] = s.plan.ResolutionTail
		}
		if s.binding != nil {
			args["binding"] = s.binding
		}
	} else if s.previewBinding != nil {
		name = "stagePackageSiteWithPreviewStore"
	}
	if s.previewBinding != nil {
		args["previewBinding"] = s.previewBinding
	}
	return p.write(withStageExpectation(ctx, s.prior), name, args)
}

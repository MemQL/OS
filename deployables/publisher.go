package deployables

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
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
	"github.com/MemQL/OS/deployables/sites"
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
		p.files, p.sources, p.names = files, s, w.Hostnames()
		p.invites, _ = w.Plugin("campaigns").(reviewdue.Mailer)
		p.build, err = build.BuilderFor(w)
		if err != nil {
			return err
		}
		s.SetPublisher(p.publish)
		s.SetResolutionCheck(p.resolvedStore)
		s.SetReconciler(p.reconcile)
		return wireHealth(w, p, nil)
	})
}

func (*publisher) IntegrationName() string { return "packages" }
func (p *publisher) Capabilities() []memql.IntegrationCapability {
	return []memql.IntegrationCapability{{Name: "reviewDraft", Handler: p.reviewLink(false)}, {Name: "reviewSubmit", Handler: p.reviewLink(true)}, {Name: "publishedReviews", Handler: p.publishedReviews}, {Name: "sendInvitations", Handler: p.sendInvitations}, {Name: "section", Handler: p.inventoryCall("section")}, {Name: "change", Handler: p.inventoryCall("change")}, {Name: "placement", Handler: p.inventoryCall("placement")}, {Name: "source", Handler: p.inventoryCall("source")}, {Name: "inventory", Handler: p.inventoryCall("inventory")}, {Name: "details", Handler: p.inventoryCall("details")}, {Name: "health", Handler: p.inventoryCall("health")}, {Name: "deploy", Handler: p.deploy}, {Name: "publishSiteVersion", Handler: p.publishVersionCall}, {Name: "reconcileDeployedVersion", Handler: p.reconcileCall}}
}
func (p *publisher) deploy(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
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

func (p *publisher) storeBinding(ctx context.Context, account string, binding *packages.ManifestBinding) (map[string]any, string, error) {
	if binding == nil || binding.Store == "" {
		return nil, "", nil
	}
	rows, err := p.rows(ctx, "storeByDomain", map[string]any{"domain": binding.Store})
	if err != nil {
		return nil, "", err
	}
	if len(rows) != 1 || siteText(rows[0], "id") == "" || !p.capable(ctx, account, "execute", partPrefix+"store") {
		return nil, "The named store could not be attached.", nil
	}
	return map[string]any{"storeId": memql.BareShortId(siteText(rows[0], "id"))}, "", nil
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
	allow := func(account, part string) bool { return p.capable(ctx, account, "execute", partPrefix+part) }
	stages, err := prepareStages(run.PackageID, run.AccountID, siteDomain(), run.Automatic, run.Snapshot.Report.Deployables, run.Placements, existing, allow)
	if err != nil {
		return nil, err
	}
	for i := range stages {
		s := &stages[i]
		if s.skip {
			continue
		}
		holder, busy, err := p.names.Holder(ctx, s.hostname)
		if err != nil {
			return nil, err
		}
		if busy && holder != sites.SiteConcept+":"+memql.BareShortId(s.siteID) {
			return nil, errors.New("deployment hostname unavailable")
		}
		if s.placeServingStore {
			s.binding, s.note, err = p.storeBinding(ctx, s.account, s.plan.Binding)
			if err != nil {
				return nil, err
			}
		}
		if s.plan.Testing != nil && !(s.reviewed && s.prior == nil) {
			var note string
			s.previewBinding, note, err = p.storeBinding(ctx, s.account, s.plan.Testing.Binding)
			if err != nil {
				return nil, err
			}
			if s.reviewed && s.plan.Testing.Binding != nil && s.plan.Testing.Binding.Store != "" {
				// A separate reviewed store action owns binding changes. Recheck
				// the provider lookup before the first build, including ambiguity.
				current, _ := s.prior["previewBinding"].(map[string]any)
				if note != "" || !sameSiteID(siteText(current, "storeId"), siteText(s.previewBinding, "storeId")) {
					return nil, errors.New("review the sandbox store before staging")
				}
				s.previewBinding = nil
			}
			if note != "" {
				s.note = note
			}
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
	rows, err := p.rows(ctx, "packageById", byPkg)
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 || siteText(rows[0], "status") != "active" || !sameSiteID(siteText(rows[0], "accountId"), run.AccountID) || !sameSiteID(siteText(rows[0], "ownerUserId"), run.OwnerID) || !allow(run.AccountID, "deploy") || run.Automatic && rows[0]["autoDeploy"] != true {
		return nil, errors.New("source authority or deployment policy changed during build")
	}
	if err = p.write(ctx, "advancePackageDeployment", map[string]any{"deploymentId": run.DeploymentID, "status": "publishing"}); err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(stages))
	for _, s := range stages {
		result := map[string]any{"name": s.plan.Name}
		if s.skip {
			result["refusal"] = packages.Problem{Code: "deployable_skipped", Scope: s.plan.Name, Message: "Skipped in this deployment."}
			out = append(out, result)
			continue
		}
		if !allow(s.account, "deploy") || !allow(s.account, "preview") {
			return failedStages(out, stages, run.AccountID, true), fmt.Errorf("%w: site authority changed during deployment", memql.ErrCapabilityNotHeld)
		}
		if err = p.stage(ctx, run.PackageID, s); err != nil {
			return failedStages(out, stages, run.AccountID, false), err
		}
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
	return out, nil
}
func (p *publisher) stage(ctx context.Context, pkg string, s siteStage) error {
	args := map[string]any{"siteId": s.siteID, "candidateRef": s.ref}
	name := "setSiteCandidate"
	if s.prior == nil {
		name = "stagePackageSite"
		args["hostname"], args["accountId"], args["kind"] = s.hostname, s.account, s.plan.Kind
		args["packageId"], args["packageDeployableName"] = pkg, s.plan.Name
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

package deployables

import (
	"context"
	"fmt"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"time"
)

func (p *publisher) reconcile(ctx context.Context, packageID string) error {
	if !auth.OriginFromContext(ctx).IsInternal() {
		return fmt.Errorf("%w: deployment reconciliation requires an internal origin", memql.ErrCapabilityNotHeld)
	}
	if packageID == "" {
		return fmt.Errorf("%w: missing package id", memql.ErrInvalidArgument)
	}
	pid := "v1:deployables:package:" + memql.BareShortId(packageID)
	db, err := memql.ResolveWriteGatePool(p.gateDB, "deployment reconciliation", "GateDB")
	if err != nil {
		return err
	}
	release, err := memql.AcquireWriteGate(ctx, db, "deployables:package:"+pid)
	if err != nil {
		return err
	}
	defer release()
	ctx, err = memql.ContextAsInstance(ctx, "system:app:deployables:version")
	if err != nil {
		return err
	}
	ctx = auth.ContextWithInternalOrigin(ctx)
	args := map[string]any{"packageId": pid}
	rows, err := p.rows(ctx, "packageById", args)
	if err != nil || len(rows) == 0 {
		return err
	}
	pkg := rows[0]
	if siteText(pkg, "status") != "active" {
		return nil
	}
	runs, err := p.rows(ctx, "packageDeployments", args)
	if err != nil {
		return err
	}
	sites, err := p.rows(ctx, "sitesForPackage", args)
	if err != nil {
		return err
	}
	v, available, ok := deployedVersion(pkg, runs, sites)
	if !ok || (siteText(pkg, "deployedVersion") == v && pkg["updateAvailable"] == available) {
		return nil
	}
	stamp := time.Now().UTC()
	if last := rowTime(pkg, "createdAt"); !stamp.After(last) {
		stamp = last.Add(time.Microsecond)
	}
	return p.write(ctx, "recordPackageDeployedVersion", map[string]any{"packageId": pid, "deployedVersion": v, "updateAvailable": available, "versionTime": stamp.Format(time.RFC3339Nano)})
}

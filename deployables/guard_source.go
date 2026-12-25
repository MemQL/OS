package deployables

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/pipelines"
)

func init() {
	memql.RegisterOrganizationOwned("v1:deployables:package", "app:deployables")
	memql.RegisterOrganizationOwned("v1:deployables:packageDeployment", "app:deployables")
	memql.RegisterWriteGuard("v1:deployables:package", guardPackage)
	memql.RegisterWriteGuard("v1:deployables:packageDeployment", guardDeployment)
}
func sourceField(row map[string]any, key string) string { v, _ := row[key].(string); return v }
func sameSourceOwner(a, b string) bool {
	return a != "" && b != "" && memql.BareShortId(a) == memql.BareShortId(b)
}
func authorizeCredentialSource(ctx context.Context, prior, final map[string]any) error {
	caller, ok := auth.AccessFromContext(ctx)
	if prior == nil {
		if !ok || !sameSourceOwner(caller.UserId, sourceField(final, "ownerUserId")) {
			return fmt.Errorf("%w: a new repository belongs to the caller", memql.ErrCapabilityNotHeld)
		}
		return nil
	}
	if !reflect.DeepEqual(prior["autoDeploy"], final["autoDeploy"]) || !reflect.DeepEqual(prior["autoDeployChangedAt"], final["autoDeployChangedAt"]) {
		if !ok || !caller.IsClusterOwner() && !sameSourceOwner(caller.UserId, sourceField(prior, "ownerUserId")) {
			return fmt.Errorf("%w: changing the automatic deployment policy requires its owner or the cluster owner", memql.ErrCapabilityNotHeld)
		}
	}
	if sourceField(prior, "credentialId") == "" && sourceField(final, "credentialId") == "" {
		return nil
	}
	for _, k := range []string{"repoUrl", "repoRef", "credentialId", "accountId"} {
		if !reflect.DeepEqual(prior[k], final[k]) && (!ok || !sameSourceOwner(caller.UserId, sourceField(prior, "ownerUserId"))) {
			return fmt.Errorf("%w: changing a credential-backed repository requires its owner", memql.ErrCapabilityNotHeld)
		}
	}
	return nil
}

// A source that names a token, or deploys by itself, works in its owner's name when nobody
// is there. So no badge at a shared terminal and no program that runs for a person sets one
// up, brings one back from the archive, changes where it points or turns its automatic
// deployment on. A token named before or after the change counts, automatic deployment when it
// is on afterwards: a badge and a program still turn that off, and change a source that has
// neither.
func authorizeUnattendedSource(ctx context.Context, prior, final map[string]any) error {
	automatic := final["autoDeploy"] == true
	if !automatic && sourceField(prior, "credentialId") == "" && sourceField(final, "credentialId") == "" {
		return nil
	}
	changed := func(fields ...string) bool {
		return slices.ContainsFunc(fields, func(k string) bool { return !reflect.DeepEqual(prior[k], final[k]) })
	}
	broughtBack := sourceField(prior, "status") != "active" && sourceField(final, "status") == "active"
	if broughtBack || changed("repoUrl", "repoRef", "credentialId", "accountId") || automatic && changed("autoDeploy", "autoDeployChangedAt") {
		return auth.MayChangeAuthority(ctx)
	}
	return nil
}
func guardDeployment(ctx context.Context, w *memql.GuardedWrite) error {
	if !auth.OriginFromContext(ctx).IsInternal() {
		return fmt.Errorf("%w: deployment rows are server-written", memql.ErrCapabilityNotHeld)
	}
	switch sourceField(w.Prior, "status") {
	case "succeeded", "failed", "refused", "abandoned", "cancelled":
		return errors.New("deployment already finished")
	}
	return nil
}
func guardPackage(ctx context.Context, w *memql.GuardedWrite) error {
	final := w.Row()
	if auth.OriginFromContext(ctx).IsInternal() {
		return pipelines.CheckSourceWrite(ctx, w, final)
	}
	if err := authorizeCredentialSource(ctx, w.Prior, final); err != nil {
		return err
	}
	if err := authorizeUnattendedSource(ctx, w.Prior, final); err != nil {
		return err
	}
	for _, key := range []string{"deployedVersion", "latestKnownVersion", "updateAvailable", "declares", "name"} {
		if reflect.DeepEqual(w.Prior[key], final[key]) {
			continue
		}
		if w.Prior == nil {
			if key == "name" || key == "updateAvailable" && final[key] == false || final[key] == "" {
				continue
			}
		}
		return fmt.Errorf("%w: source observations are server-written", memql.ErrCapabilityNotHeld)
	}
	for _, key := range []string{"ownerUserId", "accountId", "repoUrl", "repoRef", "credentialId", "sourceKind", "autoDeploy", "autoDeployChangedAt", "status"} {
		if reflect.DeepEqual(w.Prior[key], final[key]) {
			continue
		}
		for _, row := range []map[string]any{w.Prior, final} {
			if row != nil && !w.OrganizationCapable(sourceField(row, "accountId"), "execute", "app:pipelines/repositories") {
				return fmt.Errorf("%w: changing a source requires the repositories capability in its account", memql.ErrCapabilityNotHeld)
			}
		}
		if key == "ownerUserId" && w.Prior != nil && !sameSourceOwner(sourceField(w.Prior, key), sourceField(final, key)) {
			return fmt.Errorf("%w: source owner is immutable", memql.ErrCapabilityNotHeld)
		}
	}
	return pipelines.CheckSourceWrite(ctx, w, final)
}

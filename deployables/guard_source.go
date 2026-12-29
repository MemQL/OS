package deployables

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/pipelines"
)

func init() {
	for _, concept := range []string{"v1:deployables:package", "v1:deployables:packageDeployment"} {
		memql.RegisterOrganizationOwned(concept, "app:deployables")
		memql.RegisterShownBy(concept, "deployables/see", "pipelines/see")
	}
	memql.RegisterWriteGuard("v1:deployables:package", guardPackage)
	memql.RegisterWriteGuard("v1:deployables:packageDeployment", guardDeployment)
}
func sourceField(row map[string]any, key string) string { v, _ := row[key].(string); return v }
func sameSourceOwner(a, b string) bool {
	return a != "" && b != "" && memql.BareShortId(a) == memql.BareShortId(b)
}

// authorizeCredentialSource is who may add a repository, turn its automatic builds on or off, and
// change what is read and with which connection. All of them also need the right to change
// repositories in its organization, which guardPackage asks. That a connection is the caller's own is
// asked where the repository is read with it (pipelines.CheckSourceWrite).
func authorizeCredentialSource(ctx context.Context, prior, final map[string]any) error {
	caller, ok := auth.AccessFromContext(ctx)
	if prior == nil {
		if !ok || !sameSourceOwner(caller.UserId, sourceField(final, "ownerUserId")) {
			return fmt.Errorf("%w: a new repository belongs to the caller", memql.ErrCapabilityNotHeld)
		}
		return nil
	}
	if fieldsChanged(prior, final, "autoDeploy", "autoDeployChangedAt") && !(ok && switchesAutomaticBuilds(caller, prior)) {
		return fmt.Errorf("%w: changing the automatic deployment policy requires its owner or the cluster owner", memql.ErrCapabilityNotHeld)
	}
	if sourceField(prior, "credentialId") == "" && sourceField(final, "credentialId") == "" {
		return nil
	}
	elsewhere, reconnected := fieldsChanged(prior, final, "repoUrl", "repoRef", "accountId"), fieldsChanged(prior, final, "credentialId")
	if !elsewhere && !reconnected {
		return nil
	}
	// Where places decide whoever may change repositories in its organization points it.
	pointsIt := ok && discovery.ByPlace(func() bool {
		return caller.IsClusterOwner() || sameSourceOwner(caller.UserId, sourceField(prior, "ownerUserId"))
	}, func() bool { return true })
	reads := ok && sameSourceOwner(caller.UserId, pipelines.ReadBy(prior))
	// Whose connection it is may take another of theirs. Once it has ended, everybody may connect
	// the repository who may change repositories there.
	if !pointsIt && (elsewhere || !reads && sourceField(prior, "connectionEnded") == "") {
		return fmt.Errorf("%w: changing a credential-backed repository requires its owner", memql.ErrCapabilityNotHeld)
	}
	if !reconnected && !reads {
		return fmt.Errorf("%w: a repository that somebody else connected is changed with a connection of the caller's own", memql.ErrCapabilityNotHeld)
	}
	return nil
}

// switchesAutomaticBuilds is who turns the automatic builds of a repository on and off: whoever
// added it and the Instance Owner, and for one of the platform whoever connected it. Whether they
// have the access at GitHub that the platform asks for is a question of its own. Where places decide
// it is whoever may change repositories in its organization, which each of the callers asks.
func switchesAutomaticBuilds(caller *auth.AccessContext, source map[string]any) bool {
	return discovery.ByPlace(func() bool {
		return caller.IsClusterOwner() || sameSourceOwner(caller.UserId, sourceField(source, "ownerUserId")) ||
			pipelines.IsPlatformSource(source) && sameSourceOwner(caller.UserId, pipelines.ReadBy(source))
	}, func() bool { return caller.UserId != "" })
}
func fieldsChanged(prior, final map[string]any, fields ...string) bool {
	return slices.ContainsFunc(fields, func(k string) bool { return !reflect.DeepEqual(prior[k], final[k]) })
}

// A source that names a token is read with it, and one that deploys by itself is built, when nobody
// is there, for as long as it stays so. So no badge at a shared terminal and no program that runs
// for a person sets one up, brings one back from the archive, changes where it points or turns its
// automatic deployment on. A token named before or after the change counts, automatic deployment
// when it is on afterwards: a badge and a program still turn that off, and change a source that has
// neither.
func authorizeUnattendedSource(ctx context.Context, prior, final map[string]any) error {
	automatic := final["autoDeploy"] == true
	if !automatic && sourceField(prior, "credentialId") == "" && sourceField(final, "credentialId") == "" {
		return nil
	}
	broughtBack := sourceField(prior, "status") != "active" && sourceField(final, "status") == "active"
	if broughtBack || fieldsChanged(prior, final, "repoUrl", "repoRef", "credentialId", "accountId") || automatic && fieldsChanged(prior, final, "autoDeploy", "autoDeployChangedAt") {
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
	for _, key := range []string{"deployedVersion", "latestKnownVersion", "updateAvailable", "declares", "name", "connectedBy", "connectionEnded", "connectionEndedAt", "connectionToldAt"} {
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

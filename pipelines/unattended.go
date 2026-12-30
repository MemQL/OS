package pipelines

// unattended.go -- the work that nobody is there for. The schedule checks the sources and builds
// what is new as the instance itself, in nobody's name. So it goes on whatever becomes of whoever
// added a source, and no right of a person decides it. What it may do is stated here instead: it
// works for an organization that is active, and makes the writes that are listed and no other.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

const (
	// pollActor is the instance while it checks the sources and builds what is new there.
	pollActor = "system:pipelines:poll"
	// runActor is the instance while it keeps the record of a run, whoever began the run.
	runActor = "system:pipelines:run"
)

// appEnded is whether the instance no longer has this app. Then it asks GitHub nothing, builds
// nothing by itself and writes to nobody. It still closes the runs that nobody works on any more.
func appEnded() bool { return appNow() == auth.AppOff }

func appNow() auth.AppAnswer { return auth.AppNow("pipelines") }

// unattended is whether this is the instance checking or building, with nobody there.
func unattended(ctx context.Context) bool { return actsAs(ctx, pollActor) }

func actsAs(ctx context.Context, actors ...string) bool {
	ac, ok := auth.AccessFromContext(ctx)
	return ok && ac.Synthetic && slices.Contains(actors, ac.UserId)
}

// unattendedWrites are all the writes that the instance makes here in its own name, in this app and
// in the one that stages the websites.
var unattendedWrites = []string{
	// What a check finds out about a source, and about the connection that it is read with.
	"recordPackageUpstreamVersion", "recordSourceConnectionEnded", "recordSourceConnectionTold", "touchSourceCredential",
	// The record of a run.
	"openPackageDeployment", "recordPackageDeploymentReport", "recordPackageName", "recordPackageDeployables",
	"advancePackageDeployment", "heartbeatPackageDeployment", "closePackageDeployment",
	// The versions that a run stages. No website changes with them: that is a person's to do.
	"stagePackageSite", "stagePackageSiteWithPreviewStore", "setSiteCandidate",
}

// WritesUnattended refuses the instance a write that is not listed here. It says nothing about what
// a person may write.
func WritesUnattended(ctx context.Context, mutation string) error {
	if !actsAs(ctx, pollActor, runActor) || slices.Contains(unattendedWrites, mutation) {
		return nil
	}
	return fmt.Errorf("%w: %s is not a write of a build that nobody is there for", memql.ErrCapabilityNotHeld, mutation)
}

func asPipeline(ctx context.Context) (context.Context, error) {
	instance, err := memql.ContextAsInstance(ctx, runActor)
	if err != nil {
		return nil, err
	}
	return auth.ContextWithInternalOrigin(instance), nil
}

// errOrganizationClosed is about a source whose organization is archived, or not there. Nothing is
// checked or built for it until it is active again.
var errOrganizationClosed = errors.New("the organization of this source is not active")

// OrganizationActive is whether the instance may work for an organization: it is there, and it is not
// archived. That is errOrganizationClosed otherwise, and another error when it could not be read now.
func (s *Sources) OrganizationActive(ctx context.Context, account string) error {
	_, err := s.organization(ctx, account)
	return err
}

// organization is the name of one that the instance may work for.
func (s *Sources) organization(ctx context.Context, account string) (name string, err error) {
	server, err := asPipeline(ctx)
	if err != nil {
		return "", err
	}
	reading, failures := auth.ContextWithReadFailures(server)
	rows, err := s.query(reading, "clientAccountById", map[string]any{"accountId": account})
	if err = cmp.Or(err, failures.Err()); err != nil {
		return "", fmt.Errorf("the organization of this source cannot be read now: %w", err)
	}
	if len(rows) != 1 || !same(value(rows[0], "id"), account) || value(rows[0], "status") != "active" {
		return "", errOrganizationClosed
	}
	return value(rows[0], "name"), nil
}

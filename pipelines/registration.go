package pipelines

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

const accountConcept = "v1:accounts:account"

func sourceID(concept, id string) string {
	bare := strings.TrimPrefix(id, concept+":")
	if bare == "" || strings.TrimSpace(bare) != bare || strings.ContainsAny(bare, ":/\\") {
		return ""
	}
	return concept + ":" + bare
}

// Both command inputs and stored rows can contain bare or qualified IDs.
type registrationSource struct {
	packageID, accountID, credentialID string
	repo                               githubRepo
	ref                                string
}

func readRegistrationSource(values map[string]any, idField string) (registrationSource, error) {
	repo, err := githubRepository(value(values, "repoUrl"))
	input := registrationSource{
		packageID:    sourceID(packageConcept, value(values, idField)),
		accountID:    sourceID(accountConcept, value(values, "accountId")),
		credentialID: sourceID(credentialConcept, value(values, "credentialId")),
		repo:         repo, ref: value(values, "repoRef"),
	}
	if err != nil || input.packageID == "" || input.accountID == "" || value(values, "credentialId") != "" && input.credentialID == "" {
		return registrationSource{}, fmt.Errorf("%w: invalid repository registration", memql.ErrInvalidArgument)
	}
	return input, nil
}

func (source registrationSource) matches(row map[string]any, ownerID string) bool {
	// A source of the organization that nobody added is nobody's still.
	if owner := value(row, "ownerUserId"); owner != ownerID && !same(ownerID, owner) || value(row, "status") != "active" || value(row, "sourceKind") != "repo" {
		return false
	}
	stored, err := readRegistrationSource(row, "id")
	return err == nil && source.packageID == stored.packageID && source.accountID == stored.accountID &&
		source.credentialID == stored.credentialID && source.ref == stored.ref &&
		strings.EqualFold(source.repo.owner, stored.repo.owner) && strings.EqualFold(source.repo.name, stored.repo.name)
}

// Registration is create-only. The package gate lets identical concurrent
// requests retry as reads. The absence fence also protects IDs the caller
// cannot read, and participates in the normal Engine write transaction.
func (s *Sources) registerSource(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ac, ok := auth.AccessFromContext(ctx)
	if !ok || ac.UserId == "" || ac.Synthetic {
		return nil, fmt.Errorf("%w: registration requires a signed-in caller", memql.ErrCapabilityNotHeld)
	}
	source, err := readRegistrationSource(args, "packageId")
	if err != nil {
		return nil, err
	}
	// No badge at a shared terminal sets up a source that names a token, and no program
	// that runs for a person. The row's guard asks this too, but by then the token would
	// have been opened here.
	if source.credentialID != "" {
		if err := auth.MayChangeAuthority(ctx); err != nil {
			return nil, err
		}
	}
	unlock, err := s.gate(ctx, source.packageID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if byPlace() {
		if err := s.mayConnect(ctx, source.accountID); err != nil {
			return nil, err
		}
	} else if !s.capable(ctx, source.accountID, "execute", "app:pipelines/repositories") {
		return nil, fmt.Errorf("%w: source registration requires the repositories capability in its account", memql.ErrCapabilityNotHeld)
	}
	acting, err := asInstanceByPlace(ctx)
	if err != nil {
		return nil, err
	}
	key := map[string]any{"packageId": source.packageID}
	rows, err := s.query(acting, "packageById", key)
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 && (len(rows) != 1 || !source.matches(rows[0], ac.UserId)) {
		return nil, fmt.Errorf("%w: package unavailable for registration", memql.ErrInvalidArgument)
	}
	if err := s.checkRegistration(ctx, source, ac.UserId); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		create := map[string]any{
			"packageId": source.packageID, "accountId": source.accountID, "name": memql.BareShortId(source.packageID),
			"sourceKind": "repo", "repoUrl": "https://github.com/" + source.repo.owner + "/" + source.repo.name,
			"repoRef": source.ref, "autoDeploy": false,
		}
		if source.credentialID != "" {
			create["credentialId"] = source.credentialID
		}
		mutation := "createPackage"
		if byPlace() { // the instance writes it, for them
			mutation, create["ownerUserId"] = "registerPackage", canonical(userConcept, ac.UserId)
			delete(create, "autoDeploy")
			delete(create, "sourceKind")
			acting = auth.ContextWithInternalOrigin(acting)
		}
		absent := memql.ContextWithRowVersionFence(acting, packageConcept, source.packageID, time.Time{})
		if err := s.write(withCheckedRegistration(absent, source, ac.UserId, ac.UserId), mutation, create); err != nil {
			if memql.IsRowVersionChanged(err) {
				return nil, fmt.Errorf("%w: package unavailable for registration", memql.ErrInvalidArgument)
			}
			return nil, err
		}
		rows, err = s.query(acting, "packageById", key)
		if err != nil {
			return nil, err
		}
	}
	if len(rows) != 1 || !source.matches(rows[0], ac.UserId) {
		return nil, fmt.Errorf("%w: package unavailable for registration", memql.ErrInvalidArgument)
	}
	return nodes(map[string]any{"packageId": source.packageID, "status": "active"})
}

// Source fetches can overlap direct writes, which do not take the polling
// gate. Refreshing after our own bookkeeping may advance the row version,
// but must never authorize an archive for a different repository or owner.
func (s *Sources) currentSource(ctx context.Context, inspected map[string]any) (map[string]any, error) {
	source, err := readRegistrationSource(inspected, "id")
	if err != nil {
		return nil, err
	}
	fresh, err := s.packageRow(ctx, source.packageID)
	if err != nil {
		return nil, err
	}
	if !source.matches(fresh, value(inspected, "ownerUserId")) {
		return nil, memql.ErrRowVersionChanged
	}
	return fresh, nil
}

func packageVersion(row map[string]any) time.Time {
	if timestamp, ok := row["createdAt"].(time.Time); ok {
		return timestamp
	}
	timestamp, _ := time.Parse(time.RFC3339Nano, value(row, "createdAt"))
	return timestamp
}

func sourceFence(ctx context.Context, row map[string]any) (context.Context, error) {
	version := packageVersion(row)
	if version.IsZero() {
		return nil, errors.New("source version unavailable")
	}
	return memql.ContextWithRowVersionFence(ctx, packageConcept, value(row, "id"), version), nil
}

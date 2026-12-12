package pipelines

import (
	"context"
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
	if !same(ownerID, value(row, "ownerUserId")) || value(row, "status") != "active" || value(row, "sourceKind") != "repo" {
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
	unlock, err := s.gate(ctx, source.packageID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if !s.capable(ctx, source.accountID, "execute", "app:pipelines/repositories") {
		return nil, fmt.Errorf("%w: source registration requires the repositories capability in its account", memql.ErrCapabilityNotHeld)
	}
	key := map[string]any{"packageId": source.packageID}
	rows, err := s.query(ctx, "packageById", key)
	if err != nil {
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
		absent := memql.ContextWithRowVersionFence(ctx, packageConcept, source.packageID, time.Time{})
		if err := s.write(absent, "createPackage", create); err != nil {
			if memql.IsRowVersionChanged(err) {
				return nil, fmt.Errorf("%w: package unavailable for registration", memql.ErrInvalidArgument)
			}
			return nil, err
		}
		rows, err = s.query(ctx, "packageById", key)
		if err != nil {
			return nil, err
		}
	}
	if len(rows) != 1 || !source.matches(rows[0], ac.UserId) {
		return nil, fmt.Errorf("%w: package unavailable for registration", memql.ErrInvalidArgument)
	}
	return nodes(map[string]any{"packageId": source.packageID, "status": "active"})
}

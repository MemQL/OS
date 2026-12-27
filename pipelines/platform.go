package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/buildinfo"
)

// This catalogue belongs to the linked app. A new instance can read it before
// anyone registers a project or supplies a repository credential.
var platformRepositories = [...]string{"Engine", "OS", "Project"}

type platformRepository struct {
	Name    string `json:"name"`
	RepoURL string `json:"repoUrl"`
	Version string `json:"version,omitempty"`
}

func platformCatalog(info *debug.BuildInfo, commit string) []platformRepository {
	list := make([]platformRepository, 0, len(platformRepositories))
	for _, name := range platformRepositories {
		module := "github.com/MemQL/" + name
		repo := platformRepository{Name: name, RepoURL: "https://" + module}
		if info != nil {
			if info.Main.Path == module {
				repo.Version = info.Main.Version
				if repo.Version == "" || repo.Version == "(devel)" {
					repo.Version = commit
				}
			}
			for _, dep := range info.Deps {
				if dep.Path != module {
					continue
				}
				if dep.Replace != nil {
					dep = dep.Replace
				}
				if dep.Path == module && dep.Version != "(devel)" {
					repo.Version = dep.Version
				}
				break
			}
		}
		list = append(list, repo)
	}
	return list
}

func (*Sources) listPlatformRepositories(context.Context, map[string]any, int) ([]memorynodes.MemoryNode, error) {
	info, _ := debug.ReadBuildInfo()
	return nodes(map[string]any{"repositories": platformCatalog(info, buildinfo.Commit())})
}

func isPlatformRepository(repo githubRepo) bool {
	if !strings.EqualFold(repo.owner, "MemQL") {
		return false
	}
	for _, name := range platformRepositories {
		if strings.EqualFold(repo.name, name) {
			return true
		}
	}
	return false
}

// IsPlatformSource is whether a source is a repository of the platform. Whoever connected it is the
// only one who may deploy it by hand (authorizePlatformSource).
func IsPlatformSource(source map[string]any) bool {
	repo, err := githubRepository(value(source, "repoUrl"))
	return err == nil && isPlatformRepository(repo)
}

// platformRefusal is the answer to whoever may not act on a repository of the platform. When that is
// because its connection has ended, it says so.
func platformRefusal(cause error) error {
	refusal := fmt.Errorf("%w: platform repository actions require the caller's own current repository write access", memql.ErrCapabilityNotHeld)
	if over, ok := errors.AsType[endedConnection](cause); ok {
		over.error = refusal
		return over
	}
	return refusal
}

// authorizePlatformSource refuses whoever may not write to a repository of the platform.
// What could not be read or asked is a refusal too, and is noted for whoever listens
// (auth.NoteReadFailure): they can ask again.
func authorizePlatformSource(ctx context.Context, runner memql.QueryRunner, client *http.Client, row map[string]any) error {
	raw := value(row, "repoUrl")
	if raw == "" {
		return nil
	}
	repo, err := githubRepository(raw)
	if err != nil {
		return fmt.Errorf("%w: invalid source repository", memql.ErrInvalidArgument)
	}
	return checkPlatformAccess(ctx, runner, client, repo, ReadBy(row), value(row, "credentialId"))
}

func (s *Sources) authorizePlatformRepository(ctx context.Context, repo githubRepo, person, credentialID string) error {
	return checkPlatformAccess(ctx, s.engine, s.client, repo, person, credentialID)
}

// checkPlatformAccess asks GitHub what the connection of a repository of the platform may do there.
// A person acts on such a repository with a connection of their own alone. The instance checks and
// builds it with the one that it has.
func checkPlatformAccess(ctx context.Context, runner memql.QueryRunner, client *http.Client, repo githubRepo, person, credentialID string) error {
	if !isPlatformRepository(repo) {
		return nil
	}
	ac, ok := auth.AccessFromContext(ctx)
	theirs := ok && !ac.Synthetic && same(ac.UserId, person)
	if !theirs && !unattended(ctx) || credentialID == "" {
		return platformRefusal(nil)
	}
	token, _, err := readSourceCredential(ctx, runner, credentialID, person)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return platformRefusal(err)
	}

	// The provider, rather than a MemQL role or a successful public read,
	// supplies repository authority. It is never cached between actions.
	data, err := repo.request(ctx, client, "", token, 1<<20)
	if err != nil {
		if _, unanswered := errors.AsType[noAnswer](err); unanswered {
			auth.NoteReadFailure(ctx, err)
		}
		return platformRefusal(turnedAway(err))
	}
	var view struct {
		ID          int64
		FullName    string `json:"full_name"`
		Permissions struct{ Admin, Maintain, Push bool }
	}
	if err := json.Unmarshal(data, &view); err != nil {
		auth.NoteReadFailure(ctx, err)
		return platformRefusal(nil)
	}
	if view.ID <= 0 || !strings.EqualFold(view.FullName, repo.owner+"/"+repo.name) {
		return platformRefusal(nil)
	}
	if !(view.Permissions.Admin || view.Permissions.Maintain || view.Permissions.Push) {
		return platformRefusal(endedConnection{why: EndedRefused})
	}
	return nil
}

package pipelines

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/packages"
)

// Qualification uses the tree at the resolved revision. A project can already
// contain its deployable output, build that output from source, or describe
// an instance without a web deployable.
func analyzeProject(tree fs.FS, version string) (*packages.Report, error) {
	report, err := packages.Analyze(tree, packages.Options{SourceVersion: version})
	if err != nil {
		return nil, projectRefusal(packages.RefusalCode(err))
	}
	if len(report.Deployables) == 0 {
		if !containsInstanceDefinition(tree) {
			return nil, projectRefusal("project_layout_invalid")
		}
		return report, nil
	}
	for _, d := range report.Deployables {
		if d.Prebuilt {
			continue
		}
		if d.Command == packages.DefaultBuildCommand {
			info, err := fs.Stat(tree, path.Join(d.Path, "package.json"))
			if err == nil && info.Mode().IsRegular() {
				continue
			}
		} else if hasBuildSource(tree, d.Path) {
			continue
		}
		return nil, projectRefusal("project_layout_invalid")
	}
	return report, nil
}

func containsInstanceDefinition(tree fs.FS) bool {
	found := false
	_ = fs.WalkDir(tree, "deploy/k8s", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			switch entry.Name() {
			case "kustomization.yaml", "kustomization.yml", "Kustomization":
				found = true
				return fs.SkipAll
			}
		}
		return nil
	})
	return found
}

func hasBuildSource(tree fs.FS, dir string) bool {
	found := false
	_ = fs.WalkDir(tree, path.Clean(dir), func(name string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() && name != packages.ManifestName {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

// Refusals identify the repair without echoing repository content from YAML,
// commands, or paths. The transport retains its usual private error reference.
func projectRefusal(code string) error {
	var fix string
	switch code {
	case packages.CodeManifestMissing:
		fix = "add memql-package.yaml at the repository root"
	case packages.CodeManifestInvalid:
		fix = "correct memql-package.yaml to match the supported manifest format"
	case packages.CodeDeployablePathMissing:
		fix = "include every deployable directory declared in memql-package.yaml"
	case packages.CodeDeployableKindUnknown:
		fix = "declare a supported deployable kind in memql-package.yaml"
	case packages.CodeSourceTooLarge:
		fix = "reduce the declared assets to the supported size limits"
	default:
		code = "project_layout_invalid"
		fix = "include the declared prebuilt output or build sources, or an instance kustomization under deploy/k8s"
	}
	return fmt.Errorf("%w: %s: %s", memql.ErrInvalidArgument, code, fix)
}

// downloadedSource keeps the bytes used for qualification paired with the
// resulting plan. A scheduled deployment stores those same inspected bytes.
type downloadedSource struct {
	version  string
	raw      []byte
	snapshot *Snapshot
}

func (d *downloadedSource) close() {
	if d.snapshot != nil {
		_ = d.snapshot.Close()
	}
}

// checkRegistration checks a source that somebody sets up, with a connection of theirs.
func (s *Sources) checkRegistration(ctx context.Context, source registrationSource, person string) error {
	row := map[string]any{
		"id":           source.packageID,
		"repoUrl":      "https://github.com/" + source.repo.owner + "/" + source.repo.name,
		"repoRef":      source.ref,
		"ownerUserId":  person,
		"credentialId": source.credentialID,
	}
	d, err := s.inspectWith(ctx, row, false)
	if err == nil {
		d.close()
	}
	return err
}

// inspectUpstream reads a source as it is set up, with its connection, whoever asks.
func (s *Sources) inspectUpstream(ctx context.Context, row map[string]any, noteCredentialUse bool) (*downloadedSource, error) {
	if err := s.connectionStands(ctx, row); err != nil {
		return nil, err
	}
	return s.inspectWith(ctx, row, noteCredentialUse)
}

// A platform repo qualifies by its canonical identity and the provider grant of
// whoever connected it. Other repositories must pass the project check on every
// observation, including a poll of a previously seen revision.
func (s *Sources) inspectWith(ctx context.Context, row map[string]any, noteCredentialUse bool) (*downloadedSource, error) {
	repo, err := githubRepository(value(row, "repoUrl"))
	if err != nil {
		return nil, err
	}
	if err := s.authorizePlatformRepository(ctx, repo, ReadBy(row), value(row, "credentialId")); err != nil {
		return nil, err
	}
	token, err := s.resolveToken(ctx, row, noteCredentialUse)
	if err != nil {
		return nil, err
	}
	version, err := repo.head(ctx, s.client, value(row, "repoRef"), token)
	if err != nil {
		return nil, turnedAway(err)
	}
	if isPlatformRepository(repo) {
		return &downloadedSource{version: version}, nil
	}
	return s.downloadRevision(ctx, row, repo, token, version)
}

func (s *Sources) downloadRevision(ctx context.Context, row map[string]any, repo githubRepo, token, version string) (*downloadedSource, error) {
	key, err := snapshotKey(canonical(packageConcept, value(row, "id")), version)
	if err != nil {
		return nil, err
	}
	raw, err := repo.archive(ctx, s.client, version, token, packages.DefaultMaxSourceBytes)
	if err != nil {
		return nil, err
	}
	snapshot, err := analyzeSnapshot(raw, key, version, isPlatformRepository(repo))
	if err != nil {
		return nil, err
	}
	return &downloadedSource{version: version, raw: raw, snapshot: snapshot}, nil
}

func (s *Sources) storeDownload(ctx context.Context, row map[string]any, d *downloadedSource) (*Snapshot, error) {
	// Deployment of a platform source still requires a deployable manifest.
	if d.snapshot == nil {
		repo, err := githubRepository(value(row, "repoUrl"))
		if err != nil {
			return nil, err
		}
		if !isPlatformRepository(repo) {
			return nil, errors.New("source snapshot missing")
		}
		if err = s.authorizePlatformRepository(ctx, repo, ReadBy(row), value(row, "credentialId")); err != nil {
			return nil, err
		}
		token, err := s.token(ctx, row)
		if err != nil {
			return nil, err
		}
		d, err = s.downloadRevision(ctx, row, repo, token, d.version)
		if err != nil {
			return nil, err
		}
	}
	key := strings.TrimPrefix(d.snapshot.ArtifactID, "blob://")
	if err := s.writer.PutImmutable(ctx, key, d.raw); err != nil {
		d.close()
		return nil, err
	}
	snapshot := d.snapshot
	d.raw = nil
	d.snapshot = nil // Ownership passes to the caller.
	return snapshot, nil
}

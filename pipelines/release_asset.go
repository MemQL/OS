package pipelines

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/MemQL/OS/deployables/packages"
)

// ReadReleaseAsset fetches an asset declared by a package from that same
// repository, with the connection that the package is read with. The digest
// and declared length must match before any bytes reach the publisher.
func (s *Sources) ReadReleaseAsset(ctx context.Context, packageID string, asset packages.ManifestAsset) ([]byte, error) {
	row, err := s.packageRow(ctx, packageID)
	if err != nil {
		return nil, err
	}
	if err = s.deployAccess(ctx, row); err != nil {
		return nil, err
	}
	if err = s.connectionStands(ctx, row); err != nil {
		return nil, err
	}
	repo, err := githubRepository(value(row, "repoUrl"))
	if err != nil {
		return nil, err
	}
	token, err := s.token(ctx, row)
	if err != nil {
		return nil, err
	}
	return repo.releaseAsset(ctx, s.client, asset, token)
}
func (r githubRepo) releaseAsset(ctx context.Context, client *http.Client, asset packages.ManifestAsset, token string) ([]byte, error) {
	u, err := url.Parse(asset.Source)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return nil, errors.New("invalid release asset source")
	}
	parts := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
	if len(parts) != 6 || !strings.EqualFold(parts[0], r.owner) || !strings.EqualFold(parts[1], r.name) || parts[2] != "releases" || parts[3] != "download" {
		return nil, errors.New("release asset must belong to the package repository")
	}
	tag, tagErr := url.PathUnescape(parts[4])
	name, nameErr := url.PathUnescape(parts[5])
	if nameErr != nil || tagErr != nil || tag == "" || name == "" || tag == "." || tag == ".." || strings.ContainsAny(name, "/\\\x00") {
		return nil, errors.New("invalid release or asset name")
	}
	if asset.Size <= 0 || asset.Size > packages.DefaultMaxFileBytes {
		return nil, errors.New("release asset exceeds the file size limit")
	}
	metadata, err := r.request(ctx, client, "releases/tags/"+url.PathEscape(tag), token, 2<<20)
	if err != nil {
		return nil, err
	}
	var release struct {
		Assets []struct {
			ID   int64
			Name string
		}
	}
	if err := json.Unmarshal(metadata, &release); err != nil {
		return nil, errors.New("invalid release metadata")
	}
	for _, entry := range release.Assets {
		if entry.Name == name && entry.ID > 0 {
			data, err := r.requestType(ctx, client, fmt.Sprintf("releases/assets/%d", entry.ID), token, asset.Size, "application/octet-stream")
			if err != nil {
				return nil, err
			}
			sum := sha256.Sum256(data)
			if int64(len(data)) != asset.Size || hex.EncodeToString(sum[:]) != asset.SHA256 {
				return nil, fmt.Errorf("%w: release asset differs from its declared size or SHA-256", packages.ErrUnbuildable)
			}
			return data, nil
		}
	}
	return nil, errors.New("release asset not found")
}

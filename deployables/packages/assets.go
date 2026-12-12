package packages

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"strings"
)

// ManifestAsset declares the relative site path and pinned bytes of a release asset.
type ManifestAsset struct {
	Path   string `yaml:"path" json:"path"`
	Source string `yaml:"source" json:"source"`
	SHA256 string `yaml:"sha256" json:"sha256"`
	Size   int64  `yaml:"size" json:"size"`
}

func validateReleaseAssetSource(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("asset source must be an HTTPS GitHub release download URL without credentials or query parameters")
	}
	p := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
	if len(p) != 6 || p[2] != "releases" || p[3] != "download" {
		return fmt.Errorf("asset source must name a GitHub release tag and file")
	}
	for i := range p {
		p[i], err = url.PathUnescape(p[i])
		if err != nil || p[i] == "" || strings.ContainsAny(p[i], "\x00\\") || p[i] == "." || p[i] == ".." {
			return fmt.Errorf("asset source contains an invalid path segment")
		}
	}
	if strings.ContainsAny(p[0]+p[1]+p[5], "/") {
		return fmt.Errorf("asset repository and filename must be single path segments")
	}
	return nil
}

func validateAssets(assets []ManifestAsset) error {
	seen := map[string]bool{}
	for _, a := range assets {
		if a.Path == "." || !fs.ValidPath(a.Path) || strings.TrimSpace(a.Path) != a.Path || strings.ContainsAny(a.Path, "\\\x00") {
			return fmt.Errorf("asset %q must have a clean, relative site path", a.Path)
		}
		if seen[a.Path] {
			return fmt.Errorf("asset path %q is declared twice", a.Path)
		}
		seen[a.Path] = true
		digest, err := hex.DecodeString(a.SHA256)
		if err != nil || len(digest) != sha256.Size || a.SHA256 != strings.ToLower(a.SHA256) || a.Size <= 0 || a.Size == math.MaxInt64 {
			return fmt.Errorf("asset %q needs a lowercase SHA-256 digest and positive size", a.Path)
		}
		if err := validateReleaseAssetSource(a.Source); err != nil {
			return fmt.Errorf("asset %q: %w", a.Path, err)
		}
	}
	for p := range seen {
		for parent := p; strings.Contains(parent, "/"); {
			parent = parent[:strings.LastIndexByte(parent, '/')]
			if seen[parent] {
				return fmt.Errorf("asset %q is also the parent directory of %q", parent, p)
			}
		}
	}
	return nil
}

func assetDeclaredLimits(assets []ManifestAsset, limits Limits) error {
	limits = limits.normalized()
	if len(assets) > limits.MaxFileCount {
		return fmt.Errorf("declared assets exceed the file count limit")
	}
	var total int64
	for _, a := range assets {
		if a.Size > limits.MaxFileBytes || a.Size > limits.MaxSourceBytes-total {
			return fmt.Errorf("asset %q exceeds the file or complete output size limit", a.Path)
		}
		total += a.Size
	}
	return nil
}

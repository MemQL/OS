package packages

import (
	"math"
	"strings"
	"testing"
)

func TestManifestAssetDeclarations(t *testing.T) {
	valid := ManifestAsset{Path: "media/file", Source: "https://github.com/sample/source/releases/download/v1/file", SHA256: strings.Repeat("a", 64), Size: 5}
	if err := validateAssets([]ManifestAsset{valid}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../file", "/absolute", "a/../file", "a\\b", ".", "a/", " a", "nul\x00byte"} {
		a := valid
		a.Path = path
		if err := validateAssets([]ManifestAsset{a}); err == nil {
			t.Errorf("accepted path %q", path)
		}
	}
	for _, source := range []string{"http://github.com/sample/source/releases/download/v/file", "https://example.test/private", "https://github.com/sample/source/releases/download/v/file?query=x", "https://github.com/sample/source/releases/download/v/a%2fb"} {
		a := valid
		a.Source = source
		if err := validateAssets([]ManifestAsset{a}); err == nil {
			t.Errorf("accepted source %q", source)
		}
	}
	parent, badDigest, badSize := valid, valid, valid
	parent.Path, badDigest.SHA256, badSize.Size = "media", strings.Repeat("A", 64), 0
	for _, invalid := range [][]ManifestAsset{{valid, valid}, {valid, parent}, {badDigest}, {badSize}} {
		if err := validateAssets(invalid); err == nil {
			t.Errorf("accepted %+v", invalid)
		}
	}
}

func TestManifestDeclaredAssetLimits(t *testing.T) {
	assets := []ManifestAsset{{Path: "one", Size: 7}, {Path: "two", Size: 3}}
	if err := assetDeclaredLimits(assets, Limits{MaxFileBytes: 7, MaxSourceBytes: 10, MaxFileCount: 2}); err != nil {
		t.Fatal(err)
	}
	for _, limits := range []Limits{{MaxFileBytes: 6}, {MaxSourceBytes: 9}, {MaxFileCount: 1}} {
		if err := assetDeclaredLimits(assets, limits); err == nil {
			t.Errorf("ignored limit %+v", limits)
		}
	}
	huge := []ManifestAsset{{Size: math.MaxInt64 - 1}, {Size: 3}}
	if err := assetDeclaredLimits(huge, Limits{MaxFileBytes: math.MaxInt64, MaxSourceBytes: math.MaxInt64}); err == nil {
		t.Fatal("accepted asset sizes above the maximum total")
	}
}

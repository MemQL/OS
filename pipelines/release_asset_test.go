package pipelines

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/MemQL/OS/deployables/packages"
)

func TestReadReleaseAssetUsesThePackagesOwnRepoAndDigest(t *testing.T) {
	data := "fixture"
	asset := packages.ManifestAsset{Path: "icon", Source: "https://github.com/example/source/releases/download/v1/icon", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}
	repo, _ := githubRepository("https://github.com/example/source")
	var count int
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		count++
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatal("wrong fixture credential")
		}
		var content string
		switch r.URL.Path {
		case "/repos/example/source/releases/tags/v1":
			content = `{"assets":[{"id":42,"name":"icon"}]}`
		case "/repos/example/source/releases/assets/42":
			if r.Header.Get("Accept") != "application/octet-stream" {
				t.Fatal("wrong asset content type")
			}
			content = data
		default:
			t.Fatalf("unexpected path: %q", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(content))}, nil
	})}
	got, err := repo.releaseAsset(context.Background(), client, asset, "fixture")
	if err != nil || string(got) != data {
		t.Fatalf("read asset %q %v", got, err)
	}
	asset.SHA256 = strings.Repeat("0", 64)
	if _, err := repo.releaseAsset(context.Background(), client, asset, "fixture"); !errors.Is(err, packages.ErrUnbuildable) {
		t.Fatal("changed asset bytes", err)
	}
	asset.Source = "https://github.com/another/source/releases/download/v1/icon"
	before := count
	if _, err := repo.releaseAsset(context.Background(), client, asset, "fixture"); err == nil || count != before {
		t.Fatal("read asset from another source")
	}
}

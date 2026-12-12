package pipelines

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

func TestRegistrationRechecksRemoteTreeUnderTheExactResolvedCommit(t *testing.T) {
	sha := strings.Repeat("a", 40)
	manifest := "formatVersion: 1\nname: sample\ndeployables: [{name: web, path: web, kind: static}]\n"
	good := repositoryArchive(t, map[string]string{"repo/memql-package.yaml": manifest, "repo/web/dist/index.html": "page"})
	bad := repositoryArchive(t, map[string]string{"repo/memql-package.yaml": manifest, "repo/renamed/dist/index.html": "page"})
	var paths []string
	archive := good
	s := &Sources{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("Authorization") != "" {
			t.Fatal("public project sent a credential")
		}
		data := archive
		switch r.URL.Path {
		case "/repos/example/sample/commits/main":
			data = []byte("{\"sha\":\"" + sha + "\"}")
		case "/repos/example/sample/tarball/" + sha:
		default:
			t.Fatalf("unexpected source request: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}}
	source, err := readRegistrationSource(map[string]any{"packageId": "sample", "accountId": "self", "repoUrl": "https://github.com/example/sample", "repoRef": "main"}, "packageId")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.checkRegistration(context.Background(), source, "owner"); err != nil {
		t.Fatal(err)
	}
	archive = bad
	if err = s.checkRegistration(context.Background(), source, "owner"); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("no refusal after project stopped qualifying: %v", err)
	}
	if len(paths) != 4 {
		t.Fatalf("expected both checks to resolve and inspect a commit, got %v", paths)
	}
}

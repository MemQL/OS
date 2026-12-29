package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime/debug"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestPlatformDeploymentRequiresTheCallersRepositoryGrant(t *testing.T) {
	s := &Sources{capable: func(context.Context, string, string, string) bool { return true }}
	ctx := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "owner", Role: "owner"})
	row := map[string]any{"accountId": "instance", "ownerUserId": "owner", "repoUrl": "https://github.com/MemQL/Engine"}
	if err := s.deployAccess(ctx, row); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatalf("deployment without a personal grant: %v", err)
	}
	row["credentialId"] = "personal-grant"
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: "other", Role: "owner"})
	if err := s.deployAccess(ctx, row); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatalf("deployment using another person's grant: %v", err)
	}
}

func TestFreshProviderHasThePlatformRepositoryList(t *testing.T) {
	s := &Sources{}
	for _, c := range s.Capabilities() {
		if c.Name == "listPlatformRepositories" {
			out, err := c.Handler(context.Background(), nil, 0)
			if err != nil || len(out) != 1 {
				t.Fatalf("list: %v", err)
			}
			var result struct {
				Repositories []struct{ Name, RepoURL string }
			}
			if err := json.Unmarshal(out[0].Payload, &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Repositories) != 3 {
				t.Fatalf("catalog: %v", result)
			}
			for i, name := range []string{"Engine", "OS", "Project"} {
				row := result.Repositories[i]
				if row.Name != name || row.RepoURL != "https://github.com/MemQL/"+name {
					t.Fatalf("repository %d: %+v", i, row)
				}
			}
			return
		}
	}
	t.Fatal("a fresh instance has no platform repository list")
}

func TestCatalogUsesOnlyVersionsInThisBuild(t *testing.T) {
	info := &debug.BuildInfo{Main: debug.Module{Path: "github.com/MemQL/OS", Version: "(devel)"}, Deps: []*debug.Module{{Path: "github.com/MemQL/Engine", Version: "v1.2.3"}}}
	const commit = "0404040404040404040404040404040404040404"
	list := platformCatalog(info, commit)
	if list[0].Version != "v1.2.3" || list[1].Version != commit || list[2].Version != "" {
		t.Fatalf("versions: %+v", list)
	}
	info.Main = debug.Module{Path: "example.test/instance", Version: "v1.4.9"}
	info.Deps = append(info.Deps, &debug.Module{Path: "github.com/MemQL/OS", Version: "v1.9.0", Replace: &debug.Module{Path: "../os"}})
	list = platformCatalog(info, commit)
	if list[1].Version != "" {
		t.Fatalf("wrongly reported version for a local replacement: %+v", list[1])
	}
}

type platformCredentialQuery struct {
	credential map[string]any
	calls      int
}

func (q *platformCredentialQuery) Execute(ctx context.Context, query string) (*memql.ExecuteResult, error) {
	// The instance reads it, and asks for the credential of this one person.
	ac, ok := auth.AccessFromContext(ctx)
	if !ok || ac.UserId != runActor || !auth.OriginFromContext(ctx).IsInternal() || !strings.Contains(query, "sourceCredentialSealedById(") || !strings.Contains(query, `"v1:identity:user:account-member"`) {
		return nil, fmt.Errorf("unexpected credential query")
	}
	q.calls++
	return memql.NewResultWithOutput([]map[string]any{q.credential}), nil
}
func TestPlatformAuthorityFollowsThePersonalGrantOnEachAction(t *testing.T) {
	discoverytest.BothWays(t, testPlatformAuthorityFollowsThePersonalGrantOnEachAction)
}

func testPlatformAuthorityFollowsThePersonalGrantOnEachAction(t *testing.T) {
	t.Setenv(secret.EnvMasterKey, strings.Repeat("12", 32))
	cipher, _, err := secret.Encrypt("fixture")
	if err != nil {
		t.Fatal(err)
	}
	ctx := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "account-member", Role: "developer"})
	q := &platformCredentialQuery{credential: map[string]any{"id": credentialConcept + ":fixture", "ownerUserId": "account-member", "encryptedValue": cipher, "status": "active", "host": "github.com"}}
	row := map[string]any{"ownerUserId": "account-member", "credentialId": "fixture", "repoUrl": "https://github.com/memql/os.git"}
	for _, tc := range []struct {
		label, body string
		allow       bool
	}{
		{"write", `{"id":42,"full_name":"MemQL/OS","permissions":{"push":true}}`, true},
		{"downgraded", `{"id":42,"full_name":"MemQL/OS","permissions":{"pull":true}}`, false},
		{"maintain", `{"id":42,"full_name":"MemQL/OS","permissions":{"maintain":true}}`, true},
		{"other repository", `{"id":42,"full_name":"other/OS","permissions":{"admin":true}}`, false},
		{"missing identity", `{"full_name":"MemQL/OS","permissions":{"admin":true}}`, false},
		{"no permissions", `{"id":42,"full_name":"MemQL/OS"}`, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			calls := 0
			c := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.String() != "https://api.github.com/repos/memql/os" || r.Header.Get("Authorization") != "Bearer fixture" {
					t.Fatal("incorrect authority request")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body)), Header: http.Header{}}, nil
			})}
			err := authorizePlatformSource(ctx, q, c, row)
			if calls != 1 || (err == nil) != tc.allow || !tc.allow && !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Fatalf("provider requests %d; decision %v", calls, err)
			}
		})
	}
	q.credential["status"] = "revoked"
	c := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("revoked grant reached provider")
		return nil, nil
	})}
	if err := authorizePlatformSource(ctx, q, c, row); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatalf("revoked: %v", err)
	}
}

// Whoever may not is told so. Whoever could not be asked about is not, and a read that
// failed is kept for whoever listens.
func TestPlatformAuthorityThatCouldNotBeAskedIsNoRefusal(t *testing.T) {
	discoverytest.BothWays(t, testPlatformAuthorityThatCouldNotBeAskedIsNoRefusal)
}

func testPlatformAuthorityThatCouldNotBeAskedIsNoRefusal(t *testing.T) {
	t.Setenv(secret.EnvMasterKey, strings.Repeat("12", 32))
	cipher, _, err := secret.Encrypt("fixture")
	if err != nil {
		t.Fatal(err)
	}
	stored := &platformCredentialQuery{credential: map[string]any{"id": credentialConcept + ":fixture", "ownerUserId": "account-member", "encryptedValue": cipher, "status": "active", "host": "github.com"}}
	row := map[string]any{"ownerUserId": "account-member", "credentialId": "fixture", "repoUrl": "https://github.com/memql/os.git"}
	answer := func(status int, body string, header http.Header) roundTripFunc {
		return func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: header, Request: r}, nil
		}
	}
	for _, tc := range []struct {
		label  string
		runner memql.QueryRunner
		github roundTripFunc
		unread bool
	}{
		{"GitHub does not answer", stored, func(*http.Request) (*http.Response, error) { return nil, errors.New("no route to the host") }, true},
		{"GitHub fails", stored, answer(502, "", nil), true},
		{"GitHub asks to wait", stored, answer(429, "", nil), true},
		{"GitHub has a limit for an hour", stored, answer(403, "", http.Header{"X-Ratelimit-Remaining": {"0"}}), true},
		{"GitHub has a limit for a minute", stored, answer(403, "", http.Header{"Retry-After": {"60"}}), true},
		{"GitHub has a limit that only its message tells", stored, answer(403, `{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`, http.Header{"X-Ratelimit-Remaining": {"41"}}), true},
		{"GitHub breaks off its refusal", stored, func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 403, Body: io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF)), Request: r}, nil
		}, true},
		{"GitHub breaks off", stored, answer(200, `{"id":42,"full_na`, nil), true},
		{"the connection cannot be read", unreadableCredential{}, answer(200, "{}", nil), true},
		{"the repository is not theirs", stored, answer(404, "", nil), false},
		{"the token is refused", stored, answer(401, "", nil), false},
		{"the repository is forbidden", stored, answer(403, `{"message":"Resource not accessible by personal access token"}`, http.Header{"X-Ratelimit-Remaining": {"41"}}), false},
		{"the repository moved", stored, answer(301, "", http.Header{"Location": {"https://api.github.com/repositories/42"}}), false},
		{"they only read it", stored, answer(200, `{"id":42,"full_name":"MemQL/OS","permissions":{"pull":true}}`, nil), false},
	} {
		ctx, failures := auth.ContextWithReadFailures(auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: "account-member", Role: "developer"}))
		client := sourceClient()
		client.Transport = tc.github
		if err := authorizePlatformSource(ctx, tc.runner, client, row); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v", tc.label, err)
		}
		if got := failures.Err(); (got != nil) != tc.unread {
			t.Errorf("%s: it is kept as a failed read: %v", tc.label, got)
		}
	}
}

type unreadableCredential struct{}

func (unreadableCredential) Execute(context.Context, string) (*memql.ExecuteResult, error) {
	return nil, errors.New("the database is unreachable")
}

func TestSourceRedirectKeepsTheRegisteredRepositoryIdentity(t *testing.T) {
	// GitHub returns API redirects for a repository that has moved. The caller
	// must re-register its new identity so the source policy is evaluated again.
	client := sourceClient()
	request := func(path string) *http.Request {
		req, err := http.NewRequest(http.MethodGet, path, nil)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	original := request("https://api.github.com/repos/sample/project/tarball/revision")
	for _, tc := range []struct {
		url   string
		allow bool
	}{
		{"https://api.github.com/repos/memql/engine/tarball/revision", false},
		{"https://api.github.com/repositories/42/tarball/revision", false},
		{"https://release-assets.githubusercontent.com/asset", false},
		{"https://codeload.github.com/other/project/legacy.tar.gz/revision", false},
		{"https://codeload.github.com/sample/project/legacy.tar.gz/revision", true},
		{"https://api.github.com/repos/SAMPLE/Project/tarball/revision", true},
	} {
		req := request(tc.url)
		req.Header.Set("Authorization", "Bearer fixture")
		err := client.CheckRedirect(req, []*http.Request{original})
		if (err == nil) != tc.allow {
			t.Errorf("redirect %s: %v", tc.url, err)
		}
		if err == nil && req.URL.Host != original.URL.Host && req.Header.Get("Authorization") != "" {
			t.Error("cross-host redirect retained credential")
		}
	}
	req := request("https://release-assets.githubusercontent.com/asset")
	req.Header.Set("Authorization", "Bearer fixture")
	origin := request("https://api.github.com/repos/sample/project/releases/assets/123")
	if err := client.CheckRedirect(req, []*http.Request{origin}); err != nil || req.Header.Get("Authorization") != "" {
		t.Fatalf("release asset CDN redirect: %v", err)
	}

}

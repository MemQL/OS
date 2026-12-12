//go:build live

package build

import (
	"errors"
	"log/slog"
	"net/http"
	"os"
	"testing"

	"github.com/MemQL/Engine/component/node"
)

// The API-side build service uses a real node token from the temporary
// instance. The receiver is the workbench process started by make test-live.
func TestLiveBuildOnWorkbench(t *testing.T) {
	if os.Getenv(workerEnv) == "" {
		t.Fatal("run through make test-live with a workbench")
	}
	source, plan := fixture(t, false)
	files, err := Build(t.Context(), "live-deployment", source, plan)
	if err != nil {
		t.Fatal(err)
	}
	if string(files["index.html"]) != "built on worker" {
		t.Fatalf("unexpected build output: %q", files)
	}

	// A second node type may have a valid instance signature. The worker still
	// requires the API node role before it reads any source.
	t.Setenv("MEMQL_NODE_TYPE", "workbench")
	t.Setenv("MEMQL_NODE_ID", "live-build-wrong-role")
	id := node.NewIdentity("")
	if err := id.EnsureBearerToken(t.Context(), slog.Default()); err != nil {
		t.Fatal(err)
	}
	token := id.BearerTokenValue()
	if token == "" {
		t.Fatal("missing node credential")
	}
	endpoint, err := workerURL(os.Getenv(workerEnv))
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong-node call returned HTTP %d", response.StatusCode)
	}

	t.Setenv("MEMQL_NODE_TYPE", "bff")
	t.Setenv(workerEnv, "")
	if _, err := Build(t.Context(), "live-deployment", source, plan); !errors.Is(err, ErrNoWorker) {
		t.Fatalf("missing workbench: %v", err)
	}
}

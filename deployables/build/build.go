// Package build runs one analyzed deployable on an instance's build node.
package build

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/node"
	"github.com/MemQL/Engine/core/publicerror"
	"github.com/MemQL/OS/deployables/packages"
)

const workerEnv = "MEMQL_DEPLOYABLES_BUILD_URL"
const workerPath = "/internal/deployables/build"

// buildTimeout is how long the build of one website may take.
var buildTimeout = 15 * time.Minute

var ErrNoWorker = errors.New("no build node is available for this deployment")

type BuildFunc func(context.Context, string, fs.FS, packages.DeployableReport) (map[string][]byte, error)

type builder struct {
	identity *node.Identity
	worker   *worker
}

// BuilderFor connects a node's deployment provider to its build service.
// A workbench runs local scheduled builds and API requests through one slot,
// and taken says whether somebody has it. No other node can tell.
func BuilderFor(w *app.Wiring) (build BuildFunc, taken func() bool, err error) {
	b := builder{identity: node.NewIdentity("")}
	if w.NodeType() != "workbench" {
		return b.build, func() bool { return false }, nil
	}
	b.worker = newWorker()
	b.worker.logger = w.Logger()
	err = w.Handle(app.Route{Pattern: "POST " + workerPath, Surface: app.SignedIn, Handler: b.worker})
	return b.build, b.worker.taken, err
}

var defaultBuilder = sync.OnceValue(func() *builder { return &builder{identity: node.NewIdentity("")} })

// Build forwards an authorized API-side build or reads prebuilt output.
func Build(ctx context.Context, deploymentID string, source fs.FS, plan packages.DeployableReport) (map[string][]byte, error) {
	return defaultBuilder().build(ctx, deploymentID, source, plan)
}

func (b *builder) build(ctx context.Context, deploymentID string, source fs.FS, plan packages.DeployableReport) (map[string][]byte, error) {
	if deploymentID == "" || plan.Name == "" || plan.Problem != nil || !relative(plan.Path) || !relative(plan.Output) {
		return nil, fmt.Errorf("%w: invalid deployment build plan", packages.ErrUnbuildable)
	}
	if plan.Prebuilt {
		dir := path.Join(plan.Path, plan.Output)
		for name := dir; name != "."; name = path.Dir(name) {
			info, err := fs.Lstat(source, name)
			if err != nil {
				return nil, err
			}
			if !info.IsDir() {
				return nil, fmt.Errorf("%w: build path %q is not a directory in the snapshot", packages.ErrUnbuildable, name)
			}
		}
		output, err := fs.Sub(source, dir)
		if err != nil {
			return nil, err
		}
		files, err := readFiles(ctx, output)
		if err != nil {
			return nil, err
		}
		if _, ok := files["index.html"]; !ok {
			return nil, fmt.Errorf("%w: prebuilt output has no index.html", packages.ErrUnbuildable)
		}
		return files, nil
	}
	if b.worker != nil {
		return b.worker.localBuild(ctx, deploymentID, source, plan)
	}
	address := os.Getenv(workerEnv)
	if address == "" {
		return nil, ErrNoWorker
	}
	if _, err := workerURL(address); err != nil {
		return nil, err
	}
	id := b.identity
	if id.Type != node.NodeTypeBFF {
		return nil, errors.New("only the API node dispatches deployment builds")
	}
	if err := id.EnsureBearerToken(ctx, slog.Default()); err != nil {
		return nil, err
	}
	bearer := id.BearerTokenForDial(ctx, slog.Default())
	if bearer == "" {
		return nil, errors.New("build forwarding needs the API node credential")
	}
	return forward(ctx, address, bearer, deploymentID, source, plan)
}

func workerURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("invalid build node address")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && ip != nil && ip.IsLoopback()) {
		return nil, errors.New("build node requires HTTPS outside loopback")
	}
	u.Path = workerPath
	return u, nil
}

func forward(ctx context.Context, addr, token, deploymentID string, source fs.FS, dep packages.DeployableReport) (map[string][]byte, error) {
	worker, err := workerURL(addr)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, buildTimeout+time.Minute)
	defer cancel()
	src, err := os.CreateTemp("", "os-build-source-*.tar.gz")
	if err != nil {
		return nil, err
	}
	defer os.Remove(src.Name())
	defer src.Close()
	if err := pack(ctx, src, source); err != nil {
		return nil, err
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, worker.String(), src)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/gzip")
	req.Header.Set("X-MemQL-Deployment", url.QueryEscape(deploymentID))
	req.Header.Set("X-MemQL-Deployable", url.QueryEscape(dep.Name))
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", ErrNoWorker, err)
	}
	defer resp.Body.Close()
	if raw := resp.Header.Get("X-MemQL-Build-Events"); len(raw) <= 512 {
		for _, code := range strings.Split(raw, ",") {
			packages.Note(ctx, code)
		}
	}
	if resp.StatusCode != http.StatusOK {
		var envelope struct {
			Ref string `json:"error_id"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&envelope); err == nil && publicerror.IsRef(envelope.Ref) {
			return nil, fmt.Errorf("build node refused the deployment (HTTP %d, %s)", resp.StatusCode, envelope.Ref)
		}
		return nil, fmt.Errorf("build node refused the deployment (HTTP %d)", resp.StatusCode)
	}
	if strings.TrimSpace(resp.Header.Get("Content-Type")) != "application/gzip" {
		return nil, errors.New("build node did not return a site bundle")
	}
	files, err := unpack(io.LimitReader(resp.Body, maxWireBytes), limits)
	if err != nil {
		return nil, err
	}
	if _, ok := files["index.html"]; !ok {
		return nil, errors.New("worker output has no index.html")
	}
	return files, nil
}

const maxWireBytes = packages.DefaultMaxSourceBytes + packages.DefaultMaxFileCount*4096

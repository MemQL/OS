package build

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/OS/deployables/packages"
)

var ErrWorkerBusy = errors.New("workbench is busy")

type worker struct {
	active chan struct{}
	logger *slog.Logger
	run    func(context.Context, fs.FS, packages.DeployableReport) (map[string][]byte, error)
}

func newWorker() *worker {
	return &worker{active: make(chan struct{}, 1), logger: slog.Default(), run: runIsolated}
}

func (w *worker) acquire() bool {
	select {
	case w.active <- struct{}{}:
		return true
	default:
		return false
	}
}

func (w *worker) release() { <-w.active }

// taken is whether a build is at work.
func (w *worker) taken() bool { return len(w.active) > 0 }

func (w *worker) localBuild(ctx context.Context, _ string, source fs.FS, plan packages.DeployableReport) (map[string][]byte, error) {
	if !w.acquire() {
		return nil, ErrWorkerBusy
	}
	defer w.release()
	return w.run(ctx, source, plan)
}

func (w *worker) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	caller, ok := verifier.VerifiedFromContext(r.Context())
	if !ok || caller.Source != verifier.SourceJWT || caller.Class != verifier.ClassNode || caller.NodeType != "bff" || caller.NodeId == "" {
		identity.WriteHTTPError(rw, r, w.logger, http.StatusForbidden, "permission_denied", "only the API node can forward a deployment build")
		return
	}
	deployable, err := url.QueryUnescape(r.Header.Get("X-MemQL-Deployable"))
	deploymentID, idErr := url.QueryUnescape(r.Header.Get("X-MemQL-Deployment"))
	if err != nil || idErr != nil || deployable == "" || deploymentID == "" {
		identity.WriteHTTPError(rw, r, w.logger, http.StatusBadRequest, "invalid_argument", "missing deployment build identity")
		return
	}
	if !w.acquire() {
		identity.WriteHTTPError(rw, r, w.logger, http.StatusServiceUnavailable, "unavailable", ErrWorkerBusy.Error())
		return
	}
	defer w.release()
	ctx, cancel := context.WithTimeout(r.Context(), buildTimeout)
	defer cancel()
	deadline := time.Now().Add(buildTimeout)
	_ = http.NewResponseController(rw).SetReadDeadline(deadline)
	_ = http.NewResponseController(rw).SetWriteDeadline(deadline.Add(time.Minute))
	body := http.MaxBytesReader(rw, r.Body, maxWireBytes)
	defer body.Close()
	ctx, trace := packages.WithTrace(ctx)
	files, err := w.build(ctx, body, deployable)
	if events := trace.Text(); events != "" {
		rw.Header().Set("X-MemQL-Build-Events", strings.ReplaceAll(events, "\n", ","))
	}
	if err != nil {
		identity.WriteHTTPError(rw, r, w.logger, http.StatusUnprocessableEntity, "build_failed", err.Error(), "deployment", deploymentID)
		return
	}
	rw.Header().Set("Content-Type", "application/gzip")
	gz := gzip.NewWriter(rw)
	tw := tar.NewWriter(gz)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		data := files[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(data))}); err != nil {
			break
		}
		if _, err := tw.Write(data); err != nil {
			break
		}
	}
	_ = tw.Close()
	_ = gz.Close()
}

func (w *worker) build(ctx context.Context, src io.Reader, name string) (map[string][]byte, error) {
	dir, err := os.MkdirTemp("", "os-build-snapshot-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := extract(src, root); err != nil {
		return nil, err
	}
	report, err := packages.Analyze(root.FS(), packages.Options{})
	if err != nil {
		return nil, err
	}
	for _, dep := range report.Deployables {
		if dep.Name == name {
			if !relative(dep.Path) || !relative(dep.Output) {
				return nil, errors.New("deployable paths must be relative to the build workspace")
			}
			return w.run(ctx, root.FS(), dep)
		}
	}
	return nil, errors.New("deployable is missing from the source manifest")
}

package build

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/MemQL/OS/deployables/packages"
	"github.com/google/uuid"
)

const defaultBuildImage = "node:26.15.0-bookworm-slim@sha256:4a5807762790d6e489c993634938788d597859e636be4c5219f4f3690119ba2f"

// unbuildable is the status by which the script says that the build itself failed. Docker ends with
// 1 or 125 when it is Docker that failed.
const unbuildable = 64

// This script runs inside a disposable container. The command comes from the
// source manifest. The API process and the workbench host never evaluate it.
const buildScript = `set -eu
umask 077
export HOME=/tmp/home TMPDIR=/tmp CI=true
mkdir -p "$HOME" /workspace/src
cd /workspace/src
tar -xzf -
cd "./$1"
{ sh -c "$2" >&2 && cd "./$3" && test -f index.html; } || exit 64
tar -czf - .
`

func runIsolated(ctx context.Context, tree fs.FS, dep packages.DeployableReport) (map[string][]byte, error) {
	image := os.Getenv("MEMQL_DEPLOYABLES_BUILD_IMAGE")
	if image == "" {
		image = defaultBuildImage
	}
	// The worker operator may supply a network with restricted registry egress
	// for dependency installs. A build cannot select the network or its image.
	network := os.Getenv("MEMQL_DEPLOYABLES_BUILD_NETWORK")
	if network == "" {
		network = "none"
	}
	if network == "host" || network == "bridge" || network == "default" || strings.ContainsAny(network, ":/") {
		return nil, errors.New("build network must be an isolated named network")
	}

	archive, err := os.CreateTemp("", "os-container-input-*.tar.gz")
	if err != nil {
		return nil, err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	if err := pack(ctx, archive, tree); err != nil {
		return nil, err
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	id := "memql-build-" + uuid.NewString()
	ctx, cancel := context.WithTimeoutCause(ctx, buildTimeout, fmt.Errorf("%w: the build did not end within %v", packages.ErrUnbuildable, buildTimeout))
	defer cancel()
	// Installed project tools run only in the disposable workspace. Docker
	// defaults tmpfs to noexec, which prevents npm scripts from starting them.
	// Keep /tmp non-executable and never mount host paths or credentials.
	args := []string{"run", "--rm", "--name", id, "--pull=never", "--network", network, "--read-only", "--user", "10001:10001",
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=256", "--memory=1g", "--cpus=2",
		"--tmpfs", "/workspace:rw,nosuid,nodev,exec,size=768m,mode=1777", "--tmpfs", "/tmp:rw,nosuid,nodev,noexec,size=128m,mode=1777",
		"--log-driver=none", "--entrypoint", "/bin/sh", "-i", image, "-c", buildScript, "build", dep.Path, dep.Command, dep.Output}
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = archive
	// Build output can contain credentials or fill disk; keep it out of node
	// logs. The exit status and the deployment identify a failed action.
	if trace := packages.TraceFor(ctx); trace != nil {
		cmd.Stderr = trace
	} else {
		cmd.Stderr = io.Discard
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_ = exec.CommandContext(cleanup, "docker", "rm", "-f", id).Run()
	}()
	files, parseErr := unpack(io.LimitReader(stdout, maxWireBytes), limits)
	if parseErr != nil {
		cancel()
		_ = stdout.Close()
	}
	err = cmd.Wait()
	// A build was cut off above when its output cannot be taken, so the way it ended says nothing.
	// An output that ends early can have any reason.
	if parseErr != nil && !errors.Is(parseErr, io.EOF) && !errors.Is(parseErr, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("%w: %w", packages.ErrUnbuildable, parseErr)
	}
	if cmd.ProcessState.ExitCode() == unbuildable {
		return nil, fmt.Errorf("%w: isolated build failed: %w", packages.ErrUnbuildable, err)
	}
	if cause := context.Cause(ctx); err != nil && errors.Is(cause, packages.ErrUnbuildable) {
		return nil, cause
	}
	if err != nil {
		return nil, fmt.Errorf("isolated build failed: %w", err)
	}
	if parseErr != nil {
		return nil, parseErr
	}
	if _, ok := files["index.html"]; !ok {
		return nil, fmt.Errorf("%w: build output has no index.html", packages.ErrUnbuildable)
	}
	return files, nil
}

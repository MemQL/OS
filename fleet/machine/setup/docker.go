package setup

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// Image is what a workbench runs on: Python's own of 3.14.11, named by its
// contents, for both kinds of processor.
const Image = "docker.io/library/python@sha256:6d1ef73b35eb9aa9e2e268517bc82e2e8ec7a74dbac397b46c70b020331084d0"

// What one workbench may use of a machine at most.
const (
	benchMemory     = 1536 // MiB
	benchProcessors = 1
	benchPrograms   = 128
)

// Why Docker cannot be used right now. The person can do something about each.
var (
	ErrMissing = errors.New("Docker is not installed")
	ErrStopped = errors.New("Docker does not run")
	ErrTheirs  = errors.New("Docker does not run, and only the person can start it")
	ErrClosed  = errors.New("the Docker here is its administrator's, and the person can have one beside it")
	ErrBarred  = errors.New("the Docker here is its administrator's alone")
	ErrNotYet  = errors.New("the person is let in to the Docker here, and that counts after a restart")
	ErrPodman  = errors.New("the docker command here is Podman's")
	ErrRoom    = errors.New("Docker has too few processors or too little memory")
	ErrKind    = errors.New("Docker runs another kind of containers")
)

// Docker is what a workbench runs in. Whichever of this machine answers is used:
// Docker's own, or one that speaks as it does.
type Docker struct {
	OS     string // as contract has it
	Home   string
	Folder string // of a configuration of its own, without the person's sign-ins
	Known  Found  // what answered in the person's own window
	run    func(ctx context.Context, env []string, program string, args ...string) (string, error)
	feed   func(ctx context.Context, env []string, in io.Reader, program string, args ...string) ([]byte, error) // for tests
	there  func(path string) bool                                                                                // whether something is there
	link   func(path string) (to string, err error)
	open   func(app string, inFront bool) error // on Windows, as a click would
	shop   string                               // where images come from, for tests
}

// Found is a Docker that answered: its command, and where it listens.
type Found struct{ Program, End string }

// registry is where the workbench's image comes from.
func (d Docker) registry() string { return cmp.Or(d.shop, "https://registry-1.docker.io/v2/") }

// NewDocker is the Docker of this machine.
func NewDocker(system, home, folder string) Docker {
	return Docker{OS: system, Home: home, Folder: folder, run: runProgram, open: start, link: os.Readlink,
		there: func(path string) bool { _, err := os.Stat(path); return err == nil }}
}

// runProgram returns what a program says, and with an error what it says of it.
func runProgram(ctx context.Context, env []string, program string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.WaitDelay = 5 * time.Second
	last := &tail{}
	cmd.Stderr = last
	tether(cmd)
	out, err := cmd.Output()
	if err != nil {
		err = fmt.Errorf("%s: %w: %s", filepath.Base(program), err, last)
	}
	return string(out), err
}

// program is Docker's command. A program that started at login does not have the
// person's PATH, so the usual places are looked at too.
func (d Docker) program() (string, bool) {
	if found, err := exec.LookPath("docker"); err == nil {
		if full, err := filepath.Abs(found); err == nil {
			return full, true
		}
	}
	for _, place := range append(d.places(), d.Known.Program) {
		if place != "" && d.there(place) {
			return place, true
		}
	}
	return "", false
}

func (d Docker) places() []string {
	switch d.OS {
	case contract.Mac:
		return []string{"/Applications/Docker.app/Contents/Resources/bin/docker", filepath.Join(d.Home, "Applications/Docker.app/Contents/Resources/bin/docker"),
			filepath.Join(d.Home, ".docker/bin/docker"), "/usr/local/bin/docker", "/opt/homebrew/bin/docker", filepath.Join(d.Home, ".orbstack/bin/docker"), filepath.Join(d.Home, ".rd/bin/docker")}
	case contract.Windows:
		return []string{filepath.Join(d.Home, `AppData\Local\Programs\DockerDesktop\resources\bin\docker.exe`), filepath.Join(os.Getenv("ProgramFiles"), `Docker\Docker\resources\bin\docker.exe`)}
	}
	return []string{"/usr/bin/docker", "/usr/local/bin/docker", filepath.Join(d.Home, "bin/docker"), "/snap/bin/docker", filepath.Join(d.Home, ".rd/bin/docker")}
}

// App is Docker Desktop, or "".
func (d Docker) App() string {
	places := []string{"/Applications/Docker.app", filepath.Join(d.Home, "Applications/Docker.app")}
	if d.OS == contract.Windows {
		places = []string{filepath.Join(d.Home, `AppData\Local\Programs\DockerDesktop\Docker Desktop.exe`), filepath.Join(os.Getenv("ProgramFiles"), `Docker\Docker\Docker Desktop.exe`)}
	} else if d.OS != contract.Mac {
		return ""
	}
	for _, place := range places {
		if d.there(place) {
			return place
		}
	}
	return ""
}

// ends are where a Docker of this machine listens. One of another machine would
// have the work leave this one, and is never used.
func (d Docker) ends(ctx context.Context, program string) (ends []string) {
	add := func(end string) {
		end = strings.TrimSpace(end)
		if (strings.HasPrefix(end, "unix:///") || strings.HasPrefix(end, "npipe:////./pipe/")) && !strings.ContainsAny(end, "\r\n\x00") {
			ends = append(ends, end)
		}
	}
	add(os.Getenv("DOCKER_HOST"))
	if said, err := d.run(ctx, nil, program, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}"); err == nil {
		add(said)
	}
	switch d.OS {
	case contract.Mac:
		add("unix://" + filepath.Join(d.Home, ".orbstack/run/docker.sock"))
		fallthrough
	case contract.Windows:
		for _, end := range d.desktops() {
			add(end)
		}
	default:
		add(fmt.Sprintf("unix:///run/user/%d/docker.sock", os.Getuid()))
		add("unix:///var/run/docker.sock")
	}
	add(d.Known.End)
	return ends
}

// desktops are where Docker Desktop listens.
func (d Docker) desktops() []string {
	if d.OS == contract.Windows {
		return []string{"npipe:////./pipe/dockerDesktopLinuxEngine", "npipe:////./pipe/docker_engine"}
	}
	return []string{"unix://" + filepath.Join(d.Home, ".docker/run/docker.sock"), "unix:///var/run/docker.sock"}
}

// leads is where an address leads. Docker Desktop, OrbStack and Rancher Desktop can each have
// /var/run/docker.sock be a link to their own, and a restart takes that away.
func (d Docker) leads(end string) string {
	if to, err := d.link(strings.TrimPrefix(end, "unix://")); err == nil && filepath.IsAbs(to) {
		return "unix://" + to
	}
	return end
}

// elsewhere is whether this person works with another Docker than Docker Desktop, which is
// here too. Then only they start one.
func (d Docker) elsewhere(ctx context.Context) bool {
	program, ok := d.program()
	if !ok || d.App() == "" {
		return false
	}
	for _, end := range []string{d.ends(ctx, program)[0], d.Known.End} {
		if end = d.leads(end); end != "" && !slices.Contains(d.desktops(), end) {
			return true
		}
	}
	return false
}

// Engine is a Docker that answers.
type Engine struct {
	Found
	ID      string
	Version string
	limits  bool // on processors, which not every Linux lets a person set
}

// Look finds the Docker that answers, and whether a workbench can run in it.
func (d Docker) Look(ctx context.Context) (Engine, error) {
	program, ok := d.program()
	if !ok {
		if d.App() != "" {
			return Engine{}, ErrStopped // it puts its command there when it first starts
		}
		return Engine{}, ErrMissing
	}
	var problem error
	seen := map[string]bool{}
	for _, end := range d.ends(ctx, program) {
		if seen[end] {
			continue
		}
		seen[end] = true
		e, err := d.ask(ctx, program, end)
		if err == nil {
			return e, nil
		}
		if err != ErrStopped {
			problem = err
		}
	}
	if problem == nil {
		problem = d.whose(ctx, program)
	}
	return Engine{}, problem
}

// rootless is Docker's own script for a Docker that has no rights but this
// person's.
const rootless = "dockerd-rootless-setuptool.sh"

func (d Docker) script() string {
	for _, place := range []string{filepath.Join(d.Home, "bin", rootless), "/usr/bin/" + rootless} {
		if d.there(place) {
			return place
		}
	}
	return ""
}

// connect has the person's own Docker reach the network with the helper that is a part of
// it. By itself it takes another one that comes with Podman, where it finds that, and
// SELinux keeps that one from working for it. programs is where Docker's own are.
func (d Docker) connect(programs string) {
	starts, _ := os.ReadFile(filepath.Join(programs, "dockerd-rootless.sh"))
	if !bytes.Contains(starts, []byte("gvisor-tap-vsock")) {
		return // an older one has none
	}
	// Whatever is wrong with this folder, Docker's own script says it next.
	folder := filepath.Join(d.Home, ".config/systemd/user/docker.service.d")
	_ = os.MkdirAll(folder, 0755)
	_ = os.WriteFile(filepath.Join(folder, "memql-cockpit.conf"), []byte("# MemQL Cockpit wrote this when it set up Docker.\n[Service]\nEnvironment=DOCKERD_ROOTLESS_ROOTLESSKIT_NET=gvisor-tap-vsock\n"), 0644)
}

// unfinished is a note that lies there while this program installs Docker on Linux. An
// installation that was cut off has left a Docker of the administrator's perhaps, which
// is not meant to stay.
func (d Docker) unfinished() string { return filepath.Join(d.Folder, "unfinished") }

const desktopOnLinux = "/opt/docker-desktop"

// whose is what can be done about a Docker that is here and does not answer. Another
// one than Docker Desktop, or the system's, is nobody's to start but the person's.
func (d Docker) whose(ctx context.Context, program string) error {
	switch {
	case d.OS == contract.Linux && d.there(d.unfinished()):
		return ErrMissing
	case d.App() != "", d.OS == contract.Linux && d.there(filepath.Join(d.Home, ".config/systemd/user/docker.service")):
		return ErrStopped
	case d.OS != contract.Linux, d.there(desktopOnLinux):
		return ErrTheirs
	}
	if said, _ := d.run(ctx, nil, program, "--version"); strings.Contains(strings.ToLower(said), "podman") {
		return ErrPodman
	}
	groups, err := d.run(ctx, nil, "sh", "-c", `id -nG "$(id -un)"`)
	switch {
	case err != nil:
		return ErrTheirs
	case slices.Contains(strings.Fields(groups), "docker"):
		// Whatever runs already keeps the groups that it began with.
		if now, _ := d.run(ctx, nil, "id", "-nG"); strings.TrimSpace(now) != "" && !slices.Contains(strings.Fields(now), "docker") {
			return ErrNotYet
		}
		return ErrTheirs
	case d.script() == "":
		return ErrBarred
	}
	return ErrClosed
}

// tidy clears away what an installation on a Mac leaves that was cut off: Docker's disk
// image, which is open in a folder, and the half of an app.
func (d Docker) tidy(ctx context.Context, volume, app string) {
	ctx = context.WithoutCancel(ctx)
	if d.there(volume) {
		_, _ = d.run(ctx, nil, "/usr/bin/hdiutil", "detach", "-quiet", "-force", volume)
		_ = os.Remove(volume)
	}
	if d.there(app) {
		_, _ = d.run(ctx, nil, "/bin/rm", "-rf", app)
	}
}

func (d Docker) ask(ctx context.Context, program, end string) (Engine, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	said, err := d.run(ctx, d.env(), program, "--host", end, "info", "--format", "{{json .}}")
	var info struct {
		ID, OSType, ServerVersion           string
		NCPU                                int
		MemTotal                            int64
		MemoryLimit, PidsLimit, CpuCfsQuota bool
	}
	if err != nil || json.Unmarshal([]byte(said), &info) != nil || info.ServerVersion == "" {
		return Engine{}, ErrStopped
	}
	switch {
	case info.OSType != "linux":
		return Engine{}, ErrKind
	case info.NCPU < 2 || info.MemTotal < 1_900_000_000:
		return Engine{}, ErrRoom
	case !info.MemoryLimit || !info.PidsLimit:
		return Engine{}, fmt.Errorf("Docker %s cannot limit what a container uses", info.ServerVersion)
	}
	return Engine{Found: Found{program, d.leads(end)}, ID: info.ID, Version: info.ServerVersion, limits: info.CpuCfsQuota}, nil
}

func (d Docker) env() []string {
	return []string{"DOCKER_CONFIG=" + d.Folder, "DOCKER_CONTEXT=", "DOCKER_HOST="}
}

// Prepare has the workbench's image on this machine. fresh says that it was not
// here before.
func (d Docker) Prepare(ctx context.Context, e Engine) (fresh bool, err error) {
	if _, err := d.run(ctx, d.env(), e.Program, "--host", e.End, "image", "inspect", "--format", "{{.Id}}", Image); err == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	if err := os.MkdirAll(d.Folder, 0700); err != nil {
		return false, err
	}
	_, err = d.run(ctx, d.env(), e.Program, "--host", e.End, "pull", "--quiet", Image)
	if err != nil && strings.Contains(err.Error(), "no space left") {
		return false, ErrDisk
	}
	return err == nil, err
}

// drop takes the image away again.
func (d Docker) drop(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	e, err := d.Look(ctx)
	if err != nil {
		return err
	}
	_, err = d.run(ctx, d.env(), e.Program, "--host", e.End, "image", "rm", Image)
	return err
}

// sealed is a program that runs in a workbench of a moment and tries what must not
// work: to be the administrator, to change the system, to reach a network, and to
// use more than its share. It says "sealed" when all of it is refused.
const sealed = `
import os, socket, sys
def refused(what, attempt):
    try:
        attempt()
    except OSError:
        return
    sys.exit("open: " + what)
if os.getuid() == 0:
    sys.exit("open: administrator")
refused("system", lambda: open("/usr/probe", "w"))
refused("network", lambda: socket.create_connection(("1.1.1.1", 443), 3))
refused("names", lambda: socket.getaddrinfo("example.com", 443))
if [n for _, n in socket.if_nameindex() if n != "lo" and open("/sys/class/net/%s/operstate" % n).read().strip() == "up"]:
    sys.exit("open: devices")
limits = {}
for name in ("memory.max", "pids.max"):
    try:
        limits[name] = open("/sys/fs/cgroup/" + name).read().strip()
    except OSError:
        limits[name] = "unknown"
if "max" in limits.values():
    sys.exit("open: limits")
with open("/workspace/probe", "w") as f:
    f.write("sealed")
print(open("/workspace/probe").read())
`

// bench is how every workbench is started: for one piece of work, without a
// network, a folder of this machine, or any right that a container can lack.
func (e Engine) bench(name string) []string {
	args := []string{"run", "--rm", "--name", name, "--label", "io.memql.workbench=1", "--pull=never", "--init", "--read-only", "--network=none",
		"--cap-drop=ALL", "--security-opt=no-new-privileges", fmt.Sprintf("--pids-limit=%d", benchPrograms),
		fmt.Sprintf("--memory=%dm", benchMemory), fmt.Sprintf("--memory-swap=%dm", benchMemory), "--user=65532:65532",
		"--tmpfs", "/workspace:rw,exec,nosuid,nodev,size=256m,uid=65532,gid=65532,mode=0700",
		"--tmpfs", "/tmp:rw,nosuid,nodev,noexec,size=64m,uid=65532,gid=65532,mode=0700",
		"--workdir=/workspace", "--env=HOME=/tmp", "--log-driver=none"}
	if e.limits {
		args = append(args, fmt.Sprintf("--cpus=%d", benchProcessors))
	}
	return append(args, "--entrypoint=python3", Image, "-I", "-c")
}

// Test runs a program in a workbench and takes the workbench away again.
func (d Docker) Test(ctx context.Context, e Engine) error {
	name := benchName()
	run, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	said, err := d.run(run, d.env(), e.Program, append(append([]string{"--host", e.End}, e.bench(name)...), sealed)...)
	if err != nil {
		d.clear(ctx, e, name)
		return err
	}
	if strings.TrimSpace(said) != "sealed" {
		return errors.New("the workbench did not say that it is sealed")
	}
	return nil
}

// Start starts a Docker that is installed. It returns before Docker answers. In
// front of the person it may ask them for something, such as to accept its terms.
func (d Docker) Start(ctx context.Context, inFront bool) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	switch app := d.App(); {
	case d.OS == contract.Mac && app != "":
		how := []string{"-g", "-a", app}
		if inFront {
			how = how[1:]
		}
		_, err := d.run(ctx, nil, "/usr/bin/open", how...)
		return err
	case d.OS == contract.Windows && app != "":
		return d.open(app, inFront)
	case d.OS == contract.Linux:
		_, err := d.run(ctx, nil, "systemctl", "--user", "start", "docker.service")
		return err
	}
	return ErrMissing
}

package setup

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
)

// Advice is what keeps something from being installed that only the person can do
// something about, in words for them.
type Advice string

func (a Advice) Error() string { return string(a) }

// ErrRestart is said when the machine has to restart before it can go on.
var ErrRestart = errors.New("the machine has to restart first")

// Talk is how the person hears of it: a line, how far a download is, and a program
// that asks them for something itself, as sudo does. What that one puts out besides
// is in its error.
type Talk struct {
	Say    func(format string, args ...any)
	Show   func(what string, done, total int64)
	Attach func(ctx context.Context, program string, args ...string) error
}

// Guide installs Docker while the person is there: the system asks for their
// password, and Docker shows terms that nobody else can accept for them. It takes
// Docker's own installers only, checking a signature or the pinned Linux script.
type Guide struct {
	Talk
	Docker Docker
	Info   host.Info
	Folder string // for what it fetches

	files   fetcher
	desktop string // where Docker Desktop is
	script  file   // Docker's Linux installer and its SHA-256
	apps    string // the folder for apps on a Mac
	free    func(folder string) (uint64, error)
	calm    time.Duration
	long    time.Duration
}

// newGuide is a guide for this machine.
func newGuide(d Docker, info host.Info, folder string, talk Talk) Guide {
	g := Guide{Talk: talk, Docker: d, Info: info, Folder: folder, files: aFetcher(), desktop: "https://desktop.docker.com/",
		apps: theApps, free: host.Room, calm: 2 * time.Second, long: 15 * time.Minute}
	if info.Kind == contract.Linux {
		// Update both together from the exact install.sh of a verified commit.
		g.script = file{
			url: "https://raw.githubusercontent.com/docker/docker-install/6937af6a110f3e5935f3116242eb079505cd56f0/install.sh",
			sum: "77f623a9f23857ebc45a50e37696fc406e3a60bda4ef17399444f792ecf8895d",
		}
		g.long = 2 * time.Minute // there are no terms to read
	}
	return g
}

// Bytes is about what Docker takes from the internet, for a list of what happens.
func (d Docker) Bytes() int64 {
	if d.OS == contract.Linux {
		return 130_000_000
	}
	return 620_000_000
}

// Terms are what a person has to know before Docker Desktop is installed for them.
const Terms = "Docker Desktop is free for personal use, for education, and for companies with fewer than 250 people and less than $10 million a year. Others need one of Docker's paid plans."

const later = "The workbench gets ready by itself as soon as Docker runs."

// Run has Docker installed and running. It returns nil once Docker answers, an
// Advice, ErrRestart, or an error that nobody expected.
func (g Guide) Run(ctx context.Context) error {
	_, problem := g.Docker.Look(ctx)
	switch {
	case problem == nil:
		return nil
	case problem == ErrStopped:
		g.Say("Starting Docker.")
		if err := g.Docker.Start(ctx, true); err != nil {
			return err
		}
		return g.until(ctx)
	case problem != ErrMissing && problem != ErrClosed:
		return g.advised(problem)
	}
	switch g.Info.Kind {
	case contract.Mac:
		return g.mac(ctx)
	case contract.Windows:
		return g.windows(ctx)
	}
	return g.linux(ctx, problem == ErrClosed)
}

// advised is what the person can do about a problem that is theirs to solve. Any other
// one comes back as it is.
func (g Guide) advised(problem error) error {
	switch {
	case problem == ErrNotYet:
		return ErrRestart
	case problem == ErrRoom:
		return Advice("Docker has less than 2 processors or 2 GB of memory. Give it more in its settings, under Resources. " + later)
	case problem == ErrKind:
		return Advice("Docker runs Windows containers right now. Switch it to Linux containers in its menu. " + later)
	case problem == ErrBarred:
		return Advice("The Docker here lets only its administrator in. To be let in: sudo groupadd -f docker && sudo usermod -aG docker $USER, then restart the computer. Know that whoever is in that group can do everything that the administrator can. " + later)
	case problem == ErrPodman:
		return Advice("The docker command here is Podman's, and a workbench needs Docker itself. Remove the package podman-docker, and run the command again. Podman stays, and gets Docker beside it.")
	case problem == ErrTheirs && g.Docker.there(desktopOnLinux):
		return Advice("Docker Desktop does not run. Open it. " + later)
	case problem == ErrTheirs && g.Info.Kind == contract.Linux:
		return Advice("Docker does not run. Start it, for example with: sudo systemctl start docker. " + later)
	case problem == ErrTheirs:
		return Advice("Docker does not run. The one here is not Docker Desktop, so only you can start it: open the program that it belongs to, such as OrbStack or Rancher Desktop. If there is none, install Docker Desktop from https://www.docker.com/products/docker-desktop. " + later)
	}
	return problem
}

// until waits for Docker to answer. The first time it shows its terms.
func (g Guide) until(ctx context.Context) error {
	for end := time.Now().Add(g.long); ; {
		_, err := g.Docker.Look(ctx)
		switch {
		case err == nil:
			return nil
		case err != ErrStopped && err != ErrMissing:
			return g.advised(err)
		case time.Now().Before(end):
		case g.Info.Kind == contract.Linux:
			return errors.New("Docker was started and does not answer")
		default:
			return Advice("Docker does not run yet. Finish what its window asks for. " + later)
		}
		if !wait(ctx, g.calm) {
			return ctx.Err()
		}
	}
}

// fetch verifies the Linux installer before it can be run as administrator.
// The Mac and Windows callers verify Docker's signature on the downloaded file.
func (g Guide) fetch(ctx context.Context, from file, name string) (string, error) {
	need, goes := uint64(8), g.Docker.Home
	switch g.Info.Kind {
	case contract.Mac:
		goes = g.apps
	case contract.Linux:
		if from.sum == "" {
			return "", errOther
		}
		need, goes = 3, "/"
	}
	if room, err := g.free(goes); err != nil {
		return "", err
	} else if room < need<<30 {
		return "", Advice(fmt.Sprintf("Docker needs %d GB of free space, and %d GB are free. Make room and run the command again.", need, room>>30))
	}
	to := filepath.Join(g.Folder, name)
	err := errors.Join(os.MkdirAll(g.Folder, 0700), os.RemoveAll(to))
	if err != nil {
		return "", err
	}
	err = g.files.fetch(ctx, from, to, func(n int64) {
		if g.Info.Kind != contract.Linux { // there it is a script, and Docker comes with the packages
			g.Show("Docker", n, g.Docker.Bytes())
		}
	})
	switch {
	case errors.Is(err, ErrOffline):
		return "", Advice("The download of Docker did not get through. Check your connection and run the command again.")
	case errors.Is(err, ErrDisk):
		return "", Advice("There is too little free space for Docker. Make room and run the command again.")
	}
	return to, err
}

// signedByDocker is a requirement in the language of codesign: Apple has vouched
// for the signer, who is Docker's team.
const signedByDocker = `-R=anchor apple generic and certificate leaf[subject.OU] = "9BNSXJN65R"`

// theApps is where the apps are on a Mac, and halfDocker what Docker is called there
// until all of it is.
const (
	theApps    = "/Applications"
	halfDocker = ".Docker.app.memql-cockpit"
)

// opened is the folder that Docker's disk image is open in.
func opened(folder string) string { return filepath.Join(folder, "docker-volume") }

func (g Guide) mac(ctx context.Context) error {
	run := func(program string, args ...string) error {
		_, err := g.Docker.run(ctx, nil, program, args...)
		return err
	}
	if run("/bin/test", "-w", g.apps) != nil {
		return Advice("Only an administrator of this Mac can install Docker Desktop. Ask them to install it from https://www.docker.com/products/docker-desktop. " + later)
	}
	kind := "amd64"
	if g.Info.ARM {
		kind = "arm64"
	}
	image, err := g.fetch(ctx, file{url: g.desktop + "mac/main/" + kind + "/Docker.dmg"}, "Docker.dmg")
	if err != nil {
		return err
	}
	defer os.Remove(image)
	volume, half := opened(g.Folder), filepath.Join(g.apps, halfDocker)
	g.Docker.tidy(ctx, volume, half)
	if err := os.MkdirAll(volume, 0700); err != nil {
		return err
	}
	defer func() { g.Docker.tidy(ctx, volume, half); _ = os.Remove(volume) }()
	g.Say("Installing Docker Desktop. This takes a minute or two.")
	if err := run("/usr/bin/hdiutil", "attach", "-quiet", "-nobrowse", "-readonly", "-noautoopen", "-mountpoint", volume, image); err != nil {
		return err
	}
	app := filepath.Join(volume, "Docker.app")
	if err := run("/usr/bin/codesign", "--verify", "--deep", "--strict", signedByDocker, app); err != nil {
		return fmt.Errorf("Docker's signature does not hold: %w", err)
	}
	if err := run("/usr/bin/ditto", app, half); err != nil {
		return err
	}
	// One that somebody has put there meanwhile stays, and nothing gets into it.
	if here := filepath.Join(g.apps, "Docker.app"); !g.Docker.there(here) {
		if err := run("/bin/mv", "-n", half, here); err != nil {
			return err
		}
	}
	return g.first(ctx)
}

// first opens Docker Desktop for the first time.
func (g Guide) first(ctx context.Context) error {
	if err := g.Docker.Start(ctx, true); err != nil {
		return err
	}
	g.Say("Docker Desktop opens now and shows its terms. Read them, and accept them there if you agree.")
	g.Say(Terms)
	g.Say("Signing in to Docker is not needed: you can skip it.")
	g.Say("Waiting until Docker runs.")
	return g.until(ctx)
}

const powershell = "powershell.exe"

// ask is a question to PowerShell. words come to it from its environment, as
// $env:MEMQL_1 and so on, so that no path is ever read as a command.
func (g Guide) ask(ctx context.Context, command string, words ...string) (string, error) {
	env := []string{host.WindowsModules()}
	for i, word := range words {
		env = append(env, fmt.Sprintf("MEMQL_%d=%s", i+1, word))
	}
	said, err := g.Docker.run(ctx, env, powershell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", command)
	return strings.TrimSpace(said), err
}

// The first is WSL's own version, whatever language Windows speaks.
var wslVersion = regexp.MustCompile(`([0-9]+)\.([0-9]+)\.([0-9]+)\.[0-9]+`)

// oldestWSL is the first one that Docker Desktop works with: 2.1.5.
const oldestWSL = 2_001_005

// wsl is the version of the Windows Subsystem for Linux, or 0. The one that came with
// an old Windows does not know the question, and some wait for a key then.
func (g Guide) wsl(ctx context.Context) (version int) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	said, err := g.Docker.run(ctx, []string{"WSL_UTF8=1"}, "wsl.exe", "--version")
	part := wslVersion.FindStringSubmatch(strings.ReplaceAll(said, "\x00", ""))
	if err != nil || part == nil {
		return 0
	}
	for _, digits := range part[1:] {
		n, _ := strconv.Atoi(digits)
		version = version*1000 + n
	}
	return version
}

// parts are what Windows says of WSL: how many systems the person has in it, and of the
// parts that it runs in, whether anything here can run a virtual machine now, whether
// its service is there, and whether the part is switched on. WSL itself goes by these.
func (g Guide) parts(ctx context.Context) string {
	said, _ := g.ask(ctx, `'{0} {1} {2} {3}' -f @(Get-ChildItem HKCU:\Software\Microsoft\Windows\CurrentVersion\Lxss -ErrorAction SilentlyContinue | Where-Object PSChildName -Like '{*').Count, (Get-CimInstance Win32_ComputerSystem).HypervisorPresent, (Test-Path HKLM:\SYSTEM\CurrentControlSet\Services\vmcompute), (Get-CimInstance Win32_OptionalFeature -Filter "Name='VirtualMachinePlatform'").InstallState`)
	return said
}

// switchedOff finds a no in it. 2 is a part that is switched off, and 3 one that is
// not there. What Windows does not say is no reason to ask the person for anything.
var (
	switchedOff = regexp.MustCompile(`False| [23]\z`)
	inUse       = regexp.MustCompile(`\A[1-9]`)
)

// subsystem has Windows switch on WSL, which takes an administrator, and mostly a
// restart. It asks for that once: if a restart does not help, another one would not.
func (g Guide) subsystem(ctx context.Context) error {
	const note = "restart"
	version, parts := g.wsl(ctx), g.parts(ctx)
	runs := func() bool { return version >= oldestWSL && !switchedOff.MatchString(parts) }
	switch {
	case version != 0 && version < oldestWSL, version == 0 && inUse.MatchString(parts):
		return Advice("Docker needs a newer Windows Subsystem for Linux. Its update closes everything that runs in it, so save your work there first. Then run wsl --update, and run the command again.")
	case runs():
		_ = os.Remove(filepath.Join(g.Folder, note))
		return nil
	}
	var asked time.Time
	if read(g.Folder, note, &asked) {
		if (Wants{Booted: asked}).waitsForRestart() {
			return ErrRestart
		}
		_ = os.Remove(filepath.Join(g.Folder, note))
		return fmt.Errorf("the Windows Subsystem for Linux (%d) does not run after a restart: %s", version, parts)
	}
	g.Say("Docker needs the Windows Subsystem for Linux, a part of Windows. Windows asks you to allow it.")
	if _, err := g.ask(ctx, `$ErrorActionPreference = 'Stop'
try { $p = Start-Process -FilePath "$env:SystemRoot\System32\wsl.exe" -ArgumentList '--install','--no-distribution' -Verb RunAs -Wait -PassThru } catch { exit 77 }
exit $p.ExitCode`); err != nil {
		if strings.Contains(err.Error(), "exit status 77") {
			return Advice("Windows did not get your permission, or needs an administrator's. Run the command again and allow it. Without it this computer is no workbench.")
		}
		return err
	}
	if version, parts = g.wsl(ctx), g.parts(ctx); runs() {
		return nil
	}
	if err := errors.Join(local.PrivateDir(g.Folder), write(g.Folder, note, booted())); err != nil {
		return err
	}
	return ErrRestart
}

func (g Guide) windows(ctx context.Context) error {
	if err := g.subsystem(ctx); err != nil {
		return err
	}
	kind := "amd64"
	if g.Info.ARM {
		kind = "arm64"
	}
	installer, err := g.fetch(ctx, file{url: g.desktop + "win/main/" + kind + "/Docker%20Desktop%20Installer.exe"}, "Docker Desktop Installer.exe")
	if err != nil {
		return err
	}
	defer os.Remove(installer)
	signer, err := g.ask(ctx, `$s = Get-AuthenticodeSignature -LiteralPath $env:MEMQL_1; if ($s.Status -eq 'Valid') { $s.SignerCertificate.GetNameInfo('SimpleName', $false) }`, installer)
	if err != nil {
		return err
	}
	if signer != "Docker Inc" {
		return fmt.Errorf("Docker's signature does not hold: %q", signer)
	}
	g.Say("Installing Docker Desktop. This takes a few minutes.")
	if _, err := g.Docker.run(ctx, nil, installer, "install", "--user", "--quiet"); err != nil {
		return err
	}
	return g.first(ctx)
}

// forRoot is what the administrator's part does on Linux.
//
//go:embed linux.sh
var forRoot string

// packaged are the systems for which Docker has packages, by the names that they
// go by. The last ones are made of Ubuntu.
var packaged = []string{"ubuntu", "debian", "raspbian", "fedora", "fedora-asahi-remix", "rhel", "centos", "rocky", "almalinux", "ol", "linuxmint", "pop", "zorin", "elementary"}

// linux installs Docker, or sets up one of the person's own beside the administrator's.
func (g Guide) linux(ctx context.Context, beside bool) error {
	if !beside && !slices.Contains(packaged, g.Info.Distribution) {
		return Advice("Docker has no packages for this Linux. Install Docker with your system's own, so that it runs without the administrator's rights, and run the command again.")
	}
	if err := os.MkdirAll(g.Docker.Folder, 0700); err != nil {
		return err
	}
	script, note := "", g.Docker.unfinished()
	if !beside {
		var err error
		if script, err = g.fetch(ctx, g.script, "get-docker.sh"); err != nil {
			return err
		}
		defer os.Remove(script)
		g.Say("Installing Docker's own packages, which takes a few minutes. It gets no rights but yours.")
		g.Say("If this computer is updating itself right now, that comes first.")
	}
	if err := g.asRoot(ctx, "docker", script, note); err != nil {
		return err
	}
	runtime := fmt.Sprintf("/run/user/%d", os.Getuid())
	env := []string{"XDG_RUNTIME_DIR=" + runtime, "DBUS_SESSION_BUS_ADDRESS=unix:path=" + runtime + "/bus", "PATH=/usr/local/sbin:/usr/sbin:/sbin:" + os.Getenv("PATH")}
	if beside {
		// The person's own command goes on with the Docker that it knows.
		env = append(env, "DOCKER_CONFIG="+g.Docker.Folder)
	}
	install := cmp.Or(g.Docker.script(), "/usr/bin/"+rootless)
	g.Docker.connect(filepath.Dir(install))
	if _, err := g.Docker.run(ctx, env, install, "install", "--force"); err != nil {
		return err
	}
	_ = os.Remove(note)
	return g.until(ctx)
}

// OpenCard lets this person's programs use an AMD graphics card. It takes effect
// once the machine has restarted.
func (g Guide) OpenCard(ctx context.Context) error {
	if err := g.asRoot(ctx, "card", "", ""); err != nil {
		return err
	}
	return ErrRestart
}

// guide is held while a window installs Docker with the person, so that the Keeper
// leaves it to them and nobody is told meanwhile that it is missing.
func guide(folder string) (release func()) {
	folder = filepath.Join(folder, "guide")
	if local.PrivateDir(folder) != nil {
		return func() {}
	}
	for range 20 {
		if lock, err := local.TryLock(folder); err == nil {
			return func() { lock.Close() }
		}
		time.Sleep(20 * time.Millisecond) // the Keeper looks at it now and then
	}
	return func() {}
}

func guided(folder string) bool {
	lock, err := local.TryLock(filepath.Join(folder, "guide"))
	if err == nil {
		lock.Close()
	}
	return errors.Is(err, local.ErrRunning)
}

// asRoot has the administrator's part run. Whatever fails inside of it ends with
// 70, so that anything else is sudo's own no.
func (g Guide) asRoot(ctx context.Context, what, script, note string) error {
	person, err := g.Docker.run(ctx, nil, "id", "-un")
	if err != nil {
		return err
	}
	g.Say("This needs the administrator once. sudo may ask for your password.")
	err = g.Attach(ctx, "sudo", "sh", "-c", forRoot, "memql-cockpit", strings.TrimSpace(person), what, script, note)
	if err != nil && ctx.Err() == nil && !strings.Contains(err.Error(), "exit status 70") {
		return Advice("The administrator's part was not allowed. Run the command again as somebody who may use sudo.")
	}
	return err
}

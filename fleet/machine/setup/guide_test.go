package setup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
)

// desk is a machine on which Docker is set up. It writes down what is done to it,
// and answers as answers says. Docker runs once started has been called.
type desk struct {
	t       *testing.T
	guide   Guide
	did     []string
	said    []string
	has     map[string]bool // what is on it, by the end of its path
	answers func(line string) (string, error)
	docker  string // what docker info says once it runs
	looks   int    // how often it is still asked in vain
	started bool
	shown   bool // how far a download is
	fetched []string
	groups  string            // the person's, on Linux
	env     map[string]string // by the end of a program's name, what it was given beside its arguments
	free    map[string]uint64 // by folder, or as much as anybody needs
}

func aDesk(t *testing.T, info host.Info) *desk {
	d := &desk{t: t, docker: goodDocker, looks: 2, has: map[string]bool{}, groups: "jo sudo", env: map[string]string{}, answers: func(string) (string, error) { return "", nil }}
	t.Setenv("PATH", t.TempDir())
	shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.fetched = append(d.fetched, r.URL.Path)
		fmt.Fprint(w, "an installer")
	}))
	t.Cleanup(shop.Close)
	docker := Docker{OS: info.Kind, Home: "/home/jo", Folder: filepath.Join(t.TempDir(), "docker"), run: d.run, link: noLink, there: func(path string) bool {
		for end := range d.has {
			if strings.HasSuffix(path, end) {
				return true
			}
		}
		return false
	}}
	docker.open = func(app string, inFront bool) error {
		d.did, d.started, d.has["docker.exe"] = append(d.did, "opens "+app), true, true
		if !inFront {
			t.Error("the person does not see what it asks them")
		}
		return nil
	}
	d.guide = Guide{Docker: docker, Info: info, Folder: filepath.Join(t.TempDir(), "setup"), files: quick(), desktop: shop.URL + "/", script: file{url: shop.URL + "/linux", sum: sum([]byte("an installer"))}, apps: "/Applications",
		calm: time.Millisecond, long: 200 * time.Millisecond, free: func(folder string) (uint64, error) {
			if d.free != nil {
				return d.free[folder], nil
			}
			return 100 << 30, nil
		}, Talk: Talk{
			Say: func(format string, args ...any) { d.said = append(d.said, fmt.Sprintf(format, args...)) }, Show: func(string, int64, int64) { d.shown = true },
			Attach: func(_ context.Context, program string, args ...string) error {
				_, err := d.run(context.Background(), nil, program, args...)
				return err
			}}}
	return d
}

func (d *desk) run(ctx context.Context, env []string, program string, args ...string) (string, error) {
	name := program[strings.LastIndexAny(program, `/\`)+1:]
	line := name + " " + strings.Join(args, " ")
	d.env[name] = strings.Join(env, " ")
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, ends := ctx.Deadline(); !ends && strings.HasPrefix(line, "wsl.exe") {
		d.t.Error("a WSL that waits for a key is waited for")
	}
	switch {
	case strings.HasPrefix(line, "sh -c id -nG "):
		return d.groups + "\n", nil
	case line == "id -nG":
		return d.groups + "\n", nil
	case line == "docker --version":
		return d.answers(line)
	case strings.HasPrefix(line, "docker "), strings.HasPrefix(line, "docker.exe "):
		if strings.Contains(line, " info ") && d.started && d.docker != "" {
			if d.looks--; d.looks < 0 {
				return d.docker, nil
			}
		}
		return "", errors.New("cannot connect")
	case strings.HasPrefix(line, "hdiutil attach"):
		d.has["/docker-volume"] = true
	case strings.HasPrefix(line, "hdiutil detach"):
		delete(d.has, "/docker-volume")
	case strings.HasPrefix(line, "ditto "):
		d.has[halfDocker] = true
	case strings.HasPrefix(line, "rm -rf /Applications/"+halfDocker):
		delete(d.has, halfDocker)
	case strings.HasPrefix(line, "mv "):
		delete(d.has, halfDocker)
		d.has["/Applications/Docker.app"] = true
	case strings.HasPrefix(line, "open "), strings.Contains(line, "start docker.service"):
		d.started = true
		d.has["/docker"] = true
	case strings.HasPrefix(line, rootless):
		d.started, d.has["/usr/bin/docker"], d.has["/systemd/user/docker.service"] = true, true, true
		delete(d.has, "/docker/unfinished")
	}
	d.did = append(d.did, line)
	return d.answers(line)
}

// steps are the things that were done, by their first words.
func (d *desk) steps() string {
	var short []string
	for _, line := range d.did {
		words := strings.Fields(line)
		short = append(short, strings.Join(words[:min(len(words), 2)], " "))
	}
	return strings.Join(short, ", ")
}

func (d *desk) empty() {
	d.t.Helper()
	if left, _ := filepath.Glob(filepath.Join(d.guide.Folder, "*")); len(left) != 0 {
		d.t.Error("it left", left)
	}
}

func TestDockerOnAMac(t *testing.T) {
	unix(t)
	mac := host.Info{Kind: contract.Mac, ARM: true, System: "macOS 27.2"}
	d := aDesk(t, mac)
	if err := d.guide.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	// It opens in front of the person, who reads its terms there.
	if want := "test -w, hdiutil attach, codesign --verify, ditto " + d.guide.Folder + "/docker-volume/Docker.app, mv -n, open -a, hdiutil detach"; d.steps() != want {
		t.Errorf("it did %s", d.steps())
	}
	if !slices.Equal(d.fetched, []string{"/mac/main/arm64/Docker.dmg"}) || !d.shown {
		t.Error("it fetched", d.fetched)
	}
	if said := strings.Join(d.said, " "); !strings.Contains(said, "accept them there if you agree") || !strings.Contains(said, "fewer than 250 people") {
		t.Error("it does not say what Docker asks for:", said)
	}
	d.empty()

	// Whatever is not Docker's own never gets into the folder for apps.
	d = aDesk(t, mac)
	d.answers = func(line string) (string, error) {
		if strings.HasPrefix(line, "codesign") {
			return "", errors.New("code failed to satisfy specified code requirement(s)")
		}
		return "", nil
	}
	if err := d.guide.Run(t.Context()); err == nil || strings.Contains(d.steps(), "ditto") || !strings.Contains(d.steps(), "detach") {
		t.Error(err, d.steps())
	}
	d.empty()

	d = aDesk(t, mac)
	d.answers = func(line string) (string, error) { return "", errors.New("exit status 1") }
	if err := d.guide.Run(t.Context()); !advises(err, "Only an administrator") || len(d.fetched) != 0 {
		t.Error(err, d.fetched)
	}

	// One that the person has installed themself meanwhile is the one.
	d = aDesk(t, mac)
	d.answers = func(line string) (string, error) {
		if strings.HasPrefix(line, "ditto ") {
			d.has["/Applications/Docker.app"] = true
		}
		return "", nil
	}
	if err := d.guide.Run(t.Context()); err != nil || !strings.HasSuffix(d.steps(), "Docker.app, open -a, hdiutil detach, rm -rf") || d.has[halfDocker] {
		t.Error(err, d.steps(), d.has)
	}
	d.empty()

	// One that is there is started, and one that does not get ready is left to the
	// person.
	d = aDesk(t, mac)
	d.has["/Docker.app"] = true
	if err := d.guide.Run(t.Context()); err != nil || d.steps() != "open -a" {
		t.Error(err, d.steps())
	}
	d = aDesk(t, mac)
	d.has["/Docker.app"], d.docker = true, ""
	if err := d.guide.Run(t.Context()); !advises(err, "Finish what its window asks for") {
		t.Error(err)
	}
	d = aDesk(t, mac)
	d.free = map[string]uint64{"/Applications": 5 << 30}
	if err := d.guide.Run(t.Context()); !advises(err, "5 GB are free") {
		t.Error(err)
	}
}

// Whoever closes the window while Docker is copied leaves no half of it behind, and
// what a computer that lost its power has left is cleared away the next time.
func TestAnInstallationThatIsCutOff(t *testing.T) {
	unix(t)
	mac := host.Info{Kind: contract.Mac, ARM: true, System: "macOS 27.2"}
	d := aDesk(t, mac)
	ctx, cancel := context.WithCancel(t.Context())
	d.answers = func(line string) (string, error) {
		if strings.HasPrefix(line, "ditto ") {
			cancel()
			return "", errors.New("signal: killed")
		}
		return "", nil
	}
	if err := d.guide.Run(ctx); err == nil || !strings.HasSuffix(d.steps(), "hdiutil detach, rm -rf") || d.has[halfDocker] || d.has["/docker-volume"] {
		t.Error(err, d.steps(), d.has)
	}
	d.empty()

	d = aDesk(t, mac)
	d.has[halfDocker], d.has["/docker-volume"] = true, true
	if err := d.guide.Run(t.Context()); err != nil || !strings.HasPrefix(d.steps(), "test -w, hdiutil detach, rm -rf, hdiutil attach") {
		t.Error(err, d.steps())
	}
	// Whoever removes MemQL Cockpit then gets rid of that too.
	d = aDesk(t, mac)
	folder := filepath.Join(t.TempDir(), "setup")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	d.has[halfDocker], d.has["/docker-volume"] = true, true
	if _, err := Clear(t.Context(), folder, Ollama{Theirs: "http://127.0.0.1:1"}, d.guide.Docker); err != nil || d.steps() != "hdiutil detach, rm -rf" {
		t.Error(err, d.steps())
	}
}

// A Docker that is here and does not answer is started, left to the person, or gets
// another one beside it, by whose it is.
func TestADockerThatDoesNotAnswer(t *testing.T) {
	const own = "/home/jo/.config/systemd/user/docker.service"
	onWindows, _, _ := strings.Cut(filepath.Join("/home/jo", `AppData\Local\Programs\DockerDesktop\Docker Desktop.exe`), " ")
	for what, c := range map[string]struct {
		system string
		has    []string
		groups string
		want   error
		does   string // what the command does then
		says   string // or what it tells the person to do
	}{
		"Docker Desktop":                       {contract.Mac, []string{"/Applications/Docker.app"}, "", ErrStopped, "open -a", ""},
		"Docker Desktop in the person's own":   {contract.Mac, []string{"/home/jo/Applications/Docker.app"}, "", ErrStopped, "open -a", ""},
		"OrbStack":                             {contract.Mac, []string{"/home/jo/.orbstack/bin/docker"}, "", ErrTheirs, "", "only you can start it"},
		"a command without a Docker":           {contract.Mac, []string{"/opt/homebrew/bin/docker"}, "", ErrTheirs, "", "https://www.docker.com/products/docker-desktop"},
		"both, of which one can be started":    {contract.Mac, []string{"/home/jo/.orbstack/bin/docker", "/Applications/Docker.app"}, "", ErrStopped, "open -a", ""},
		"Docker Desktop on Windows":            {contract.Windows, []string{"Docker Desktop.exe"}, "", ErrStopped, "opens " + onWindows, ""},
		"another one on Windows":               {contract.Windows, []string{"docker.exe"}, "", ErrTheirs, "", "only you can start it"},
		"the person's own on Linux":            {contract.Linux, []string{"/usr/bin/docker", own}, "jo docker", ErrStopped, "systemctl --user", ""},
		"the system's, which they may use":     {contract.Linux, []string{"/usr/bin/docker", "/usr/bin/" + rootless}, "jo docker", ErrTheirs, "", "sudo systemctl start docker"},
		"Docker Desktop on Linux":              {contract.Linux, []string{"/usr/bin/docker", "/opt/docker-desktop"}, "jo", ErrTheirs, "", "Open it"},
		"the snap store's":                     {contract.Linux, []string{"/snap/bin/docker"}, "jo", ErrBarred, "", "sudo groupadd -f docker && sudo usermod -aG docker $USER"},
		"Podman under that name":               {contract.Linux, []string{"/usr/bin/docker", "/usr/bin/podman"}, "jo", ErrPodman, "", "Remove the package podman-docker"},
		"the administrator's alone":            {contract.Linux, []string{"/usr/bin/docker", "/usr/bin/" + rootless}, "jo", ErrClosed, "id -un, sudo sh, " + rootless + " install", ""},
		"the same without Docker's own script": {contract.Linux, []string{"/usr/bin/docker"}, "jo", ErrBarred, "", "can do everything that the administrator can"},
		"one that was cut off":                 {contract.Linux, []string{"/usr/bin/docker", "/usr/bin/" + rootless, own, "/docker/unfinished"}, "jo", ErrMissing, "id -un, sudo sh, " + rootless + " install", ""},
	} {
		t.Run(what, func(t *testing.T) {
			if c.system != contract.Windows {
				unix(t)
			}
			d := aDesk(t, host.Info{Kind: c.system, Systemd: true, Distribution: "ubuntu"})
			d.groups = c.groups
			d.answers = func(line string) (string, error) {
				version := "Docker version 29.8.2, build 1234567\n"
				if slices.Contains(c.has, "/usr/bin/podman") {
					version = "podman version 5.6.2\n"
				}
				return map[string]string{"id -un": "jo\n", "docker --version": version}[line], nil
			}
			for _, path := range c.has {
				d.has[path] = true
			}
			if _, err := d.guide.Docker.Look(t.Context()); err != c.want {
				t.Errorf("it is %v, want %v", err, c.want)
			}
			err := d.guide.Run(t.Context())
			if c.says != "" && !advises(err, c.says) || c.says == "" && err != nil || d.steps() != c.does {
				t.Errorf("%v, and it did %s", err, d.steps())
			}
			if whole := len(d.fetched) > 0; whole != (c.want == ErrMissing) {
				t.Error("it fetched", d.fetched)
			}
			// The person's own command goes on with the Docker that it knows.
			if apart := strings.Contains(d.env[rootless], "DOCKER_CONFIG="+d.guide.Docker.Folder); apart != (c.want == ErrClosed) {
				t.Errorf("Docker's script got %s", d.env[rootless])
			}
		})
	}
}

// An installation on Linux that was cut off is done again as a whole. One that the
// administrator did not allow has not begun.
func TestAnInstallationOnLinuxThatIsCutOff(t *testing.T) {
	unix(t)
	for sudo, begun := range map[string]bool{"exit status 1": false, "signal: interrupt": false, "exit status 70": true, "signal: hangup": true, "": false} {
		d := aDesk(t, host.Info{Kind: contract.Linux, Systemd: true, Distribution: "ubuntu"})
		ctx, cancel := context.WithCancel(t.Context())
		d.answers = func(line string) (string, error) {
			switch {
			case line == "id -un":
				return "jo\n", nil
			case !strings.HasPrefix(line, "sudo"):
				return "", nil
			case begun || sudo == "": // the script writes it, once it is allowed to run
				d.has["/docker/unfinished"] = true
				if err := os.WriteFile(line[strings.LastIndex(line, " ")+1:], nil, 0644); err != nil {
					t.Error(err)
				}
			}
			if strings.HasPrefix(sudo, "signal") {
				cancel()
			}
			if sudo == "" {
				return "", nil
			}
			return "", errors.New("sudo: " + sudo)
		}
		if err := d.guide.Run(ctx); (err == nil) != (sudo == "") {
			t.Error(sudo, err)
		}
		if _, err := os.Stat(d.guide.Docker.unfinished()); (err == nil) != begun {
			t.Errorf("%q: it is to be done again: %v", sudo, err == nil)
		}
		cancel()
	}
}

// What Docker says once it answers is heard while it is waited for: it is not told
// that its window asks for something.
func TestADockerThatAnswersAnotherWay(t *testing.T) {
	for docker, says := range map[string]string{
		strings.Replace(goodDocker, `"NCPU":8`, `"NCPU":1`, 1): "less than 2 processors", strings.Replace(goodDocker, "linux", "windows", 1): "Windows containers",
		strings.Replace(goodDocker, `"PidsLimit":true`, `"PidsLimit":false`, 1): "",
	} {
		d := aDesk(t, host.Info{Kind: contract.Windows})
		d.has["Docker Desktop.exe"], d.docker = true, docker
		if err := d.guide.Run(t.Context()); err == nil || advises(err, "") != (says != "") || !strings.Contains(err.Error(), says) || strings.Contains(err.Error(), "window") {
			t.Error(err)
		}
	}
	// On Linux no window asks for anything.
	unix(t)
	d := aDesk(t, host.Info{Kind: contract.Linux, Systemd: true, Distribution: "ubuntu"})
	d.has["/usr/bin/docker"], d.has["/home/jo/.config/systemd/user/docker.service"], d.docker = true, true, ""
	if err := d.guide.Run(t.Context()); err == nil || advises(err, "") {
		t.Error(err)
	}
}

func advises(err error, what string) bool {
	var a Advice
	return errors.As(err, &a) && strings.Contains(string(a), what)
}

func TestDockerOnWindows(t *testing.T) {
	pc := host.Info{Kind: contract.Windows, System: "Windows 11 24H2", Build: 26100}
	version, active, signer, uac, works := "2.3.26.0", true, "Docker Inc", error(nil), "0"
	aPC := func() *desk {
		d := aDesk(t, pc)
		d.answers = func(line string) (string, error) {
			switch {
			case strings.HasPrefix(line, "wsl.exe"):
				if version == "" {
					return "", errors.New("wsl.exe: exit status 1")
				}
				return "WSL-Version: " + version + "\r\nKernelversion: 5.15.167.4-1\r\n", nil
			case strings.Contains(line, "HypervisorPresent"):
				if !active {
					return works + " False True 1\r\n", nil
				}
				return works + " True True 1\r\n", nil
			case strings.Contains(line, "RunAs"):
				return "", uac
			case strings.Contains(line, "Get-AuthenticodeSignature"):
				return signer + "\r\n", nil
			case strings.HasPrefix(line, "Docker Desktop Installer.exe"):
				d.has["Docker Desktop.exe"], d.has["docker.exe"] = true, true
			}
			return "", nil
		}
		return d
	}
	installs := func(d *desk) bool {
		return strings.Contains(strings.Join(d.did, "\n"), "Installer.exe install --user --quiet")
	}
	asks := func(d *desk) bool { return strings.Contains(strings.Join(d.did, "\n"), "RunAs") }

	d := aPC()
	if err := d.guide.Run(t.Context()); err != nil || !installs(d) || asks(d) || !strings.HasPrefix(d.did[len(d.did)-1], "opens ") {
		t.Error(err, d.steps())
	}
	if !slices.Equal(d.fetched, []string{"/win/main/amd64/Docker Desktop Installer.exe"}) {
		t.Error("it fetched", d.fetched)
	}
	if strings.Contains(strings.Join(d.did, " "), "accept-license") {
		t.Error("it accepts Docker's terms in the person's place")
	}
	d.empty()

	signer, d = "Somebody Else", aPC()
	if err := d.guide.Run(t.Context()); err == nil || advises(err, "") || installs(d) {
		t.Error("it runs an installer that is not Docker's", err)
	}
	d.empty()

	signer, version, d = "Docker Inc", "", aPC()
	if err := d.guide.Run(t.Context()); err != ErrRestart || !asks(d) || installs(d) {
		t.Error(err, d.steps())
	}
	uac = errors.New("powershell.exe: exit status 77: ")
	if err := aPC().guide.Run(t.Context()); !advises(err, "did not get your permission") {
		t.Error(err)
	}
	uac = errors.New("powershell.exe: exit status 1: ")
	if err := aPC().guide.Run(t.Context()); err == nil || advises(err, "") {
		t.Error(err)
	}

	// WSL is there, and the part of Windows is switched off that it runs in. It asks
	// for that once. If a restart does not help, nobody is told to restart again.
	was, started := booted, time.Now().Add(-time.Hour)
	booted = func() time.Time { return started }
	t.Cleanup(func() { booted = was })
	version, active, uac, d = "2.3.26.0", false, nil, aPC()
	again := func() error { d.did = nil; return d.guide.Run(t.Context()) }
	if err := again(); err != ErrRestart || !asks(d) || installs(d) {
		t.Error(err, d.steps())
	}
	if err := again(); err != ErrRestart || asks(d) {
		t.Error("before the restart it asks again:", err, d.steps())
	}
	started = time.Now()
	if err := again(); err == nil || err == ErrRestart || advises(err, "") || !strings.Contains(err.Error(), "2003026") {
		t.Error("the restart did not help, and it says", err)
	}
	if err := again(); err != ErrRestart || !asks(d) {
		t.Error("it does not try again:", err, d.steps())
	}
	active = true
	if err := again(); err != nil || asks(d) || !installs(d) {
		t.Error(err, d.steps())
	}
	d.empty()

	// An older WSL is the person's, and an update ends what they do in it. The one that
	// came with Windows does not know its version, but what somebody has put into it.
	for _, old := range [][2]string{{"2.0.9.0", "0"}, {"2.0.9.0", "1"}, {"", "1"}, {"", "12"}} {
		version, works = old[0], old[1]
		d = aPC()
		if err := d.guide.Run(t.Context()); !advises(err, "wsl --update") || asks(d) || installs(d) {
			t.Error(old, err, d.steps())
		}
		d.empty()
	}
	// Another PowerShell that the person uses has put its own modules in front.
	if set := d.env[powershell]; !strings.Contains(set, host.WindowsModules()) {
		t.Error("it got", set)
	}
}

// What Windows says of the parts that WSL runs in. In doubt they are there: then
// Docker's own window says what is missing.
func TestThePartsOfWindows(t *testing.T) {
	for said, off := range map[string]bool{
		"0 True True 1": false, "3 True True ": false, "2 True True 4": false, "": false, "0   ": false,
		"0 False True 1": true, "1 True False 1": true, "0 True True 2": true, "2 True True 3": true, "0 False False 2": true,
	} {
		if switchedOff.MatchString(strings.TrimSpace(said)) != off {
			t.Errorf("%q is switched off: %v", said, !off)
		}
	}
}

func TestWSLVersions(t *testing.T) {
	for said, want := range map[string]int{
		"WSL version: 2.3.26.0\r\n": 2_003_026, "WSL-Version: 2.1.5.0": oldestWSL, "WSL version: 2.1.4.0": oldestWSL - 1, "WSL 版本： 2.6.1.0": 2_006_001,
		"W\x00S\x00L\x00:\x00 \x002\x00.\x006\x00.\x001\x00.\x000\x00": 2_006_001, "WSL version: 1.2.5.0": 1_002_005, "": 0, "Copyright (c) Microsoft Corporation.": 0,
	} {
		d := aDesk(t, host.Info{Kind: contract.Windows})
		d.answers = func(string) (string, error) { return said, nil }
		if got := d.guide.wsl(t.Context()); got != want {
			t.Errorf("%q is %d, want %d", said, got, want)
		}
	}
}

func TestLinuxUsesAPinnedDockerInstaller(t *testing.T) {
	info := host.Info{Kind: contract.Linux, Systemd: true, Distribution: "ubuntu"}
	script := newGuide(Docker{}, info, "", Talk{}).script
	if !regexp.MustCompile(`^https://raw[.]githubusercontent[.]com/docker/docker-install/[a-f0-9]{40}/install[.]sh$`).MatchString(script.url) ||
		!regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(script.sum) {
		t.Error("missing Docker installer pin", script)
	}
	d := aDesk(t, info)
	d.guide.script.sum = ""
	if err := d.guide.Run(t.Context()); !errors.Is(err, errOther) || len(d.fetched) != 0 || len(d.did) != 0 {
		t.Errorf("without an installer checksum: %v, fetched %v, ran %s", err, d.fetched, d.steps())
	}
}

// No administrator prompt or installer is allowed after a download changes.
func TestAChangedLinuxInstallerIsRejected(t *testing.T) {
	unix(t)
	d := aDesk(t, host.Info{Kind: contract.Linux, Systemd: true, Distribution: "ubuntu"})
	changed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "an installer!")
	}))
	defer changed.Close()
	d.guide.script.url = changed.URL + "/linux"
	if err := d.guide.Run(t.Context()); !errors.Is(err, errOther) || len(d.did) != 0 {
		t.Errorf("the changed installer returned %v and ran %s", err, d.steps())
	}
	d.empty()
}

func TestDockerOnLinux(t *testing.T) {
	unix(t)
	pc := host.Info{Kind: contract.Linux, System: "Ubuntu 24.04", Systemd: true, Distribution: "ubuntu"}
	who := func(line string) (string, error) {
		if line == "id -un" {
			return "jo\n", nil
		}
		return "", nil
	}
	d := aDesk(t, pc)
	d.answers = who
	if err := d.guide.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d.steps() != "id -un, sudo sh, "+rootless+" install" || !strings.HasSuffix(d.did[1], "memql-cockpit jo docker "+filepath.Join(d.guide.Folder, "get-docker.sh")+" "+d.guide.Docker.unfinished()) {
		t.Error("it did", d.did)
	}
	// Docker itself comes with the system's own packages, so how far this is says
	// nothing.
	if !slices.Equal(d.fetched, []string{"/linux"}) || d.shown {
		t.Error("it fetched", d.fetched)
	}
	if said := strings.Join(d.said, " "); !strings.Contains(said, "takes a few minutes") || !strings.Contains(said, "sudo may ask for your password") {
		t.Error("it does not say what it takes:", said)
	}
	d.empty()

	// A Docker for the whole system stays as it is.
	d = aDesk(t, pc)
	d.answers, d.has["/usr/bin/docker"], d.has["/usr/bin/"+rootless] = who, true, true
	if err := d.guide.Run(t.Context()); err != nil || !strings.HasSuffix(d.did[1], "memql-cockpit jo docker  "+d.guide.Docker.unfinished()) || len(d.fetched) != 0 {
		t.Error(err, d.did, d.fetched)
	}
	for says, want := range map[string]string{"exit status 1": "not allowed", "exit status 70": ""} {
		d = aDesk(t, pc)
		d.answers = func(line string) (string, error) {
			if strings.HasPrefix(line, "sudo") {
				return "", errors.New("sudo: " + says)
			}
			return who(line)
		}
		if err := d.guide.Run(t.Context()); err == nil || advises(err, want) != (want != "") || strings.Contains(d.steps(), rootless) {
			t.Error(says, err, d.did)
		}
		d.empty()
	}
	pc.Distribution = "arch"
	if err := aDesk(t, pc).guide.Run(t.Context()); !advises(err, "no packages for this Linux") {
		t.Error(err)
	}
	d = aDesk(t, pc)
	d.answers = who
	if err := d.guide.OpenCard(t.Context()); err != ErrRestart || !strings.HasSuffix(d.did[1], "memql-cockpit jo card  ") {
		t.Error(err, d.steps())
	}
}

// Docker takes a helper for the network that Podman brings, where that is there, and
// SELinux keeps it from working for Docker. So Docker's own is chosen before it starts.
// An older Docker has none, and is left as it is.
func TestDockerBesidePodman(t *testing.T) {
	unix(t)
	for starts, want := range map[string]bool{
		"#   * Defaults to slirp4netns, else pasta, else vpnkit, else gvisor-tap-vsock.\n": true,
		"#   * Defaults to slirp4netns if installed, else vpnkit.\n":                       false,
	} {
		d := aDesk(t, host.Info{Kind: contract.Linux, System: "Fedora 43", Systemd: true, Distribution: "fedora"})
		home := t.TempDir()
		d.guide.Docker.Home, d.has["/bin/"+rootless] = home, true
		if err := os.MkdirAll(filepath.Join(home, "bin"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "bin", "dockerd-rootless.sh"), []byte(starts), 0700); err != nil {
			t.Fatal(err)
		}
		chosen := filepath.Join(home, ".config", "systemd", "user", "docker.service.d", "memql-cockpit.conf")
		d.answers = func(line string) (string, error) {
			if strings.HasPrefix(line, rootless) {
				if said, _ := os.ReadFile(chosen); strings.Contains(string(said), "[Service]\nEnvironment=DOCKERD_ROOTLESS_ROOTLESSKIT_NET=gvisor-tap-vsock\n") != want {
					t.Errorf("%s: %q", starts, said)
				}
			}
			return "jo\n", nil
		}
		if err := d.guide.Run(t.Context()); err != nil || !strings.Contains(d.steps(), rootless) {
			t.Error(err, d.steps())
		}
	}
}

// What the person can change in Docker's own settings is said, and nothing is done.
func TestADockerThatIsNotEnough(t *testing.T) {
	for docker, says := range map[string]string{
		strings.Replace(goodDocker, `"NCPU":8`, `"NCPU":1`, 1): "less than 2 processors", strings.Replace(goodDocker, "linux", "windows", 1): "Windows containers",
	} {
		d := aDesk(t, host.Info{Kind: contract.Windows})
		d.has["docker.exe"], d.docker, d.started, d.looks = true, docker, true, 0
		if err := d.guide.Run(t.Context()); !advises(err, says) || len(d.did) != 0 {
			t.Error(err, d.steps())
		}
	}
}

// The administrator's part is a script that a shell can read, and it does nothing
// on a system that it does not know.
func TestTheAdministratorsPart(t *testing.T) {
	for _, needs := range []string{"set -eu", "exit 70", "systemctl disable --now docker.service", "Delegate=cpu", `patiently sh "$script"`, "patiently apt-get -y -qq install"} {
		if !strings.Contains(forRoot, needs) {
			t.Error("it lacks", needs)
		}
	}
	if strings.Contains(forRoot, "usermod -aG docker") {
		t.Error("it makes the person an administrator")
	}
	if system() == contract.Windows {
		return
	}
	// What its programs say is on its output, where the person does not see it, and
	// where the reason is when it fails.
	tools := t.TempDir()
	for name, does := range map[string]string{"getent": "exit 0", "usermod": "echo 'usermod: cannot lock /etc/group' >&2; exit 1"} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\n"+does+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("/bin/sh", "-c", forRoot, "memql-cockpit", "jo", "card", "")
	cmd.Env = []string{"PATH=" + tools}
	var seen strings.Builder
	cmd.Stderr = &seen
	said, err := cmd.Output()
	if err == nil || err.Error() != "exit status 70" || string(said) != "usermod: cannot lock /etc/group\n" || seen.Len() != 0 {
		t.Errorf("%v: %q, and the person sees %q", err, said, seen.String())
	}
}

// A system that updates itself in the background lets nobody else install anything
// meanwhile. The administrator's part waits for that, and for nothing else.
func TestASystemThatUpdatesItself(t *testing.T) {
	unix(t)
	_, rest, _ := strings.Cut(forRoot, "\npatiently() {\n")
	body, _, found := strings.Cut(rest, "\n}\n")
	if !found {
		t.Fatal("it does not wait")
	}
	for says, want := range map[string]struct{ times, waits int }{
		"E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 948 (unattended-upgr)": {4, 3},
		"E: Unable to lock directory /var/lib/apt/lists/":                                                {4, 3},
		"E: Unable to locate package docker-ce":                                                          {1, 0},
	} {
		tools := t.TempDir()
		for name, does := range map[string]string{
			"apt-get": `echo x >>"` + tools + `/tried"; [ "$(wc -l <"` + tools + `/tried")" -ge 4 ] || { echo "$SAYS" >&2; exit 100; }`,
			"sleep":   `echo x >>"` + tools + `/waited"`,
		} {
			if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\n"+does+"\n"), 0755); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("/bin/sh", "-c", "set -eu\npatiently() {\n"+body+"\n}\npatiently apt-get -qq update\necho done")
		cmd.Env = []string{"PATH=" + tools + ":/usr/bin:/bin", "SAYS=" + says}
		said, err := cmd.CombinedOutput()
		count := func(name string) int {
			b, _ := os.ReadFile(filepath.Join(tools, name))
			return strings.Count(string(b), "x")
		}
		if count("tried") != want.times || count("waited") != want.waits {
			t.Errorf("%s: tried %d times, and waited %d", says, count("tried"), count("waited"))
		}
		if want.waits > 0 && (err != nil || string(said) != "done\n") || want.waits == 0 && (err == nil || string(said) != says+"\n") {
			t.Errorf("%s: %v %q", says, err, said)
		}
	}
}

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
	"github.com/MemQL/OS/fleet/machine/setup"
)

// Each system has its own way to Docker, and its own name for the command.
func TestWhatHappensOnEachSystem(t *testing.T) {
	missing, stopped := setup.Needs{Docker: setup.ErrMissing}, setup.Needs{Docker: setup.ErrStopped}
	theirs, closed, barred, letIn := setup.Needs{Docker: setup.ErrTheirs}, setup.Needs{Docker: setup.ErrClosed}, setup.Needs{Docker: setup.ErrBarred}, setup.Needs{Docker: setup.ErrNotYet}
	approve := "You approve this computer with your passkey, in your browser."
	for _, c := range []struct {
		system string
		offer  offer
		fresh  bool
		want   []string
	}{
		{contract.Linux, offer{Needs: missing, workbench: true}, true, []string{
			"You approve this computer with your passkey, in your browser.",
			"Docker is installed, which holds the workbench (about 620 MB). That takes the administrator's password."}},
		{contract.Linux, offer{Needs: setup.Needs{Models: []string{"qwen3.5:4b-q4_K_M"}, Bytes: 3_320_000_000, Room: 100_000_000_000, CardClosed: true}, models: true}, false, []string{
			"The AI models that fit this computer are downloaded: qwen3.5:4b (3.3 GB).",
			"Your programs get to use the graphics card. That takes the administrator's password, and a restart.",
			"The downloads go on in the background, and 100.0 GB are free."}},
		{contract.Windows, offer{Needs: missing, workbench: true}, false, []string{
			"Docker Desktop is installed, which holds the workbench (about 620 MB).",
			"You read Docker's terms in its window, and accept them if you agree. " + setup.Terms}},
		{contract.Windows, offer{Needs: stopped, workbench: true}, false, []string{"Docker is started, which holds the workbench."}},
		{contract.Linux, offer{Needs: closed, workbench: true}, false, []string{
			"You get a Docker of your own, which holds the workbench, beside the one here that only its administrator may use. That takes the administrator's password."}},
		// What only the person can do is no step of this program's.
		{contract.Linux, offer{Needs: theirs, workbench: true}, true, []string{approve, "The workbench waits until you start your Docker."}},
		{contract.Linux, offer{Needs: barred, workbench: true}, true, []string{approve, "The workbench waits until the Docker here lets you in."}},
		{contract.Linux, offer{Needs: letIn, workbench: true}, true, []string{approve, "The workbench waits until this computer has restarted."}},
		{contract.Mac, offer{Needs: theirs, workbench: true}, false, nil},
		{contract.Mac, offer{Needs: barred, workbench: true}, false, nil},
		{contract.Mac, offer{Needs: missing}, false, nil},
		{contract.Mac, offer{workbench: true, models: true}, false, nil},
	} {
		at := &cockpit{system: c.system, setup: &readiness{}}
		if got := c.offer.steps(at, c.fresh); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q\nwant %q", c.system, got, c.want)
		}
	}
	for system, want := range map[string][2]string{
		contract.Mac:     {"this Mac", "~/.memql-cockpit/bin/memql-cockpit"},
		contract.Linux:   {"this computer", "~/.memql-cockpit/bin/memql-cockpit"},
		contract.Windows: {"this computer", `& "$env:USERPROFILE\.memql-cockpit\bin\memql-cockpit.exe"`},
	} {
		at := &cockpit{system: system}
		if got := [2]string{at.here(), at.typed()}; got != want || !strings.Contains(at.usage(), want[1]+" remove") {
			t.Errorf("%s: %q\n%s", system, got, at.usage())
		}
	}
}

// Whether it works on battery can be decided later too, and stays as it is without a
// word about it.
func TestWorkOnBatteryIsAllowedLater(t *testing.T) {
	m := aMac(t)
	m.must("connect", m.URL)
	for _, c := range []struct {
		option, says string
		allowed      bool
	}{
		{"--allow-battery", "It works on battery too now.", true},
		{"--yes", "", true},
		{"--allow-battery=false", "It works only while it is plugged in now.", false},
	} {
		said := m.must("connect", m.URL, c.option)
		if !strings.Contains(said, c.says) || c.says == "" && strings.Contains(said, "It works") || !strings.Contains(said, "Connected, and waiting for work.") {
			t.Errorf("%s: %s", c.option, said)
		}
		if now, err := local.Load(m.dir()); err != nil || now.AllowBattery != c.allowed || len(now.Models) != 1 {
			t.Errorf("%s: %+v %v", c.option, now, err)
		}
	}
	if len(m.asked) != 1 {
		t.Error("it asked again", m.asked)
	}
	for name, says := range map[string]bool{"Loft Mac": true, "Studio Mac": false} {
		if said := m.must("connect", m.URL, "--name", name); strings.Contains(said, "\n  To give it another name, use the Fleet page.\n") != says {
			t.Error(name, said)
		}
	}
	m.must("remove")
}

// A laptop on battery is added all the same, and says when it works.
func TestAMachineOnBattery(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		var out bytes.Buffer
		c := standIn(t.TempDir(), &out)
		if _, err := c.offer(t.Context(), host.Info{Chip: "Apple M4", System: "macOS 27.2", MemoryGB: 24, OnBattery: true}, options{battery: &allowed}, "os.example.test"); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "It is on battery now. It runs models only while it is plugged in.") == allowed {
			t.Errorf("allowed %v:\n%s", allowed, &out)
		}
	}
}

// Whoever runs the command again while the downloads go on has agreed to them, and
// sees how far they are.
func TestAnotherWindowWhileItGetsReady(t *testing.T) {
	m := aMac(t)
	m.readiness(readiness{Program: 160_000_000, Bytes: 9_870_000_000, NoDocker: true, Becomes: "advice"})
	slow, answer := filepath.Join(m.home, "slow"), filepath.Join(m.home, "answer")
	if err := os.WriteFile(slow, nil, 0600); err != nil {
		t.Fatal(err)
	}
	first := make(chan string, 1)
	go func() {
		said, err := m.do("connect", m.URL)
		first <- fmt.Sprint(said, err)
	}()
	eventually(t, "it downloads", func() bool {
		return m.count(func(i *instance) int { return strings.Count(strings.Join(i.offers, ""), `"percent":34`) }) > 0
	})
	// Nobody is there to answer. They have opened a Docker, which their window finds, and the
	// program in the background does not by itself.
	if err := errors.Join(os.Remove(answer), os.WriteFile(filepath.Join(m.home, "docker"), nil, 0600)); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(m.home, folder, "setup")
	before, _ := setup.Agreed(ready)
	go func() {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if now, _ := setup.Agreed(ready); now.Docker == theirDocker {
				break
			}
		}
		time.Sleep(500 * time.Millisecond) // it follows along by then
		_ = os.Remove(slow)
	}()
	said, err := m.do("connect", m.URL)
	if err != nil || strings.Contains(said, "what happens now") || !strings.Contains(said, "This Mac gets ready now. That goes on by itself, so you can close this window.\nTo stop it, press Control-C.\n  Downloading qwen3.5:9b.\n") || !strings.Contains(said, "\n  Inference  Ready.\n") {
		t.Error(said, err)
	}
	if said := <-first; !strings.Contains(said, "\n  Inference  Ready.\n") {
		t.Error("the first window:", said)
	}
	if now, _ := setup.Agreed(ready); before.Docker == theirDocker || now.Docker != theirDocker || !now.Asked.Equal(before.Asked) {
		t.Errorf("the background knows %+v, and knew %+v", now, before)
	}
	// What is missing once it was ready is asked for again.
	if _, err := m.do("connect", m.URL); err == nil || !strings.HasPrefix(err.Error(), "it cannot ask you here") {
		t.Error(err)
	}
	// So is anything that was not agreed to.
	if err := os.WriteFile(slow, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(m.home, "docker")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.do("connect", m.URL); err == nil || !strings.HasPrefix(err.Error(), "it cannot ask you here") {
		t.Error(err)
	}
	m.must("remove")
}

// A window that follows along notices what another one changes.
func TestAWindowThatIsOvertaken(t *testing.T) {
	m := aMac(t)
	m.readiness(readiness{Program: 160_000_000, Bytes: 9_870_000_000})
	slow := filepath.Join(m.home, "slow")
	if err := os.WriteFile(slow, nil, 0600); err != nil {
		t.Fatal(err)
	}
	window := func(args ...string) chan string {
		end, before := make(chan string, 1), m.count(func(i *instance) int { return len(i.offers) })
		go func() {
			said, err := m.do(append([]string{"connect", m.URL}, args...)...)
			end <- fmt.Sprint(said, err)
		}()
		eventually(t, "it downloads", func() bool {
			return m.count(func(i *instance) int {
				return strings.Count(strings.Join(i.offers[min(before, len(i.offers)):], ""), `"percent":34`)
			}) > 0
		})
		return end
	}
	first := window()
	if said := m.must("connect", m.URL, "--no-models"); !strings.Contains(said, "\n  Inference  Left out, as you asked.\n") {
		t.Error("the other window:", said)
	}
	if said := <-first; !strings.Contains(said, "\nSomething else was asked for in another window.\n") || !strings.Contains(said, "\n  Inference  Left out, as you asked.\n") || strings.Contains(said, "not begun") {
		t.Error("the first window:", said)
	}

	second := window()
	m.must("remove")
	if said := <-second; !strings.HasSuffix(said, "\nThis Mac was disconnected in another window.\n<nil>") {
		t.Error("after it was removed:", said)
	}
}

// The system starts the program in the background again when it has ended. A window
// that follows along waits for that, and says so if it does not come back.
func TestAWindowWhileItIsStartedAgain(t *testing.T) {
	for what, says := range map[string]string{"again": "\n  Inference  Ready.\n", "gone": "\nIt has stopped. See in a moment how it stands.\n"} {
		m := aMac(t)
		m.readiness(readiness{Program: 160_000_000, Bytes: 9_870_000_000})
		slow := filepath.Join(m.home, "slow")
		if err := os.WriteFile(slow, nil, 0600); err != nil {
			t.Fatal(err)
		}
		var said bytes.Buffer
		window := standIn(m.home, &said)
		window.start = 2 * time.Second
		end := make(chan error, 1)
		go func() { end <- window.command(t.Context(), []string{"connect", m.URL}) }()
		eventually(t, "it downloads", func() bool {
			return m.count(func(i *instance) int { return strings.Count(strings.Join(i.offers, ""), `"percent":34`) }) > 0
		})
		time.Sleep(window.start)
		m.turnedOff()
		if what == "again" {
			time.Sleep(200 * time.Millisecond)
			if err := errors.Join(os.Remove(slow), (jobs{m.home}).Install(filepath.Join(m.dir(), theProgram), m.dir())); err != nil {
				t.Fatal(err)
			}
		}
		if err := <-end; err != nil || !strings.Contains(said.String(), says) || strings.Contains(said.String(), "not begun") {
			t.Error(what, err, said.String())
		}
		m.must("remove")
	}
}

func TestWhatIsOnItsWayAlready(t *testing.T) {
	c := standIn(t.TempDir(), &bytes.Buffer{})
	if err := errors.Join(local.PrivateDir(c.root), local.PrivateDir(c.ready())); err != nil {
		t.Fatal(err)
	}
	two := []string{"qwen3.5:4b-q4_K_M", "qwen3.5:9b-q4_K_M"}
	if err := (setup.Wants{Asked: time.Now(), Models: two, Workbench: true}).Save(c.ready()); err != nil {
		t.Fatal(err)
	}
	stands := func(state string) {
		if err := local.Write(c.ready(), "state", []byte(`{"system":"mac","models":{"state":"`+state+`"},"workbench":{"state":"ready"}}`), true); err != nil {
			t.Fatal(err)
		}
	}
	stands(contract.Getting)
	same := offer{Needs: setup.Needs{Models: two}, models: true, workbench: true}
	// After a pause, or when the program was ended: they have agreed to it, and nobody is at work.
	if _, agreed, yes := c.begun(same); !agreed || yes {
		t.Errorf("agreed %v, on its way %v", agreed, yes)
	}
	lock, err := local.TryLock(c.ready())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	fewer, more, none, bench, docker, card := same, same, same, same, same, same
	fewer.Models = two[:1] // the download has taken the room for the other one
	more.Models = append(slices.Clone(two), "qwen3.8:27b-q4_K_M")
	none.models = false
	bench.workbench = false
	docker.Docker = setup.ErrStopped
	card.CardClosed = true // it has to be opened first
	for what, offered := range map[string]offer{"the same": same, "fewer": fewer, "more": more, "no models": none, "no workbench": bench, "Docker does not run": docker, "a closed graphics card": card} {
		before, agreed, yes := c.begun(offered)
		if want := what == "the same" || what == "fewer"; yes != want || agreed != want || !slices.Equal(before.Models, two) {
			t.Errorf("%s: %v, with %v", what, yes, before)
		}
	}
	// They have agreed to it, and it is begun again.
	for _, state := range []string{contract.Waiting, contract.Trouble} {
		stands(state)
		if _, agreed, yes := c.begun(same); !agreed || yes {
			t.Errorf("%s: agreed %v, on its way %v", state, agreed, yes)
		}
	}
	stands(contract.Ready)
	if _, agreed, _ := c.begun(same); agreed {
		t.Error("what is ready is not on its way")
	}
	// What goes on after a restart has it behind it, and has the Docker of this window.
	stands(contract.Getting)
	restarted := setup.Wants{Asked: time.Now(), Models: two, Workbench: true, Booted: time.Now().Add(-48 * time.Hour)}
	if err := restarted.Save(c.ready()); err != nil {
		t.Fatal(err)
	}
	before, _, yes := c.begun(same)
	if now := before.GoOn(theirDocker); !yes || !now.Booted.IsZero() || !now.Asked.Equal(restarted.Asked) || now.Docker != theirDocker || now.GoOn(setup.Found{}).Docker != theirDocker {
		t.Errorf("%v: it goes on with %+v", yes, now)
	}
}

// Whoever shuts Windows down and switches it on again has not restarted it.
func TestARestartOnWindows(t *testing.T) {
	var out bytes.Buffer
	c := standIn(t.TempDir(), &out)
	c.system, c.setup = contract.Windows, &readiness{Becomes: "restart"}
	if err := local.PrivateDir(c.root); err != nil {
		t.Fatal(err)
	}
	c.prepareWithThem(t.Context(), nil, host.Info{}, offer{workbench: true, Needs: setup.Needs{Docker: setup.ErrMissing}}, setup.Wants{Workbench: true}, "https://os.example.org")
	if !strings.Contains(out.String(), "This computer has to restart once. Do it when it suits you.\nChoose Restart for that, as Shut down is not enough.\n") {
		t.Error(out.String())
	}
}

func TestHowFarItIs(t *testing.T) {
	c := &cockpit{system: contract.Windows}
	getting := contract.Part{State: contract.Getting, Percent: 34}
	s := setup.State{Doing: "qwen3.8:27b-q4_K_M", Done: 9_300_000_000, Total: 27_610_000_000}
	virtual := contract.Part{State: contract.Unable, Why: contract.WhyVirtual}
	for _, c := range [][2]string{
		{c.part(getting, true, s), "Downloading qwen3.8:27b: 9.3 GB of 27.6 GB, 34%."},
		{c.part(getting, true, setup.State{}), "Getting ready."},
		{c.part(getting, false, s), "Getting ready."},
		{c.part(contract.Part{State: contract.Declined}, true, s), "Left out, as you asked."},
		{c.part(virtual, false, s), "Virtualization is switched off in the settings that the computer starts with, its BIOS or UEFI. Switch it on there, and run the command again."},
	} {
		if c[0] != c[1] {
			t.Errorf("%q, want %q", c[0], c[1])
		}
	}
}

func TestWhoseFleetItIs(t *testing.T) {
	for want, j := range map[string]machine.Join{
		`the fleet of Jo Baker at "Example Bakery"`: {Owner: "Jo Baker", Company: "Example Bakery"},
		`your fleet at "Example Bakery"`:            {Company: "Example Bakery"},
		"the fleet of Jo Baker":                     {Owner: "Jo Baker"},
		"your fleet":                                {},
	} {
		if got := fleetOf(j); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// The person may sit at another device than the one with their browser.
func TestAPageThatDoesNotOpen(t *testing.T) {
	m := aMac(t)
	if err := os.Mkdir(filepath.Join(m.home, "opened"), 0700); err != nil {
		t.Fatal(err)
	}
	if said := m.must("connect", m.URL); !strings.Contains(said, "The page did not open by itself. Open it on any device that has your passkey.\n") {
		t.Error(said)
	}
	m.must("remove")
}

// Their touch has added it, and then its key cannot be kept. The person is told
// which machine to take away.
func TestAKeyThatCannotBeKept(t *testing.T) {
	m := aMac(t)
	t.Setenv(standInKeys, "later")
	_, err := m.do("connect", m.URL)
	if want := `this Mac was added, but its key could not be kept. Remove "Studio Mac" on the Fleet page, press Add machine and run the command again`; err == nil || err.Error() != want {
		t.Errorf("%v\nwant %s", err, want)
	}
	if _, err := os.Lstat(m.dir()); !errors.Is(err, os.ErrNotExist) {
		t.Error("it left", m.left())
	}
}

// Whoever removed the machine on the page reads here what to do, and adds it again with
// the same command. What it has downloaded stays.
func TestAMachineThatWasRemovedOnThePage(t *testing.T) {
	m := aMac(t)
	m.must("connect", m.URL)
	m.count(func(i *instance) int { i.gone = true; return 0 })
	eventually(t, "it notices", func() bool { return strings.Contains(m.must("status"), "has removed this Mac from its fleet") })
	eventually(t, "the downloads stop", func() bool { _, alive := setup.Look(filepath.Join(m.home, folder, "setup")); return !alive })
	mark := filepath.Join(m.home, folder, "setup", "half-a-model")
	if err := os.WriteFile(mark, nil, 0600); err != nil {
		t.Fatal(err)
	}
	said := m.must("connect", m.URL)
	if !strings.Contains(said, `"Studio Mac" was removed on the Fleet page, so it is added again now.`) || !strings.Contains(said, "Approved.") || !strings.Contains(said, "  Inference  Ready.") || len(m.asked) != 2 {
		t.Error(said, len(m.asked))
	}
	if _, err := os.Lstat(mark); err != nil {
		t.Error("what it had downloaded is gone:", err)
	}
	m.must("remove")
}

// One that is paused on the page says so, stops its downloads, and goes on by itself.
func TestAMachineThatIsPausedOnThePage(t *testing.T) {
	m := aMac(t)
	m.must("connect", m.URL)
	paused := func(yes bool) { m.count(func(i *instance) int { i.paused = yes; return 0 }) }
	alive := func() bool { _, alive := setup.Look(filepath.Join(m.home, folder, "setup")); return alive }
	paused(true)
	eventually(t, "it stops", func() bool { return strings.Contains(m.must("status"), "Paused on the Fleet page") && !alive() })
	if said := m.must("connect", m.URL); !strings.Contains(said, "It goes on as soon as somebody presses Resume there.") {
		t.Error(said)
	}
	paused(false)
	eventually(t, "it goes on", func() bool { return strings.Contains(m.must("status"), "Connected") && alive() })
	m.must("remove")
}

// Whoever takes away the program alone keeps the downloads, the key and the connection,
// and the same command puts it back without a touch.
func TestTheProgramAlone(t *testing.T) {
	m := aMac(t)
	m.must("connect", m.URL)
	bin := filepath.Join(m.home, folder, "bin")
	if err := errors.Join(os.MkdirAll(bin, 0700), os.WriteFile(filepath.Join(bin, theProgram), []byte("x"), 0700)); err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(m.home, folder, "setup", "a-model")
	if err := os.WriteFile(mark, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if said := m.must("remove", "--keep-data"); !strings.Contains(said, "Its downloads and its connection stay in ~/.memql-cockpit.") {
		t.Error(said)
	}
	jobs, _ := filepath.Glob(filepath.Join(m.home, "job-*"))
	for _, left := range m.left() {
		if strings.HasSuffix(left, "/"+theProgram) {
			t.Error("a program is left:", left)
		}
	}
	if _, err := os.Lstat(mark); err != nil || len(jobs) != 0 {
		t.Error("the downloads:", err, "and what starts it:", jobs)
	}
	said := m.must("connect", m.URL)
	if !strings.Contains(said, "already connected") || strings.Contains(said, "newer MemQL Cockpit") || !strings.Contains(said, "  Inference  Ready.") || len(m.asked) != 1 {
		t.Error(said, len(m.asked))
	}
	// All of it goes even after its program is gone.
	m.must("remove", "--keep-data")
	if said := m.must("remove"); !strings.Contains(said, "MemQL Cockpit is removed.\n") || len(m.left()) != 0 {
		t.Error(said, m.left())
	}
}

// Control-C asks what was meant. Without an answer the downloads go on.
func TestControlCWhileItDownloads(t *testing.T) {
	for answer, stops := range map[string]bool{"": false, "stop": true, "Stop ": true, "none": false} {
		m := aMac(t)
		m.readiness(readiness{Program: 160_000_000, Bytes: 9_870_000_000})
		slow := filepath.Join(m.home, "slow")
		if err := os.WriteFile(slow, nil, 0600); err != nil {
			t.Fatal(err)
		}
		var said bytes.Buffer
		ctx, controlC := context.WithCancel(t.Context())
		end := make(chan error, 1)
		go func() { end <- standIn(m.home, &said).command(ctx, []string{"connect", m.URL}) }()
		eventually(t, "it downloads", func() bool {
			return m.count(func(i *instance) int { return strings.Count(strings.Join(i.offers, ""), `"percent":34`) }) > 0
		})
		file := filepath.Join(m.home, "answer")
		if answer == "none" { // nobody is at the window
			_ = os.Remove(file)
		} else if err := os.WriteFile(file, []byte(answer), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond) // it follows along by then
		controlC()
		if err := <-end; err != nil {
			t.Error(err)
		}
		if strings.Contains(said.String(), "Stopped. What was downloaded stays.") != stops || strings.Contains(said.String(), "It goes on.") == stops || local.Paused(m.dir()) != stops {
			t.Errorf("after %q: %s", answer, &said)
		}
		if err := errors.Join(os.Remove(slow), os.WriteFile(file, nil, 0600)); err != nil {
			t.Fatal(err)
		}
		if again := m.must("connect", m.URL); !strings.Contains(again, "  Inference  Ready.") || local.Paused(m.dir()) {
			t.Errorf("after %q the command again: %s", answer, again)
		}
		m.must("remove")
	}
}

func TestAStatusOfTwoConnections(t *testing.T) {
	m := aMac(t)
	m.must("connect", m.URL)
	other := filepath.Join(filepath.Dir(m.dir()), "os.example.org")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "settings.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	job, _ := os.ReadFile(filepath.Join(m.home, "job-"+filepath.Base(m.dir())))
	if err := (jobs{m.home}).Uninstall(m.dir()); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" { // where it ends once it is removed, or by force
		pid, _ := strconv.Atoi(string(job))
		end(pid, true)
	}
	var said string
	eventually(t, "it has ended", func() bool {
		said = m.must("status")
		return strings.Contains(said, "  Not running. It starts when you log in.\n")
	})
	if !strings.Contains(said, "\n\nhttps://os.example.org\n  Its settings cannot be read. To take it away: "+onAMac+" disconnect https://os.example.org\n") {
		t.Error(said)
	}
	// The program of a connection may be gone too.
	if err := os.Remove(filepath.Join(m.dir(), theProgram)); err != nil {
		t.Fatal(err)
	}
	if said := m.must("remove"); !strings.Contains(said, "Disconnected from "+m.URL) || !strings.Contains(said, "MemQL Cockpit is removed.\n") || len(m.left()) != 0 {
		t.Error(said, m.left())
	}
}

// What cannot be taken away is named, and what is busy is tried again.
func TestWhatRemoveLeaves(t *testing.T) {
	m := aMac(t)
	m.readiness(readiness{Stuck: true})
	if _, err := m.do("remove"); err == nil || !strings.HasSuffix(err.Error(), "Run remove again") {
		t.Error(err)
	}
	m.readiness(readiness{Left: []string{"qwen3.5:4b-q4_K_M"}})
	if said := m.must("remove"); !strings.Contains(said, "These stay in your own Ollama or Docker, as it did not answer or you have downloaded them yourself: qwen3.5:4b-q4_K_M\n") || !strings.Contains(said, "Docker stays on this Mac.") || !strings.Contains(said, "MemQL Cockpit is removed.\n") {
		t.Error(said)
	}
}

// Whatever an administrator's program says besides its question is for the log.
func TestAProgramAtTheWindow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("only Linux has one")
	}
	if err := attach(t.Context(), "/bin/sh", "-c", "echo fine"); err != nil {
		t.Error(err)
	}
	err := attach(t.Context(), "/bin/sh", "-c", "echo 'E: no such package'; exit 70")
	if err == nil || err.Error() != "sh: exit status 70: E: no such package" {
		t.Error(err)
	}
}

// Keep the worker stopped. Testing permission changes must never probe or
// invoke the programs installed on the test host.
type noStart struct{ jobs }

func (noStart) Install(string, string) error { return nil }

func TestAgentPermissionBelongsToOneConnection(t *testing.T) {
	m := aMac(t)
	c := standIn(m.home, &bytes.Buffer{})
	c.login = noStart{jobs{m.home}}
	on, off := true, false
	for _, step := range []struct {
		request *bool
		want    bool
	}{{nil, false}, {&on, true}, {nil, true}, {&off, false}, {nil, false}} {
		if _, err := c.connect(t.Context(), m.URL, options{agents: step.request, yes: true}); err != nil {
			t.Fatal(err)
		}
		config, err := local.Load(m.dir())
		if err != nil || config.ExtensionAgents != step.want || config.AllowBattery {
			t.Fatalf("expected agent permission %t, got %+v (%v)", step.want, config, err)
		}
	}
	if len(m.asked) != 1 {
		t.Errorf("changing agent permission required another pairing: %v", m.asked)
	}
	if _, err := m.do("connect", m.URL, "--allow-agents=maybe"); err == nil || !strings.Contains(err.Error(), "--allow-agents") {
		t.Fatal("accepted invalid permission", err)
	}
}

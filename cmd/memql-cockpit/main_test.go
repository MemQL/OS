package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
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

const onAMac = "~/.memql-cockpit/bin/memql-cockpit"

// A Mac is added, works, pauses, and leaves without a trace.
func TestFromTheCommandToTheEnd(t *testing.T) {
	m := aMac(t)
	said := m.must("connect", m.URL)
	want := []string{
		"This Mac: Apple M4 Max, 64 GB of memory, macOS 26.1",
		"  Inference  Yes. It can run AI models for your fleet.",
		"  Workbench  Yes. It can run tools in a sealed container.",
		"  - You approve this Mac with your passkey, in your browser.",
		`To add "Studio Mac" to your fleet, approve it with your passkey on this page:`,
		"  https://identity.example.test/approve?request=abc",
		"Type this number there:",
		"  012345",
		`Approved. "Studio Mac" is in the fleet of Jo Baker at "Example Bakery".`,
		"Connected, and waiting for work.",
		"  Inference  Ready.",
		"  Workbench  Ready.",
		"  ~/.memql-cockpit/bin/memql-cockpit status",
	}
	at := 0
	for _, line := range want {
		i := strings.Index(said[at:], line)
		if i < 0 {
			t.Fatalf("it does not say %q after the lines before:\n%s", line, said)
		}
		at += i
	}
	if opened, _ := os.ReadFile(filepath.Join(m.home, "opened")); string(opened) != "https://identity.example.test/approve?request=abc" {
		t.Errorf("it opened %q", opened)
	}
	if ask := m.asked[0]; ask["name"] != "Studio Mac" || ask["secret"] != nil {
		t.Error("it asked with", ask)
	}
	if wants, _ := setup.Agreed(filepath.Join(m.home, folder, "setup")); wants.Docker != theirDocker {
		t.Errorf("the program in the background is to look for %+v", wants.Docker)
	}
	// The key is where the stand-in keeps keys, and nowhere else.
	for _, name := range []string{"settings.json", "state"} {
		if b, err := local.Read(m.dir(), name); err != nil || strings.Contains(string(b), machineKey) {
			t.Errorf("%s: %s %v", name, b, err)
		}
	}
	if strings.Contains(said, machineKey) {
		t.Error("it shows the key")
	}
	offers := func(i *instance) int { return len(i.offers) }
	eventually(t, "it asks for work", func() bool { return m.count(offers) > 1 })

	status := m.must("status")
	for _, line := range []string{m.URL, `"Studio Mac" in the fleet of Jo Baker at "Example Bakery"`, "Connected, and waiting for work.", "small:4b", "\nThis Mac\n  Inference  Ready.\n  Workbench  Ready.\n"} {
		if !strings.Contains(status, line) {
			t.Errorf("the status lacks %q:\n%s", line, status)
		}
	}
	// Once more does no harm and asks nobody.
	if again := m.must("connect", m.URL+"/"); !strings.Contains(again, "already connected") || strings.Contains(again, "This is what happens now") || !strings.Contains(again, "  Workbench  Ready.") || len(m.asked) != 1 {
		t.Errorf("a second time: %s, asked %d times", again, len(m.asked))
	}

	m.must("pause")
	eventually(t, "it signs off", func() bool { return m.count(func(i *instance) int { return i.byes }) == 1 })
	if status := m.must("status"); !strings.Contains(status, "Paused.") {
		t.Error("paused:", status)
	}
	if again := m.must("connect", m.URL); !strings.Contains(again, "It was paused here, and goes on now.") || !strings.Contains(again, "  Inference  Ready.") {
		t.Error("connected while it is paused:", again)
	}
	m.must("pause")
	m.must("resume")
	before := m.count(offers)
	eventually(t, "it asks for work again", func() bool { return m.count(offers) > before })

	said = m.must("disconnect", m.URL)
	if !strings.Contains(said, "Disconnected from "+m.URL) || !strings.Contains(said, `Remove "Studio Mac" on the Fleet page`) {
		t.Error(said)
	}
	if _, err := os.Lstat(m.dir()); !os.IsNotExist(err) {
		t.Error("its folder is still there", m.left())
	}
	if jobs, _ := filepath.Glob(filepath.Join(m.home, "job-*")); len(jobs) != 0 {
		t.Error("its login job is still there", jobs)
	}
	if _, err := m.do("disconnect", m.URL); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Error("twice:", err)
	}
	if status := m.must("status"); status != "This Mac is in no fleet.\n" {
		t.Error(status)
	}
}

// Whatever ends a request without a machine leaves nothing here, and says what
// to do.
func TestARequestThatAddsNothing(t *testing.T) {
	for state, says := range map[string]string{
		"declined": "it was declined on the page, or a wrong number was typed there five times. To try again, run the command again. Nothing was added",
		// Also what a Mac hears that was added and never got the answer with its key.
		"ended":        "the time to approve is over. Press Add machine on the Fleet page and run the command again. If this Mac is in the list there already, remove it first",
		"not_expected": "you had not pressed Add machine before you ran this command, or another machine used it. If you have pressed it since, run the command again. If not, press Add machine on the Fleet page first. Nothing was added",
		"not_allowed":  "your role may not have machines",
	} {
		m := aMac(t)
		m.approve = func(int) string { return `{"state":"` + state + `"}` }
		said, err := m.do("connect", m.URL)
		if err == nil || !strings.HasPrefix(err.Error(), says) || strings.Contains(said, "Approved") || state == "ended" && err.Error() != says {
			t.Errorf("%s: %v\n%s", state, err, said)
		}
		if left := m.left(); !slices.Equal(left, []string{folder, folder + "/instances", folder + "/lock"}) {
			t.Errorf("%s left %q", state, left)
		}
	}
}

// Where nobody can approve, no page is opened that is not there.
func TestAddingIsNotSwitchedOn(t *testing.T) {
	m := aMac(t)
	m.refuses = 501
	said, err := m.do("connect", m.URL)
	if err == nil || err.Error() != "Adding a machine is not switched on at "+m.site()+". Ask whoever runs it to switch it on. Nothing was added." || strings.Contains(said, "on this page") {
		t.Errorf("%v\n%s", err, said)
	}
	if _, err := os.Stat(filepath.Join(m.home, "opened")); err == nil {
		t.Error("a page was opened")
	}
}

// When asking fails the program ends, and says so. It does not say that it waits.
func TestWhenAskingFails(t *testing.T) {
	for status, says := range map[int]string{
		429: "Too many machines are asking right now. Wait a minute and run the command again. Nothing was added.",
		503: "%s does not answer. Check your connection and run the command again. Nothing was added.",
		401: "%s cannot add this Mac this way yet. Ask whoever runs it to update it. Nothing was added.",
		404: "%s cannot add this Mac this way yet. Ask whoever runs it to update it. Nothing was added.",
	} {
		m := aMac(t)
		m.refuses = status
		_, err := m.do("connect", m.URL)
		if err == nil || sentence(err) != strings.ReplaceAll(says, "%s", m.site()) {
			t.Errorf("%d: %v", status, err)
		}
	}
	// Nobody is there at all.
	m := aMac(t)
	m.Server.Close()
	if _, err := m.do("connect", m.URL); err == nil || sentence(err) != m.site()+" does not answer. Check your connection and run the command again. Nothing was added." {
		t.Error(err)
	}
}

// While an instance is being updated an old node answers now and then, and knows
// nothing of the request. The person may have approved already, so this Mac goes
// on asking until the time is over.
func TestItWaitsThroughAnUpdate(t *testing.T) {
	m := aMac(t)
	m.missed = 4
	if said := m.must("connect", m.URL); !strings.Contains(said, "Approved.") {
		t.Error(said)
	}
	m.must("remove")

	m = aMac(t)
	m.missed, m.lasts = 1000, -2*time.Minute
	_, err := m.do("connect", m.URL)
	if err == nil || !strings.HasPrefix(err.Error(), m.site()+" gave no answer until the time to approve was over") {
		t.Error(err)
	}
}

// What cannot be done on this Mac is found before anybody is asked. Otherwise the
// page has a machine that no Mac is.
func TestALockedKeychainIsFoundBeforeAnybodyIsAsked(t *testing.T) {
	m := aMac(t)
	t.Setenv(standInKeys, "all")
	_, err := m.do("connect", m.URL)
	if err == nil || !strings.Contains(err.Error(), "your Keychain is locked, or does not take a key") || len(m.asked) != 0 {
		t.Error(err, m.asked)
	}
	if left := m.left(); !slices.Equal(left, []string{folder, folder + "/instances", folder + "/lock"}) {
		t.Errorf("left %q", left)
	}
}

// Whoever adds a machine while other programs use its memory reads that this is
// what it waits for.
func TestAModelThatDoesNotFitRightNow(t *testing.T) {
	m := aMac(t)
	m.models = strings.Replace(smallModel, "3000000000", "60000000000", 1)
	const waits = "  Inference  Other programs use its memory right now. It works again once enough is free.\n  Workbench  Ready.\n"
	if said := m.must("connect", m.URL); !strings.Contains(said, "\nConnected.\n"+waits) {
		t.Error(said)
	}
	if said := m.must("status"); !strings.Contains(said, "\n  Connected.\n\nThis Mac\n"+waits) {
		t.Error(said)
	}
	m.must("remove")

	// One that works with its small model, while a larger one waits.
	m = aMac(t)
	m.models = smallModel + "," + strings.NewReplacer("small:4b", "large:70b", "3000000000", "45000000000", "aaaaaaaa", "bbbbbbbb").Replace(smallModel)
	m.must("connect", m.URL)
	want := "\n  Connected, and waiting for work.\n  Models that passed the test: small:4b\n\nThis Mac\n" +
		"  Inference  Ready. Other programs use much of its memory right now, so its larger models wait until enough of it is free.\n  Workbench  Ready.\n"
	eventually(t, "the larger one waits", func() bool { return strings.Contains(m.must("status"), want) })
	m.must("remove")

	// Its Ollama has ended, and starts again within a minute.
	m = aMac(t)
	m.must("connect", m.URL)
	m.mu.Lock()
	m.models = "nobody answers"
	m.mu.Unlock()
	want = "\n  Connected.\n  Models that passed the test: small:4b\n\nThis Mac\n  Inference  Getting ready.\n  Workbench  Ready.\n"
	eventually(t, "its Ollama starts again", func() bool { return strings.Contains(m.must("status"), want) })
	m.must("remove")
}

// Settings that cannot be read say neither which machine this is nor what its
// key is called. The connection is taken away all the same, with the program that
// works for it, and the person hears what is left to do.
func TestADamagedConnectionCanBeTakenAway(t *testing.T) {
	for word, args := range map[string]func(*mac) []string{
		"disconnect": func(m *mac) []string { return []string{"disconnect", m.URL} },
		"remove":     func(*mac) []string { return []string{"remove"} },
		"connect":    func(m *mac) []string { return []string{"connect", m.URL} },
	} {
		m := aMac(t)
		m.must("connect", m.URL)
		job := filepath.Join(m.home, "job-"+filepath.Base(m.dir()))
		before, _ := os.ReadFile(job)
		settings := filepath.Join(m.dir(), "settings.json")
		if err := os.Chmod(settings, 0644); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "windows" { // where that says nothing
			if err := os.WriteFile(settings, []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if said := m.must("status"); !strings.Contains(said, m.URL) || !strings.Contains(said, "Its settings cannot be read. To take it away: "+onAMac+" disconnect "+m.URL) {
			t.Error("the status:", said)
		}
		said := m.must(args(m)...)
		if !strings.Contains(said, "The connection with "+m.URL+" was damaged, and is deleted.") || !strings.Contains(said, "Remove this Mac on the Fleet page") {
			t.Errorf("%s: %s", word, said)
		}
		pid, _ := strconv.Atoi(string(before))
		eventually(t, "the old program ends", func() bool { return !runs(pid) })
		after, _ := os.ReadFile(job)
		if word == "connect" {
			if len(after) == 0 || string(after) == string(before) || !strings.Contains(said, "Approved.") {
				t.Errorf("job %s, then %s\n%s", before, after, said)
			}
			m.must("remove")
		} else if len(after) != 0 {
			t.Errorf("%s left the login job", word)
		}
		if _, err := os.Lstat(m.dir()); !os.IsNotExist(err) {
			t.Errorf("%s left %q", word, m.left())
		}
	}
}

// A download that was killed leaves a folder of the installer's own, and on Windows
// a program that was replaced while it ran stays beside the new one.
func TestRemoveTakesWhatTheInstallerLeft(t *testing.T) {
	m := aMac(t)
	for _, left := range []string{".download.Ab12Cd", "bin"} {
		if err := os.MkdirAll(filepath.Join(m.home, folder, left), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(m.home, folder, "bin", "0a1b2c3d.old.exe"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	if said := m.must("remove"); !strings.Contains(said, "MemQL Cockpit is removed.\n") || len(m.left()) != 0 {
		t.Error(said, m.left())
	}
}

// The code that this program shares with memql-fleet speaks to its people. Ours
// read a sentence of ours.
func TestSharedErrorsAreSaidInItsOwnWords(t *testing.T) {
	for _, err := range []error{local.ErrPrivate, local.ErrRunning, local.ErrAtWork, local.ErrKeyRead, local.ErrKeyDelete, host.ErrLogin, host.ErrConflict} {
		if says := sentence(err); strings.Contains(says, "Fleet") || strings.EqualFold(strings.TrimSuffix(says, "."), err.Error()) || !strings.HasSuffix(says, ".") {
			t.Errorf("%v becomes %q", err, says)
		}
	}
	m := aMac(t)
	m.must("connect", m.URL)
	if err := os.WriteFile(filepath.Join(m.dir(), "key"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.do("disconnect", m.URL); err == nil || !strings.Contains(err.Error(), "your Keychain") {
		t.Error(err)
	}
	if said, err := m.do("remove"); err == nil || !strings.Contains(said, "your Keychain") || strings.Contains(said+err.Error(), "Local settings") {
		t.Error(said, err)
	}
}

// The person may have chosen a name on the page. From then on this Mac goes by
// it here too, so that they find it there.
func TestTheNameThatWasChosenOnThePage(t *testing.T) {
	m := aMac(t)
	m.approve = func(int) string {
		return strings.Replace(addedAnswer, `"company"`, `"name":"Jo's “desk”","company"`, 1)
	}
	said := m.must("connect", m.URL)
	if !strings.Contains(said, `To add "Studio Mac" to your fleet`) || !strings.Contains(said, `Approved. "Jo's desk" is in the fleet of Jo Baker`) {
		t.Error(said)
	}
	if said := m.must("status"); !strings.Contains(said, `"Jo's desk" in the fleet`) {
		t.Error(said)
	}
	if said := m.must("remove"); !strings.Contains(said, `Remove "Jo's desk" on the Fleet page`) {
		t.Error(said)
	}
}

// Control-C while the person has not approved adds nothing and leaves nothing.
// Once the instance has added the Mac, stopping would leave a machine on the page
// that no Mac is, so what has begun is finished.
func TestControlCWhileItWaits(t *testing.T) {
	for name, c := range map[string]struct {
		answer string
		stays  bool
		says   string
	}{
		"nobody has approved":      {`{"state":"waiting"}`, false, "stopped. Nothing was added"},
		"the answer is on its way": {addedAnswer, true, ""},
		// It may have been the one with the key.
		"an answer broke off": {addedAnswer[:20], false, "stopped. If this Mac is in the list on the Fleet page, remove it there"},
	} {
		t.Run(name, func(t *testing.T) {
			m := aMac(t)
			ctx, controlC := context.WithCancel(t.Context())
			defer controlC()
			m.approve = func(int) string { controlC(); return c.answer }
			var out bytes.Buffer
			err := standIn(m.home, &out).command(ctx, []string{"connect", m.URL})
			_, kept := os.Stat(filepath.Join(m.dir(), "settings.json"))
			if (err == nil) != c.stays || (kept == nil) != c.stays {
				t.Fatalf("%v, kept: %v\n%s", err, kept, out.String())
			}
			if !c.stays && (err.Error() != c.says || slices.ContainsFunc(m.left(), func(f string) bool { return strings.Contains(f, "instances/") })) {
				t.Error(err, m.left())
			}
		})
	}
}

// readiness sets what the machine of a test can do and lacks.
func (m *mac) readiness(r readiness) {
	m.t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		m.t.Fatal(err)
	}
	m.t.Setenv(standInSetup, string(b))
}

// A machine that cannot run models is a workbench, and says why it is no more.
func TestAMachineThatIsOnlyAWorkbench(t *testing.T) {
	m := aMac(t)
	m.readiness(readiness{NoModels: contract.WhyMemory})
	said := m.must("connect", m.URL)
	for _, line := range []string{"  Inference  No. Models need a Mac with 16 GB of memory.\n  Workbench  Yes.", "Connected.\n  Inference  Models need a Mac with 16 GB of memory.\n  Workbench  Ready.\n"} {
		if !strings.Contains(said, line) {
			t.Errorf("it lacks %q:\n%s", line, said)
		}
	}
	eventually(t, "the instance hears what it is", func() bool {
		return m.count(func(i *instance) int {
			return strings.Count(strings.Join(i.offers, ""), `"models":[],"state":"ready"`) + strings.Count(strings.Join(i.offers, ""), `{"state":"unable","why":"memory"}`)
		}) > 1
	})
	m.must("remove")
}

func TestAMachineThatIsOfNoUse(t *testing.T) {
	for _, c := range []struct {
		r    readiness
		args []string
		says string
	}{
		{readiness{NoModels: contract.WhyChip, NoWorkbench: contract.WhyMemory}, nil, "this Mac can do neither, so it is of no use to a fleet. Nothing was changed"},
		{readiness{}, []string{"--no-models", "--no-workbench"}, "that leaves nothing for it to do. Nothing was changed"},
		{readiness{NoModels: contract.WhyChip}, []string{"--no-workbench"}, "that leaves nothing for it to do. Nothing was changed"},
	} {
		m := aMac(t)
		m.readiness(c.r)
		if said, err := m.do(append([]string{"connect", m.URL}, c.args...)...); err == nil || err.Error() != c.says || len(m.asked) != 0 {
			t.Errorf("%v\n%s", err, said)
		}
	}
}

// What happens is said before it does, with its size, and only then the person
// agrees.
func TestItSaysWhatHappensAndAsks(t *testing.T) {
	m := aMac(t)
	m.readiness(readiness{NoDocker: true, Program: 160_000_000, Bytes: 9_870_000_000})
	answer := filepath.Join(m.home, "answer")
	for says, problem := range map[string]string{"no": "stopped. Nothing was added", "what?": "stopped. Nothing was added", "": "it cannot ask you here"} {
		if err := os.WriteFile(answer, []byte(says), 0600); err != nil {
			t.Fatal(err)
		}
		if says == "" {
			_ = os.Remove(answer)
		}
		if _, err := m.do("connect", m.URL); err == nil || !strings.HasPrefix(err.Error(), problem) || len(m.asked) != 0 {
			t.Errorf("%q: %v", says, err)
		}
	}
	// Nobody has to be there with --yes.
	said := m.must("connect", m.URL, "--yes")
	for _, line := range []string{
		"  - Ollama is downloaded, the program that runs the models (160 MB).\n",
		"  - The AI models that fit this Mac are downloaded: qwen3.5:4b and qwen3.5:9b (9.9 GB).\n",
		"  - Docker Desktop is installed, which holds the workbench (about 620 MB).\n",
		"companies with fewer than 250 people and less than $10 million a year",
		"  - The downloads go on in the background, and 96.6 GB are free.\n",
		"Installing Docker Desktop.\nDocker runs.\n",
		"  Workbench  Ready.\n",
	} {
		if !strings.Contains(said, line) {
			t.Errorf("it lacks %q:\n%s", line, said)
		}
	}
	m.must("remove")

	// What the person leaves out is not installed.
	m = aMac(t)
	m.readiness(readiness{NoDocker: true})
	if said := m.must("connect", m.URL, "--no-workbench"); strings.Contains(said, "Docker") || strings.Count(said, "Workbench  Left out, as you asked.") != 2 {
		t.Error(said)
	}
	// Neither are the models, even where the person has an Ollama with one.
	if said := m.must("connect", m.URL, "--no-models"); !strings.Contains(said, "Docker runs.") || !strings.Contains(said, "\n  Inference  Left out, as you asked.\n  Workbench  Ready.\n") {
		t.Error(said)
	}
	before := m.count(func(i *instance) int { i.offers = nil; return 0 })
	eventually(t, "the instance hears of it", func() bool { return m.count(func(i *instance) int { return len(i.offers) }) > before+1 })
	m.count(func(i *instance) int {
		if last := i.offers[len(i.offers)-1]; !strings.Contains(last, `"models":{"state":"declined"}`) || strings.Contains(last, "small:4b") {
			t.Error("it offers", last)
		}
		return 0
	})
	// They run it again without that, and it goes on from there.
	if said := m.must("connect", m.URL); !strings.Contains(said, "Connected, and waiting for work.\n  Inference  Ready.\n  Workbench  Ready.\n") || len(m.asked) != 1 {
		t.Error(said)
	}
	m.must("remove")
}

// Whatever becomes of Docker, the machine is added and the rest goes on.
func TestDockerThatIsNotThereYet(t *testing.T) {
	m := aMac(t)
	m.readiness(readiness{NoDocker: true, Becomes: "advice"})
	said := m.must("connect", m.URL)
	if !strings.Contains(said, "Only an administrator of this Mac can install Docker Desktop.\n") || !strings.Contains(said, "  Workbench  There is no Docker yet that it may use. Run the command again, and it helps with that.\n") {
		t.Error(said)
	}
	if strings.Contains(said, "gets ready now") {
		t.Error("nothing more comes by itself:", said)
	}
	m.readiness(readiness{NoDocker: true, Becomes: "restart"})
	if said := m.must("connect", m.URL); !strings.Contains(said, "This Mac has to restart once. Do it when it suits you.\nThe rest follows by itself.\n") {
		t.Error(said)
	}
	m.must("remove")
}

// No model comes to a machine before its graphics card is open to it, however much there
// is to download.
func TestAGraphicsCardThatStaysClosed(t *testing.T) {
	m := aMac(t)
	m.readiness(readiness{CardClosed: true, Program: 1_757_300_000, Bytes: 9_870_000_000})
	said := m.must("connect", m.URL)
	if !strings.Contains(said, "  - Your programs get to use the graphics card. That takes the administrator's password, and a restart.\n") || !strings.Contains(said, "Only an administrator can open the graphics card.\n") {
		t.Error(said)
	}
	if strings.Contains(said, "gets ready now") || strings.Contains(said, "  Inference  Ready.") {
		t.Error("it is not on its way:", said)
	}
	m.must("remove")
}

// Some servers stop whatever a person has started when they log out. Whoever adds one
// hears of it, and what helps, until it is so.
func TestAServerThatStopsWithThem(t *testing.T) {
	m := aMac(t)
	note := filepath.Join(m.home, "stay")
	if err := os.WriteFile(note, []byte("sudo loginctl enable-linger jo"), 0600); err != nil {
		t.Fatal(err)
	}
	const says = "When you log out, it stops until you are back. An administrator can change that:\n  sudo loginctl enable-linger jo\n"
	for range 2 {
		if said := m.must("connect", m.URL); !strings.Contains(said, says) {
			t.Error(said)
		}
	}
	if err := os.Remove(note); err != nil {
		t.Fatal(err)
	}
	if said := m.must("connect", m.URL); strings.Contains(said, "log out") {
		t.Error(said)
	}
	m.must("remove")
}

// Where a system can have a window go on after the restart, it does so for a
// connection that is still there.
func TestTheWindowAfterARestart(t *testing.T) {
	m := aMac(t)
	window := filepath.Join(m.home, "next", "window")
	if err := os.Mkdir(filepath.Dir(window), 0700); err != nil {
		t.Fatal(err)
	}
	m.readiness(readiness{NoDocker: true, Becomes: "restart"})
	if said := m.must("connect", m.URL); !strings.Contains(said, "This Mac has to restart once. Do it when it suits you.\nA window opens after that, and goes on by itself.\n") {
		t.Error(said)
	}
	opens := func() string {
		b, _ := os.ReadFile(window)
		return string(b)
	}
	if got := opens(); got != m.URL {
		t.Errorf("it opens for %q", got)
	}
	// It goes on with what they asked for, and not with what they did not want. Whoever
	// has decided otherwise since has nothing that opens.
	for _, c := range [][2]string{{"--no-models", m.URL + " --no-models"}, {"--no-workbench", ""}, {"--yes", m.URL}} {
		if said := m.must("connect", m.URL, c[0]); opens() != c[1] {
			t.Errorf("%s: it opens for %q\n%s", c[0], opens(), said)
		}
	}
	m.must("disconnect", m.URL)
	if _, err := os.Lstat(window); !os.IsNotExist(err) {
		t.Error("it still opens", err)
	}
	m.must("remove")
}

// What nobody expected is told to the instance, and the person sees nothing of it
// but the reference. It holds nothing of where their files are.
func TestTroubleLeadsToAReference(t *testing.T) {
	m := aMac(t)
	m.readiness(readiness{NoDocker: true, Becomes: "broken"})
	said := m.must("connect", m.URL)
	if !strings.Contains(said, "Something went wrong on this Mac.\nContact an administrator of "+m.site()+" with this reference:\n  "+aReference+"\nThe rest goes on.\n") || strings.Contains(said, "hdiutil") || strings.Contains(said, "Nothing was added") {
		t.Error(said)
	}
	want := `Bearer ` + machineKey + ` {"step":"docker","system":"mac","chip":"Apple M4 Max","release":"macOS 26.1","version":"` + machine.Version + `","detail":"hdiutil: exit status 1: ~/x is no image"}`
	if len(m.trouble) != 1 || m.trouble[0] != want {
		t.Errorf("the instance heard %q\nwant %q", m.trouble, want)
	}
	if b, err := local.Read(filepath.Join(m.home, folder), "log"); err != nil || !strings.HasSuffix(string(b), " docker "+aReference+" hdiutil: exit status 1: ~/x is no image\n") {
		t.Errorf("the log has %q %v", b, err)
	}
	// The same once more is the same trouble.
	if said := m.must("connect", m.URL); !strings.Contains(said, aReference) || len(m.trouble) != 1 {
		t.Errorf("%q\n%s", m.trouble, said)
	}
	m.must("remove")

	// An instance that cannot be told.
	m = aMac(t)
	m.older = true
	m.readiness(readiness{NoDocker: true, Becomes: "broken"})
	if said := m.must("connect", m.URL); !strings.Contains(said, m.site()+" could not be told of it. What happened is written in "+filepath.Join("~", folder, "log")+"\n") {
		t.Error(said)
	}
	m.must("remove")
}

// Whoever runs the command again, as no model answered, has them tested at once.
func TestAnotherRunTestsTheModelsAgain(t *testing.T) {
	m := aMac(t)
	m.models, m.mute = strings.Replace(smallModel, "small:4b", "qwen3.5:4b-q4_K_M", 1), true
	m.holds = time.Second // so the program in the background learns of it only a moment later
	const wrong = "  Inference  Something went wrong. It tries again by itself. If it stays so, contact an administrator with this reference: " + aReference + "\n  Workbench  Ready.\n"
	for range 2 {
		if said := m.must("connect", m.URL); !strings.Contains(said, "\nConnected.\n"+wrong) {
			t.Error(said)
		}
	}
	m.count(func(*instance) int { m.mute = false; return 0 })
	if said := m.must("status"); !strings.Contains(said, wrong) {
		t.Error("it was tested again unasked:", said)
	}
	if said := m.must("connect", m.URL); !strings.Contains(said, "\nConnected, and waiting for work.\n  Inference  Ready.\n") {
		t.Error(said)
	}
	m.must("remove")

	// What they have for something else is no trouble, and nobody waits for it.
	m = aMac(t)
	m.mute = true
	if said := m.must("connect", m.URL); !strings.Contains(said, "\nConnected.\n  Inference  Left out, as you asked.\n  Workbench  Ready.\n") {
		t.Error(said)
	}
	m.must("remove")
}

// What goes wrong in the background has a reference too, where the person looks.
func TestTroubleInTheBackground(t *testing.T) {
	m := aMac(t)
	m.readiness(readiness{Broken: "the model is broken"})
	want := "  Inference  Something went wrong. It tries again by itself. If it stays so, contact an administrator with this reference: " + aReference + "\n"
	if said := m.must("connect", m.URL); !strings.Contains(said, want) {
		t.Error(said)
	}
	if said := m.must("status"); !strings.Contains(said, want) || m.count(func(i *instance) int { return len(i.trouble) }) != 1 {
		t.Error(said, m.trouble)
	}
	m.must("remove")
}

// A connection of an older program gets this one, with the same key.
func TestARunWithANewerProgram(t *testing.T) {
	m := aMac(t)
	m.must("connect", m.URL)
	program := filepath.Join(m.dir(), theProgram)
	newer, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	job, _ := os.ReadFile(filepath.Join(m.home, "job-"+filepath.Base(m.dir())))
	if err := errors.Join(os.Rename(program, filepath.Join(m.home, "running")), os.WriteFile(program, append(slices.Clone(newer), "older"...), 0700)); err != nil {
		t.Fatal(err)
	}
	before := m.count(func(i *instance) int { return len(i.offers) })
	said := m.must("connect", m.URL)
	now, _ := os.ReadFile(program)
	after, _ := os.ReadFile(filepath.Join(m.home, "job-"+filepath.Base(m.dir())))
	if !strings.Contains(said, "The connection gets the newer MemQL Cockpit.") || !strings.Contains(said, "  Workbench  Ready.") || !bytes.Equal(now, newer) || bytes.Equal(job, after) || len(m.asked) != 1 {
		t.Errorf("job %s, then %s\n%s", job, after, said)
	}
	eventually(t, "it works with its key", func() bool { return m.count(func(i *instance) int { return len(i.offers) }) > before })
	if left, _ := filepath.Glob(program + ".*"); len(left) != 0 {
		t.Error("it left", left)
	}
	if said := m.must("connect", m.URL); strings.Contains(said, "newer") {
		t.Error("again:", said)
	}
	m.must("remove")
}

// stuck are login jobs of a system that says no when the program has ended already.
type stuck struct{ jobs }

func (s stuck) Uninstall(dir string) error {
	for _ = s.jobs.Uninstall(dir); local.Locked(dir); {
		time.Sleep(20 * time.Millisecond)
	}
	return host.ErrLogin
}

// A change that does not work out leaves the connection as it was, and at work.
func TestAChangeThatFails(t *testing.T) {
	m := aMac(t)
	m.must("connect", m.URL)
	program := filepath.Join(m.dir(), theProgram)
	before, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	broken, held := filepath.Join(m.home, "broken"), filepath.Join(m.home, "held")
	// The second one leaves a folder in its place, which no file can replace.
	if err := errors.Join(os.WriteFile(broken, []byte("this is no program"), 0700), os.WriteFile(held, []byte("#!/bin/sh\nrm \"$0\"\nmkdir -p \"$0/x\"\nexit 3\n"), 0700)); err != nil {
		t.Fatal(err)
	}
	for what, c := range map[string]struct {
		change       func(*cockpit)
		option, says string
	}{
		"a newer program that does not start":        {func(c *cockpit) { c.self = broken }, "--yes", "with this reference:\n  " + aReference},
		"a newer program that cannot be overwritten": {func(c *cockpit) { c.self = held }, "--yes", "with this reference:\n  " + aReference},
		"a login job that does not go":               {func(c *cockpit) { c.login = stuck{jobs{m.home}} }, "--allow-battery", "could not be changed"},
	} {
		t.Run(what, func(t *testing.T) {
			if runtime.GOOS == "windows" && strings.HasSuffix(what, "overwritten") {
				t.Skip("it is a script")
			}
			var out bytes.Buffer
			with := standIn(m.home, &out)
			c.change(with)
			err := with.command(t.Context(), []string{"connect", m.URL, c.option})
			if err == nil || !strings.Contains(sentence(err), c.says) {
				t.Errorf("%v\n%s", err, &out)
			}
			if now, err := os.ReadFile(program); err != nil || !bytes.Equal(now, before) {
				t.Error("its program is another one", len(now), err)
			}
			if left, _ := filepath.Glob(program + ".*"); len(left) != 0 {
				t.Error("it left", left)
			}
			offers := m.count(func(i *instance) int { return len(i.offers) })
			eventually(t, "it works again, with its key", func() bool { return m.count(func(i *instance) int { return len(i.offers) }) > offers+1 })
			if now, err := local.Load(m.dir()); err != nil || now.AllowBattery {
				t.Error(now, err)
			}
		})
	}
	m.must("remove")
}

// Nothing may put the older program back, as while a virus scanner looks into the one
// in its place. Then it stays beside it, and the next run brings the connection back,
// also with a newer one that is refused again.
func TestAChangeThatCannotBeTakenBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the program that holds its place is a script")
	}
	m := aMac(t)
	m.must("connect", m.URL)
	program := filepath.Join(m.dir(), theProgram)
	before, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	broken, held, none := filepath.Join(m.home, "broken"), filepath.Join(m.home, "held"), []byte("this is no program")
	if err := errors.Join(os.WriteFile(broken, none, 0700), os.WriteFile(held, []byte("#!/bin/sh\nrm \"$0\"\nmkdir -p \"$0/x\" \"$0.new/x\"\nexit 3\n"), 0700)); err != nil {
		t.Fatal(err)
	}
	with := func(newer string) error {
		c := standIn(m.home, io.Discard)
		if newer != "" {
			c.self = newer
		}
		return c.command(t.Context(), []string{"connect", m.URL, "--yes"})
	}
	for _, next := range []string{"", broken} {
		if with(held) == nil {
			t.Error("it says that all is well")
		}
		if now, err := os.ReadFile(program + ".old"); err != nil || !bytes.Equal(now, before) {
			t.Fatal("the program that worked is gone", err)
		}
		if err := errors.Join(os.RemoveAll(program), os.WriteFile(program, none, 0700)); err != nil {
			t.Fatal(err)
		}
		offers := m.count(func(i *instance) int { return len(i.offers) })
		if err := with(next); (err == nil) != (next == "") {
			t.Error(next, err)
		}
		if now, err := os.ReadFile(program); err != nil || !bytes.Equal(now, before) {
			t.Error("its program is another one", len(now), err)
		}
		if left, _ := filepath.Glob(program + ".*"); len(left) != 0 || len(m.asked) != 1 {
			t.Error("it left", left, m.asked)
		}
		eventually(t, "it works again, with its key", func() bool { return m.count(func(i *instance) int { return len(i.offers) }) > offers+1 })
	}
	m.must("remove")
}

// A new Keychain holds no key, and Windows opens none any more after somebody else has
// set a new password. Only a new approval helps then.
func TestAConnectionWithoutItsKey(t *testing.T) {
	m := aMac(t)
	m.must("connect", m.URL)
	m.turnedOff()
	if err := os.Remove(filepath.Join(m.dir(), "key")); err != nil {
		t.Fatal(err)
	}
	if said := m.must("status"); !strings.Contains(said, "  Its key is gone. Press Add machine on the Fleet page and run the command again.") {
		t.Error("the status:", said)
	}
	said := m.must("connect", m.URL)
	if !strings.Contains(said, "The connection with "+m.URL+" was damaged, and is deleted.") || !strings.Contains(said, "Approved.") || !strings.Contains(said, "  Workbench  Ready.") || len(m.asked) != 2 {
		t.Error(said)
	}
	m.must("remove")
}

// Control-C does not end a removal half-way: what was fetched into the person's own Ollama
// and Docker is known only until then.
func TestControlCWhileItIsRemoved(t *testing.T) {
	m := aMac(t)
	m.must("connect", m.URL)
	var out bytes.Buffer
	c := standIn(m.home, &out)
	ctx, controlC := context.WithCancel(t.Context())
	c.next = func(string, bool, ...string) error { controlC(); return nil } // it is the first thing that goes
	if err := c.command(ctx, []string{"remove"}); err != nil || ctx.Err() == nil || !strings.Contains(out.String(), "MemQL Cockpit is removed.\n") || strings.Contains(out.String(), "These stay") || len(m.left()) != 0 {
		t.Errorf("%v, stopped: %v, it left %v\n%s", err, ctx.Err(), m.left(), &out)
	}
}

// Such a connection goes only when the person agrees to a new one, and not where none can
// be made: then its key may well be in order.
func TestAConnectionIsNotDeletedUnasked(t *testing.T) {
	m := aMac(t)
	m.must("connect", m.URL)
	kept := func(what string) {
		t.Helper()
		if _, err := local.Load(m.dir()); err != nil || len(m.asked) != 1 {
			t.Errorf("%s: %v, asked %d times", what, err, len(m.asked))
		}
		if left, _ := filepath.Glob(filepath.Join(m.home, folder, "instances", "*")); len(left) != 1 {
			t.Errorf("%s: it left %q", what, left)
		}
	}
	t.Setenv(standInKeys, "far")
	_, err := m.do("connect", m.URL, "--yes")
	if want := "the connection with " + m.site() + " cannot be used from here. Run the command on this Mac itself, in a window of its own. Nothing was changed"; err == nil || err.Error() != want {
		t.Errorf("%v\nwant %s", err, want)
	}
	kept("a window that opens no key")
	os.Unsetenv(standInKeys)
	if err := errors.Join(os.Remove(filepath.Join(m.dir(), "key")), os.WriteFile(filepath.Join(m.home, "answer"), []byte("no"), 0600)); err != nil {
		t.Fatal(err)
	}
	said, err := m.do("connect", m.URL)
	if err == nil || err.Error() != errStopped.Error() || !strings.Contains(said, "The connection with "+m.site()+" is damaged, and has to be made anew.\n") || !strings.Contains(said, "- You approve this Mac with your passkey") {
		t.Errorf("%v\n%s", err, said)
	}
	kept("somebody who said no")
	m.must("remove")
}

// The released program does not get a machine ready. Where the newer one may not have its
// key, nothing gets ready then, so nobody is told that it does.
func TestAnOlderProgramThatStays(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the older program is a script")
	}
	m := aMac(t)
	m.must("connect", m.URL)
	program := filepath.Join(m.dir(), theProgram)
	newer, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := setup.Agreed(filepath.Join(m.home, folder, "setup"))
	released := []byte("#!/bin/sh\necho 'MemQL Cockpit connects this Mac' >&2\nexit 1\n")
	for what, c := range map[string]struct {
		program []byte
		keys    noKeys
		says    string
		how     string
	}{
		"one that does":       {append(slices.Clone(newer), "older"...), noKeys{}, "", "so the older one goes on working."},
		"one that knows less": {released, noKeys{}, "the older one cannot get this Mac ready, and the newer one may not use the key. Nothing was changed. Run the command again, and allow it", ""},
		"one whose key is gone": {released, noKeys{far: true}, "nothing was changed",
			"The key of this connection is gone, so it has to be made anew. Disconnect it, and run the command again:\n  ~/.memql-cockpit/bin/memql-cockpit disconnect " + m.URL + "\n"},
	} {
		if err := errors.Join(os.Remove(program), os.WriteFile(program, c.program, 0700)); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		with := standIn(m.home, &out)
		with.keys = func(string) local.Vault { return c.keys }
		err := with.command(t.Context(), []string{"connect", m.URL, "--yes"})
		if c.says != "" && (err == nil || err.Error() != c.says) || c.says == "" && err != nil || !strings.Contains(out.String(), c.how) {
			t.Errorf("%s: %v\n%s", what, err, &out)
		}
		if now, err := os.ReadFile(program); err != nil || !bytes.Equal(now, c.program) {
			t.Errorf("%s: its program is another one (%v)", what, err)
		}
		if now, _ := setup.Agreed(with.ready()); now.Asked.Equal(before.Asked) != (c.says != "") {
			t.Errorf("%s: the wish is %v, and was %v", what, now, before)
		} else {
			before = now
		}
	}
	if err := os.WriteFile(program, newer, 0700); err != nil {
		t.Fatal(err)
	}
	m.must("remove")
}

// Where a connection's own program does not start any more, the one that was typed
// takes the connection away.
func TestAConnectionWhoseProgramIsBroken(t *testing.T) {
	is := func(what string) func(string) error {
		return func(program string) error {
			return errors.Join(os.Remove(program), os.WriteFile(program, []byte(what), 0700))
		}
	}
	ways := map[string]func(program string) error{"deleted": os.Remove, "damaged": is("this is no program")}
	if runtime.GOOS != "windows" {
		ways["one that breaks down"] = is("#!/bin/sh\necho 'fatal error: fault' >&2\nexit 2\n")
	}
	for what, breaks := range ways {
		m := aMac(t)
		m.must("connect", m.URL)
		m.turnedOff()
		if err := breaks(filepath.Join(m.dir(), theProgram)); err != nil {
			t.Fatal(what, err)
		}
		byes := m.count(func(i *instance) int { return i.byes })
		if said := m.must("remove"); !strings.Contains(said, "MemQL Cockpit is removed.") || strings.Contains(said, "fault") || len(m.left()) != 0 {
			t.Error(what, said, m.left())
		}
		if now := m.count(func(i *instance) int { return i.byes }); now != byes+1 {
			t.Error(what, "it signed off", now-byes, "times")
		}
	}
}

// What a connection's program says before it ends with 1 is a sentence for the person.
// Whatever else ends it is for the log, with why it was.
func TestWhatAConnectionsProgramSays(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("it is a script")
	}
	c := standIn(t.TempDir(), io.Discard)
	dir := filepath.Join(c.root, "instances", "x")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for script, want := range map[string]string{
		"echo 'It is busy.' >&2; exit 1": "It is busy.",
		"printf 'fatal error: fault\\n[signal addr=0x7]\\n\\ngoroutine 1 [running]:\\n' >&2; exit 2": c.program(dir) + " did not run: exit status 2: fatal error: fault",
		"exit 1":     c.program(dir) + " did not run: exit status 1",
		"kill -9 $$": c.program(dir) + " did not run: signal: killed",
	} {
		if err := os.WriteFile(c.program(dir), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := c.pinned(t.Context(), dir, "", "has"); err == nil || err.Error() != want || errors.Is(err, errNoWord) != strings.Contains(want, "did not run") {
			t.Errorf("%s: %v", script, err)
		}
	}
	if err := os.Remove(c.program(dir)); err != nil {
		t.Fatal(err)
	}
	if err := c.pinned(t.Context(), dir, "", "has"); !errors.Is(err, errNoWord) || !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
}

// The last line of a window is written anew, and never longer than it was needed.
func TestTheLineOfProgress(t *testing.T) {
	var out bytes.Buffer
	c := standIn(t.TempDir(), &out)
	c.still = false
	c.line("  Docker: 10% of 620 MB")
	c.line("  Docker: 9%")
	c.say("Docker runs.")
	c.say("Ready.")
	if got, want := out.String(), "\r  Docker: 10% of 620 MB\r  Docker: 9%           \r            \rDocker runs.\nReady.\n"; got != want {
		t.Errorf("%q\nwant\n%q", got, want)
	}
	part := func(state string) contract.Part { return contract.Part{State: state, Percent: 34} }
	getting := setup.State{Doing: "qwen3.8:27b-q4_K_M", Done: 9_300_000_000, Total: 27_610_000_000}
	getting.Models, getting.Workbench = part(contract.Getting), part(contract.Getting)
	if got := progress(getting, false); got != "Inference: 34% of 27.6 GB   Workbench: getting ready" {
		t.Error(got)
	}
	getting.Models, getting.Workbench = part(contract.Ready), part(contract.Waiting)
	if got := progress(getting, true); got != "Inference: testing the models   Workbench: see below" {
		t.Error(got)
	}
	// What it will never have is no part of it.
	getting.Models, getting.Workbench = part(contract.Unable), part(contract.Getting)
	if got := progress(getting, false); got != "Workbench: getting ready" {
		t.Error(got)
	}
	getting.Models, getting.Workbench = part(contract.Getting), part(contract.Declined)
	if got := progress(getting, false); got != "Inference: 34% of 27.6 GB" {
		t.Error(got)
	}
}

// Windows opens a window for a program that is made for one, also at login.
func TestAProgramWithoutAWindow(t *testing.T) {
	program := make([]byte, 1024)
	program[0x3c] = 0x80
	copy(program[0x80:], "PE\x00\x00")
	program[0x80+24+68] = 3
	if err := windowless(program); err != nil || program[0x80+24+68] != 2 {
		t.Error(err, program[0x80+24+68])
	}
	for _, bad := range [][]byte{nil, make([]byte, 64), make([]byte, 1024), program[:0x90], program} {
		if windowless(bad) == nil {
			t.Errorf("changed one of %d bytes", len(bad))
		}
	}
}

// remove takes back what this program made, and nothing that is somebody
// else's.
func TestRemoveLeavesTheRestOfTheMacAlone(t *testing.T) {
	m := aMac(t)
	others := []string{".memql/config", ".local/bin/memql-cockpit", ".local/bin/memql-fleet", "Library/Application Support/MemQL/Fleet/settings.json",
		"Library/LaunchAgents/io.memql.fleet.abc.plist", "Applications/MemQL Cockpit.app/Contents/Info.plist"}
	for _, name := range others {
		path := filepath.Join(m.home, name)
		if os.MkdirAll(filepath.Dir(path), 0700) != nil || os.WriteFile(path, []byte("theirs"), 0600) != nil {
			t.Fatal("fixture")
		}
	}
	bin := filepath.Join(m.home, folder, "bin", theProgram)
	if os.MkdirAll(filepath.Dir(bin), 0700) != nil || os.WriteFile(bin, []byte("program"), 0700) != nil {
		t.Fatal("fixture")
	}
	m.must("connect", m.URL)
	if said := m.must("remove"); !strings.Contains(said, "MemQL Cockpit is removed.") {
		t.Error(said)
	}
	if left := m.left(); len(left) != 0 {
		t.Error("left behind", left)
	}
	for _, name := range others {
		if b, err := os.ReadFile(filepath.Join(m.home, name)); err != nil || string(b) != "theirs" {
			t.Error("changed", name, err)
		}
	}

	// A file that it did not make keeps its folder.
	if os.MkdirAll(filepath.Join(m.home, folder), 0700) != nil || os.WriteFile(filepath.Join(m.home, folder, "notes"), nil, 0600) != nil {
		t.Fatal("fixture")
	}
	if said := m.must("remove"); !strings.Contains(said, "something else and stays") || !slices.Equal(m.left(), []string{folder, folder + "/notes"}) {
		t.Error(said, m.left())
	}
}

// Two instances are two connections, and one goes without the other.
func TestOneFolderForEachInstance(t *testing.T) {
	c := standIn(t.TempDir(), nil)
	seen := map[string]bool{}
	for _, origin := range []string{"https://os.example.test", "https://os.example.test:8443", "https://os.example.org"} {
		dir, clean, err := c.connection(origin + "/")
		if err != nil || clean != origin || seen[dir] || filepath.Dir(dir) != filepath.Join(c.root, "instances") {
			t.Error(origin, dir, clean, err)
		}
		seen[dir] = true
	}
	if dir, _, _ := c.connection("https://OS.Example.TEST"); !seen[dir] {
		t.Error("the same instance in capitals has another folder")
	}
	for _, origin := range []string{"http://os.example.test", "https://", "https://..", "https://.hidden", "https://os.example.test/../..", "https://os.example.test/path", "https://u@os.example.test", "https://os.example.test?x", "os.example.test", "https://os.example.test\n", "--dir"} {
		if dir, _, err := c.connection(origin); err == nil {
			t.Errorf("%q has the folder %s", origin, dir)
		}
	}
}

// Its names on a Mac are nobody else's.
func TestItsNamesAreItsOwn(t *testing.T) {
	real, err := onThisMachine()
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if real.root != filepath.Join(home, ".memql-cockpit") || real.login != host.Cockpit {
		t.Error(real.root, real.login)
	}
	if keys, ok := real.keys("").(host.Keychain); runtime.GOOS == "darwin" && (!ok || keys.Service != "io.memql.machine") {
		t.Errorf("%+v", real.keys(""))
	}
}

// What went wrong is read by a person, as a sentence. Nothing is added to an
// address or a command at its end, which they may copy.
func TestWhatWentWrongIsASentence(t *testing.T) {
	for given, want := range map[string]string{
		"you declined it. Nothing was added":                "You declined it. Nothing was added.",
		"MemQL Cockpit cannot write to its folder":          "MemQL Cockpit cannot write to its folder.",
		"to try again: ~/x connect https://os.example.test": "To try again: ~/x connect https://os.example.test",
		"Settings retained.":                                "Settings retained.",
		"os.example.test does not answer":                   "os.example.test does not answer.",
		help:                                                help,
	} {
		if got := sentence(errors.New(given)); got != want {
			t.Errorf("%q becomes %q", given, got)
		}
	}
	m := aMac(t)
	m.count(func(i *instance) int { i.approve = func(int) string { return `{"state":"declined"}` }; return 0 })
	cmd := exec.Command(os.Args[0], "connect", m.URL)
	var said bytes.Buffer
	cmd.Stderr = &said
	if err := cmd.Run(); err == nil || said.String() != "\nIt was declined on the page, or a wrong number was typed there five times. To try again, run the command again. Nothing was added.\n" {
		t.Errorf("%v: %q", err, said.String())
	}
}

func TestCommandsThatAreNone(t *testing.T) {
	m := aMac(t)
	for _, args := range [][]string{{"setup"}, {"connect"}, {"connect", m.URL, "other"}, {"status", "x"}, {"connect", "--code", "x", m.URL}, {"run"}, {"run", "--dir", m.home}, {"forget", "--dir", filepath.Join(m.home, folder, "instances", "..", "..")}} {
		if said, err := m.do(args...); err == nil {
			t.Errorf("%q: %s", args, said)
		}
	}
	if said := m.must(); !strings.Contains(said, "memql-cockpit connect https://os.example.org") {
		t.Error(said)
	}
	for args, says := range map[string]string{
		"connect " + m.URL + " --battery":         "There is no option --battery.\n\n",
		"connect " + m.URL + " --name":            "The option --name needs a value.\n\n",
		"connect " + m.URL + " --allow-battery=x": "The option --allow-battery takes no value like that.\n\n",
	} {
		if _, err := m.do(strings.Fields(args)...); err == nil || !strings.HasPrefix(sentence(err), says+onAMac+" connect https://os.example.org") {
			t.Errorf("%s: %v", args, err)
		}
	}
	// Options may follow the address, as a person adds them to the command.
	if said := m.must("connect", m.URL, "--name", "Loft \"Mac\""); !strings.Contains(said, `"Loft Mac" is in`) {
		t.Error(said)
	}
	m.must("remove")
}

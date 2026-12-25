package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
)

// A Mac is added, works, pauses, and leaves without a trace.
func TestFromTheCommandToTheEnd(t *testing.T) {
	m := aMac(t)
	said := m.must("connect", m.URL)
	want := []string{
		"This Mac: Apple M4 Max, 64 GB of memory, macOS 26.1",
		"small:4b works on this Mac.",
		`To add "Studio Mac" to your fleet, approve it with your passkey on this page:`,
		"  https://identity.example.test/approve?request=abc",
		"Type this number there:",
		"  012345",
		`Approved. "Studio Mac" is in the fleet of Jo Baker at "Example Bakery".`,
		"Connected, and waiting for work.",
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
	for _, line := range []string{m.URL, `"Studio Mac" in the fleet of Jo Baker at "Example Bakery"`, "Connected, and waiting for work.", "small:4b"} {
		if !strings.Contains(status, line) {
			t.Errorf("the status lacks %q:\n%s", line, status)
		}
	}
	// Once more does no harm and asks nobody.
	if again := m.must("connect", m.URL+"/"); !strings.Contains(again, "already connected") || len(m.asked) != 1 {
		t.Errorf("a second time: %s, asked %d times", again, len(m.asked))
	}

	m.must("pause")
	eventually(t, "it signs off", func() bool { return m.count(func(i *instance) int { return i.byes }) == 1 })
	if status := m.must("status"); !strings.Contains(status, "Paused.") {
		t.Error("paused:", status)
	}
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
	if err == nil || err.Error() != "Adding a machine is not switched on at "+m.site()+". Ask whoever runs it to switch it on. Nothing was added." || strings.Contains(said, "approve") {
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
		401: "%s cannot add a Mac this way yet. Ask whoever runs it to update it. Nothing was added.",
		404: "%s cannot add a Mac this way yet. Ask whoever runs it to update it. Nothing was added.",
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
	t.Setenv(standInKeys, "1")
	_, err := m.do("connect", m.URL)
	if err == nil || !strings.Contains(err.Error(), "your Keychain is locked, or does not take a key") || len(m.asked) != 0 {
		t.Error(err, m.asked)
	}
	if left := m.left(); !slices.Equal(left, []string{folder, folder + "/instances", folder + "/lock"}) {
		t.Errorf("left %q", left)
	}
}

// An installed model that does not fit right now is no reason to get another one.
func TestAModelThatDoesNotFit(t *testing.T) {
	for size, c := range map[string]struct {
		says string
		get  bool
	}{
		"60000000000":  {"No installed model fits into the memory that is free right now. Close a few programs, and this Mac offers one by itself.", false},
		"600000000000": {"The installed models are too large for this Mac.", true},
	} {
		m := aMac(t)
		m.models = strings.Replace(smallModel, "3000000000", size, 1)
		m.approve = func(int) string { return `{"state":"declined"}` }
		said, _ := m.do("connect", m.URL)
		if !strings.Contains(said, c.says) || strings.Contains(said, "ollama pull") != c.get {
			t.Errorf("%s bytes:\n%s", size, said)
		}
	}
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
		if err := os.Chmod(filepath.Join(m.dir(), "settings.json"), 0644); err != nil {
			t.Fatal(err)
		}
		if said := m.must("status"); !strings.Contains(said, m.URL) || !strings.Contains(said, "Its settings cannot be read. To take it away: "+typed+" disconnect "+m.URL) {
			t.Error("the status:", said)
		}
		said := m.must(args(m)...)
		if !strings.Contains(said, "The connection with "+m.URL+" was damaged, and is deleted.") || !strings.Contains(said, "Remove this Mac on the Fleet page") {
			t.Errorf("%s: %s", word, said)
		}
		pid, _ := strconv.Atoi(string(before))
		eventually(t, "the old program ends", func() bool { return syscall.Kill(pid, 0) != nil })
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

// A download that was killed leaves a folder of the installer's own.
func TestRemoveTakesABrokenDownload(t *testing.T) {
	m := aMac(t)
	if err := os.MkdirAll(filepath.Join(m.home, folder, ".download.Ab12Cd"), 0700); err != nil {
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

func TestWhatIsMissingIsSaid(t *testing.T) {
	m := aMac(t)
	t.Setenv(standInMemory, "8")
	if _, err := m.do("connect", m.URL); err == nil || !strings.Contains(err.Error(), "needs 16 GB of memory, and this Mac has 8 GB") {
		t.Error("too little memory:", err)
	}
	t.Setenv(standInMemory, "")
	runtime := os.Getenv(standInRuntime)
	t.Setenv(standInRuntime, "http://127.0.0.1:9")
	if _, err := m.do("connect", m.URL); err == nil || !strings.Contains(err.Error(), "https://ollama.com/download") {
		t.Error("no Ollama:", err)
	}
	if len(m.asked) != 0 {
		t.Error("a Mac that cannot work asked to be added")
	}
	t.Setenv(standInRuntime, runtime)
	// Without a model it is added, and offers one as soon as there is one.
	m.models = ""
	said := m.must("connect", m.URL)
	if !strings.Contains(said, "ollama pull qwen3.5:4b-q4_K_M") || !strings.Contains(said, "Connected, but without a model") {
		t.Error("no model:", said)
	}
	m.mu.Lock()
	m.models = smallModel
	m.mu.Unlock()
	eventually(t, "the new model is offered", func() bool {
		return m.count(func(i *instance) int { return strings.Count(strings.Join(i.offers, ""), `"small:4b"`) }) > 0
	})
	eventually(t, "the status names it", func() bool { return strings.Contains(m.must("status"), "small:4b") })
	m.must("remove")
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
	bin := filepath.Join(m.home, folder, "bin", "memql-cockpit")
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
	real, err := onThisMac()
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if real.root != filepath.Join(home, ".memql-cockpit") || real.login != host.Cockpit {
		t.Error(real.root, real.login)
	}
	if keys, ok := real.keys("").(host.Keychain); !ok || keys.Service != "io.memql.machine" {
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
	// Options may follow the address, as a person adds them to the command.
	if said := m.must("connect", m.URL, "--name", "Loft \"Mac\""); !strings.Contains(said, `"Loft Mac" is in`) {
		t.Error(said)
	}
	m.must("remove")
}

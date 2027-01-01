// Command memql-cockpit adds this machine to a person's fleet, gets it ready and
// works for it, on a Mac, on Windows and on Linux. An instance hands it out itself,
// at /fleet/cockpit (package fleet/cockpit).
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
	"github.com/MemQL/OS/fleet/machine/setup"
)

// folder is all this program keeps, in the person's home. The older MemQL
// Cockpit has ~/.memql and its command in ~/.local/bin, where its installer
// deletes files of this program's name. memql-fleet and the Mac app MemQL
// Cockpit keep theirs in ~/Library/Application Support/MemQL.
const folder = ".memql-cockpit"

const help = `@ connect https://os.example.org     add %[1]s to your fleet there, or go on with it
@ status                             how it stands
@ pause                              take no work until you resume
@ resume                             take work again
@ disconnect https://os.example.org  leave that fleet
@ remove                             leave every fleet and delete MemQL Cockpit
@ remove --keep-data                 delete its program only, for a repair

connect takes these too:
  --name "Studio"   call %[1]s something else
  --allow-battery   work while it is not plugged in
  --allow-agents    offer installed agent CLIs to this instance (off by default)
  --no-models       run no AI models here
  --no-workbench    no workbench here, and so no Docker
  --yes             ask nothing here. Your passkey and the terms of Docker still need you

After remove --keep-data the downloads and the connection stay. The command from the
Fleet page puts the program back, and goes on.`

// untilStopped lasts until somebody presses Control-C, closes the window or ends this
// program. What has begun is then finished, or taken back.
func untilStopped() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

func main() {
	ctx, cancel := untilStopped()
	defer cancel()
	c, err := onThisMachine()
	if err == nil {
		err = c.command(ctx, os.Args[1:])
	}
	if err != nil {
		fmt.Fprint(os.Stderr, "\n", sentence(err), "\n")
		os.Exit(1)
	}
}

// words says an error of the code that this program shares with memql-fleet as a
// person of this program reads it.
func words(err error) error {
	switch err {
	case local.ErrPrivate:
		return errors.New("MemQL Cockpit cannot use its folder ~/" + folder + ". It has to be yours, and nobody else may open it")
	case local.ErrRunning, local.ErrAtWork:
		return errors.New("MemQL Cockpit is still finishing its work. Run this again in a moment")
	case local.ErrKeyRead, local.ErrKeyDelete:
		return errors.New("the key of this machine could not be read. On a Mac, unlock your Keychain. Then run this again")
	case host.ErrLogin:
		return errors.New("what starts when you log in could not be changed. Run this again")
	case host.ErrConflict:
		return errors.New("what starts MemQL Cockpit when you log in was changed by somebody else, and is left alone. Its name begins with " + host.Cockpit.Job)
	}
	return err
}

// sentence is an error as a person reads it. An address or a command at its end
// stays as it is, for them to copy, and so does an address at its beginning.
func sentence(err error) string {
	says := words(err).Error()
	if says == "" || strings.Contains(says, "\n") {
		return says
	}
	last := says[strings.LastIndexByte(says, ' ')+1:]
	if !strings.HasSuffix(says, ".") && !strings.Contains(last, "/") {
		says += "."
	}
	if first, _, _ := strings.Cut(says, " "); strings.Contains(first, ".") {
		return says
	}
	return strings.ToUpper(says[:1]) + says[1:]
}

// cockpit is the program with what it needs of a machine. Only tests have another.
type cockpit struct {
	root    string // the folder
	self    string // the file of this program
	system  string // contract.Mac, Windows or Linux
	out     io.Writer
	still   bool                                         // out is no window whose last line can be written again
	shown   int                                          // the letters on that line
	lock    *os.File                                     // while this command alone changes the folder
	ask     func(question string) (line string, ok bool) // the person at the window, if there is one
	runtime string                                       // where the person's own Ollama would answer
	roots   *x509.CertPool
	inspect func() (host.Info, error)
	name    func() string // what the person calls this machine
	open    func(address string) error
	next    func(origin string, opens bool, options ...string) error // the window after a restart
	keys    func(dir string) local.Vault
	setup   getting
	login   interface {
		Install(executable, dir string) error
		Uninstall(dir string) error
		Stay() string
	}
	every time.Duration // how often it asks whether the person has approved
	start time.Duration // how long it waits for a new connection's first word

	key     string // of the connection that it is at work for
	telling sync.Mutex
}

// getting gets this machine ready (setup.Machine).
type getting interface {
	Needs(ctx context.Context, info host.Info) setup.Needs
	Docker(ctx context.Context) error
	DockerBytes() int64
	Install(ctx context.Context, info host.Info, talk setup.Talk) error
	OpenCard(ctx context.Context, info host.Info, talk setup.Talk) error
	Keep(ctx context.Context, report func(ctx context.Context, step string, err error) string)
	Bench(ctx context.Context, files []byte, step contract.Step, limit time.Duration) (contract.Done, error)
	Clear(ctx context.Context) (left []string, err error)
}

func onThisMachine() (*cockpit, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errors.New("this program needs your home folder")
	}
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		return nil, errors.New("this program cannot find its own file")
	}
	system := map[string]string{"darwin": contract.Mac, "windows": contract.Windows}[runtime.GOOS]
	system = cmp.Or(system, contract.Linux)
	root := filepath.Join(home, folder)
	return &cockpit{
		root: root, self: self, system: system, out: os.Stdout, still: !isTerminal(os.Stdout), ask: askAtTheWindow,
		runtime: machine.DefaultRuntime, inspect: host.Inspect, name: computerName, open: openPage, keys: keysOf,
		setup: setup.Machine{Folder: filepath.Join(root, "setup"), Home: home, System: system, Theirs: machine.DefaultRuntime, Inspect: host.Inspect},
		login: host.Cockpit, every: 3 * time.Second, start: 20 * time.Second,
		next: func(origin string, opens bool, options ...string) error {
			return nextWindow(self, origin, opens, options...)
		},
	}, nil
}

// isTerminal is whether a file is a window that a person looks at.
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// built is this program as a connection has it.
func (c *cockpit) built() ([]byte, error) {
	b, err := os.ReadFile(c.self)
	if err == nil && c.system == contract.Windows {
		err = windowless(b)
	}
	return b, err
}

// askAtTheWindow asks the person. The program came through a pipe, so it cannot
// read their answer from there, but from the window itself.
func askAtTheWindow(question string) (string, bool) {
	in, err := os.OpenFile(theWindow, os.O_RDWR, 0)
	if err != nil {
		return "", false
	}
	defer in.Close()
	fmt.Print(question)
	line, err := bufio.NewReader(io.LimitReader(in, 1000)).ReadString('\n')
	return strings.TrimSpace(line), err == nil
}

// here is this machine as its person says it, and typed the command as they type
// it. Nothing changes their PATH.
func (c *cockpit) here() string {
	if c.system == contract.Mac {
		return "this Mac"
	}
	return "this computer"
}
func (c *cockpit) typed() string {
	if c.system == contract.Windows {
		return `& "$env:USERPROFILE\` + folder + `\bin\memql-cockpit.exe"`
	}
	return "~/" + folder + "/bin/memql-cockpit"
}
func (c *cockpit) words(origin string) machine.Words {
	return machine.Words{Site: site(origin), Here: c.here()}
}
func (c *cockpit) usage() string {
	return strings.ReplaceAll(fmt.Sprintf(help, c.here()), "@", c.typed())
}

// executable is what a program's file is called.
func (c *cockpit) executable() string {
	if runtime.GOOS == "windows" {
		return "memql-cockpit.exe"
	}
	return "memql-cockpit"
}

func (c *cockpit) say(format string, args ...any) {
	c.line("")
	fmt.Fprintf(c.out, format+"\n", args...)
}

// line writes the window's last line anew. It uses nothing but spaces for that,
// which every window understands.
func (c *cockpit) line(text string) {
	if c.still || text == "" && c.shown == 0 {
		return
	}
	letters := len([]rune(text))
	fmt.Fprintf(c.out, "\r%s%s", text, strings.Repeat(" ", max(0, c.shown-letters)))
	if c.shown = letters; text == "" {
		fmt.Fprint(c.out, "\r")
	}
}

// misread says what is wrong with an option.
func misread(err error) string {
	says := err.Error()
	name := regexp.MustCompile(`-([a-z][a-z0-9-]*)(: |\z)`).FindStringSubmatch(says)
	switch {
	case name == nil:
		return "An option cannot be read."
	case strings.HasPrefix(says, "flag provided but not defined"):
		return "There is no option --" + name[1] + "."
	case strings.HasPrefix(says, "flag needs an argument"):
		return "The option --" + name[1] + " needs a value."
	}
	return "The option --" + name[1] + " takes no value like that."
}

func (c *cockpit) command(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		c.say("%s", c.usage())
		return nil
	}
	help := c.usage()
	word, rest := args[0], args[1:]
	fs := flag.NewFlagSet("memql-cockpit", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var dir string
	var o options
	keep, wants := false, 0
	switch word {
	case "connect":
		fs.StringVar(&o.name, "name", "", "")
		fs.BoolFunc("allow-battery", "", func(s string) error {
			allowed, err := strconv.ParseBool(s)
			o.battery = &allowed
			return err
		})
		fs.BoolFunc("allow-agents", "", func(s string) error {
			allowed, err := strconv.ParseBool(s)
			o.agents = &allowed
			return err
		})
		fs.BoolVar(&o.noModels, "no-models", false, "")
		fs.BoolVar(&o.noWorkbench, "no-workbench", false, "")
		fs.BoolVar(&o.yes, "yes", false, "")
		wants = 1
	case "disconnect":
		wants = 1
	case "remove":
		fs.BoolVar(&keep, "keep-data", false, "")
	case "status", "pause", "resume":
	case "run", "try", "keep", "has", "forget":
		// What the program does for itself, with one connection's folder.
		fs.StringVar(&dir, "dir", "", "")
	default:
		return errors.New(help)
	}
	// The address may stand before the options or after them.
	var given []string
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return fmt.Errorf("%s\n\n%s", misread(err), help)
		}
		if rest = fs.Args(); len(rest) > 0 {
			given, rest = append(given, rest[0]), rest[1:]
		}
	}
	if len(given) != wants {
		return errors.New(help)
	}
	switch word {
	case "connect":
		var follow func()
		err := c.alone(func() (err error) {
			follow, err = c.connect(ctx, given[0], o)
			return err
		})
		if err == nil {
			follow()
		}
		return err
	case "disconnect":
		return c.alone(func() error { return c.disconnect(ctx, given[0]) })
	case "remove":
		if keep {
			return c.alone(func() error { return c.removeProgram(ctx) })
		}
		return c.alone(func() error { return c.remove(ctx) })
	case "status":
		return c.status(ctx)
	case "pause", "resume":
		return c.pause(word == "pause")
	}
	return c.own(ctx, word, dir)
}

// alone keeps two commands from changing the same folder at once. The programs
// that work for an instance each have a lock of their own.
func (c *cockpit) alone(fn func() error) error {
	if err := local.PrivateDir(c.root); err != nil {
		return fmt.Errorf("%s has to be a folder that only you can open", c.root)
	}
	lock, err := local.TryLock(c.root)
	if err != nil {
		return errors.New("MemQL Cockpit is already at work in another window")
	}
	defer lock.Close()
	c.lock = lock
	return fn()
}

var address = regexp.MustCompile(`\Ahttps://([a-z0-9][a-z0-9.-]*)(:([0-9]{1,5}))?\z`)

// connection is the folder of the connection with an instance: its settings, its
// lock and state, and the program that works for it.
//
// That program is a copy. macOS lets only the program that stored a key read it
// without asking the person, and any other build is another program to it. So a
// connection stays with the program that it was made with, whatever is installed
// for another instance later.
func (c *cockpit) connection(origin string) (dir, clean string, err error) {
	clean = strings.ToLower(strings.TrimSuffix(origin, "/"))
	part := address.FindStringSubmatch(clean)
	if part == nil {
		return "", "", errors.New("give the address of the instance as in https://os.example.org")
	}
	name := part[1]
	if part[3] != "" {
		name += "_" + part[3]
	}
	return filepath.Join(c.root, "instances", name), clean, nil
}

// instanceOf is the address that connection made this folder of.
func instanceOf(dir string) string {
	return "https://" + strings.ReplaceAll(filepath.Base(dir), "_", ":")
}

// site is an instance's address as a person says it.
func site(origin string) string { return strings.TrimPrefix(origin, "https://") }

func (c *cockpit) program(dir string) string { return filepath.Join(dir, c.executable()) }

// connections are the folders that hold a connection, in the order of their
// names.
func (c *cockpit) connections() ([]string, error) {
	found, err := filepath.Glob(filepath.Join(c.root, "instances", "*", "settings.json"))
	if err != nil {
		return nil, local.ErrPrivate
	}
	for i, file := range found {
		found[i] = filepath.Dir(file)
	}
	slices.Sort(found)
	return found, nil
}

func (c *cockpit) status(ctx context.Context) error {
	found, err := c.connections()
	if err != nil {
		return err
	}
	if len(found) == 0 {
		c.say("%s is in no fleet.", capital(c.here()))
		return nil
	}
	parts, alive := setup.Look(c.ready())
	var models contract.Part
	for i, dir := range found {
		if i > 0 {
			c.say("")
		}
		config, err := local.Load(dir)
		if err != nil {
			c.say("%s", instanceOf(dir))
			c.say("  Its settings cannot be read. To take it away: %s disconnect %s", c.typed(), instanceOf(dir))
			continue
		}
		c.say("%s", config.Instance)
		c.say("  %s", described(config))
		paused, running, state, err := local.Standing(dir)
		switch {
		case err != nil:
			return err
		case paused:
			c.say("  Paused. To take work again: %s resume", c.typed())
		case running:
			if alive {
				var now contract.Part
				state, now = machine.Apart(state)
				models = cmp.Or(models, now)
			}
			c.say("  %s", c.words(config.Instance).Explain(state))
		case c.keyless(ctx, dir):
			c.say("  Its key is gone. Press Add machine on the Fleet page and run the command again.")
		default:
			c.say("  Not running. It starts when you log in.")
		}
		if names := modelNames(config); names != "" {
			c.say("  Models that passed the test: %s", names)
		}
	}
	if alive {
		c.say("")
		c.say("%s", capital(c.here()))
		c.stands(parts, models)
	}
	return nil
}

// ready is the folder of all that gets this machine ready.
func (c *cockpit) ready() string { return filepath.Join(c.root, "setup") }

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func described(config local.Config) string {
	if config.Fleet == "" {
		return fmt.Sprintf("%q", config.Name)
	}
	return fmt.Sprintf(`"%s" in %s`, config.Name, config.Fleet)
}

func modelNames(config local.Config) string {
	var names []string
	for _, m := range config.Models {
		names = append(names, m.Name)
	}
	return strings.Join(names, ", ")
}

func (c *cockpit) pause(paused bool) error {
	found, err := c.connections()
	if err != nil {
		return err
	}
	if len(found) == 0 {
		c.say("%s is in no fleet.", capital(c.here()))
		return nil
	}
	if err := c.pauses(paused); err != nil {
		return err
	}
	if paused {
		c.say("Paused. %s takes no work until you resume, even after a restart.", capital(c.here()))
	} else {
		c.say("Resumed. %s takes work again.", capital(c.here()))
	}
	return nil
}

// pauses has every connection stop or go on, and wake has it go on.
func (c *cockpit) pauses(paused bool) error {
	found, err := c.connections()
	if err != nil {
		return err
	}
	for _, dir := range found {
		if paused {
			err = local.Pause(dir)
		} else {
			err = local.Resume(dir)
		}
		if err != nil {
			return local.ErrPrivate
		}
	}
	return nil
}
func (c *cockpit) wake() error { return c.pauses(false) }

// disconnect leaves the fleet of one instance.
func (c *cockpit) disconnect(ctx context.Context, origin string) error {
	dir, origin, err := c.connection(origin)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(dir, "settings.json")); err != nil {
		return fmt.Errorf("%s is not connected to %s", c.here(), origin)
	}
	return c.leave(ctx, dir)
}

// leave cannot be stopped half-way: a connection that is paused, and that nothing starts
// any more, would be left of it.
func (c *cockpit) leave(ctx context.Context, dir string) error {
	config, err := local.Load(dir)
	if err != nil {
		_ = c.next(instanceOf(dir), false)
		return c.abandon(context.WithoutCancel(ctx), dir)
	}
	if err := c.forget(ctx, dir); err != nil {
		return err
	}
	c.say("Disconnected from %s. The key of %s is deleted.", config.Instance, c.here())
	c.say(`Remove "%s" on the Fleet page too, so that it is gone from your list.`, config.Name)
	return nil
}

// forget takes away a connection with its key.
func (c *cockpit) forget(ctx context.Context, dir string) error {
	ctx = context.WithoutCancel(ctx)
	_ = c.next(instanceOf(dir), false)
	c.restore(dir)
	err := c.pinned(ctx, dir, "", "forget")
	if errors.Is(err, errNoWord) {
		// Somebody deleted it, or it does not start. macOS may ask the person before
		// this one gets the key.
		err = c.own(ctx, "forget", dir)
	}
	if err != nil {
		return err
	}
	if err := local.Delete(dir); err != nil {
		return local.ErrPrivate
	}
	return nil
}

// abandon takes away a connection whose settings cannot be read: the program that
// works for it, its login job and its folder. Only the settings knew which
// machine it was, and so what its key is called.
func (c *cockpit) abandon(ctx context.Context, dir string) error {
	lock, err := local.Pairing{Dir: dir, Config: local.Config{Login: true}, StopLogin: c.login.Uninstall}.Stop(ctx)
	if err != nil {
		return err
	}
	// Nothing starts its program again. Windows keeps the name of a deleted file
	// until nobody has it open any more.
	lock.Close()
	if err := local.Delete(dir); err != nil {
		return local.ErrPrivate
	}
	c.say("The connection with %s was damaged, and is deleted.", instanceOf(dir))
	c.say("Remove %s on the Fleet page too. A key of it that is left opens nothing after that.", c.here())
	return nil
}

// remove takes back everything connect and the installer made, and nothing else. It cannot
// be stopped half-way either: what is in the person's own Ollama and Docker, and theirs to
// keep or not, is known only until it is through.
func (c *cockpit) remove(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx)
	found, err := c.connections()
	if err != nil {
		return err
	}
	var problem error
	for _, dir := range found {
		if err := c.leave(ctx, dir); err != nil {
			problem = err
			c.say("%s: %s", site(instanceOf(dir)), sentence(err))
		}
	}
	if problem != nil {
		return errors.New("MemQL Cockpit stays until every connection is gone. Run remove again")
	}
	left, err := c.setup.Clear(ctx)
	if err != nil {
		return errors.New("what MemQL Cockpit has downloaded could not be deleted. Run remove again")
	}
	if len(left) > 0 {
		c.say("These stay in your own Ollama or Docker, as it did not answer or you have downloaded them yourself: %s", strings.Join(left, ", "))
	}
	if c.setup.Docker(ctx) != setup.ErrMissing {
		c.say("Docker stays on %s. If you do not need it, remove it as you would any other program.", c.here())
	}
	// What an interrupted connect left. A folder with settings has been left above.
	if err := local.Delete(filepath.Join(c.root, "instances")); err != nil {
		return local.ErrPrivate
	}
	c.discardProgram()
	c.lock.Close() // for Windows, as in abandon
	for _, name := range []string{"log", "log.old", troubles, "bin/" + c.executable(), "bin", "lock"} {
		if err := os.Remove(filepath.Join(c.root, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			c.say("MemQL Cockpit is removed. %s holds something else and stays.", filepath.Join(c.root, name))
			return nil
		}
	}
	if err := os.Remove(c.root); err != nil {
		c.say("MemQL Cockpit is removed. %s holds something else and stays.", c.root)
		return nil
	}
	c.say("MemQL Cockpit is removed.")
	return nil
}

// discardProgram takes away the program that the person types, and what an installer that
// was killed left, and the programs that one on Windows moved away.
func (c *cockpit) discardProgram() {
	downloads, _ := filepath.Glob(filepath.Join(c.root, ".download.*"))
	for _, download := range downloads {
		_ = os.RemoveAll(download)
	}
	older, _ := filepath.Glob(filepath.Join(c.root, "bin", "*.old.exe"))
	for _, program := range older {
		if os.Remove(program) != nil {
			discard(program)
		}
	}
	discard(filepath.Join(c.root, "bin", c.executable()))
}

// sumOf is the file that says which program a connection had.
const sumOf = "program.sum"

func sum(program []byte) []byte { return fmt.Appendf(nil, "%x", sha256.Sum256(program)) }

// removeProgram takes the programs away and what starts them, and leaves the downloads,
// the connections and their keys. Nobody has to add this machine anew after that.
func (c *cockpit) removeProgram(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx)
	found, err := c.connections()
	if err != nil {
		return err
	}
	for _, dir := range found {
		lock, err := local.Pairing{Dir: dir, Config: local.Config{Login: true}, StopLogin: c.login.Uninstall}.Stop(ctx)
		if err != nil {
			return err
		}
		program := c.program(dir)
		if b, err := os.ReadFile(program); err == nil {
			err = local.Write(dir, sumOf, sum(b), true)
			if err != nil {
				lock.Close()
				return err
			}
		}
		lock.Close() // for Windows, as in abandon
		for _, file := range []string{program, program + ".old", program + ".new"} {
			if err := local.Delete(file); err != nil {
				return local.ErrPrivate
			}
		}
	}
	c.discardProgram()
	for _, name := range []string{"bin/" + c.executable(), "bin"} {
		_ = os.Remove(filepath.Join(c.root, name))
	}
	c.say("The program of MemQL Cockpit is removed. Its downloads and its connection stay in ~/%s.", folder)
	c.say("To go on, run the command from the Fleet page again. It puts the program back.")
	return nil
}

// restore puts the program of a connection back that removeProgram took away. macOS lets
// only the same one read the key without asking the person, so any other one goes the way
// of a newer program (renew).
func (c *cockpit) restore(dir string) {
	program := c.program(dir)
	if _, err := os.Lstat(program); !errors.Is(err, os.ErrNotExist) {
		return
	}
	was, err := local.Read(dir, sumOf)
	if err != nil {
		return
	}
	if now, err := c.built(); err == nil && bytes.Equal(sum(now), was) && os.WriteFile(program, now, 0700) == nil {
		_ = os.Remove(filepath.Join(dir, sumOf))
	}
}

// errNoWord is said of a program that did not start, broke down or ended without a word.
var errNoWord = errors.New("did not run")

// pinned has a connection's own program do what needs its key. The key goes in
// through its standard input, never as an argument.
func (c *cockpit) pinned(ctx context.Context, dir, input, word string) error {
	cmd := exec.CommandContext(ctx, c.program(dir), word, "--dir", dir)
	cmd.Stdin = strings.NewReader(input)
	var said strings.Builder
	cmd.Stderr = &said
	if err := cmd.Run(); err != nil {
		// It ends with 1 after a sentence for the person. Whatever else it says is for the log.
		text := strings.TrimSpace(said.String())
		if text != "" && cmd.ProcessState.ExitCode() == 1 {
			return errors.New(text)
		}
		err = fmt.Errorf("%s %w: %w", c.program(dir), errNoWord, err)
		if first, _, _ := strings.Cut(text, "\n"); first != "" {
			err = fmt.Errorf("%w: %s", err, first)
		}
		return err
	}
	return nil
}

// errKeyless is what a connection's program says when its key is gone: after a new
// Keychain, or where somebody else has set the password of a Windows account.
var errKeyless = errors.New("the key of this connection is gone")

func (c *cockpit) keyless(ctx context.Context, dir string) bool {
	err := c.pinned(ctx, dir, "", "has")
	return err != nil && err.Error() == sentence(errKeyless)
}

// own is what a connection's program does: try whether a key can be kept, keep
// one, say whether it is there, work, forget it.
func (c *cockpit) own(ctx context.Context, word, dir string) error {
	if filepath.Dir(filepath.Dir(dir)) != c.root || filepath.Base(filepath.Dir(dir)) != "instances" || local.PrivateDir(dir) != nil {
		return errors.New("not a folder of MemQL Cockpit")
	}
	keys := c.keys(dir)
	if word == "try" {
		const trial = "trial"
		_ = keys.Delete(trial) // one that a try before this left
		if err := keys.Put(trial, trial); err != nil {
			return err
		}
		return keys.Delete(trial)
	}
	config, err := local.Load(dir)
	if err != nil {
		return err
	}
	if word == "keep" {
		key, err := io.ReadAll(io.LimitReader(os.Stdin, 200))
		if err != nil {
			return err
		}
		return keys.Put(config.Account(), string(key))
	}
	if word == "has" {
		if _, err := keys.Get(config.Account()); errors.Is(err, os.ErrNotExist) {
			return errKeyless
		}
		return nil
	}
	client, err := machine.New(config.Instance, c.runtime, c.roots, c.inspect)
	if err != nil {
		return err
	}
	defer client.Close()
	pairing := local.Pairing{Dir: dir, Config: config, Client: client, Keys: keys, StopLogin: c.login.Uninstall}
	if word == "run" {
		return c.work(ctx, pairing)
	}
	_, err = pairing.Remove(context.WithoutCancel(ctx)) // Control-C reaches this program too
	return err
}

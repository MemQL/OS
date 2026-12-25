// Command memql-cockpit adds this Mac to a person's fleet and works for it. An
// instance hands it out itself, at /fleet/cockpit (package fleet/cockpit).
package main

import (
	"context"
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
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
)

// folder is all this program keeps, in the person's home. The older MemQL
// Cockpit has ~/.memql and its command in ~/.local/bin, where its installer
// deletes files of this program's name. memql-fleet and the Mac app MemQL
// Cockpit keep theirs in ~/Library/Application Support/MemQL.
const folder = ".memql-cockpit"

// typed is the command as a person types it. Nothing changes their PATH.
const typed = "~/" + folder + "/bin/memql-cockpit"

const help = `memql-cockpit connect https://os.example.org   add this Mac to your fleet there
memql-cockpit status                            how each connection stands
memql-cockpit pause                             take no work until you resume
memql-cockpit resume                            take work again
memql-cockpit disconnect https://os.example.org leave that fleet
memql-cockpit remove                            leave every fleet and delete MemQL Cockpit

connect takes --name "Studio Mac" to call this Mac something else, and
--allow-battery to work while it is not plugged in.`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	c, err := onThisMac()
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
		return errors.New("the key of this Mac could not be taken out of your Keychain. Unlock the Keychain and run this again")
	case host.ErrLogin:
		return errors.New("macOS did not change what starts when you log in. Run this again")
	case host.ErrConflict:
		return errors.New("what starts MemQL Cockpit when you log in was changed by somebody else, and is left alone. It is a file in ~/Library/LaunchAgents whose name begins with " + host.Cockpit.Job)
	}
	return err
}

// sentence is an error as a person reads it. An address or a command at its end
// stays as it is, for them to copy, and so does an address at its beginning.
func sentence(err error) string {
	says := words(err).Error()
	if says == "" || says == help {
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

// cockpit is the program with what it needs of a Mac. Only tests have another.
type cockpit struct {
	root    string // the folder
	self    string // the file of this program
	out     io.Writer
	runtime string
	roots   *x509.CertPool
	inspect func() (host.Info, error)
	name    func() string // what the person calls this Mac
	open    func(address string) error
	keys    func(dir string) local.Vault
	login   interface {
		Install(executable, dir string) error
		Uninstall(dir string) error
	}
	every time.Duration // how often it asks whether the person has approved
	start time.Duration // how long it waits for a new connection's first word
}

func onThisMac() (*cockpit, error) {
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
	return &cockpit{
		root: filepath.Join(home, folder), self: self, out: os.Stdout,
		runtime: machine.DefaultRuntime, inspect: host.Inspect, name: computerName,
		open:  func(address string) error { return exec.Command("/usr/bin/open", address).Run() },
		keys:  func(string) local.Vault { return host.Keychain{Service: host.Cockpit.Keys} },
		login: host.Cockpit, every: 3 * time.Second, start: 20 * time.Second,
	}, nil
}

func computerName() string {
	out, err := exec.Command("/usr/sbin/scutil", "--get", "ComputerName").Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func (c *cockpit) say(format string, args ...any) { fmt.Fprintf(c.out, format+"\n", args...) }

func (c *cockpit) command(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		c.say(help)
		return nil
	}
	word, rest := args[0], args[1:]
	fs := flag.NewFlagSet("memql-cockpit", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var name, dir string
	var battery bool
	wants := 0
	switch word {
	case "connect":
		fs.StringVar(&name, "name", "", "")
		fs.BoolVar(&battery, "allow-battery", false, "")
		wants = 1
	case "disconnect":
		wants = 1
	case "status", "pause", "resume", "remove":
	case "run", "try", "keep", "forget":
		// What the program does for itself, with one connection's folder.
		fs.StringVar(&dir, "dir", "", "")
	default:
		return errors.New(help)
	}
	// The address may stand before the options or after them.
	var given []string
	for len(rest) > 0 {
		if fs.Parse(rest) != nil {
			return errors.New(help)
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
		return c.alone(func() error { return c.connect(ctx, given[0], name, battery) })
	case "disconnect":
		return c.alone(func() error { return c.disconnect(ctx, given[0]) })
	case "remove":
		return c.alone(func() error { return c.remove(ctx) })
	case "status":
		return c.status()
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

func (c *cockpit) program(dir string) string { return filepath.Join(dir, "memql-cockpit") }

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

func (c *cockpit) status() error {
	found, err := c.connections()
	if err != nil {
		return err
	}
	if len(found) == 0 {
		c.say("This Mac is in no fleet.")
		return nil
	}
	for i, dir := range found {
		if i > 0 {
			c.say("")
		}
		config, err := local.Load(dir)
		if err != nil {
			c.say("%s", instanceOf(dir))
			c.say("  Its settings cannot be read. To take it away: %s disconnect %s", typed, instanceOf(dir))
			continue
		}
		c.say("%s", config.Instance)
		c.say("  %s", described(config))
		paused, running, state, err := local.Standing(dir)
		switch {
		case err != nil:
			return err
		case paused:
			c.say("  Paused. To take work again: %s resume", typed)
		case running:
			c.say("  %s", machine.Explain(state, site(config.Instance)))
		default:
			c.say("  Not running. It starts when you log in.")
		}
		if names := modelNames(config); names != "" {
			c.say("  Models that passed the test: %s", names)
		}
	}
	return nil
}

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
		c.say("This Mac is in no fleet.")
		return nil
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
	if paused {
		c.say("Paused. This Mac takes no work until you resume, even after a restart.")
	} else {
		c.say("Resumed. This Mac takes work again.")
	}
	return nil
}

// disconnect leaves the fleet of one instance.
func (c *cockpit) disconnect(ctx context.Context, origin string) error {
	dir, origin, err := c.connection(origin)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(dir, "settings.json")); err != nil {
		return fmt.Errorf("this Mac is not connected to %s", origin)
	}
	return c.leave(ctx, dir)
}

func (c *cockpit) leave(ctx context.Context, dir string) error {
	config, err := local.Load(dir)
	if err != nil {
		return c.abandon(ctx, dir)
	}
	forget := func() error { return c.pinned(ctx, dir, "", "forget") }
	if _, err := os.Lstat(c.program(dir)); errors.Is(err, os.ErrNotExist) {
		// Somebody deleted it. macOS may ask the person before this one gets the key.
		forget = func() error { return c.own(ctx, "forget", dir) }
	}
	if err := forget(); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return local.ErrPrivate
	}
	c.say("Disconnected from %s. The key of this Mac is deleted.", config.Instance)
	c.say(`Remove "%s" on the Fleet page too, so that it is gone from your list.`, config.Name)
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
	defer lock.Close()
	if err := os.RemoveAll(dir); err != nil {
		return local.ErrPrivate
	}
	c.say("The connection with %s was damaged, and is deleted.", instanceOf(dir))
	c.say("Remove this Mac on the Fleet page too. The key that is left in your Keychain opens nothing after that.")
	return nil
}

// remove takes back everything connect and the installer made, and nothing else.
func (c *cockpit) remove(ctx context.Context) error {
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
	// What an interrupted connect left. A folder with settings has been left above.
	if err := os.RemoveAll(filepath.Join(c.root, "instances")); err != nil {
		return local.ErrPrivate
	}
	// What an installer that was killed left.
	downloads, _ := filepath.Glob(filepath.Join(c.root, ".download.*"))
	for _, download := range downloads {
		_ = os.RemoveAll(download)
	}
	for _, name := range []string{"bin/memql-cockpit", "bin", "lock"} {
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

// pinned has a connection's own program do what needs its key. The key goes in
// through its standard input, never as an argument.
func (c *cockpit) pinned(ctx context.Context, dir, input, word string) error {
	cmd := exec.CommandContext(ctx, c.program(dir), word, "--dir", dir)
	cmd.Stdin = strings.NewReader(input)
	var said strings.Builder
	cmd.Stderr = &said
	if err := cmd.Run(); err != nil {
		if text := strings.TrimSpace(said.String()); text != "" {
			return errors.New(text)
		}
		return fmt.Errorf("%s did not run", c.program(dir))
	}
	return nil
}

// own is what a connection's program does: try whether a key can be kept, keep
// one, work, forget it.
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
	client, err := machine.New(config.Instance, c.runtime, c.roots, c.inspect)
	if err != nil {
		return err
	}
	defer client.Close()
	pairing := local.Pairing{Dir: dir, Config: config, Client: client, Keys: keys, StopLogin: c.login.Uninstall}
	if word == "run" {
		return pairing.Run(ctx)
	}
	_, err = pairing.Remove(ctx)
	return err
}

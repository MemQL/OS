// Command memql-fleet runs a single local inference worker.
package main

import (
	"context"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
	"golang.org/x/term"
)

const help = `memql-fleet setup [--name NAME] [--models TAG,TAG] [--login] [--allow-battery] [--file-key] https://os.example.org
memql-fleet run | status | pause | resume | remove
All commands accept --dir PATH. Use setup without --models to list eligible local models.
Use --download with setup to request the recommended model with confirmation.
Setup reads the one-use code from the terminal. Never put a code or key on the command line.`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := command(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type environment struct {
	runtime string
	roots   *x509.CertPool
	inspect func() (host.Info, error)
	prompt  func(string) (string, error)
}

func command(ctx context.Context, args []string) error {
	return environment{runtime: machine.DefaultRuntime, inspect: host.Inspect, prompt: hidden}.command(ctx, args)
}

func (env environment) command(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Println(help)
		return nil
	}
	fs := flag.NewFlagSet("memql-fleet", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	root, err := os.UserConfigDir()
	if err != nil {
		return local.ErrPrivate
	}
	dir := fs.String("dir", filepath.Join(root, "MemQL", "Fleet"), "settings directory")
	var name, models string
	var login, download, battery, fileKey bool
	switch args[0] {
	case "setup":
		fs.StringVar(&name, "name", "Local worker", "machine name")
		fs.StringVar(&models, "models", "", "exact local tags")
		fs.BoolVar(&login, "login", false, "start at login")
		fs.BoolVar(&download, "download", false, "offer a model download")
		fs.BoolVar(&battery, "allow-battery", false, "allow battery power")
		fs.BoolVar(&fileKey, "file-key", false, "private file instead of Keychain")
	case "run", "status", "pause", "resume", "remove":
	default:
		return errors.New(help)
	}
	if fs.Parse(args[1:]) != nil || args[0] == "setup" && fs.NArg() != 1 || args[0] != "setup" && fs.NArg() != 0 {
		return errors.New(help)
	}
	*dir, err = filepath.Abs(*dir)
	if err != nil {
		return local.ErrPrivate
	}
	if args[0] != "setup" {
		if _, err := os.Lstat(*dir); err != nil {
			return errors.New("Fleet is not configured")
		}
	}
	if err := local.PrivateDir(*dir); err != nil {
		return err
	}
	if args[0] == "setup" {
		return env.setup(ctx, *dir, fs.Arg(0), name, models, login, download, battery, fileKey)
	}
	s, err := local.Load(*dir)
	if err != nil {
		return err
	}
	c, err := machine.New(s.Instance, env.runtime, env.roots, env.inspect)
	if err != nil {
		return err
	}
	defer c.Close()
	pairing := local.Pairing{Dir: *dir, Config: s, Client: c, Keys: storage(s, *dir), StopLogin: host.Fleet.Uninstall}
	switch args[0] {
	case "status":
		fmt.Printf("Instance %s\nStart at login %t\nAllow battery %t\n", s.Instance, s.Login, s.AllowBattery)
		for _, m := range s.Models {
			fmt.Printf("Allowed model %s\n", m.Name)
		}
		paused, running, state, err := local.Standing(*dir)
		switch {
		case err != nil:
			return err
		case paused:
			fmt.Println("Paused")
		case running:
			fmt.Println("Running", state)
		default:
			fmt.Println("Stopped")
		}
		return nil
	case "pause":
		return local.Pause(*dir)
	case "resume":
		if err := local.Resume(*dir); err != nil {
			return err
		}
		if !s.Login {
			fmt.Println("Enabled. If stopped, start with memql-fleet run.")
		}
		return nil
	case "remove":
		return remove(ctx, pairing)
	default:
		return pairing.Run(ctx)
	}
}

func storage(s local.Config, dir string) local.Vault {
	if s.FileKey {
		return local.FileVault{Dir: dir}
	}
	return host.Keychain{}
}

func hidden(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	defer clear(b)
	return string(b), err
}
func (env environment) setup(ctx context.Context, dir, instance, name, models string, login, download, battery, fileKey bool) error {
	lock, err := local.TryLock(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if _, err := os.Lstat(filepath.Join(dir, "settings.json")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("settings already exist, use a different directory or remove the old pairing")
	}
	c, err := machine.New(instance, env.runtime, env.roots, env.inspect)
	if err != nil {
		return err
	}
	defer c.Close()
	info, err := env.inspect()
	if err != nil || !host.Supported(info) {
		return errors.New("requires Apple Silicon with macOS 13 or later and 16 GiB of memory")
	}
	fmt.Printf("%s, %s, %d GiB RAM, %d GiB available, %d GiB disk free\n", info.Chip, info.System, info.MemoryGB, info.FreeBytes>>30, info.DiskBytes>>30)
	list, err := c.Inventory(ctx)
	if err != nil {
		return err
	}
	fmt.Println("Eligible local models", strings.Join(slices.Sorted(maps.Keys(list)), ", "))
	fmt.Println("Recommended for small edits", machine.Recommended)
	if download {
		if _, ok := list[machine.Recommended]; !ok {
			yes, err := env.prompt("Download " + machine.Recommended + " (about 3.32 GB) through the local runtime? Type yes to agree (hidden) ")
			if err != nil || yes != "yes" {
				return errors.New("download declined")
			}
			if err := c.DownloadRecommended(ctx, battery); err != nil {
				return err
			}
		}
		if models == "" {
			models = machine.Recommended
		}
	}
	if models == "" {
		fmt.Println("Choose exact tags with --models. No pairing attempted.")
		return nil
	}
	fmt.Println("Pair with", instance, "as", name)
	if fileKey {
		fmt.Println("Development mode stores the machine key in a private file.")
	}
	s, key, err := c.Setup(ctx, name, strings.Split(models, ","), battery, func() (string, error) { return env.prompt("Enter pairing code (hidden) ") })
	if err != nil {
		return err
	}
	settings := local.Config{Settings: s, Login: login, FileKey: fileKey}
	v := storage(settings, dir)
	if err := v.Put(settings.Account(), key); err != nil {
		return errors.New("cannot store the key. Revoke this new device on the instance")
	}
	if err := settings.Save(dir, false); err != nil {
		if v.Delete(settings.Account()) != nil {
			return errors.New("key cleanup failed. Revoke this device and check local key storage")
		}
		return errors.New("cannot save settings. Revoke this new device on the instance")
	}
	fmt.Println("Paired. Revoke the device on the instance when retiring it.")
	if login {
		exe, err := os.Executable()
		if err != nil {
			return errors.New("paired but cannot find executable")
		}
		lock.Close()
		if err := host.Fleet.Install(exe, dir); err != nil {
			return errors.New("paired but login job failed. Use run in the foreground or remove to unpair")
		}
		return nil
	}
	fmt.Println("Starting in the foreground. Press Control-C to stop.")
	return local.Pairing{Dir: dir, Config: settings, Client: c, Keys: v}.Work(ctx, key)
}

func remove(ctx context.Context, p local.Pairing) error {
	told, err := p.Remove(ctx)
	if err != nil {
		return err
	}
	if !told {
		fmt.Println("Offline notification was not acknowledged.")
	}
	fmt.Println("Removed locally. Revoke the machine on the instance to invalidate the device key.")
	return nil
}

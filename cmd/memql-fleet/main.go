// Command memql-fleet runs a single local inference worker.
package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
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
	"time"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/host"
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
		return errPrivate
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
		return errPrivate
	}
	if args[0] != "setup" {
		if _, err := os.Lstat(*dir); err != nil {
			return errors.New("Fleet is not configured")
		}
	}
	if err := privateDir(*dir); err != nil {
		return err
	}
	if args[0] == "setup" {
		return env.setup(ctx, *dir, fs.Arg(0), name, models, login, download, battery, fileKey)
	}
	var s config
	data, err := read(*dir, "settings.json")
	if err != nil || json.Unmarshal(data, &s) != nil || s.ID == "" || len(s.Models) == 0 {
		return errors.New("no valid pairing in this directory")
	}
	c, err := machine.New(s.Instance, env.runtime, env.roots, env.inspect)
	if err != nil {
		return err
	}
	defer c.Close()
	switch args[0] {
	case "status":
		fmt.Printf("Instance %s\nStart at login %t\nAllow battery %t\n", s.Instance, s.Login, s.AllowBattery)
		for _, m := range s.Models {
			fmt.Printf("Allowed model %s\n", m.Name)
		}
		if paused(*dir) {
			fmt.Println("Paused")
			return nil
		}
		lock, err := tryLock(*dir)
		if err == nil {
			lock.Close()
			fmt.Println("Stopped")
			return nil
		}
		if errors.Is(err, errPrivate) {
			return err
		}
		state, _ := read(*dir, "state")
		fmt.Println("Running", string(state))
		return nil
	case "pause":
		return pause(*dir)
	case "resume":
		if err := resume(*dir); err != nil {
			return err
		}
		if !s.Login {
			fmt.Println("Enabled. If stopped, start with memql-fleet run.")
		}
		return nil
	case "remove":
		return remove(ctx, *dir, s, c)
	default:
		return run(ctx, *dir, s, c)
	}
}

func storage(s config, dir string) vault {
	if s.FileKey {
		return fileVault{dir}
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
	lock, err := tryLock(dir)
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
	settings := config{s, login, fileKey}
	v := storage(settings, dir)
	if err := v.Put(settings.account(), key); err != nil {
		return errors.New("cannot store the key. Revoke this new device on the instance")
	}
	data, _ := json.MarshalIndent(settings, "", "  ")
	if err := write(dir, "settings.json", data, false); err != nil {
		if v.Delete(settings.account()) != nil {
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
		if err := host.Install(exe, dir); err != nil {
			return errors.New("paired but login job failed. Use run in the foreground or remove to unpair")
		}
		return nil
	}
	fmt.Println("Starting in the foreground. Press Control-C to stop.")
	return supervise(ctx, dir, func(ctx context.Context) error { return work(ctx, dir, c, s, key) })
}

func run(ctx context.Context, dir string, s config, c *machine.Client) error {
	lock, err := tryLock(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	key, err := storage(s, dir).Get(s.account())
	if err != nil {
		return errors.New("cannot load machine key")
	}
	return supervise(ctx, dir, func(ctx context.Context) error { return work(ctx, dir, c, s.Settings, key) })
}
func work(ctx context.Context, dir string, c *machine.Client, s machine.Settings, key string) error {
	last := ""
	return c.Run(ctx, s, key, func(status string) {
		if status != last {
			if write(dir, "state", []byte(status), true) == nil {
				last = status
			}
		}
	})
}

// Observe a persistent pause even during a long poll, a retry or a call.
// Wait for the previous loop to finish before accepting a resume.
func supervise(ctx context.Context, dir string, start func(context.Context) error) error {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		if removing(dir) {
			return nil
		}
		if paused(dir) {
			select {
			case <-ctx.Done():
				return nil
			case <-tick.C:
				continue
			}
		}
		active, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- start(active) }()
		for active.Err() == nil {
			select {
			case <-active.Done():
			case err := <-done:
				stop()
				return err
			case <-tick.C:
				if paused(dir) || removing(dir) {
					stop()
				}
			}
		}
		stop()
		if err := <-done; err != nil {
			return err
		}
	}
	return nil
}

func removing(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, "removing"))
	return !errors.Is(err, os.ErrNotExist)
}
func remove(ctx context.Context, dir string, s config, c *machine.Client) error {
	if err := write(dir, "removing", []byte("stop"), true); err != nil {
		return err
	}
	defer os.Remove(filepath.Join(dir, "removing"))
	if err := pause(dir); err != nil {
		return err
	}
	if s.Login {
		if err := host.Uninstall(dir); err != nil {
			return err
		}
	}
	var lock *os.File
	for i := 0; i < 60; i++ {
		var err error
		lock, err = tryLock(dir)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		time.Sleep(100 * time.Millisecond)
	}
	if lock == nil {
		return errors.New("paused. Stop the foreground worker and retry remove")
	}
	defer lock.Close()
	v := storage(s, dir)
	key, err := v.Get(s.account())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("cannot read the machine key. Local settings retained")
	}
	if err == nil {
		if err := c.Bye(ctx, key); err != nil {
			fmt.Println("Offline notification was not acknowledged.")
		}
		if v.Delete(s.account()) != nil {
			return errors.New("cannot delete key. Local settings retained")
		}
	}
	for _, name := range []string{"state", "paused", "settings.json"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errPrivate
		}
	}
	fmt.Println("Removed locally. Revoke the machine on the instance to invalidate the device key.")
	return nil
}

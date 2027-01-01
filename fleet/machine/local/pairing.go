package local

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/MemQL/OS/fleet/machine"
)

// ErrRunning is said of a folder that another process works for.
var ErrRunning = errors.New("worker is running")

// Why a pairing could not be removed. Its settings are still there.
var (
	ErrAtWork    = errors.New("paused. Stop the foreground worker and retry remove")
	ErrKeyRead   = errors.New("cannot read the machine key. Local settings retained")
	ErrKeyDelete = errors.New("cannot delete key. Local settings retained")
)

// Pairing is one folder at work: its settings, the instance it talks to, and
// where its key is.
type Pairing struct {
	Dir    string
	Config Config
	Client *machine.Client
	Keys   Vault
	// StopLogin takes back the folder's login job.
	StopLogin func(dir string) error
	// Beside runs next to the work, and stops when it does: with a pause too, here or on
	// the instance's page.
	Beside func(ctx context.Context, key string)
}

// Load reads the settings of the pairing in a folder.
func Load(dir string) (Config, error) {
	var s Config
	data, err := Read(dir, "settings.json")
	if err != nil || json.Unmarshal(data, &s) != nil || s.ID == "" || len(s.Models) == 0 && !s.AnyModel {
		return Config{}, errors.New("no valid pairing in this directory")
	}
	return s, nil
}

// Save writes them. A folder's first settings never replace others.
func (s Config) Save(dir string, replace bool) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return Write(dir, "settings.json", data, replace)
}

// Standing is what a pairing is doing: paused, or running with what it says of
// itself, or neither.
func Standing(dir string) (paused, running bool, says string, err error) {
	if Paused(dir) {
		return true, false, "", nil
	}
	lock, err := TryLock(dir)
	if err == nil {
		lock.Close()
		return false, false, "", nil
	}
	if errors.Is(err, ErrPrivate) {
		return false, false, "", err
	}
	state, _ := Read(dir, "state")
	return false, true, string(state), nil
}

// Run works for the instance until ctx ends or the pairing is removed.
func (p Pairing) Run(ctx context.Context) error {
	lock, err := TryLock(p.Dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	key, err := p.Keys.Get(p.Config.Account())
	if err != nil {
		return errors.New("cannot load machine key")
	}
	return p.Work(ctx, key)
}

// Work is Run for whoever holds the folder's lock and the key already.
func (p Pairing) Work(ctx context.Context, key string) error {
	if p.Config.AnyModel {
		p.Client.Keep = func(models []machine.Model) {
			p.Config.Models = models
			_ = p.Config.Save(p.Dir, true)
		}
	}
	return Supervise(ctx, p.Dir, func(ctx context.Context) error {
		if p.Beside != nil {
			var stop func()
			rest := func(resting bool) {
				if stop != nil {
					stop()
					stop = nil
				}
				if resting {
					return
				}
				beside, end := context.WithCancel(ctx)
				done := make(chan struct{})
				go func() { defer close(done); p.Beside(beside, key) }()
				stop = func() { end(); <-done }
			}
			rest(false)
			defer rest(true)
			p.Client.Rest = rest
		}
		last := ""
		return p.Client.Run(ctx, p.Config.Settings, key, func(status string) {
			if status != last {
				if Write(p.Dir, "state", []byte(status), true) == nil {
					last = status
				}
			}
		})
	})
}

// Supervise runs start while the pairing is not paused, until it is removed. It
// observes a persistent pause even during a long poll, a retry or a call, and
// waits for the previous loop to finish before accepting a resume.
func Supervise(ctx context.Context, dir string, start func(context.Context) error) error {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		if removing(dir) {
			return nil
		}
		if Paused(dir) {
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
				if Paused(dir) || removing(dir) {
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

// Stop ends the pairing's work here and takes its login job away. Whoever calls
// it holds the folder's lock until they close what it returns.
func (p Pairing) Stop(ctx context.Context) (*os.File, error) {
	if err := Write(p.Dir, "removing", []byte("stop"), true); err != nil {
		return nil, err
	}
	defer os.Remove(filepath.Join(p.Dir, "removing"))
	if p.Config.Login {
		if err := p.StopLogin(p.Dir); err != nil {
			return nil, err
		}
	}
	for range 150 {
		if lock, err := TryLock(p.Dir); err == nil {
			return lock, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, ErrRunning
}

// Remove stops the pairing and forgets it: its login job, its key and its
// settings. told is whether the instance heard that the machine is leaving. The
// instance still knows the key: only there is it taken away for good.
func (p Pairing) Remove(ctx context.Context) (told bool, err error) {
	if err := Pause(p.Dir); err != nil {
		return false, err
	}
	lock, err := p.Stop(ctx)
	if errors.Is(err, ErrRunning) {
		return false, ErrAtWork
	}
	if err != nil {
		return false, err
	}
	defer lock.Close()
	key, err := p.Keys.Get(p.Config.Account())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, ErrKeyRead
	}
	if err == nil {
		told = p.Client.Bye(ctx, key) == nil
		if p.Keys.Delete(p.Config.Account()) != nil {
			return told, ErrKeyDelete
		}
	}
	for _, name := range []string{"state", "paused", "settings.json"} {
		if err := os.Remove(filepath.Join(p.Dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return told, ErrPrivate
		}
	}
	return told, nil
}

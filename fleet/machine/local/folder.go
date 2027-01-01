// Package local is a pairing as it is kept on the person's own machine: one
// folder for each, with its settings, its key or where that is, and whether it
// is paused. The programs that work for an instance share it.
package local

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MemQL/OS/fleet/machine"
)

// Config is what a folder's settings.json holds. It names no key.
type Config struct {
	machine.Settings
	Login   bool `json:"login"`
	FileKey bool `json:"fileKey"`
	// ExtensionAgents is local permission to probe and offer installed agents
	// to this instance. Missing on existing connections means disabled.
	ExtensionAgents bool `json:"extensionAgents,omitempty"`
	// What the person calls the machine, and whose fleet it is in, in words.
	Name  string `json:"name,omitempty"`
	Fleet string `json:"fleet,omitempty"`
}

// Account is what the pairing's key is stored under.
func (s Config) Account() string { return s.Instance + "/" + s.ID }

// Vault keeps the key of a pairing.
type Vault interface {
	Put(string, string) error
	Get(string) (string, error)
	Delete(string) error
}

var ErrPrivate = errors.New("Fleet needs a private directory and private files owned by the current user")

// PrivateDir makes a folder that only this person can open, or checks that it is
// one.
func PrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return ErrPrivate
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || alone(dir) != nil || !private(info) {
		return ErrPrivate
	}
	return nil
}

func TryLock(dir string) (*os.File, error) {
	f, err := open(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, ErrPrivate
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !private(info) {
		f.Close()
		return nil, ErrPrivate
	}
	if lock(f) != nil {
		f.Close()
		return nil, ErrRunning
	}
	return f, nil
}

// Locked is whether a process holds the folder's lock. Looking leaves nothing there.
func Locked(dir string) bool {
	f, err := open(filepath.Join(dir, "lock"), os.O_RDWR)
	if err != nil {
		return false
	}
	defer f.Close()
	return lock(f) != nil
}

// Read takes a private file of the folder, and never one that a link leads to. A file
// that is replaced at this very moment has lost its name by the time it is looked at:
// then it is read again, which gives the new one.
func Read(dir, name string) (b []byte, err error) {
	for range 5 {
		if b, err = readOnce(dir, name); err == nil || errors.Is(err, os.ErrNotExist) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	return b, err
}

func readOnce(dir, name string) ([]byte, error) {
	f, err := open(filepath.Join(dir, name), os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !private(info) || info.Size() > 64<<10 {
		return nil, ErrPrivate
	}
	return io.ReadAll(io.LimitReader(f, 64<<10))
}
func Write(dir, name string, b []byte, replace bool) error {
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return ErrPrivate
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return ErrPrivate
	}
	return place(f.Name(), filepath.Join(dir, name), replace)
}

// Move gives a file the name of another one, which is gone then.
func Move(from, to string) error { return place(from, to, true) }

// FileVault keeps the key in a private file of the folder. It binds the key to its
// original instance and device, even when settings are later edited. Where a
// file's privacy is not enough, Seal closes it for this person and Unseal opens it.
type FileVault struct {
	Dir          string
	Seal, Unseal func([]byte) ([]byte, error)
}
type secret struct{ Account, Key string }

func (v FileVault) Put(id, key string) error {
	b, _ := json.Marshal(secret{id, key})
	defer clear(b)
	if v.Seal != nil {
		sealed, err := v.Seal(b)
		if err != nil {
			return ErrPrivate
		}
		b = sealed
	}
	return Write(v.Dir, "key", b, false)
}
func (v FileVault) Get(id string) (string, error) {
	b, err := Read(v.Dir, "key")
	if err != nil {
		return "", err
	}
	defer clear(b)
	k, err := v.opened(b)
	if errors.Is(err, errSealed) {
		return "", os.ErrNotExist
	}
	if err != nil || k.Account != id {
		return "", ErrPrivate
	}
	return k.Key, nil
}

// errSealed is said of a key that opens for nobody any more, which is as good as none.
// Windows seals with the person's password, and somebody else may have set a new one.
var errSealed = errors.New("sealed for good")

func (v FileVault) opened(b []byte) (secret, error) {
	var k secret
	if v.Unseal != nil {
		plain, err := v.Unseal(b)
		if err != nil {
			return k, errSealed
		}
		defer clear(plain)
		b = plain
	}
	return k, json.Unmarshal(b, &k)
}

// Delete takes away a key that others could read as well. It never follows a
// substitute link, and leaves a file that is another's.
func (v FileVault) Delete(id string) error {
	path := filepath.Join(v.Dir, "key")
	f, err := open(path, os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return ErrPrivate
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 || !owned(info) {
		return ErrPrivate
	}
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	defer clear(b)
	if err != nil {
		return ErrPrivate
	}
	if k, err := v.opened(b); err != nil || k.Account != id {
		return ErrPrivate
	}
	return os.Remove(path)
}

// Log writes a line into the folder's private log, which never grows beyond a
// megabyte: the older half is in log.old.
func Log(dir, line string) error {
	const name = "log"
	if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && info.Size() > 512<<10 {
		_ = os.Rename(filepath.Join(dir, name), filepath.Join(dir, name+".old"))
	}
	f, err := open(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_APPEND)
	if err != nil {
		return ErrPrivate
	}
	_, err = f.WriteString(time.Now().UTC().Format(time.RFC3339) + " " + strings.Join(strings.Fields(line), " ") + "\n")
	return errors.Join(err, f.Close())
}

// Delete takes a folder away. On Windows a program that has just ended, and
// whatever checks programs there, may hold its files for a moment.
func Delete(dir string) (err error) {
	for range 40 {
		if err = os.RemoveAll(dir); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

func Pause(dir string) error { return Write(dir, "paused", []byte("paused\n"), true) }
func Paused(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, "paused"))
	return !errors.Is(err, os.ErrNotExist)
}
func Resume(dir string) error {
	err := os.Remove(filepath.Join(dir, "paused"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

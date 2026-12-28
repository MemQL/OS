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
	"syscall"

	"github.com/MemQL/OS/fleet/machine"
)

// Config is what a folder's settings.json holds. It names no key.
type Config struct {
	machine.Settings
	Login   bool `json:"login"`
	FileKey bool `json:"fileKey"`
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

func private(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && (info.IsDir() || st.Nlink == 1) && int(st.Uid) == os.Getuid() && info.Mode().Perm()&0077 == 0
}

func PrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return ErrPrivate
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !private(info) {
		return ErrPrivate
	}
	return nil
}

func TryLock(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, ErrPrivate
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !private(info) {
		f.Close()
		return nil, ErrPrivate
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, ErrRunning
	}
	return f, nil
}
func Read(dir, name string) ([]byte, error) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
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
	path := filepath.Join(dir, name)
	if replace {
		return os.Rename(f.Name(), path)
	}
	return os.Link(f.Name(), path)
}

// The explicitly selected development backend binds the key to its
// original instance and device, even when settings are later edited.
type FileVault struct{ Dir string }
type secret struct{ Account, Key string }

func (v FileVault) Put(id, key string) error {
	b, _ := json.Marshal(secret{id, key})
	defer clear(b)
	return Write(v.Dir, "key", b, false)
}
func (v FileVault) Get(id string) (string, error) {
	b, err := Read(v.Dir, "key")
	if err != nil {
		return "", err
	}
	defer clear(b)
	var k secret
	if json.Unmarshal(b, &k) != nil || k.Account != id {
		return "", ErrPrivate
	}
	return k.Key, nil
}
func (v FileVault) Delete(id string) error {
	// Never follow a substitute link or change permissions on another file.
	path := filepath.Join(v.Dir, "key")
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return ErrPrivate
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return ErrPrivate
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Getuid() || st.Nlink != 1 {
		return ErrPrivate
	}
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	defer clear(b)
	var k secret
	if err != nil || json.Unmarshal(b, &k) != nil || k.Account != id {
		return ErrPrivate
	}
	return os.Remove(path)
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

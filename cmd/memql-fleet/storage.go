package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/MemQL/OS/fleet/machine"
)

type config struct {
	machine.Settings
	Login   bool `json:"login"`
	FileKey bool `json:"fileKey"`
}

func (s config) account() string { return s.Instance + "/" + s.ID }

type vault interface {
	Put(string, string) error
	Get(string) (string, error)
	Delete(string) error
}

var errPrivate = errors.New("Fleet needs a private directory and private files owned by the current user")

func private(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && (info.IsDir() || st.Nlink == 1) && int(st.Uid) == os.Getuid() && info.Mode().Perm()&0077 == 0
}

func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return errPrivate
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !private(info) {
		return errPrivate
	}
	return nil
}

func tryLock(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, errPrivate
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !private(info) {
		f.Close()
		return nil, errPrivate
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errors.New("worker is running")
	}
	return f, nil
}
func read(dir, name string) ([]byte, error) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !private(info) || info.Size() > 64<<10 {
		return nil, errPrivate
	}
	return io.ReadAll(io.LimitReader(f, 64<<10))
}
func write(dir, name string, b []byte, replace bool) error {
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return errPrivate
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errPrivate
	}
	path := filepath.Join(dir, name)
	if replace {
		return os.Rename(f.Name(), path)
	}
	return os.Link(f.Name(), path)
}

// The explicitly selected development backend binds the key to its
// original instance and device, even when settings are later edited.
type fileVault struct{ dir string }
type secret struct{ Account, Key string }

func (v fileVault) Put(id, key string) error {
	b, _ := json.Marshal(secret{id, key})
	defer clear(b)
	return write(v.dir, "key", b, false)
}
func (v fileVault) Get(id string) (string, error) {
	b, err := read(v.dir, "key")
	if err != nil {
		return "", err
	}
	defer clear(b)
	var k secret
	if json.Unmarshal(b, &k) != nil || k.Account != id {
		return "", errPrivate
	}
	return k.Key, nil
}
func (v fileVault) Delete(id string) error {
	// Never follow a substitute link or change permissions on another file.
	path := filepath.Join(v.dir, "key")
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errPrivate
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return errPrivate
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Getuid() || st.Nlink != 1 {
		return errPrivate
	}
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	defer clear(b)
	var k secret
	if err != nil || json.Unmarshal(b, &k) != nil || k.Account != id {
		return errPrivate
	}
	return os.Remove(path)
}

func pause(dir string) error { return write(dir, "paused", []byte("paused\n"), true) }
func paused(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, "paused"))
	return !errors.Is(err, os.ErrNotExist)
}
func resume(dir string) error {
	err := os.Remove(filepath.Join(dir, "paused"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

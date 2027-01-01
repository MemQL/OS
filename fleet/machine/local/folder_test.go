package local

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// byMode is whether the bits of a file say who may open it, as everywhere but on
// Windows. There a list goes with the folder (TestWhoMayOpenTheFolder).
const byMode = runtime.GOOS != "windows"

func TestStateDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fleet")
	if err := PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	lock, err := TryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := TryLock(dir); err == nil {
		t.Fatal("second client")
	}
	vault := FileVault{Dir: dir}
	value := strings.Repeat("x", 47)
	if err := vault.Put("id", value); err != nil {
		t.Fatal(err)
	}
	if v, err := vault.Get("id"); err != nil || v != value {
		t.Fatal("read")
	}
	if err := vault.Put("id", "other"); err == nil {
		t.Fatal("overwrote device")
	}
	if err := os.Chmod(filepath.Join(dir, "key"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Get("id"); byMode && err == nil {
		t.Fatal("read exposed key")
	}
	if err := vault.Delete("id"); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Get("id"); err == nil {
		t.Fatal("retained key")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if byMode && PrivateDir(dir) == nil {
		t.Fatal("accepted public directory")
	}
}
func TestScopedVaultAndState(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	v := FileVault{Dir: dir}
	if err := v.Put("origin-a", "sentinel"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get("origin-b"); err == nil {
		t.Fatal("changed origin")
	}
	if v.Delete("origin-b") == nil {
		t.Fatal("removed other pairing")
	}
	if err := Pause(dir); err != nil || !Paused(dir) {
		t.Fatal("pause should persist")
	}
	if err := Resume(dir); err != nil || Paused(dir) {
		t.Fatal("resume")
	}
	if err := v.Delete("origin-a"); err != nil {
		t.Fatal(err)
	}
}

func TestRejectReplacedStorage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fleet")
	if err := PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	v := FileVault{Dir: dir}
	if err := v.Put("id", "private"); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "key")
	copy := filepath.Join(dir, "extra")
	if byMode {
		if err := os.Link(key, copy); err != nil {
			t.Fatal(err)
		}
		if _, err := v.Get("id"); err == nil {
			t.Fatal("read hard-linked key")
		}
		if err := v.Delete("id"); err == nil {
			t.Fatal("partial cleanup")
		}
		if err := os.Remove(key); err != nil {
			t.Fatal(err)
		}
	} else if err := os.Rename(key, copy); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(copy, key); err != nil {
		if !byMode {
			t.Skip("this person may not make links here:", err)
		}
		t.Fatal(err)
	}
	if _, err := v.Get("id"); err == nil {
		t.Fatal("followed link")
	}
}

// Where a file's privacy is not enough, what stands in it is closed.
func TestASealedKey(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	turned := func(b []byte) ([]byte, error) {
		out := make([]byte, len(b))
		for i := range b {
			out[i] = b[i] ^ 0x5a
		}
		return out, nil
	}
	refused := func([]byte) ([]byte, error) { return nil, os.ErrPermission }
	v := FileVault{Dir: dir, Seal: turned, Unseal: turned}
	if err := v.Put("origin/id", "sentinel"); err != nil {
		t.Fatal(err)
	}
	if b, err := Read(dir, "key"); err != nil || strings.Contains(string(b), "sentinel") {
		t.Errorf("the file shows the key: %q %v", b, err)
	}
	if k, err := v.Get("origin/id"); err != nil || k != "sentinel" {
		t.Error(k, err)
	}
	for what, other := range map[string]FileVault{"a plain one": {Dir: dir}, "somebody else's": {Dir: dir, Seal: refused, Unseal: refused}} {
		if _, err := other.Get("origin/id"); err == nil || other.Delete("origin/id") == nil {
			t.Error(what, "opened it")
		}
	}
	// One that opens for nobody any more is as good as none.
	if _, err := (FileVault{Dir: dir, Seal: refused, Unseal: refused}).Get("origin/id"); !errors.Is(err, os.ErrNotExist) {
		t.Error("it is said to be there:", err)
	}
	if _, err := (FileVault{Dir: dir, Seal: turned, Unseal: turned}).Get("origin/other"); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Error("the key of another machine:", err)
	}
	if err := v.Delete("origin/id"); err != nil {
		t.Error(err)
	}
	if err := (FileVault{Dir: dir, Seal: refused}).Put("origin/id", "sentinel"); err == nil {
		t.Error("a key that could not be closed was kept")
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Error("left", left)
	}
}

// The log is private, holds one line for each thing, and does not grow for ever.
func TestTheLog(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"first", "second\nwith two\r\nlines"} {
		if err := Log(dir, line); err != nil {
			t.Fatal(err)
		}
	}
	b, err := Read(dir, "log")
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if err != nil || len(lines) != 2 || !strings.HasSuffix(lines[0], "Z first") || !strings.HasSuffix(lines[1], "Z second with two lines") {
		t.Fatalf("%v %q", err, lines)
	}
	long := strings.Repeat("a", 64<<10)
	for range 24 {
		if err := Log(dir, long); err != nil {
			t.Fatal(err)
		}
	}
	var size int64
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		info, _ := f.Info()
		size += info.Size()
	}
	if len(files) != 2 || size > 1300<<10 {
		t.Error(len(files), "files with", size, "bytes")
	}
	if err := Delete(dir); err != nil {
		t.Error(err)
	}
}

func TestWhoHoldsTheLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "folder")
	if err := PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(dir); Locked(dir) || err != nil || len(left) != 0 {
		t.Error("nobody holds it:", left, err)
	}
	held, err := TryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !Locked(dir) {
		t.Error("it is held")
	}
	held.Close()
	if Locked(dir) {
		t.Error("it was let go")
	}
}

// A file is replaced while others read it, many times a minute during a download. Who
// reads it gets the one or the other, never a no.
func TestAFileThatIsReplacedWhileItIsRead(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fleet")
	if err := PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := Write(dir, "state", []byte("one"), true); err != nil {
		t.Fatal(err)
	}
	ends := make(chan error, 1)
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		var err error
		for ctx.Err() == nil && err == nil {
			err = Write(dir, "state", []byte("two"), true)
		}
		ends <- err
	}()
	for i := range 3000 {
		if b, err := Read(dir, "state"); err != nil || len(b) != 3 {
			t.Errorf("the %d. time: %q %v", i+1, b, err)
			break
		}
	}
	stop()
	if err := <-ends; err != nil {
		t.Error("it could not be replaced:", err)
	}
}

package local

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
	vault := FileVault{dir}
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
	if _, err := vault.Get("id"); err == nil {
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
	if PrivateDir(dir) == nil {
		t.Fatal("accepted public directory")
	}
}
func TestScopedVaultAndState(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	v := FileVault{dir}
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
	v := FileVault{dir}
	if err := v.Put("id", "private"); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "key")
	copy := filepath.Join(dir, "extra")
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
	if err := os.Symlink(copy, key); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get("id"); err == nil {
		t.Fatal("followed link")
	}
}

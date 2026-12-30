package people

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/MemQL/Engine/component/filestore"
)

func TestUploadedFilesAreDeletedAndNothingElse(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	write := func(in, name string) {
		t.Helper()
		file := filepath.Join(in, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, []byte("words"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"spaces/a/one.pdf", "spaces/a/two.pdf", "sites/shop/index.html"} {
		write(dir, name)
	}
	write(outside, "kept.pdf")
	if err := os.Symlink(outside, filepath.Join(dir, "spaces", "link")); err != nil {
		t.Fatal(err)
	}
	files := []string{"spaces/a/one.pdf", "spaces/a/gone.pdf", "spaces/a/one.pdf/deeper", "spaces/a", "sites/shop/index.html",
		"https://example.test/spaces/a/two.pdf"}
	// Once more is no error: the transaction around it can be taken back.
	for range 2 {
		if err := deleteFiles(dir, files); err != nil {
			t.Fatal(err)
		}
	}
	if err := deleteFiles(dir, []string{"spaces/link/kept.pdf"}); err == nil {
		t.Error("a link led out of the store")
	}
	for name, stays := range map[string]bool{
		filepath.Join(dir, "spaces/a/one.pdf"): false, filepath.Join(dir, "spaces/a/two.pdf"): true,
		filepath.Join(dir, "sites/shop/index.html"): true, filepath.Join(outside, "kept.pdf"): true,
	} {
		if _, err := os.Stat(name); (err == nil) != stays {
			t.Errorf("%s: %v, want it to stay: %v", name, err, stays)
		}
	}
	if err := deleteFiles("", []string{"spaces/a/two.pdf"}); !errors.Is(err, filestore.ErrNotConfigured) {
		t.Errorf("without a file store: %v", err)
	}
	if err := deleteFiles("", []string{"sites/shop/index.html"}); err != nil {
		t.Errorf("without a file store and without an upload: %v", err)
	}
	if err := deleteFiles(t.TempDir(), []string{"spaces/a/two.pdf"}); err == nil {
		t.Error("the place for uploads is missing, and nobody hears of it")
	}
	if err := deleteFiles(t.TempDir(), []string{"sites/shop/index.html"}); err != nil {
		t.Errorf("without a place for uploads and without an upload: %v", err)
	}
	for _, name := range []string{"spaces/../sites/shop/index.html", "spaces/a//two.pdf", "spaces/"} {
		if err := deleteFiles(dir, []string{"spaces/a/two.pdf", name}); err == nil {
			t.Errorf("%q can't be read, and nobody hears of it", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "spaces/a/two.pdf")); err != nil {
		t.Errorf("a file was deleted though another name can't be read: %v", err)
	}
}

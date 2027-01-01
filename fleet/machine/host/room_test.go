package host

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A folder for models that is no whole path is not where they are: Ollama would look
// for it wherever it was started, and a "~" in quotes stays one.
func TestWhereTheModelsAre(t *testing.T) {
	home := t.TempDir()
	own := filepath.Join(home, ".ollama", "models")
	for set, want := range map[string]string{"": own, "~/models": own, "models": own, filepath.Join(home, "elsewhere"): filepath.Join(home, "elsewhere")} {
		t.Setenv("OLLAMA_MODELS", set)
		if got := ModelFolder(home); got != want {
			t.Errorf("%q: %q, want %q", set, got, want)
		}
		if room, err := diskSpace(); err != nil || room == 0 {
			t.Errorf("%q: %d %v", set, room, err)
		}
	}
}

// The free space is that of the disk, whether the folder is there yet or not, and
// whether this person may look into it or not.
func TestHowMuchRoomThereIs(t *testing.T) {
	home := t.TempDir()
	there, err := Room(home)
	if err != nil || there == 0 {
		t.Fatal(there, err)
	}
	near := func(a, b uint64) bool { return max(a, b)-min(a, b) < 2<<30 } // others write meanwhile
	if got, err := Room(filepath.Join(home, "not", "here", "yet")); err != nil || !near(got, there) {
		t.Error(got, there, err)
	}
	if _, err := Room("relative"); err == nil {
		t.Error("it measures a folder without its disk")
	}
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		return
	}
	closed := filepath.Join(home, "of another")
	if err := os.MkdirAll(filepath.Join(closed, ".ollama", "models"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0700) })
	if got, err := Room(filepath.Join(closed, ".ollama", "models")); err != nil || !near(got, there) {
		t.Error("a folder of another person's:", got, err)
	}
}

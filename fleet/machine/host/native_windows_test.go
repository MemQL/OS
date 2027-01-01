package host

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestAKeyIsSealedForThisPerson(t *testing.T) {
	plain := []byte("sentinel")
	sealed, err := Seal(plain)
	if err != nil || bytes.Contains(sealed, plain) {
		t.Fatalf("%q %v", sealed, err)
	}
	if got, err := Unseal(sealed); err != nil || !bytes.Equal(got, plain) {
		t.Errorf("%q %v", got, err)
	}
	sealed[len(sealed)-1] ^= 1
	if got, err := Unseal(sealed); err == nil {
		t.Errorf("opened a changed one: %q", got)
	}
}

func TestThePersonsOwnList(t *testing.T) {
	const name = "io.memql.machine.test"
	var list runKey
	t.Cleanup(func() { _ = list.remove(name) })
	if _, there, err := list.get(name); there || err != nil {
		t.Fatal(there, err)
	}
	if err := list.set(name, `"C:\none.exe" run`); err != nil {
		t.Fatal(err)
	}
	if line, there, err := list.get(name); line != `"C:\none.exe" run` || !there || err != nil {
		t.Error(line, there, err)
	}
	if err := list.remove(name); err != nil {
		t.Error(err)
	}
	if _, there, err := list.get(name); there || err != nil {
		t.Error("it is still there", err)
	}
}

// One at least of the graphics cards that Windows knows is in the computer.
func TestTheCardsThatAreThere(t *testing.T) {
	all := adapters()
	if len(all) == 0 {
		t.Skip("this Windows has no graphics card")
	}
	if !slices.ContainsFunc(all, func(a adapter) bool { return !a.gone }) {
		t.Errorf("%+v", all)
	}
}

// Models on a drive that is not plugged in say nothing about the rest of the computer.
func TestADriveThatIsNotThere(t *testing.T) {
	for letter := 'Z'; ; letter-- {
		if letter == 'C' {
			t.Skip("every drive is there")
		}
		folder := string(letter) + `:\models`
		if _, err := Room(folder); err == nil {
			continue
		}
		t.Setenv("OLLAMA_MODELS", folder)
		if info, err := Inspect(); err != nil || info.MemoryGB == 0 || info.DiskBytes != 0 {
			t.Errorf("%+v %v", info, err)
		}
		return
	}
}

// A program in the background goes on by itself, and opens no window.
func TestAProgramInTheBackground(t *testing.T) {
	made := filepath.Join(t.TempDir(), "made")
	shell := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	if err := background(shell, "/d", "/c", "mkdir", made); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(made); err == nil {
			return
		}
		if time.Now().After(end) {
			t.Fatal("it did nothing")
		}
	}
}

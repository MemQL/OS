package setup

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
)

// thisSystem is the one that the test runs on.
func thisSystem() string {
	switch runtime.GOOS {
	case "darwin":
		return contract.Mac
	case "windows":
		return contract.Windows
	}
	return contract.Linux
}

// live is the folder for tests with the real programs, which fetch them. What they
// fetch stays there, for the next time.
func live(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("MEMQL_COCKPIT_LIVE")
	if dir == "" {
		t.Skip("uses this machine's Docker, and fetches Ollama: set MEMQL_COCKPIT_LIVE to a folder for it")
	}
	return dir
}

// The copy of Ollama is fetched, unpacked and started, gets a model and ends. The
// model is the smallest that there is, 46 MB.
func TestARealOllama(t *testing.T) {
	dir := live(t)
	info, err := host.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	card, _ := info.Card()
	home, _ := os.UserHomeDir()
	o := NewOllama(thisSystem(), info.ARM, card.Maker == host.AMD, home, dir, "http://127.0.0.1:11434")
	t.Logf("%+v\ntheir own is of use: %v, with its models in %s", info, o.Usable(t.Context()), o.keeps(t.Context(), true))
	if !o.Copied() {
		started := time.Now()
		if err := errors.Join(os.MkdirAll(o.Folder, 0700), o.get(t.Context(), func(int64) {})); err != nil {
			t.Fatal(err)
		}
		t.Log("fetched and unpacked in", time.Since(started))
	}
	at, err := address()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- o.serve(ctx, at, false) }()
	started := time.Now()
	for at.Version(t.Context()) != ollamaVersion {
		select {
		case err := <-ended:
			t.Fatal(err)
		case <-time.After(50 * time.Millisecond):
		}
	}
	t.Log("answers after", time.Since(started))
	const small = "all-minilm:22m"
	var most int64
	if err := at.pull(t.Context(), small, func(n int64) { most = max(most, n) }); err != nil || most < 40_000_000 {
		t.Error(most, err)
	}
	if err := at.pull(t.Context(), "all-minilm:no-such-one", func(int64) {}); err == nil {
		t.Error("it has a model that does not exist")
	} else {
		t.Log("a model that does not exist:", err)
	}
	if names, err := at.names(t.Context()); !names[small] || err != nil {
		t.Error(names, err)
	}
	if folder := at.folder(t.Context()); folder != o.models() {
		t.Errorf("it says that its models are in %q", folder)
	}
	if err := at.drop(t.Context(), small); err != nil {
		t.Error(err)
	}
	cancel()
	if err := <-ended; !errors.Is(err, context.Canceled) || at.Version(t.Context()) != "" {
		t.Error("it did not end:", err)
	}
}

// A real download is broken off again and again, as by a pause. Each time it goes on, and
// what had arrived stays, but for what was on its way in that moment. It fetches some of a
// model of 3 GB, and not all of it.
func TestARealDownloadThatIsBrokenOff(t *testing.T) {
	dir := live(t)
	home, _ := os.UserHomeDir()
	info, err := host.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	card, _ := info.Card()
	o := NewOllama(thisSystem(), info.ARM, card.Maker == host.AMD, home, dir, "http://127.0.0.1:11434")
	if !o.Copied() {
		if err := errors.Join(os.MkdirAll(o.Folder, 0700), o.get(t.Context(), func(int64) {})); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d downloads cannot be read before it begins", len(broken(o.pieces())))
	var before int64
	for round := range 5 {
		at, err := address()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		ended := make(chan error, 1)
		go func() { ended <- o.serve(ctx, at, true) }()
		for at.Version(ctx) == "" && ctx.Err() == nil {
			time.Sleep(50 * time.Millisecond)
		}
		var first, most int64
		err = at.pull(ctx, "qwen3.5:4b-q4_K_M", func(n int64) {
			if n > 700_000_000 && first == 0 { // the model's other file is 676 MB
				first = n
			}
			most = max(most, n)
		})
		if ctx.Err() == nil {
			t.Fatalf("round %d ended by itself: %v", round, err)
		}
		<-ended
		cancel()
		t.Logf("round %d: from %d MB to %d MB, %d downloads cannot be read", round, first/1e6, most/1e6, len(broken(o.pieces())))
		if most <= before || len(broken(o.pieces())) > 0 || round > 0 && first < before-50_000_000 {
			t.Errorf("round %d: %d MB had arrived before", round, before/1e6)
		}
		before = most
	}
}

// The seal is Docker's work, so only a real Docker can show that it holds. This
// fetches the workbench's image, some 45 MB, the first time.
func TestAWorkbenchIsSealed(t *testing.T) {
	dir := live(t)
	home, _ := os.UserHomeDir()
	d := NewDocker(thisSystem(), home, filepath.Join(dir, "docker"))
	e, err := d.Look(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", e)
	if _, err := d.Prepare(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	if err := d.Test(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	// The program notices a seal that is broken, one at a time.
	for broken, says := range map[string]string{
		"--network=none": "open: network", "--read-only": "", "--user=65532:65532": "open: administrator", "--pids-limit=128": "open: limits", "--memory=1536m": "open: limits",
	} {
		args := e.bench("memql-workbench-broken")
		for i, arg := range args {
			switch {
			case arg != broken:
			case broken == "--user=65532:65532":
				args[i] = "--user=0:0"
			case broken == "--memory=1536m":
				args[i], args[i+1] = "--label=a", "--label=b"
			default:
				args[i] = "--label=a"
			}
		}
		said, err := d.run(t.Context(), d.env(), e.Program, append(append([]string{"--host", e.End}, args...), sealed)...)
		// Without a right to write there, an open system stays closed to it.
		if says == "" && err != nil || says != "" && (err == nil || !strings.Contains(err.Error(), says)) {
			t.Errorf("without %s: %q %v", broken, said, err)
		}
	}
}

// Docker's own installer for a Mac is fetched, held against Docker's signature and
// copied to a folder of the test, 577 MB. A Docker.dmg in the live folder saves the
// download. What was copied is not opened.
func TestARealDockerDesktop(t *testing.T) {
	dir := live(t)
	if thisSystem() != contract.Mac {
		t.Skip("only on a Mac")
	}
	info, err := host.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	d := NewDocker(contract.Mac, home, filepath.Join(dir, "docker"))
	real, opened := d.run, 0
	d.run = func(ctx context.Context, env []string, program string, args ...string) (string, error) {
		if program == "/usr/bin/open" {
			opened++
			return "", nil
		}
		return real(ctx, env, program, args...)
	}
	// Apple has vouched for its own programs too, but they are not Docker's.
	if said, err := real(t.Context(), nil, "/usr/bin/codesign", "--verify", "--strict", signedByDocker, "/System/Applications/Calculator.app"); err == nil {
		t.Error("the signature of another program holds:", said)
	}
	most := int64(0)
	g := newGuide(d, info, filepath.Join(dir, "guide"), Talk{Say: t.Logf, Show: func(_ string, done, _ int64) { most = max(most, done) }})
	g.apps, g.long = t.TempDir(), 0
	if image := filepath.Join(dir, "Docker.dmg"); d.there(image) {
		shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, image) }))
		defer shop.Close()
		g.desktop = shop.URL + "/"
	}
	started := time.Now()
	err = g.mac(t.Context())
	// Where no Docker runs, this is as far as it gets without a person.
	if advice := Advice(""); err != nil && !errors.As(err, &advice) {
		t.Fatal(err)
	}
	t.Logf("%d bytes, in %s", most, time.Since(started))
	app := filepath.Join(g.apps, "Docker.app")
	if said, err := real(t.Context(), nil, "/usr/bin/codesign", "--verify", "--strict", signedByDocker, app); err != nil || opened != 1 {
		t.Error("the copy:", said, err, opened)
	}
	if said, err := real(t.Context(), nil, filepath.Join(app, "Contents", "Resources", "bin", "docker"), "--version"); err != nil {
		t.Error("its program:", said, err)
	} else {
		t.Log(strings.TrimSpace(said))
	}
	for _, folder := range []string{g.apps, g.Folder} {
		left, err := os.ReadDir(folder)
		if want := map[string]int{g.apps: 1}[folder]; err != nil || len(left) != want {
			t.Error("left in", folder, left, err)
		}
	}
}

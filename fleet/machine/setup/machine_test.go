package setup

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
)

const (
	small  = 3_320_000_000
	medium = 6_550_000_000
	large  = 17_740_000_000
)

// What a person is told before anything begins: what the machine can do, and what is
// fetched for it. Nothing that is here already is among it.
func TestWhatAMachineNeeds(t *testing.T) {
	aMachine := func(t *testing.T) (*Keeper, *engine, Machine) {
		k, e := aKeeper(t)
		return k, e, Machine{Folder: k.Folder, System: k.System, Inspect: k.Inspect, itsOllama: &k.Ollama, itsDocker: &k.Docker}
	}
	desktop := func(path string) bool { return path == "/Applications/Docker.app" }
	check := func(t *testing.T, m Machine, want Needs) {
		t.Helper()
		info, err := m.Inspect()
		got := m.Needs(t.Context(), info)
		if err != nil || got.NoModels != want.NoModels || got.NoWorkbench != want.NoWorkbench || !slices.Equal(got.Models, want.Models) ||
			got.Bytes != want.Bytes || got.Program != want.Program || got.Docker != want.Docker {
			t.Errorf("it says %+v %v\nwant     %+v", got, err, want)
		}
	}

	t.Run("from nothing to all of it", func(t *testing.T) {
		k, e, m := aMachine(t)
		e.info, k.Docker.there = "", desktop
		program := k.Ollama.list[0].size
		check(t, m, Needs{Models: all, Bytes: small + medium + large, Program: program, Docker: ErrStopped})
		if m.Docker(t.Context()) != ErrStopped {
			t.Error("a Docker that is closed answers")
		}
		e.be(func(e *engine) { e.info = goodDocker })
		check(t, m, Needs{Models: all, Bytes: small + medium + large, Program: program})
		if m.Docker(t.Context()) != nil || m.Install(t.Context(), host.Info{}, Talk{}) != nil || m.DockerBytes() == 0 {
			t.Error("a Docker that runs is installed again")
		}

		agree(t, k, all[:2], true)
		ctx, cancel := context.WithCancel(t.Context())
		var working sync.WaitGroup
		working.Go(func() {
			m.Keep(ctx, func(_ context.Context, step string, err error) string { t.Error(step, err); return "" })
		})
		until(t, k, "it is ready", ready)
		check(t, m, Needs{Models: all, Bytes: large})
		cancel()
		working.Wait()
		// The same when nobody is at work.
		check(t, m, Needs{Models: all, Bytes: large})
		if left, err := m.Clear(t.Context()); err != nil || len(left) != 0 {
			t.Error(left, err)
		}
		check(t, m, Needs{Models: all, Bytes: small + medium + large, Program: program})
	})
	t.Run("an Ollama of the person's own", func(t *testing.T) {
		k, _, m := aMachine(t)
		o, program := their(t, k, "mine:latest", all[1]), k.Ollama.list[0].size
		// One that does not run, or is too old, is no use.
		check(t, m, Needs{Models: all, Bytes: small + medium + large, Program: program})
		o.opens("0.31.2")
		check(t, m, Needs{Models: all, Bytes: small + medium + large, Program: program})
		o.end()
		o.opens(ollamaVersion)
		check(t, m, Needs{Models: all, Bytes: small + large})
		// The room is that where its models are.
		k.Ollama.free = func(folder string) (uint64, error) {
			return map[string]uint64{o.dir: 25 << 30, k.Ollama.Folder: 900 << 30}[folder], nil
		}
		check(t, m, Needs{Models: all[:2], Bytes: small})
		info, _ := m.Inspect()
		if got := m.Needs(t.Context(), info).Room; got != 25<<30 {
			t.Error("the room is", got)
		}
		// One whose download has begun had its room, and has taken some of it by now.
		if err := errors.Join(local.PrivateDir(k.Folder), k.note(func(n *notes) { n.Theirs.Begun[all[2]] = true })); err != nil {
			t.Fatal(err)
		}
		check(t, m, Needs{Models: all, Bytes: small + large})
	})
	t.Run("an older system", func(t *testing.T) {
		k, _, m := aMachine(t)
		t.Setenv("PATH", "")
		m.Inspect = like(k, func(i *host.Info) { i.System = "macOS 13.7" })
		check(t, m, Needs{NoModels: contract.WhySystem, NoWorkbench: contract.WhySystem, Docker: ErrMissing})
		their(t, k).opens(ollamaVersion)
		check(t, m, Needs{NoWorkbench: contract.WhySystem, Models: all, Bytes: small + medium + large, Docker: ErrMissing})
		m.Inspect = like(k, func(i *host.Info) { i.System = "macOS 15.0" })
		check(t, m, Needs{Models: all, Bytes: small + medium + large, Docker: ErrMissing})
	})
	t.Run("a computer that Docker works on, whatever else is said of it", func(t *testing.T) {
		k, e, m := aMachine(t)
		k.Docker.there = desktop
		m.Inspect = noVirtual
		check(t, m, Needs{NoModels: contract.WhyCard})
		e.info = ""
		check(t, m, Needs{NoModels: contract.WhyCard, NoWorkbench: contract.WhyVirtual, Docker: ErrStopped})
	})
}

// A machine that cannot be read is trouble, and is looked at again later.
func TestAMachineThatCannotBeRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	var steps []string
	m := Machine{Folder: t.TempDir(), Inspect: func() (host.Info, error) { return host.Info{}, errors.New("no reading") }}
	m.Keep(ctx, func(_ context.Context, step string, _ error) string { steps = append(steps, step); return aReference })
	if !slices.Equal(steps, []string{contract.StepCheck}) {
		t.Error("it told", steps)
	}
}

// Which files a machine gets, and where its programs are. Nothing of it is fetched.
func TestWhichOllama(t *testing.T) {
	for _, c := range []struct {
		system   string
		arm, amd bool
		files    []string
		program  string
	}{
		{contract.Mac, true, false, []string{"ollama-darwin.tgz"}, "memql-ollama"},
		{contract.Linux, false, false, []string{"ollama-linux-amd64.tar.zst"}, "memql-ollama"},
		{contract.Linux, true, false, []string{"ollama-linux-arm64.tar.zst"}, "memql-ollama"},
		{contract.Linux, false, true, []string{"ollama-linux-amd64.tar.zst", "ollama-linux-amd64-rocm.tar.zst"}, "memql-ollama"},
		{contract.Linux, true, true, []string{"ollama-linux-arm64.tar.zst"}, "memql-ollama"},
		{contract.Windows, false, false, []string{"ollama-windows-amd64.zip"}, "memql-ollama.exe"},
		{contract.Windows, false, true, []string{"ollama-windows-amd64.zip", "ollama-windows-amd64-rocm.zip"}, "memql-ollama.exe"},
	} {
		o := NewOllama(c.system, c.arm, c.amd, "/home/jo", "/home/jo/setup", "http://127.0.0.1:11434")
		var files []string
		var bytes int64
		for _, a := range o.needs() {
			files = append(files, a.name)
			bytes += a.size
			if len(a.sum) != 64 || a.unpacked < a.size {
				t.Errorf("%+v", a)
			}
		}
		if size, room := o.Size(); !slices.Equal(files, c.files) || size != bytes || room < 2*size {
			t.Errorf("%+v gets %v, %d bytes that need %d", c, files, size, room)
		}
		if name := filepath.Base(o.program()); name != c.program {
			t.Errorf("%+v has %s", c, name)
		}
	}
}

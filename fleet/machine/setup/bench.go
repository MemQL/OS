package setup

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// bench.go -- one command of a job, in a workbench of its own. The program step.py runs it
// in there, holds it to its time and says how it ended. Here nothing of that is trusted:
// what comes out is read up to a limit, and is only ever the end of one command.

//go:embed step.py
var stepProgram string

const (
	benchStarts = 45 * time.Second // beside the time of the command
	mostSaid    = 1 << 20          // six bytes for one that the command wrote, at worst
)

var errSaid = errors.New("the workbench did not say how the command ended")

// Bench runs one command of a job on this machine, for at most this long. An error is of the
// workbench. A command that fails is no error.
func (m Machine) Bench(ctx context.Context, files []byte, step contract.Step, limit time.Duration) (contract.Done, error) {
	d := m.docker()
	if wants, ok := Agreed(m.Folder); ok {
		d.Known = wants.Docker
	}
	return d.Do(ctx, files, step, limit)
}

// Do is Bench with this Docker.
func (d Docker) Do(ctx context.Context, files []byte, step contract.Step, limit time.Duration) (contract.Done, error) {
	var done contract.Done
	e, err := d.Look(ctx)
	if err != nil {
		return done, err
	}
	seconds := int(limit / time.Second)
	if seconds < 1 {
		return contract.Done{State: contract.TimedOut}, nil
	}
	ask, err := json.Marshal(map[string]any{"run": step.Run, "seconds": seconds, "passed": contract.MaxPassedBytes, "failed": contract.MaxOutputBytes})
	if err != nil {
		return done, err
	}
	name := benchName()
	run, cancel := context.WithTimeout(ctx, limit+benchStarts)
	defer cancel()
	args := append([]string{"--host", e.End}, e.bench(name)...)
	// Its files come in through its input, so that it sees no folder of this machine.
	args = append(args[:3:3], append([]string{"--interactive"}, args[3:]...)...)
	feed := d.feed
	if feed == nil {
		feed = feedProgram
	}
	said, err := feed(run, d.env(), io.MultiReader(bytes.NewReader(append(ask, '\n')), bytes.NewReader(files)), e.Program, append(args, stepProgram)...)
	if err != nil {
		d.clear(ctx, e, name)
		return done, err
	}
	decoder := json.NewDecoder(bytes.NewReader(said))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&done) != nil || !contract.PlainDone([]contract.Step{step}, []contract.Done{done}) {
		return contract.Done{}, errSaid
	}
	return done, nil
}

func benchName() string {
	raw := make([]byte, 6)
	rand.Read(raw)
	return "memql-workbench-" + hex.EncodeToString(raw)
}

// clear takes away one workbench, by its name. A command that was cut off leaves its own.
func (d Docker) clear(ctx context.Context, e Engine, name string) {
	ctx, done := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer done()
	_, _ = d.run(ctx, d.env(), e.Program, "--host", e.End, "rm", "--force", name)
}

// feedProgram is runProgram for one that gets something to read, and whose answer has a limit.
func feedProgram(ctx context.Context, env []string, in io.Reader, program string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.WaitDelay = 5 * time.Second
	last, out := &tail{}, &bounded{}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, last
	tether(cmd)
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w: %s", filepath.Base(program), err, last)
	}
	return out.Bytes(), nil
}

// bounded takes what is within the limit, and ends whoever writes more.
type bounded struct{ bytes.Buffer }

func (b *bounded) Write(p []byte) (int, error) {
	if b.Len()+len(p) > mostSaid {
		return 0, errSaid
	}
	return b.Buffer.Write(p)
}

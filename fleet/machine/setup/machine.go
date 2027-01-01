package setup

import (
	"context"
	"path/filepath"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
)

// Machine is the one that is got ready. All that is put on it is in Folder, but
// for Docker, and for models in an Ollama of the person's own.
type Machine struct {
	Folder  string
	Home    string
	System  string // as contract has it
	Theirs  string // where the person's own Ollama would answer
	Inspect func() (host.Info, error)

	// Only tests have these.
	itsOllama *Ollama
	itsDocker *Docker
}

func (m Machine) ollama(info host.Info) Ollama {
	if m.itsOllama != nil {
		return *m.itsOllama
	}
	return NewOllama(m.System, info.ARM, amd(info), m.Home, m.Folder, m.Theirs)
}

// amd is whether the models run on a graphics card of AMD's.
func amd(info host.Info) bool {
	card, _ := info.Card()
	return card.Maker == host.AMD
}
func (m Machine) docker() Docker {
	d := NewDocker(m.System, m.Home, filepath.Join(m.Folder, "docker"))
	if m.itsDocker != nil {
		d = *m.itsDocker
	}
	wants, _ := Agreed(m.Folder)
	d.Known = wants.Docker
	return d
}

// Needs is what this machine can do for a fleet, and what it takes until it does.
type Needs struct {
	NoModels, NoWorkbench string   // why it cannot, as contract has it, or ""
	CardClosed            bool     // its graphics card has to be opened for the person's programs first
	Models                []string // the ones it gets, with those that are here already
	Bytes, Program        int64    // to fetch for them, and for Ollama
	Room                  int64    // free where they go
	Docker                error    // why no workbench can run in it yet
	Found                 Found    // the Docker that one can run in
}

// Needs looks at the machine as the Keeper will.
func (m Machine) Needs(ctx context.Context, info host.Info) Needs {
	n := Needs{NoModels: info.NoModels(), NoWorkbench: info.NoWorkbench()}
	engine, problem := m.docker().Look(ctx)
	n.Docker, n.Found = problem, engine.Found
	switch {
	case n.Docker == nil:
		n.NoWorkbench = ""
	case n.Docker == ErrMissing && n.NoWorkbench == "" && !info.TakesDocker():
		n.NoWorkbench = contract.WhySystem
	}
	if n.NoModels != "" {
		return n
	}
	o := m.ollama(info)
	have, known := map[string]bool{}, remembered(m.Folder)
	wants, _ := Agreed(m.Folder)
	n.CardClosed = info.CardClosed && !o.opens(ctx)
	var need int64
	state, alive := Look(m.Folder)
	theirs := false
	switch {
	case alive && state.Ollama.Version(ctx) != "":
		theirs = state.Ollama == o.Theirs
		have, _ = state.Ollama.names(ctx)
	case !o.Mine() && o.Usable(ctx):
		theirs = true
		have, _ = o.Theirs.names(ctx)
	default:
		// Theirs may start only now, as this does.
		theirs = !o.Mine() && wants.restarted() && known.Served.Equal(wants.Asked)
		n.CardClosed = n.CardClosed && !theirs
		for name := range known.of(theirs).Seen {
			have[name] = true
		}
		if !theirs && !o.Copied() {
			if !info.TakesOllama() {
				n.NoModels = contract.WhySystem
				return n
			}
			n.Program, need = o.Size()
		}
	}
	room, _ := o.free(o.keeps(ctx, theirs))
	n.Room = int64(room)
	n.Models, n.Bytes = Choose(info, have, known.of(theirs).Begun, n.Room-need)
	return n
}

// Docker is whether one answers here in which a workbench can run, or why not.
func (m Machine) Docker(ctx context.Context) error {
	_, err := m.docker().Look(ctx)
	return err
}

// DockerBytes is about what Docker takes from the internet.
func (m Machine) DockerBytes() int64 { return m.docker().Bytes() }

// Install has Docker installed and running, together with the person (Guide.Run).
func (m Machine) Install(ctx context.Context, info host.Info, talk Talk) error {
	defer guide(m.Folder)()
	return newGuide(m.docker(), info, m.Folder, talk).Run(ctx)
}

// OpenCard lets the person's programs use an AMD graphics card on Linux.
func (m Machine) OpenCard(ctx context.Context, info host.Info, talk Talk) error {
	return newGuide(m.docker(), info, m.Folder, talk).OpenCard(ctx)
}

// Keep gets the machine ready and keeps it so, until ctx ends.
func (m Machine) Keep(ctx context.Context, report func(ctx context.Context, step string, err error) string) {
	info, err := m.Inspect()
	for err != nil {
		report(ctx, contract.StepCheck, err)
		if !wait(ctx, 10*time.Minute) {
			return
		}
		info, err = m.Inspect()
	}
	k := &Keeper{Folder: m.Folder, System: m.System, Inspect: m.Inspect, Ollama: m.ollama(info), Docker: m.docker(), Report: report, Log: filepath.Dir(m.Folder)}
	k.Run(ctx)
}

// Clear takes away what Keep has put on this machine. left are the names of what
// it could not delete.
func (m Machine) Clear(ctx context.Context) (left []string, err error) {
	info, _ := m.Inspect()
	return Clear(ctx, m.Folder, m.ollama(info), m.docker())
}

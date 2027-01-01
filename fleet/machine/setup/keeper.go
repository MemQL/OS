// Package setup gets a machine ready for a fleet, and keeps it so: Ollama with the
// models that fit, and a workbench in Docker. Only what needs the person happens
// while they wait (guide.go). The Keeper does the rest in the background, so that a
// window that is closed and a restart do no harm.
package setup

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
)

// Wants is what the person agreed to when they ran the command.
type Wants struct {
	Asked     time.Time `json:"asked"`
	Models    []string  `json:"models"` // by their exact names
	Workbench bool      `json:"workbench"`
	// Docker is the one that answered in their window, whose settings the program in the
	// background does not have.
	Docker Found `json:"docker,omitzero"`
	// Booted is when the machine started that has to restart first.
	Booted time.Time `json:"booted,omitzero"`
}

// Save keeps it for the Keeper, which sees it within moments.
func (w Wants) Save(folder string) error {
	if err := local.PrivateDir(folder); err != nil {
		return err
	}
	return write(folder, "wants", w)
}

// AfterRestart are the same wishes for a machine that has to restart first.
func (w Wants) AfterRestart() Wants {
	w.Booted = booted()
	return w
}

// waitsForRestart is whether the machine has not started again since. The clock
// may have been set meanwhile.
func (w Wants) waitsForRestart() bool {
	return !w.Booted.IsZero() && booted().Sub(w.Booted).Abs() < 2*time.Minute
}

// restarted is whether the machine had to restart for these wishes, and has only just.
func (w Wants) restarted() bool {
	return !w.Booted.IsZero() && !w.waitsForRestart() && time.Since(booted()) < 15*time.Minute
}

// GoOn are the same wishes while they are on their way, with the Docker that answers in the
// person's window now.
func (w Wants) GoOn(docker Found) Wants {
	w.Docker, w.Booted = cmp.Or(docker, w.Docker), time.Time{}
	return w
}

// Next are the wishes of whoever runs the command now. docker is the one that answers in
// their window. Right after a restart for the same wishes they go on: the person's own
// Ollama, which starts only now, is still the one that is to work.
func (w Wants) Next(models []string, workbench bool, docker Found) Wants {
	next := Wants{Asked: time.Now(), Models: models, Workbench: workbench, Docker: cmp.Or(docker, w.Docker)}
	if w.restarted() && w.Workbench == workbench && slices.Equal(w.Models, models) {
		next.Asked = w.Asked
	}
	return next
}

// Agreed is what the person agreed to last.
func Agreed(folder string) (Wants, bool) {
	var w Wants
	return w, read(folder, "wants", &w)
}

func write(folder, name string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return local.Write(folder, name, b, true)
}
func read(folder, name string, value any) bool {
	b, err := local.Read(folder, name)
	return err == nil && json.Unmarshal(b, value) == nil
}

// Choose are the models that a machine gets: those that its memory holds, and the
// disk with ten GB to spare, but the smallest in any case. have are the ones that are
// here already, begun those that had their room before, and room is what is free.
func Choose(info host.Info, have, begun map[string]bool, room int64) (names []string, bytes int64) {
	left := room - 10<<30
	for i, m := range contract.Models {
		card, own := info.Card()
		if own && card.MemoryGB < m.Card || !own && info.MemoryGB < m.Memory {
			break
		}
		if !have[m.Name] {
			if left -= int64(m.Bytes); left < 0 && i > 0 && !begun[m.Name] {
				break
			}
			bytes += int64(m.Bytes)
		}
		names = append(names, m.Name)
	}
	return names, bytes
}

// notes are what this program remembers of a machine.
type notes struct {
	// Got are the models that it fetched into the person's own Ollama, and when, by
	// Ollama's own word, and Image is whether it fetched the workbench's. They are taken
	// away with it.
	Got   map[string]time.Time
	Image bool
	// Served is the last wish of the person that their own Ollama worked for.
	Served time.Time
	// What is known of the models in the person's own Ollama, and in the copy.
	Theirs, Copy noted
}

// noted is what is known of the models in one Ollama: with which wish of the person each
// was there last, and whether its download has begun, so that there was room for it.
type noted struct {
	Seen  map[string]time.Time
	Begun map[string]bool
}

func (n *notes) of(theirs bool) *noted {
	if theirs {
		return &n.Theirs
	}
	return &n.Copy
}

func remembered(folder string) *notes {
	n := &notes{}
	read(folder, "notes", n)
	if n.Got == nil {
		n.Got = map[string]time.Time{}
	}
	for _, o := range []*noted{&n.Theirs, &n.Copy} {
		if o.Seen == nil {
			o.Seen = map[string]time.Time{}
		}
		if o.Begun == nil {
			o.Begun = map[string]bool{}
		}
	}
	return n
}

// note has this program remember something else.
func (k *Keeper) note(change func(*notes)) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	n := remembered(k.Folder)
	before, _ := json.Marshal(n)
	change(n)
	if after, err := json.Marshal(n); err != nil || bytes.Equal(before, after) {
		return err
	}
	return write(k.Folder, "notes", n)
}

// missing are the models that are to be fetched into an Ollama: all that the person
// agreed to but those that are there. One that was there with the same wish they have
// deleted: it is not fetched again until they ask again.
func (o noted) missing(wants Wants, have map[string]bool) []contract.Model {
	return slices.DeleteFunc(slices.Clone(contract.Models), func(m contract.Model) bool {
		since, before := o.Seen[m.Name]
		return !slices.Contains(wants.Models, m.Name) || have[m.Name] || before && since.Equal(wants.Asked)
	})
}

// State is how far the machine is.
type State struct {
	contract.Ability
	Ollama Server `json:"ollama,omitempty"` // the one that runs the models
	// Doing is what is being fetched right now, with its bytes.
	Doing string `json:"doing,omitempty"`
	Done  int64  `json:"done,omitempty"`
	Total int64  `json:"total,omitempty"`
	// Heard are the wishes that each part has taken up.
	Heard struct{ Models, Workbench time.Time } `json:"heard"`
}

// Knows is whether the state is already an answer to these wishes.
func (s State) Knows(w Wants) bool {
	return s.Heard.Models.Equal(w.Asked) && s.Heard.Workbench.Equal(w.Asked)
}

// Look is the state as the Keeper last wrote it, and whether one is at work.
func Look(folder string) (State, bool) {
	var s State
	if !read(folder, "state", &s) {
		return s, false
	}
	lock, err := local.TryLock(folder)
	if err == nil {
		lock.Close()
	}
	return s, errors.Is(err, local.ErrRunning)
}

// Keeper gets the machine ready. There is one for the whole machine, however many
// instances it works for: the others wait until it is gone.
type Keeper struct {
	Folder  string
	System  string
	Inspect func() (host.Info, error)
	Ollama  Ollama
	Docker  Docker
	// Report tells the instance and the log what went wrong, and returns the
	// reference to it.
	Report func(ctx context.Context, step string, err error) string
	// Log is the folder whose log says what the machine waits for, for whoever helps
	// its person. "" keeps none.
	Log string
	// Pace is how long it waits between two looks, and Quiet how long a download may
	// deliver nothing before the person hears of it. Only tests have others.
	Pace, Quiet time.Duration

	life    context.Context // until Run ends, which is longer than a part's pass
	began   time.Time
	parts   sync.WaitGroup
	mu      sync.Mutex
	state   State
	written State // the one that stands in the folder
	wrote   time.Time
	opened  bool // Docker, once, since this program started
	tested  Engine
	testFor time.Time
	crashed crash
	end     func() // ends that Ollama, and waits until it is gone
	// The download of the models: what it is, how many bytes it said last, and when
	// some arrived. That is zero while none are expected.
	what    string
	last    int64
	arrived time.Time
}

// crash is why the Ollama that a Keeper has started ended by itself, until that is told, and
// with which wish of the person it was.
type crash struct {
	err   error
	asked time.Time
}

// Run works until ctx ends.
func (k *Keeper) Run(ctx context.Context) {
	if local.PrivateDir(k.Folder) != nil {
		return
	}
	var lock *os.File
	for {
		var err error
		if lock, err = local.TryLock(k.Folder); err == nil {
			break
		}
		if !wait(ctx, k.pace(3*time.Second)) {
			return
		}
	}
	defer lock.Close()
	defer os.Remove(filepath.Join(k.Folder, "state"))
	k.life, k.began = ctx, time.Now()
	k.set(func(s *State) {
		*s = State{Ability: contract.Ability{System: k.System, Models: contract.Part{State: contract.Getting}, Workbench: contract.Part{State: contract.Getting}}}
	})
	defer k.parts.Wait()
	k.parts.Go(func() { k.repeat(ctx, contract.StepModel, k.models) })
	k.parts.Go(func() { k.repeat(ctx, contract.StepWorkbench, k.workbench) })
	k.parts.Go(func() {
		for wait(ctx, k.pace(5*time.Second)) {
			k.watch()
		}
	})
	<-ctx.Done()
}

// forget is replaced only by a test.
var forget = host.Forget

func (k *Keeper) pace(d time.Duration) time.Duration {
	if k.Pace > 0 {
		return k.Pace
	}
	return d
}

// step is what went wrong, by the name that the instance knows for it.
type step struct {
	name string
	err  error
}

func (s step) Error() string { return s.err.Error() }
func (s step) Unwrap() error { return s.err }

// repeat does one part again and again. A part says how it stands and when it
// wants to look again. What went wrong is reported once, and tried less and less
// often. A pass ends early when the person wishes for something else: a download
// may take an hour, and goes on later where it stopped.
func (k *Keeper) repeat(ctx context.Context, which string, part func(context.Context, Wants) (contract.Part, time.Duration, error)) {
	put := func(p contract.Part, heard time.Time) {
		k.set(func(s *State) {
			if which == contract.StepModel {
				s.Models, s.Heard.Models, s.Doing, s.Done, s.Total = p, heard, "", 0, 0
			} else {
				s.Workbench, s.Heard.Workbench = p, heard
			}
		})
	}
	var heard time.Time
	reported, reference, failures := "", "", 0
	noted := ""
	for ctx.Err() == nil {
		wants, _ := Agreed(k.Folder)
		if !wants.Asked.Equal(heard) {
			// The person has run the command, again perhaps, and changed something before.
			heard, reported = wants.Asked, ""
			forget()
			put(contract.Part{State: contract.Getting}, heard)
		}
		pass, stop := context.WithCancel(ctx)
		// stop does not wait for a last look. Keep this pass's timestamp even
		// if the next pass has already heard a different wish.
		go func(asked time.Time) {
			for wait(pass, k.pace(2*time.Second)) {
				if now, _ := Agreed(k.Folder); !now.Asked.Equal(asked) {
					stop()
				}
			}
		}(heard)
		p, again, err := part(pass, wants)
		over := pass.Err() != nil
		stop()
		if ctx.Err() != nil {
			return
		}
		if over {
			continue
		}
		name := which
		if s := (step{}); errors.As(err, &s) {
			name = s.name
		}
		switch {
		case err == nil:
			reported, noted, failures = "", "", 0
		case p.State == contract.Waiting:
			if says := fmt.Sprintf("%s waits (%s): %v", name, p.Why, err); says != noted && k.Log != "" {
				noted = says
				_ = local.Log(k.Log, Plain(errors.New(says), k.Docker.Home, filepath.Base(k.Docker.Home)))
			}
			reported, failures = "", 0
		default:
			if name != reported {
				// Without a reference nobody has heard of it, and it is told again.
				if reference = k.Report(ctx, name, err); reference != "" {
					reported, failures = name, 0
				}
			}
			failures++
			p, again = contract.Part{State: contract.Trouble, Reference: reference}, min(time.Duration(failures*failures)*time.Minute, time.Hour)
		}
		put(p, heard)
		for until := time.Now().Add(k.pace(again)); time.Now().Before(until); {
			if !wait(ctx, k.pace(min(again, 2*time.Second))) {
				return
			}
			if now, _ := Agreed(k.Folder); !now.Asked.Equal(heard) {
				break
			}
		}
	}
}

// set changes the state and writes it, but not at every byte that arrives.
func (k *Keeper) set(change func(*State)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	change(&k.state)
	now, before := k.state, k.written
	if reflect.DeepEqual(now, before) {
		return
	}
	before.Done, now.Done = 0, 0
	if reflect.DeepEqual(now, before) && time.Since(k.wrote) < 300*time.Millisecond {
		return
	}
	if write(k.Folder, "state", k.state) == nil {
		k.written, k.wrote = k.state, time.Now()
	}
}

func (k *Keeper) models(ctx context.Context, wants Wants) (contract.Part, time.Duration, error) {
	info, err := k.Inspect()
	if err != nil {
		return contract.Part{}, 0, step{contract.StepCheck, err}
	}
	if why := info.NoModels(); why != "" {
		return contract.Part{State: contract.Unable, Why: why}, 10 * time.Minute, nil
	}
	if len(wants.Models) == 0 {
		return contract.Part{State: contract.Declined}, 10 * time.Minute, nil
	}
	k.Ollama.AMD = amd(info) // it may be another one by now, or have got its driver
	if info.CardClosed && !k.Ollama.opens(ctx) && !k.silent(k.Ollama.Theirs.Version(ctx), wants) {
		why := contract.WhyCardClosed
		if wants.waitsForRestart() {
			why = contract.WhyRestart
		}
		return contract.Part{State: contract.Waiting, Why: why}, time.Minute, nil
	}
	at, base, err := k.serves(ctx, info, wants)
	switch {
	case err == errOldSystem:
		return contract.Part{State: contract.Unable, Why: contract.WhySystem}, 10 * time.Minute, nil
	case errors.Is(err, errSilent) && time.Since(k.began) < k.pace(2*time.Minute):
		// It starts when the person logs in, as this program does.
		return contract.Part{State: contract.Getting}, 3 * time.Second, nil
	case errors.Is(err, errSilent):
		return waits(err, 10*time.Second)
	case err != nil:
		return waits(err, time.Minute)
	}
	k.set(func(s *State) { s.Ollama = at })
	have, err := at.names(ctx)
	if err != nil {
		return failed(ctx, at, contract.StepOllama, err)
	}
	theirs := at == k.Ollama.Theirs
	var list []contract.Model
	err = k.note(func(n *notes) {
		if theirs {
			n.Served = wants.Asked
		}
		for _, name := range wants.Models {
			if have[name] {
				n.of(theirs).Seen[name] = wants.Asked
			}
		}
		list = n.of(theirs).missing(wants, have)
	})
	if err != nil {
		return contract.Part{}, 0, step{contract.StepModel, err}
	}
	if len(list) == 0 && len(have) == 0 {
		// They have deleted every one, so they want none.
		return contract.Part{State: contract.Declined}, time.Minute, nil
	}
	total := base
	for _, m := range list {
		total += int64(m.Bytes)
	}
	for _, m := range list {
		err := k.pull(ctx, at, m, func(n int64) {
			if n != whole {
				n = base + min(n, int64(m.Bytes))
			}
			k.fetching(m.Name, n, total)
		})
		if errors.Is(err, errOld) && theirs {
			// Then it is not for us. The copy gets the models instead.
			if err = os.MkdirAll(k.Ollama.models(), 0700); err == nil {
				k.set(func(s *State) { s.Ollama = "" })
				return contract.Part{State: contract.Getting}, 0, nil
			}
		}
		if err != nil {
			return failed(ctx, at, contract.StepModel, err)
		}
		now, _ := at.models(ctx)
		err = k.note(func(n *notes) {
			n.of(theirs).Seen[m.Name] = wants.Asked
			delete(n.of(theirs).Begun, m.Name)
			if theirs {
				n.Got[m.Name] = now[m.Name]
			}
		})
		if err != nil {
			return contract.Part{}, 0, step{contract.StepModel, err}
		}
		base += int64(m.Bytes)
	}
	return contract.Part{State: contract.Ready}, time.Minute, nil
}

// failed is what comes of something that an Ollama could not do. Where it has gone
// meanwhile, the next look finds out why.
func failed(ctx context.Context, at Server, name string, err error) (contract.Part, time.Duration, error) {
	if !errors.Is(err, ErrDisk) && at.Version(ctx) == "" {
		return contract.Part{State: contract.Getting}, time.Second, nil
	}
	return waits(step{name, err}, time.Minute)
}

// spare is what a download leaves to the rest of the machine.
const spare = 2 << 30

// pull fetches one model. A line that drops now and then is no trouble as long as
// something arrives.
func (k *Keeper) pull(ctx context.Context, at Server, m contract.Model, done func(int64)) error {
	theirs := at == k.Ollama.Theirs
	begun := remembered(k.Folder).of(theirs).Begun[m.Name]
	to := k.Ollama.keeps(ctx, theirs)
	room, err := k.Ollama.free(to)
	if err != nil {
		return err
	}
	// What has arrived of it has taken its part already.
	if room < spare || !begun && room < m.Bytes+spare {
		return ErrDisk
	}
	done(0)
	var most int64
	looked := time.Now()
	for try, pause := 1, k.pace(2*time.Second); ; try++ {
		before := most
		pull, stop := context.WithCancelCause(ctx)
		err := at.pull(pull, m.Name, func(n int64) {
			most = max(most, n)
			done(n)
			if n > 0 && !begun {
				begun = k.note(func(n *notes) { n.of(theirs).Begun[m.Name] = true }) == nil
			}
			// Others write on the same disk.
			if time.Since(looked) > k.pace(5*time.Second) {
				looked = time.Now()
				if room, err := k.Ollama.free(to); err == nil && room < spare {
					stop(ErrDisk)
				}
			}
		})
		if context.Cause(pull) == ErrDisk {
			err = ErrDisk
		}
		stop(nil)
		switch {
		case err == nil, ctx.Err() != nil, errors.Is(err, ErrDisk), errors.Is(err, errOld):
			return err
		case most > before:
			try = 1
		case try >= 5 && !errors.Is(err, ErrOffline) && !k.Ollama.files.answers(ctx, k.Ollama.registry()):
			return fmt.Errorf("%w: %w", ErrOffline, err)
		case try >= 5:
			return err
		}
		if !wait(ctx, pause) {
			return ctx.Err()
		}
		if !theirs {
			k.Ollama.mend()
		}
		pause = min(2*pause, time.Minute)
	}
}

// waits is a part that goes on when the person has done something, or the line is
// back: err only says more of it. Everything else is trouble.
func waits(err error, again time.Duration) (contract.Part, time.Duration, error) {
	for problem, why := range map[error]string{
		ErrOffline: contract.WhyOffline, ErrDisk: contract.WhyDisk, ErrRoom: contract.WhyRoom, ErrKind: contract.WhyDockerOther,
		ErrMissing: contract.WhyMissing, ErrClosed: contract.WhyMissing, ErrBarred: contract.WhyMissing, ErrPodman: contract.WhyMissing,
		ErrStopped: contract.WhyStopped, ErrTheirs: contract.WhyStopped, errSilent: contract.WhyStopped, ErrNotYet: contract.WhyRestart,
	} {
		if errors.Is(err, problem) {
			return contract.Part{State: contract.Waiting, Why: why}, again, err
		}
	}
	return contract.Part{}, 0, err
}

// whole is told instead of a number of bytes when all of them are there, and are
// being checked or unpacked.
const whole = -1

// fetching says how far a download is. A piece that Ollama fetches again counts
// once, and a download that got stuck is one until something arrives.
func (k *Keeper) fetching(what string, done, total int64) {
	k.set(func(s *State) {
		if done == whole {
			k.arrived = time.Time{}
			return
		}
		grows := what != k.what || done > k.last
		k.what, k.last = what, done
		if !grows && s.Models.Why == contract.WhyOffline {
			return
		}
		if grows || s.Doing == "" {
			k.arrived = time.Now()
		}
		if s.Doing == what {
			done = max(done, s.Done)
		}
		s.Doing, s.Done, s.Total = what, done, total
		s.Models = contract.Part{State: contract.Getting, Percent: int(min(100*done/max(total, 1), 99))}
	})
}

// watch notices a line that is up, and delivers nothing.
func (k *Keeper) watch() {
	k.set(func(s *State) {
		if s.Doing != "" && s.Models.State == contract.Getting && !k.arrived.IsZero() && time.Since(k.arrived) > cmp.Or(k.Quiet, 2*time.Minute) {
			s.Models = contract.Part{State: contract.Waiting, Why: contract.WhyOffline}
		}
	})
}

// errOldSystem is said of a macOS that takes no new Ollama, where none is, and
// errSilent of the person's own when it does not run any more.
var (
	errOldSystem = errors.New("this macOS is too old for Ollama")
	errSilent    = errors.New("the person's own Ollama does not run")
)

// silent is whether an answer of the person's own Ollama is waited for: the models of this
// wish are in there. The person has closed it, or it only starts now, as this program does.
func (k *Keeper) silent(version string, wants Wants) bool {
	served := remembered(k.Folder).Served
	login := time.Since(k.began) < k.pace(2*time.Minute)
	return version == "" && !k.Ollama.Mine() && !served.IsZero() && (served.Equal(wants.Asked) || login)
}

// serves has an Ollama answer, and says where: the person's own, or the copy, which
// it fetches first. fetched is how much that was. The copy goes on beside whatever
// comes next, as long as the Keeper lives.
func (k *Keeper) serves(ctx context.Context, info host.Info, wants Wants) (at Server, fetched int64, err error) {
	o := k.Ollama
	k.mu.Lock()
	running, crashed := k.state.Ollama, k.crashed
	k.crashed = crash{}
	k.mu.Unlock()
	if crashed.err != nil && crashed.asked.Equal(wants.Asked) {
		return "", 0, step{contract.StepOllama, crashed.err}
	}
	for range 3 { // a machine that has much to do may take its time
		if running != "" && running.Version(ctx) != "" {
			return running, 0, nil
		}
	}
	if k.end != nil {
		k.end()
		k.end = nil
	}
	if !o.Mine() {
		switch version := o.Theirs.Version(ctx); {
		case recent(version):
			return o.Theirs, 0, nil
		case k.silent(version, wants):
			return "", 0, step{contract.StepOllama, errSilent}
		}
	}
	if !o.Copied() {
		size, need := o.Size()
		room, err := o.free(o.keeps(ctx, false))
		switch {
		case size == 0:
			return "", 0, step{contract.StepOllama, errors.New("there is no Ollama for this machine")}
		case !info.TakesOllama():
			return "", 0, errOldSystem
		case err != nil:
			return "", 0, step{contract.StepCheck, err}
		case room < uint64(need):
			return "", 0, ErrDisk
		}
		total := size
		for _, m := range remembered(k.Folder).Copy.missing(wants, nil) {
			total += int64(m.Bytes)
		}
		if err := o.get(ctx, func(n int64) { k.fetching("Ollama", n, total) }); err != nil {
			return "", 0, step{contract.StepOllama, err}
		}
		fetched = size
	}
	if at, err = address(); err != nil {
		return "", 0, step{contract.StepOllama, err}
	}
	goesOn := false
	err = k.note(func(n *notes) {
		goesOn = slices.ContainsFunc(wants.Models, func(m string) bool { return n.Copy.Begun[m] })
		if !goesOn {
			clear(n.Copy.Begun)
		}
	})
	if err != nil {
		return "", 0, step{contract.StepOllama, err}
	}
	life, end := context.WithCancel(k.life)
	ended, gone := make(chan error, 1), make(chan struct{})
	k.end = func() { end(); <-gone }
	where := at
	k.parts.Go(func() {
		defer close(gone)
		started := time.Now()
		err := o.serve(life, where, goesOn)
		if life.Err() == nil && time.Since(started) < 5*time.Minute {
			k.mu.Lock()
			k.crashed = crash{err, k.state.Heard.Models}
			k.mu.Unlock()
		}
		ended <- err
	})
	// Whatever is wished for meanwhile, the one that has been started is the one.
	for range 240 {
		if at.Version(k.life) != "" {
			return at, fetched, nil
		}
		select {
		case err := <-ended:
			k.mu.Lock()
			k.crashed = crash{}
			k.mu.Unlock()
			return "", 0, step{contract.StepOllama, err}
		case <-k.life.Done():
			return "", 0, k.life.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return "", 0, step{contract.StepOllama, errors.New("Ollama was started and does not answer")}
}

func (k *Keeper) workbench(ctx context.Context, wants Wants) (contract.Part, time.Duration, error) {
	info, err := k.Inspect()
	if err != nil {
		return contract.Part{}, 0, step{contract.StepCheck, err}
	}
	if wants.Workbench && guided(k.Folder) {
		// A window installs Docker with the person. What answers meanwhile may go again.
		return contract.Part{State: contract.Getting}, 3 * time.Second, nil
	}
	docker := k.Docker
	docker.Known = wants.Docker
	// A Docker that works shows that the machine can, whatever else is said of it.
	engine, problem := docker.Look(ctx)
	if problem == nil {
		_ = os.Remove(docker.unfinished())
	}
	// Once after every login. Whoever closes Docker after that has a reason.
	closed := problem == ErrStopped && !k.opened
	k.opened = k.opened || problem == nil
	switch why := info.NoWorkbench(); {
	case problem != nil && why != "":
		return contract.Part{State: contract.Unable, Why: why}, 10 * time.Minute, nil
	case problem == ErrMissing && !info.TakesDocker():
		return contract.Part{State: contract.Unable, Why: contract.WhySystem}, 10 * time.Minute, nil
	case !wants.Workbench:
		return contract.Part{State: contract.Declined}, 10 * time.Minute, nil
	case problem != nil && wants.waitsForRestart():
		return contract.Part{State: contract.Waiting, Why: contract.WhyRestart}, time.Minute, nil
	case closed:
		k.opened = true
		if !docker.elsewhere(ctx) && docker.Start(ctx, false) == nil {
			return contract.Part{State: contract.Getting}, 30 * time.Second, nil
		}
		return contract.Part{State: contract.Waiting, Why: contract.WhyStopped}, 0, nil
	case problem != nil:
		// The person who has just run the command waits for it.
		again := time.Minute
		if time.Since(wants.Asked) < 20*time.Minute {
			again = 3 * time.Second
		}
		return waits(step{contract.StepDocker, problem}, again)
	case k.tested == engine && k.testFor.Equal(wants.Asked):
		return contract.Part{State: contract.Ready}, 5 * time.Minute, nil
	}
	fresh, err := docker.Prepare(ctx, engine)
	if err != nil {
		if _, gone := docker.Look(ctx); gone != nil {
			return waits(step{contract.StepDocker, gone}, 5*time.Second)
		}
		if !errors.Is(err, ErrDisk) && (line.MatchString(err.Error()) || !k.Ollama.files.answers(ctx, docker.registry())) {
			err = fmt.Errorf("%w: %w", ErrOffline, err)
		}
		return waits(step{contract.StepDocker, err}, time.Minute)
	}
	if fresh {
		if err := k.note(func(n *notes) { n.Image = true }); err != nil {
			return contract.Part{}, 0, step{contract.StepDocker, err}
		}
	}
	if err := docker.Test(ctx, engine); err != nil {
		// Docker may have been closed meanwhile.
		if _, gone := docker.Look(ctx); gone != nil {
			return waits(step{contract.StepDocker, gone}, 5*time.Second)
		}
		return contract.Part{}, 0, step{contract.StepWorkbench, err}
	}
	k.tested, k.testFor = engine, wants.Asked
	return contract.Part{State: contract.Ready}, 5 * time.Minute, nil
}

// Clear takes away what the Keeper has put on this machine, once no connection is
// left: the copy of Ollama with its models, and what it fetched into the person's
// own Ollama and Docker. left are the names of what stays there: a model in an Ollama
// that does not run, or that the person has downloaded since, which makes it theirs.
func Clear(ctx context.Context, folder string, o Ollama, d Docker) (left []string, err error) {
	if _, err := os.Lstat(folder); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	lock, err := local.TryLock(folder)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	d.tidy(ctx, opened(folder), filepath.Join(theApps, halfDocker))
	n := remembered(folder)
	if n.Image && d.drop(ctx) != nil {
		left = append(left, Image)
	}
	have, err := o.Theirs.models(ctx)
	for name, at := range n.Got {
		since, there := have[name]
		if gone := err == nil && !there; !gone && (!since.Equal(at) || o.Theirs.drop(ctx, name) != nil) {
			left = append(left, name)
		}
	}
	slices.Sort(left)
	lock.Close()
	return left, local.Delete(folder)
}

// signedIn is who signs in at an address, with their password perhaps, and coloured
// what a program says to a terminal beside its words.
var (
	signedIn = regexp.MustCompile(`://[^/\s"]*@`)
	coloured = regexp.MustCompile(`\x1b\[[0-9;]*m`)
)

// Plain is an error's words without where this person's files are, what they are called
// and how they sign in anywhere, short enough for one line of a log.
func Plain(err error, home, person string) string {
	text := strings.Join(strings.Fields(coloured.ReplaceAllString(err.Error(), "")), " ")
	text = signedIn.ReplaceAllString(text, "://")
	for _, secret := range []string{home, filepath.ToSlash(home)} {
		if len(secret) > 3 {
			text = strings.ReplaceAll(text, secret, "~")
		}
	}
	if len(person) > 2 {
		text = strings.ReplaceAll(text, person, "(person)")
	}
	if letters := []rune(text); len(letters) > 600 {
		text = string(letters[:300]) + " … " + string(letters[len(letters)-300:])
	}
	return text
}

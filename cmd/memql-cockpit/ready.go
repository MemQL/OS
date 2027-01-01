package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
	"github.com/MemQL/OS/fleet/machine/setup"
)

var errStopped = errors.New("stopped. Nothing was added")

// offer is what this machine does for the fleet: what it can, without what the
// person left out.
type offer struct {
	setup.Needs
	models, workbench bool
	without           []string // the options that left something out
}

func (f offer) wanted() []string {
	if !f.models {
		return nil
	}
	return f.Models
}

// offer finds out what this machine can do, and says so.
func (c *cockpit) offer(ctx context.Context, info host.Info, o options, site string) (offer, error) {
	c.say("%s: %s, %d GB of memory, %s", capital(c.here()), info.Chip, info.MemoryGB, info.System)
	f := offer{Needs: c.setup.Needs(ctx, info)}
	f.models, f.workbench = f.NoModels == "" && !o.noModels, f.NoWorkbench == "" && !o.noWorkbench
	if o.noModels {
		f.without = append(f.without, "--no-models")
	}
	if o.noWorkbench {
		f.without = append(f.without, "--no-workbench")
	}
	line := func(what, why string, models, leftOut bool, yes string) {
		switch {
		case why != "":
			c.say("  %-10s No. %s", what, contract.Because(c.system, why, models))
		case leftOut:
			c.say("  %-10s Left out, as you asked.", what)
		default:
			c.say("  %-10s Yes. %s", what, yes)
		}
	}
	c.say("")
	line("Inference", f.NoModels, true, o.noModels, "It can run AI models for your fleet.")
	line("Workbench", f.NoWorkbench, false, o.noWorkbench, "It can run tools in a sealed container.")
	switch {
	case f.models || f.workbench:
	case f.NoModels == "" || f.NoWorkbench == "":
		return f, errors.New("that leaves nothing for it to do. Nothing was changed")
	default:
		return f, fmt.Errorf("%s can do neither, so it is of no use to a fleet. Nothing was changed", c.here())
	}
	if f.models && info.OnBattery && !*o.battery {
		c.say("")
		c.say("It is on battery now. It runs models only while it is plugged in.")
	}
	return f, nil
}

// gigabytes is a size as a person reads it.
func gigabytes(bytes int64) string {
	if bytes < 1_000_000_000 {
		return fmt.Sprintf("%d MB", (bytes+500_000)/1_000_000)
	}
	return fmt.Sprintf("%.1f GB", float64(bytes)/1e9)
}

// short is a model's name without how it was made smaller.
func short(model string) string { return strings.TrimSuffix(model, "-q4_K_M") }

func listed(models []string) string {
	names := make([]string, len(models))
	for i, m := range models {
		names[i] = short(m)
	}
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return strings.Join(names, "")
}

// steps are what is going to happen, for the person to agree to. A machine that is
// in the fleet already, and lacks nothing, has none.
func (f offer) steps(c *cockpit, fresh bool) (steps []string) {
	add := func(format string, args ...any) { steps = append(steps, fmt.Sprintf(format, args...)) }
	if fresh {
		add("You approve %s with your passkey, in your browser.", c.here())
	}
	if f.models {
		if f.Program > 0 {
			add("Ollama is downloaded, the program that runs the models (%s).", gigabytes(f.Program))
		}
		if f.Bytes > 0 {
			add("The AI models that fit %s are downloaded: %s (%s).", c.here(), listed(f.Models), gigabytes(f.Bytes))
		}
		if f.CardClosed {
			add("Your programs get to use the graphics card. That takes the administrator's password, and a restart.")
		}
	}
	if f.workbench {
		size := gigabytes(c.setup.DockerBytes())
		switch {
		case f.Docker == setup.ErrMissing && c.system == contract.Linux:
			add("Docker is installed, which holds the workbench (about %s). That takes the administrator's password.", size)
		case f.Docker == setup.ErrMissing:
			add("Docker Desktop is installed, which holds the workbench (about %s).", size)
			add("You read Docker's terms in its window, and accept them if you agree. %s", setup.Terms)
		case f.Docker == setup.ErrStopped:
			add("Docker is started, which holds the workbench.")
		case f.Docker == setup.ErrClosed:
			add("You get a Docker of your own, which holds the workbench, beside the one here that only its administrator may use. That takes the administrator's password.")
		case f.Docker == setup.ErrTheirs && len(steps) > 0:
			add("The workbench waits until you start your Docker.")
		case f.Docker == setup.ErrBarred && len(steps) > 0:
			add("The workbench waits until the Docker here lets you in.")
		case f.Docker == setup.ErrNotYet && len(steps) > 0:
			add("The workbench waits until %s has restarted.", c.here())
		}
	}
	if len(steps) > 0 && f.models && f.Bytes+f.Program > 0 {
		add("The downloads go on in the background, and %s are free.", gigabytes(f.Room))
	}
	return steps
}

// begun is what the person has agreed to before, and whether that is all of this and not
// done yet. Then there is nothing to ask them. While it is on its way there is nothing to
// begin again either. After a pause, or when the program was ended, it is not.
func (c *cockpit) begun(f offer) (before setup.Wants, agreed, onItsWay bool) {
	before, _ = setup.Agreed(c.ready())
	state, alive := setup.Look(c.ready())
	// What waits for something, or did not work, is not done either.
	open := slices.Contains([]string{contract.Getting, contract.Waiting, contract.Trouble}, state.Models.State)
	if !open || f.models && f.CardClosed || f.workbench && f.Docker != nil {
		return before, false, false
	}
	// The download may have taken the room by now that a model was counted in with.
	news := slices.ContainsFunc(f.wanted(), func(m string) bool { return !slices.Contains(before.Models, m) })
	agreed = !news && (len(before.Models) > 0) == f.models && before.Workbench == f.workbench
	return before, agreed, agreed && alive && state.Models.State == contract.Getting
}

// agreed asks the person whether to begin.
func (c *cockpit) agreed(ctx context.Context, o options, fresh bool) error {
	if o.yes {
		return nil
	}
	c.say("")
	type said struct {
		line string
		ok   bool
	}
	answer := make(chan said, 1)
	go func() {
		line, ok := c.ask("Press Return to begin, or type no to stop: ")
		answer <- said{line, ok}
	}()
	stopped := errStopped
	if !fresh {
		stopped = errors.New("stopped. Nothing was changed")
	}
	select {
	case <-ctx.Done():
		return stopped
	case a := <-answer:
		switch {
		case !a.ok:
			return errors.New("it cannot ask you here. Run the command in a window of your own, or add --yes to it. Nothing was changed")
		case slices.Contains([]string{"", "y", "yes", "ok"}, strings.ToLower(a.line)):
			return nil
		}
		return stopped
	}
}

// prepareWithThem does what needs the person: Docker, which asks for their password
// and shows terms, and the right to use a graphics card. Nothing of it keeps the
// rest from going on.
func (c *cockpit) prepareWithThem(ctx context.Context, client *machine.Client, info host.Info, f offer, wants setup.Wants, origin string) setup.Wants {
	restart := false
	_ = c.next(origin, false) // what a run before this one had it do
	talk := setup.Talk{Say: c.say, Attach: attach, Show: func(what string, done, total int64) {
		c.line(fmt.Sprintf("  %s: %d%% of %s", what, min(99, 100*done/max(total, 1)), gigabytes(total)))
	}}
	did := func(what string, err error) {
		advice := setup.Advice("")
		switch {
		case ctx.Err() != nil:
		case err == nil:
			c.say("%s", what)
		case err == setup.ErrRestart:
			restart = true
		case errors.As(err, &advice):
			c.say("%s", string(advice))
		default:
			c.say("%s", c.trouble(ctx, client, contract.StepDocker, err, false))
			c.say("The rest goes on.")
		}
	}
	if f.workbench && f.Docker != nil {
		c.say("")
		did("Docker runs.", c.setup.Install(ctx, info, talk))
	}
	if f.models && f.CardClosed && ctx.Err() == nil {
		c.say("")
		did("", c.setup.OpenCard(ctx, info, talk))
	}
	if command := c.login.Stay(); command != "" && ctx.Err() == nil {
		c.say("")
		c.say("When you log out, it stops until you are back. An administrator can change that:")
		c.say("  %s", command)
	}
	if !restart || ctx.Err() != nil {
		return wants
	}
	wants = wants.AfterRestart()
	wants.Asked = time.Now()
	_ = wants.Save(c.ready())
	c.say("")
	c.say("%s has to restart once. Do it when it suits you.", capital(c.here()))
	if c.system == contract.Windows {
		c.say(contract.Restart)
	}
	if c.next(origin, true, f.without...) == nil {
		c.say("A window opens after that, and goes on by itself.")
	} else {
		c.say("The rest follows by itself.")
	}
	return wants
}

// attach runs a program that asks the person for something itself. What it says on
// its output is nothing for them, and comes back with an error.
func attach(ctx context.Context, program string, args ...string) error {
	var said bytes.Buffer
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &said, os.Stderr, 5*time.Second
	if in, err := os.OpenFile(theWindow, os.O_RDWR, 0); err == nil {
		defer in.Close()
		cmd.Stdin = in
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w: %s", filepath.Base(program), err, bytes.TrimSpace(said.Bytes()))
	}
	return nil
}

// follow shows how the machine gets ready, until it is, or the person has seen
// enough. The work itself is done in the background. comes is whether something is
// still to come.
func (c *cockpit) follow(ctx context.Context, dir string, config local.Config, wants setup.Wants, comes bool) {
	if comes {
		c.say("")
		c.say("%s gets ready now. That goes on by itself, so you can close this window.", capital(c.here()))
		c.say("To stop it, press Control-C.")
	}
	begin, tests := time.Now(), time.Time{}
	heard, last := begin, ""
	for {
		if now, yes := setup.Agreed(c.ready()); yes && !now.Asked.Equal(wants.Asked) {
			c.say("Something else was asked for in another window.")
			wants, begin, tests, last = now, time.Now(), time.Time{}, ""
			heard = begin
		}
		state, alive := setup.Look(c.ready())
		paused, _, says, _ := local.Standing(dir)
		written, _ := os.Stat(filepath.Join(dir, "state"))
		_, there := os.Lstat(filepath.Join(dir, "settings.json"))
		took := alive && state.Knows(wants)
		if took {
			heard = time.Now()
		}
		switch {
		case ctx.Err() != nil:
			c.interrupted(alive && (state.Models.State == contract.Getting || state.Workbench.State == contract.Getting))
			return
		case errors.Is(there, os.ErrNotExist):
			c.say("%s was disconnected in another window.", capital(c.here()))
			return
		case paused && local.Locked(c.root):
			// Another window disconnects it, which begins with a pause.
		case paused:
			c.say("It is paused. To go on: %s resume", c.typed())
			return
		case (says == machine.ErrGone.Error() || says == machine.ErrPaused.Error()) && (time.Since(begin) > c.start/2 || written != nil && written.ModTime().After(begin)):
			c.say("")
			c.say("%s", c.words(config.Instance).Explain(says))
			c.closing()
			return
		case !took && time.Since(heard) > c.start:
			// The system starts a program again that has ended. It takes a few seconds.
			if heard.Equal(begin) {
				c.say("It has not begun yet. See in a moment how it stands.")
			} else {
				c.say("It has stopped. See in a moment how it stands.")
			}
			c.closing()
			return
		case took:
			// What was wrong before they ran this is no news. The models are tested again.
			old := strings.HasPrefix(says, machine.Failing) && written != nil && written.ModTime().Before(wants.Asked)
			testing := state.Models.State == contract.Ready && (says == "" || says == machine.InTouch || old)
			if testing && tests.IsZero() {
				tests = time.Now()
			}
			busy := state.Models.State == contract.Getting || state.Workbench.State == contract.Getting ||
				testing && time.Since(tests) < 5*time.Minute || says == "" && time.Since(begin) < c.start
			if !busy {
				c.settled(config, state, says, testing)
				return
			}
			if doing := state.Doing; doing != last && doing != "" {
				last = doing
				if c.still {
					c.say("  Downloading %s.", short(doing))
				}
			}
			c.line("  " + progress(state, testing))
		}
		select {
		case <-ctx.Done():
		case <-time.After(c.every / 6):
		}
	}
}

// interrupted asks whoever pressed Control-C what they meant: the window, or the downloads
// that go on without it. Where nobody answers, they go on.
func (c *cockpit) interrupted(comes bool) {
	if comes {
		c.say("")
		c.say("The rest goes on in the background, also without this window.")
		again, stop := untilStopped()
		defer stop()
		answer := make(chan string, 1)
		go func() {
			line, _ := c.ask("Press Return to let it go on, or type stop to stop it: ")
			answer <- strings.ToLower(strings.TrimSpace(line))
		}()
		said := ""
		select {
		case said = <-answer:
		case <-again.Done():
		case <-time.After(time.Minute):
		}
		if slices.Contains([]string{"stop", "s", "no", "n"}, said) {
			if err := c.pauses(true); err != nil {
				c.say("%s", sentence(err))
				return
			}
			c.say("Stopped. What was downloaded stays. To go on where it stopped, run the command again, or:")
			c.say("  %s resume", c.typed())
			return
		}
		c.say("")
		c.say("It goes on.")
	} else {
		c.say("The rest goes on without this window.")
	}
	c.closing()
}

// progress is how far the machine is, short enough for one line of any window. What
// it is not going to have is no part of it.
func progress(s setup.State, testing bool) string {
	var parts []string
	add := func(what string, p contract.Part, says string) {
		if p.State == contract.Unable || p.State == contract.Declined {
			return
		}
		says = cmp.Or(says, map[string]string{contract.Ready: "ready", contract.Getting: "getting ready"}[p.State], "see below")
		parts = append(parts, what+": "+says)
	}
	models := ""
	switch {
	case testing:
		models = "testing the models"
	case s.Total > 0 && s.Models.State == contract.Getting:
		models = fmt.Sprintf("%d%% of %s", s.Models.Percent, gigabytes(s.Total))
	}
	add("Inference", s.Models, models)
	add("Workbench", s.Workbench, "")
	return strings.Join(parts, "   ")
}

// settled is the end of the way: what this machine is now.
func (c *cockpit) settled(config local.Config, s setup.State, says string, testing bool) {
	c.say("")
	connection, models := machine.Apart(says)
	c.say("%s", c.words(config.Instance).Explain(connection))
	c.stands(s, models)
	if testing {
		c.say("It is still testing the models. That goes on by itself.")
	}
	if says == machine.ErrRefused.Error() {
		c.say("If it was removed there, disconnect it here and run the command again:")
		c.say("  %s disconnect %s", c.typed(), config.Instance)
	}
	c.closing()
}

func (c *cockpit) closing() {
	c.say("")
	c.say("See how it stands:  %s status", c.typed())
	c.say("Take a break:       %s pause", c.typed())
	c.say("Remove it:          %s remove", c.typed())
}

// stands says what this machine can do right now, and what is missing. models is how
// those stand that are there, as far as whoever tests them says something of it.
func (c *cockpit) stands(s setup.State, models contract.Part) {
	if s.Models.State != contract.Ready || models.State == "" {
		models = s.Models
	}
	c.say("  %-10s %s", "Inference", c.part(models, true, s))
	c.say("  %-10s %s", "Workbench", c.part(s.Workbench, false, s))
}

func (c *cockpit) part(p contract.Part, models bool, s setup.State) string {
	switch p.State {
	case contract.Ready:
		return strings.TrimSpace("Ready. " + contract.Because(c.system, p.Why, models))
	case contract.Getting:
		if models && s.Total > 0 {
			return fmt.Sprintf("Downloading %s: %s of %s, %d%%.", short(s.Doing), gigabytes(s.Done), gigabytes(s.Total), p.Percent)
		}
		return "Getting ready."
	case contract.Declined:
		return "Left out, as you asked."
	case contract.Trouble:
		return "Something went wrong. It tries again by itself. " + machine.Refer(p.Reference)
	}
	return contract.Because(c.system, p.Why, models)
}

// work is what the program does in the background: it works for the instance, and
// gets the machine ready beside that.
func (c *cockpit) work(ctx context.Context, p local.Pairing) error {
	p.Client.Cockpit = true
	p.Client.ExtensionAgents = p.Config.ExtensionAgents
	look := func() (setup.State, bool) {
		// It is there a moment after the start.
		for i := 0; ; i++ {
			if s, alive := setup.Look(c.ready()); alive || i == 30 || ctx.Err() != nil {
				return s, alive
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	p.Client.At = func() string {
		// Whoever left the models out may have an Ollama of their own all the same.
		s, alive := look()
		if !alive || !s.Models.Able() {
			return ""
		}
		return string(s.Ollama)
	}
	var asked time.Time
	p.Client.Can = func() *contract.Ability {
		s, alive := look()
		if !alive || !s.Plain() {
			return nil
		}
		if !s.Heard.Models.Equal(asked) {
			asked = s.Heard.Models // the person has run the command again
			p.Client.Again()
		}
		return &s.Ability
	}
	p.Client.Glance = func() *contract.Ability {
		s, alive := setup.Look(c.ready())
		if !alive || !s.Plain() {
			return nil
		}
		return &s.Ability
	}
	p.Client.Bench = c.setup.Bench
	p.Client.Report = func(step string, err error) string { return c.tell(ctx, p.Client, step, err) }
	p.Beside = func(ctx context.Context, key string) {
		c.key = key
		c.setup.Keep(ctx, func(ctx context.Context, step string, err error) string { return c.tell(ctx, p.Client, step, err) })
	}
	return p.Run(ctx)
}

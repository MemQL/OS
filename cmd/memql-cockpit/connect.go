package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
)

// options are what a person can add to connect.
type options struct {
	name                       string
	battery, agents            *bool // nil leaves it as it is
	noModels, noWorkbench, yes bool
}

// connect adds this machine to the fleet of whoever approves it on the page that it
// opens, or goes on with one that is there. It says first what the machine can do
// and what is going to happen, and nothing is kept until it has been approved. The
// person sees the rest with what it returns, which is nothing to wait for.
func (c *cockpit) connect(ctx context.Context, origin string, o options) (follow func(), err error) {
	dir, origin, err := c.connection(origin)
	if err != nil {
		return nil, err
	}
	client, err := machine.New(origin, c.runtime, c.roots, c.inspect)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	config, err := local.Load(dir)
	if err == nil {
		c.restore(dir)
		if _, running, says, _ := local.Standing(dir); running && says == machine.ErrGone.Error() {
			c.say(`"%s" was removed on the Fleet page, so it is added again now. What it has downloaded stays.`, config.Name)
			c.say("")
			if err := c.forget(ctx, dir); err != nil {
				return nil, err
			}
			err = os.ErrNotExist
		}
	}
	known := err == nil && !c.keyless(ctx, dir)
	_, err = os.Lstat(filepath.Join(dir, "settings.json"))
	damaged := err == nil && !known
	if damaged {
		// Its key may be in order, and only this window opens none: one over the network,
		// such as on Windows. Then a new one could not be kept either.
		if c.keeps(ctx) != nil {
			return nil, fmt.Errorf("the connection with %s cannot be used from here. Run the command on %s itself, in a window of its own. Nothing was changed", site(origin), c.here())
		}
		c.say("The connection with %s is damaged, and has to be made anew.", site(origin))
		c.say("")
	}
	if known {
		c.say("%s is already connected to %s.", capital(c.here()), config.Instance)
		c.say("  %s", described(config))
		if name := contract.PlainName(o.name); name != "" && name != config.Name {
			c.say("  To give it another name, use the Fleet page.")
		}
		if local.Paused(dir) {
			// Whoever runs the command wants it to go on.
			if err := c.wake(); err != nil {
				return nil, err
			}
			c.say("  It was paused here, and goes on now.")
		}
		c.say("")
	}
	agents := known && config.ExtensionAgents
	if o.agents == nil {
		o.agents = &agents
	}
	battery := known && config.AllowBattery
	if o.battery == nil {
		o.battery = &battery
	}

	info, err := c.inspect()
	if err != nil {
		return nil, c.trouble(ctx, client, contract.StepCheck, err, !known)
	}
	can, err := c.offer(ctx, info, o, site(origin))
	if err != nil {
		return nil, err
	}
	wants, agreed, begun := c.begun(can)
	if known && begun {
		wants = wants.GoOn(can.Found)
	} else {
		wants = wants.Next(can.wanted(), can.workbench, can.Found)
	}
	if steps := can.steps(c, !known); !(known && agreed) && len(steps) > 0 {
		c.say("")
		c.say("This is what happens now:")
		for _, step := range steps {
			c.say("  - %s", step)
		}
		if err := c.agreed(ctx, o, !known); err != nil {
			return nil, err
		}
	}
	if damaged {
		// Its program would go on working with the old key, beside the new one.
		c.say("")
		if err := c.abandon(context.WithoutCancel(ctx), dir); err != nil {
			return nil, err
		}
	}
	if known {
		if err := c.renew(ctx, client, dir, config); err != nil {
			return nil, err
		}
		if err := c.allow(ctx, client, dir, config, *o.battery, *o.agents); err != nil {
			return nil, err
		}
	} else if config, err = c.join(ctx, client, dir, origin, info, o); err != nil {
		return nil, err
	}
	if err := wants.Save(c.ready()); err != nil {
		return nil, c.trouble(ctx, client, contract.StepKeep, err, false)
	}
	if err := c.login.Install(c.program(dir), dir); err != nil {
		if err != host.ErrLogin {
			return nil, words(err)
		}
		return nil, c.trouble(ctx, client, contract.StepKeep, err, false)
	}
	if !known {
		c.say("It works in the background, and starts again when you log in.")
	}
	wants = c.prepareWithThem(ctx, client, info, can, wants, origin)
	// A Docker that they did not want, or could not install, brings nothing with it.
	comes := ctx.Err() == nil && (can.models && !can.CardClosed && can.Bytes+can.Program > 0 || can.workbench && can.Docker != nil && c.setup.Docker(ctx) == nil)
	return func() { c.follow(ctx, dir, config, wants, comes) }, nil
}

// keeps finds out whether a key can be kept on this machine from this window.
func (c *cockpit) keeps(ctx context.Context) error {
	dir := filepath.Join(c.root, "instances", "trial")
	defer func() { _ = local.Delete(dir) }()
	if err := errors.Join(local.PrivateDir(filepath.Dir(dir)), local.PrivateDir(dir)); err != nil {
		return err
	}
	return c.own(ctx, "try", dir)
}

// join has the person approve this machine, and keeps what it gets for that.
func (c *cockpit) join(ctx context.Context, client *machine.Client, dir, origin string, info host.Info, o options) (local.Config, error) {
	none := local.Config{}
	name := contract.PlainName(o.name)
	if name = cmp.Or(name, contract.PlainName(c.name())); name == "" {
		name = map[string]string{contract.Mac: "Mac", contract.Windows: "Windows computer"}[c.system]
		name = cmp.Or(name, "Linux computer")
	}
	// The connection's program is there before anybody is asked, so that what can
	// fail on this machine fails first.
	if err := c.prepare(dir); err != nil {
		return none, c.trouble(ctx, client, contract.StepKeep, err, true)
	}
	kept := false
	defer func() {
		if !kept {
			_ = local.Delete(dir)
		}
	}()
	if err := c.pinned(ctx, dir, "", "try"); err != nil {
		if c.system == contract.Mac {
			return none, errors.New("your Keychain is locked, or does not take a key. Run the command on the Mac itself, in Terminal. Nothing was added")
		}
		return none, c.trouble(ctx, client, contract.StepKeep, err, true)
	}
	joined, err := c.approve(ctx, client, name, origin)
	if err != nil {
		return none, err
	}
	name = cmp.Or(joined.Name, name) // the person may have chosen one on the page
	config := local.Config{Login: true, Name: name, Fleet: fleetOf(joined), ExtensionAgents: *o.agents,
		Settings: machine.Settings{Instance: origin, ID: joined.ID, AllowBattery: *o.battery, AnyModel: true}}
	// Whoever stops this now would leave a machine on the page that no machine is.
	if err := c.keep(context.WithoutCancel(ctx), dir, config, joined.Key); err != nil {
		return none, fmt.Errorf(`%s was added, but %w. Remove "%s" on the Fleet page, press Add machine and run the command again`, c.here(), err, name)
	}
	kept = true
	c.key = joined.Key
	c.say("")
	c.say("Approved. %s.", added(name, config.Fleet))
	return config, nil
}

// approve shows the number, opens the page and waits for the person's touch.
func (c *cockpit) approve(ctx context.Context, client *machine.Client, name, origin string) (machine.Join, error) {
	none := machine.Join{}
	request, err := client.Ask(ctx, name)
	if err != nil {
		if known := c.words(origin).Known(err); known != "" {
			return none, errors.New(known)
		}
		return none, c.trouble(ctx, client, contract.StepCheck, err, true)
	}
	c.say("")
	c.say(`To add "%s" to your fleet, approve it with your passkey on this page:`, name)
	c.say("  %s", request.URL)
	c.say("")
	c.say("Type this number there:")
	c.say("  %s", request.Number)
	c.say("")
	if c.open(request.URL) != nil {
		c.say("The page did not open by itself. Open it on any device that has your passkey.")
	}
	c.say("Waiting for you, until %s. To stop, press Control-C.", request.Expires.Local().Format("15:04"))
	again := time.NewTicker(c.every)
	defer again.Stop()
	// The answer with the key comes once. If the last one did not arrive, it may
	// have been that one.
	lost := false
	for {
		select {
		case <-ctx.Done():
			if lost {
				return none, fmt.Errorf("stopped. If %s is in the list on the Fleet page, remove it there", c.here())
			}
			return none, errStopped
		case <-again.C:
		}
		// An answer that is on its way is heard: it may hold the key.
		joined, err := client.Joined(context.WithoutCancel(ctx), request)
		lost = err != nil
		switch {
		case joined.State == machine.Added:
			return joined, nil
		case ctx.Err() != nil:
			continue
		case err != nil && time.Now().Before(request.Expires.Add(time.Minute)):
			// Whatever it is. While an instance is being updated, an old node of it
			// takes this machine for one that lacks its key.
			continue
		case err != nil:
			return none, fmt.Errorf("%s gave no answer until the time to approve was over. Press Add machine on the Fleet page and run the command again. If %s is in the list there already, remove it first", site(origin), c.here())
		}
		switch joined.State {
		case machine.Declined:
			return none, errors.New("it was declined on the page, or a wrong number was typed there five times. To try again, run the command again. Nothing was added")
		case machine.NotExpected:
			return none, errors.New("you had not pressed Add machine before you ran this command, or another machine used it. If you have pressed it since, run the command again. If not, press Add machine on the Fleet page first. Nothing was added")
		case machine.NotAllowed:
			return none, errors.New("your role may not have machines there. Ask whoever manages the roles. Nothing was added")
		case machine.Ended:
			// So it is also after a lost answer with the key.
			return none, fmt.Errorf("the time to approve is over. Press Add machine on the Fleet page and run the command again. If %s is in the list there already, remove it first", c.here())
		}
	}
}

func fleetOf(j machine.Join) string {
	switch {
	case j.Owner != "" && j.Company != "":
		return fmt.Sprintf(`the fleet of %s at "%s"`, j.Owner, j.Company)
	case j.Company != "":
		return fmt.Sprintf(`your fleet at "%s"`, j.Company)
	case j.Owner != "":
		return "the fleet of " + j.Owner
	}
	return "your fleet"
}

func added(name, fleet string) string { return fmt.Sprintf(`"%s" is in %s`, name, fleet) }

// prepare makes the connection's folder with a copy of this program in it.
func (c *cockpit) prepare(dir string) error {
	if err := local.PrivateDir(filepath.Dir(dir)); err != nil {
		return err
	}
	// What an interrupted connect left. It holds no settings, or this would be
	// a connection.
	if err := local.Delete(dir); err != nil {
		return err
	}
	if err := local.PrivateDir(dir); err != nil {
		return err
	}
	program, err := c.built()
	if err != nil {
		return err
	}
	return os.WriteFile(c.program(dir), program, 0700)
}

// keep writes the settings and has the connection's own program store the key.
func (c *cockpit) keep(ctx context.Context, dir string, config local.Config, key string) error {
	if err := config.Save(dir, false); err != nil {
		return errors.New("its settings could not be kept")
	}
	if err := c.pinned(ctx, dir, key, "keep"); err != nil {
		return errors.New("its key could not be kept")
	}
	return nil
}

// allow changes the local permissions this connection reads on startup.
func (c *cockpit) allow(ctx context.Context, client *machine.Client, dir string, config local.Config, battery, agents bool) error {
	if config.AllowBattery == battery && config.ExtensionAgents == agents {
		return nil
	}
	err := c.stopped(ctx, client, dir, config, func(context.Context) error {
		// Its program may have tested other models since.
		now, err := local.Load(dir)
		if err != nil {
			return err
		}
		now.AllowBattery, now.ExtensionAgents = battery, agents
		return now.Save(dir, true)
	})
	if err != nil {
		return err
	}
	if config.ExtensionAgents != agents {
		if agents {
			c.say("Installed agents can now be offered to %s.", config.Instance)
		} else {
			c.say("Installed agents are disabled for %s.", config.Instance)
		}
	}
	if config.AllowBattery == battery {
		return nil
	}
	c.say("")
	if battery {
		c.say("It works on battery too now.")
	} else {
		c.say("It works only while it is plugged in now.")
	}
	return nil
}

// stopped changes what a connection's program goes by, while it does not run. Where
// that does not work out, it runs on as it was. Nobody can stop this half-way: they
// would leave a connection that does not start, or has no key.
func (c *cockpit) stopped(ctx context.Context, client *machine.Client, dir string, config local.Config, change func(context.Context) error) error {
	ctx = context.WithoutCancel(ctx)
	lock, err := local.Pairing{Dir: dir, Config: config, StopLogin: c.login.Uninstall}.Stop(ctx)
	if err == nil {
		if err = change(ctx); err != nil {
			err = c.trouble(ctx, client, contract.StepKeep, err, false)
		}
		lock.Close()
	}
	if err != nil {
		_ = c.login.Install(c.program(dir), dir)
	}
	return err
}

// renew gives a connection the program that the command has just installed, if it
// has another one. On a Mac only that other one may read its key, so macOS asks the
// person. One that does not take the key is not kept: then the older one is back,
// and it is deleted only when the newer one works.
func (c *cockpit) renew(ctx context.Context, client *machine.Client, dir string, config local.Config) error {
	now, err := c.built()
	if err != nil {
		return c.trouble(ctx, client, contract.StepKeep, err, false)
	}
	program := c.program(dir)
	older, newer := program+".old", program+".new"
	// Where a change was cut off, or could not be taken back, this is what worked.
	_, whole := os.Lstat(older)
	if old, err := os.ReadFile(program); err == nil && whole != nil && bytes.Equal(old, now) {
		return nil
	}
	c.say("")
	c.say("The connection gets the newer MemQL Cockpit.")
	if c.system == contract.Mac {
		c.say("macOS asks whether memql-cockpit may use its key. Type the password of this Mac, and allow it.")
	}
	keys := c.keys(dir)
	key, err := keys.Get(config.Account())
	if err != nil {
		if c.pinned(ctx, dir, "", "has") != nil {
			// It does not know the word, so it is from before a machine was got ready.
			if errors.Is(err, os.ErrNotExist) {
				c.say("The key of this connection is gone, so it has to be made anew. Disconnect it, and run the command again:")
				c.say("  %s disconnect %s", c.typed(), config.Instance)
				return errors.New("nothing was changed")
			}
			return fmt.Errorf("the older one cannot get %s ready, and the newer one may not use the key. Nothing was changed. Run the command again, and allow it", c.here())
		}
		c.say("The key could not be read, so the older one goes on working.")
		return nil
	}
	return c.stopped(ctx, client, dir, config, func(ctx context.Context) error {
		defer func() { _ = local.Delete(newer) }()
		if err := os.WriteFile(newer, now, 0700); err != nil {
			return err
		}
		if whole != nil {
			if err := local.Move(program, older); err != nil && !errors.Is(err, os.ErrNotExist) { // somebody deleted it
				return err
			}
		}
		err := local.Move(newer, program)
		if err == nil {
			err = keys.Delete(config.Account())
		}
		if err == nil {
			err = c.pinned(ctx, dir, key, "keep")
		}
		if err == nil {
			_ = local.Delete(older)
			return nil
		}
		// Windows does not replace a file that somebody looks into, such as a virus
		// scanner, but mostly lets it be moved out of the way.
		_ = local.Move(program, newer)
		if local.Move(older, program) != nil || c.pinned(ctx, dir, key, "keep") != nil {
			_ = keys.Put(config.Account(), key)
		}
		return err
	})
}

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/machine/local"
)

const getModel = `Get one with this command, and this Mac offers it by itself:
  ollama pull ` + machine.Recommended + `   (3.3 GB)`

// connect adds this Mac to the fleet of whoever approves it on the page that it
// opens. It asks nothing here, and nothing is kept until it has been approved.
func (c *cockpit) connect(ctx context.Context, origin, name string, battery bool) error {
	dir, origin, err := c.connection(origin)
	if err != nil {
		return err
	}
	if config, err := local.Load(dir); err == nil {
		return c.connected(dir, config)
	}
	if _, err := os.Lstat(filepath.Join(dir, "settings.json")); err == nil {
		// Its program would go on working with the old key, beside the new one.
		if err := c.abandon(ctx, dir); err != nil {
			return err
		}
		c.say("")
	}
	client, err := machine.New(origin, c.runtime, c.roots, c.inspect)
	if err != nil {
		return err
	}
	defer client.Close()

	info, err := c.inspect()
	if err != nil {
		return errors.New("this Mac cannot be read. MemQL Cockpit needs Apple Silicon and macOS 13 or later")
	}
	c.say("This Mac: %s, %d GB of memory, %s", info.Chip, info.MemoryGB, info.System)
	if !host.Supported(info) {
		if info.MemoryGB < 16 {
			return fmt.Errorf("a machine of a fleet needs 16 GB of memory, and this Mac has %d GB. Nothing was added", info.MemoryGB)
		}
		return errors.New("a machine of a fleet needs Apple Silicon and macOS 13 or later. Nothing was added")
	}
	if name = contract.PlainName(name); name == "" {
		if name = contract.PlainName(c.name()); name == "" {
			name = "Mac"
		}
	}
	models, err := c.models(ctx, client, info, battery, site(origin))
	if err != nil {
		return err
	}

	// The connection's program is there before anybody is asked, so that what
	// can fail on this Mac fails first.
	if err := c.prepare(dir); err != nil {
		return err
	}
	kept := false
	defer func() {
		if !kept {
			_ = os.RemoveAll(dir)
		}
	}()
	if err := c.pinned(ctx, dir, "", "try"); err != nil {
		return errors.New("your Keychain is locked, or does not take a key. Run the command on the Mac itself, in Terminal. Nothing was added")
	}
	joined, err := c.approve(ctx, client, name, site(origin))
	if err != nil {
		return err
	}
	name = cmp.Or(joined.Name, name) // the person may have chosen one on the page
	config := local.Config{Login: true, Name: name, Fleet: fleetOf(joined),
		Settings: machine.Settings{Instance: origin, ID: joined.ID, Models: models, AllowBattery: battery, AnyModel: true}}
	// Whoever stops this now would leave a machine on the page that no Mac is.
	if err := c.keep(context.WithoutCancel(ctx), dir, config, joined.Key); err != nil {
		return fmt.Errorf(`this Mac was added, but %w. Remove "%s" on the Fleet page, press Add machine and run the command again`, err, name)
	}
	kept = true
	c.say("")
	c.say("Approved. %s.", added(name, config.Fleet))
	if err := c.login.Install(c.program(dir), dir); err != nil {
		return fmt.Errorf("it does not start at login: %w. To try again: %s connect %s", words(err), typed, origin)
	}
	c.say("It works in the background, and starts again when you log in.")
	c.firstWord(ctx, dir, site(origin))
	c.say("")
	c.say("See how it stands:        %s status", typed)
	c.say("Take a break:             %s pause", typed)
	c.say("Remove it from this Mac:  %s remove", typed)
	return nil
}

// connected is for a person who runs the command again.
func (c *cockpit) connected(dir string, config local.Config) error {
	if err := c.login.Install(c.program(dir), dir); err != nil {
		return fmt.Errorf("this Mac is connected to %s, but does not start at login: %w", config.Instance, words(err))
	}
	c.say("This Mac is already connected to %s.", config.Instance)
	c.say("  %s", described(config))
	if local.Paused(dir) {
		c.say("  Paused. To take work again: %s resume", typed)
	}
	c.say("If you removed it there, disconnect it here first and run the command again:")
	c.say("  %s disconnect %s", typed, config.Instance)
	return nil
}

// models says what this Mac can work with, and tests one model while the person
// waits. The rest are tested in the background.
func (c *cockpit) models(ctx context.Context, client *machine.Client, info host.Info, battery bool, site string) ([]machine.Model, error) {
	list, err := client.Inventory(ctx)
	if err != nil {
		return nil, errors.New("Ollama is not running. Install it from https://ollama.com/download, open it, and run the command again. Nothing was added")
	}
	switch {
	case len(list) == 0:
		c.say("Ollama is running. It has no model for the fleet yet.")
		c.say(getModel)
		return nil, nil
	case info.OnBattery && !battery:
		c.say("Ollama is running. This Mac is on battery, and works for the fleet only while it is plugged in.")
		return nil, nil
	}
	c.say("Ollama is running. Testing a model, which can take two minutes.")
	m, err := client.TryModel(ctx, battery)
	if ctx.Err() != nil {
		return nil, errors.New("stopped. Nothing was added")
	}
	switch {
	case err == machine.ErrMemory && !fits(list, info):
		c.say("The installed models are too large for this Mac.")
		c.say(getModel)
		return nil, nil
	case err != nil:
		c.say("%s", machine.Trouble(err, site))
		if err == machine.ErrTest {
			c.say(getModel)
		}
		return nil, nil
	}
	if m == nil {
		return nil, nil
	}
	c.say("%s works on this Mac.", m.Name)
	return []machine.Model{*m}, nil
}

// fits is whether one of the models could ever run here, with everything closed.
func fits(models map[string]machine.Model, info host.Info) bool {
	for _, m := range models {
		if m.Bytes+machine.Spare <= uint64(info.MemoryGB)<<30 {
			return true
		}
	}
	return false
}

// approve shows the number, opens the page and waits for the person's touch.
func (c *cockpit) approve(ctx context.Context, client *machine.Client, name, site string) (machine.Join, error) {
	none := machine.Join{}
	request, err := client.Ask(ctx, name)
	if err != nil {
		return none, errors.New(machine.Trouble(err, site))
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
				return none, errors.New("stopped. If this Mac is in the list on the Fleet page, remove it there")
			}
			return none, errors.New("stopped. Nothing was added")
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
			// takes this Mac for one that lacks its key.
			continue
		case err != nil:
			return none, fmt.Errorf("%s gave no answer until the time to approve was over. Press Add machine on the Fleet page and run the command again. If this Mac is in the list there already, remove it first", site)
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
			return none, errors.New("the time to approve is over. Press Add machine on the Fleet page and run the command again. If this Mac is in the list there already, remove it first")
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
	failed := errors.New("MemQL Cockpit cannot write to its folder")
	if local.PrivateDir(filepath.Dir(dir)) != nil {
		return failed
	}
	// What an interrupted connect left. It holds no settings, or this would be
	// a connection.
	if os.RemoveAll(dir) != nil || local.PrivateDir(dir) != nil {
		return failed
	}
	from, err := os.Open(c.self)
	if err != nil {
		return failed
	}
	defer from.Close()
	to, err := os.OpenFile(c.program(dir), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		return failed
	}
	_, err = io.Copy(to, from)
	if closed := to.Close(); err != nil || closed != nil {
		return failed
	}
	return nil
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

// firstWord waits until the new connection says how it stands, for a while.
func (c *cockpit) firstWord(ctx context.Context, dir, site string) {
	for until := time.Now().Add(c.start); time.Now().Before(until); {
		if _, running, state, err := local.Standing(dir); err == nil && running && state != "" {
			c.say("%s", machine.Explain(state, site))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/local"
	"github.com/MemQL/OS/fleet/machine/setup"
)

// troubles is the file of what has been told already.
const troubles = "troubles"

// told is a trouble that an instance has heard of.
type told struct {
	Reference string
	At        time.Time
}

// tell writes trouble into the instance's log, and into this machine's. It returns
// the reference to it, or "" when the instance could not be told. The same trouble
// has the same reference for a day, however often this program starts.
func (c *cockpit) tell(ctx context.Context, client *machine.Client, step string, err error) string {
	home := filepath.Dir(c.root)
	detail := setup.Plain(err, home, filepath.Base(home))
	sum := sha256.Sum256([]byte(client.Origin() + "\n" + step + "\n" + detail))
	mark := hex.EncodeToString(sum[:12])
	c.telling.Lock()
	defer c.telling.Unlock()
	known := map[string]told{}
	if b, err := local.Read(c.root, troubles); err == nil {
		_ = json.Unmarshal(b, &known)
	}
	for mark, t := range known {
		if time.Since(t.At).Abs() > 24*time.Hour {
			delete(known, mark)
		}
	}
	if t, ok := known[mark]; ok {
		return t.Reference
	}
	report := contract.Report{Step: step, System: c.system, Version: machine.Version, Detail: detail}
	if info, err := c.inspect(); err == nil {
		report.Chip, report.Release = info.Chip, info.System
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	reference, problem := client.Tell(ctx, c.key, report)
	_ = local.Log(c.root, step+" "+cmp.Or(reference, "(not told)")+" "+detail)
	if problem == nil {
		known[mark] = told{reference, time.Now()}
		if b, err := json.Marshal(known); err == nil {
			_ = local.Write(c.root, troubles, b, true)
		}
	}
	return reference
}

// trouble is what a person reads when something went wrong that nobody expected.
// It says nothing of the error, but where whoever runs the instance finds it.
func (c *cockpit) trouble(ctx context.Context, client *machine.Client, step string, err error, nothing bool) error {
	switch {
	case ctx.Err() != nil && nothing:
		return errStopped
	case ctx.Err() != nil:
		return errors.New("stopped")
	}
	says := "Something went wrong on " + c.here() + "."
	if nothing {
		says += " Nothing was added."
	}
	where := site(client.Origin())
	if reference := c.tell(ctx, client, step, err); reference != "" {
		return errors.New(says + "\nContact an administrator of " + where + " with this reference:\n  " + reference)
	}
	return errors.New(says + "\n" + where + " could not be told of it. What happened is written in " + filepath.Join("~", folder, "log"))
}

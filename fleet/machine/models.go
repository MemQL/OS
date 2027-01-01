package machine

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// What a machine says that waits for work, with all of its models or without those
// that need more memory than is free. And what one says that has no model to offer:
// one that wants one, and one that says itself how it stands (Client.Can). Failing
// stands before the reference to why no model answers as it should.
const (
	Offering = "waiting for work"
	Tight    = "waiting for work, and for memory"
	NoModel  = "waiting for a model"
	InTouch  = "in touch"
	Without  = "in touch, without a model"
	Failing  = "no model passes "
)

// installed are the runtime's eligible models, the smallest first.
func (c *Client) installed(ctx context.Context) ([]Model, error) {
	list, err := c.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	return slices.SortedFunc(maps.Values(list), func(a, b Model) int {
		return cmp.Or(cmp.Compare(a.Bytes, b.Bytes), cmp.Compare(a.Name, b.Name))
	}), nil
}

// TryModel tests one installed model: the recommended one, or else the smallest
// that passes. It returns nil without an error when there is none to test.
func (c *Client) TryModel(ctx context.Context, battery bool) (*Model, error) {
	if _, err := c.checkHost(ctx, battery); err != nil {
		return nil, err
	}
	list, err := c.installed(ctx)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	if i := slices.IndexFunc(list, func(m Model) bool { return m.Name == Recommended }); i > 0 {
		m := list[i]
		list = slices.Insert(slices.Delete(list, i, i+1), 0, m)
	}
	var failed error
	for _, m := range list {
		if err := c.available(ctx, m, battery, true); err != nil {
			failed = cmp.Or(failed, err)
			continue
		}
		if m.Speed, err = c.selfTest(ctx, m.Name); err == nil {
			return &m, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		failed = ErrTest
	}
	return nil, failed
}

// failure is how often a model failed its test, and when it has the next one.
type failure struct {
	times int
	next  time.Time
	ours  bool // it is one that a machine gets by itself
}

// pauses are the times until the next test. The model may not be one for this work,
// or its runtime was in trouble just then.
var pauses = []time.Duration{5 * time.Minute, time.Hour, 12 * time.Hour, 24 * time.Hour}

// oursFail is whether one that a machine gets by itself is among the models that
// failed their test.
func (c *Client) oursFail() bool {
	for _, f := range c.failed {
		if f.ours {
			return true
		}
	}
	return false
}

// Again has the models that failed tested at once, as their person has done something
// about it.
func (c *Client) Again() {
	c.again = len(c.failed) > 0
	clear(c.failed)
	c.reference = ""
}

// refresh brings the models of a machine that offers any into line with its
// runtime: it drops those that are gone or were replaced, and tests one that is
// new. One in each round is enough, as the machine takes no work meanwhile.
func (c *Client) refresh(ctx context.Context, s *Settings) error {
	h, err := c.checkHost(ctx, s.AllowBattery)
	if err != nil {
		return err
	}
	list, err := c.installed(ctx)
	if err != nil {
		return err
	}
	known := func(models []Model, m Model) bool {
		return slices.ContainsFunc(models, func(k Model) bool { return k.Name == m.Name && k.Digest == m.Digest && k.Bytes == m.Bytes })
	}
	models := slices.DeleteFunc(slices.Clone(s.Models), func(m Model) bool { return !known(list, m) })
	maps.DeleteFunc(c.failed, func(digest string, _ failure) bool {
		return !slices.ContainsFunc(list, func(m Model) bool { return m.Digest == digest })
	})
	c.busy, c.more = false, false
	tested, now := false, time.Now()
	for _, m := range list {
		f := c.failed[m.Digest]
		if len(models) >= 100 || known(models, m) || now.Before(f.next) {
			continue
		}
		if tested {
			c.more = c.more || f.times == 0
			continue
		}
		if err := c.available(ctx, m, s.AllowBattery, true); err != nil {
			c.busy = c.busy || err == ErrMemory && h.Could(m.Bytes)
			continue
		}
		speed, err := c.selfTest(ctx, m.Name)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			m.Speed = speed
			models = append(models, m)
			delete(c.failed, m.Digest)
			c.reference = ""
		} else {
			ours := slices.ContainsFunc(contract.Models, func(our contract.Model) bool { return our.Name == m.Name })
			c.failed[m.Digest] = failure{f.times + 1, time.Now().Add(pauses[min(f.times, len(pauses)-1)]), ours}
		}
		tested = true
	}
	if !slices.Equal(models, s.Models) {
		s.Models = models
		if c.Keep != nil {
			c.Keep(models)
		}
	}
	return nil
}

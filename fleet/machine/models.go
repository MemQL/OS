package machine

import (
	"cmp"
	"context"
	"maps"
	"slices"
)

// NoModel is what a machine says that is in touch and has no model to offer.
const NoModel = "waiting for a model"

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
	if _, err := c.checkHost(battery); err != nil {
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
		if err := c.available(ctx, m, battery); err != nil {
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

// refresh brings the models of a machine that offers any into line with its
// runtime: it drops those that are gone or were replaced, and tests one that is
// new. One in each round is enough, as the machine takes no work meanwhile.
func (c *Client) refresh(ctx context.Context, s *Settings) error {
	if _, err := c.checkHost(s.AllowBattery); err != nil {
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
	for _, m := range list {
		if len(models) >= 100 || known(models, m) || c.failed[m.Digest] || c.available(ctx, m, s.AllowBattery) != nil {
			continue
		}
		speed, err := c.selfTest(ctx, m.Name)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			m.Speed = speed
			models = append(models, m)
		} else {
			// It is not a model for this work, or the runtime was in trouble. The
			// next start tries it again.
			if c.failed == nil {
				c.failed = map[string]bool{}
			}
			c.failed[m.Digest] = true
		}
		break
	}
	if !slices.Equal(models, s.Models) {
		s.Models = models
		if c.Keep != nil {
			c.Keep(models)
		}
	}
	return nil
}

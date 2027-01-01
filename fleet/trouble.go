package fleet

import (
	"context"
	"time"

	"github.com/MemQL/Engine/core/publicerror"
	"github.com/MemQL/OS/fleet/machine/contract"
)

// trouble.go -- a machine tells what went wrong on it that nobody expected. What it
// says is written into the log of this node under a new reference, and the machine
// gets nothing but that. Its person sees the reference and gives it to whoever looks
// after this instance, who finds the line by it.
//
// It takes no key, because most can go wrong before a machine has one. With a key the
// line names the machine and its account.

// How many troubles a minute are written down: of one visitor, and of all together.
// The second keeps the log for what else is in it.
const (
	troublesPerMinute    = 10
	allTroublesPerMinute = 300
)

func (p *provider) trouble(ctx context.Context, visitor, key string, r contract.Report) (any, error) {
	if p.db == nil {
		return nil, unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if within, err := p.attempt(ctx, "trouble "+visitor, troublesPerMinute); err != nil || !within {
		return nil, orBusy(err)
	}
	if within, err := p.attempt(ctx, "trouble", allTroublesPerMinute); err != nil || !within {
		return nil, orBusy(err)
	}
	var account, machine string
	if key != "" {
		// A key that opens nothing is no reason to stay silent about the trouble.
		_ = p.db.QueryRowContext(ctx, "SELECT account,id FROM fleet_device WHERE digest=$1", digest(key)).Scan(&account, &machine)
	}
	reference := publicerror.NewRef()
	publicerror.Record(ctx, p.log, reference, publicerror.Failure, "source", "fleet machine", "account", account, "machine", machine,
		"step", r.Step, "system", r.System, "release", r.Release, "chip", r.Chip, "version", r.Version, "detail", r.Detail)
	return map[string]string{"reference": reference}, nil
}

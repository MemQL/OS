package commercecli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/license"
)

const betweenReads = 15 * time.Minute

// permit is whether the reader may read: whether the instance has Commerce. The reader has no
// database to see the instance's license in, so it asks the licensor itself, once an hour, by
// the same settings as the nodes. Without a licensor it always may.
type permit struct {
	held      *license.Held
	transport http.RoundTripper
	last      license.Reading
	next      time.Time // when it asks again
}

// permitOf has this program go by the license, until undo is called.
func permitOf(settings license.Settings, transport http.RoundTripper) (p *permit, undo func()) {
	if !settings.Named() {
		return &permit{}, func() {}
	}
	p = &permit{held: license.Hold(settings), transport: transport, last: license.Reading{Now: time.Now()}}
	_ = p.held.Take(p.last) // nothing yet: from now on it is asked for
	return p, auth.SetInstanceLicense(p.held, settings.OnlyTell)
}

// ask fetches the license when it is time. Without an answer the reader goes by the one it has.
func (p *permit) ask(ctx context.Context, log io.Writer) {
	now := time.Now()
	if p.held == nil || now.Before(p.next) {
		return
	}
	p.next = now.Add(p.held.Settings().UntilNext(now))
	has, _ := p.held.License()
	text, err := license.Fetch(ctx, p.transport, p.held.Settings(), has.Number)
	at := time.Now()
	reading := license.Reading{Now: at, Text: text, CheckedAt: at, Answered: err == nil || errors.Is(err, license.ErrRefused),
		WithoutSince: license.AskingSince(p.last.WithoutSince, p.last.CheckedAt, at)}
	if reading.WithoutSince.IsZero() {
		reading.WithoutSince = at
	}
	if p.last = reading; errors.Join(err, p.held.Take(reading)) != nil {
		fmt.Fprintln(log, "The license could not be fetched.")
	}
	// A question without a number says that the instance goes by no license. After the first one that
	// is not so, and the licensor hears it now and not in an hour.
	if now, _ := p.held.License(); has.Number == 0 && now.Number > 0 {
		_, _ = license.Fetch(ctx, p.transport, p.held.Settings(), now.Number)
	}
}

// pass reads once if the instance has Commerce, and answers how long it is until the next pass.
func (p *permit) pass(ctx context.Context, log io.Writer, read func() error) time.Duration {
	p.ask(ctx, log)
	if auth.AppNow("commerce") == auth.AppOff {
		fmt.Fprintln(log, "This instance does not have Commerce now. Nothing is read, and the previous snapshot is retained.")
		return betweenReads
	}
	if read() != nil {
		fmt.Fprintln(log, "Development report refresh failed. Previous snapshot retained.")
		return time.Minute
	}
	fmt.Fprintln(log, "Development report refreshed.")
	return betweenReads
}

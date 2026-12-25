package fleet

import (
	"context"
	"github.com/MemQL/Engine/core/common"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/pgdriver"
	"sync"
	"sync/atomic"
	"time"
)

type events struct {
	p                         *provider
	db                        *bun.DB
	mu                        sync.Mutex
	signal, ready, stop, done chan struct{}
	running                   atomic.Bool
	once                      sync.Once
}

func newEvents(p *provider, db *bun.DB) *events {
	return &events{p: p, db: db, signal: make(chan struct{}), ready: make(chan struct{}), stop: make(chan struct{}), done: make(chan struct{})}
}
func (e *events) wait() <-chan struct{} {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.signal
}
func (e *events) Start(context.Context) {
	e.running.Store(true)
	close(e.ready)
	go func() {
		defer close(e.done)
		defer e.running.Store(false)
		sweep := time.NewTicker(15 * time.Second)
		defer sweep.Stop()
		var updates <-chan pgdriver.Notification
		// A notification carries no identifiers or payload. Work is always
		// read back under the account lock, even after listener reconnects.
		if _, ok := e.db.Driver().(pgdriver.Driver); ok {
			listener := pgdriver.NewListener(e.db)
			defer listener.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			err := listener.Listen(ctx, "fleet_ready")
			cancel()
			if err == nil {
				updates = listener.Channel()
			}
		}
		for {
			select {
			case <-e.stop:
				return
			case _, ok := <-updates:
				if !ok {
					updates = nil
					continue
				}
				e.mu.Lock()
				close(e.signal)
				e.signal = make(chan struct{})
				e.mu.Unlock()
			case <-sweep.C:
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				_ = e.p.maintain(ctx)
				cancel()
			}
		}
	}()
}
func (e *events) Stop(ctx context.Context) {
	e.once.Do(func() { close(e.stop) })
	select {
	case <-e.done:
	case <-ctx.Done():
	}
}
func (e *events) ComponentName() common.ComponentName { return "fleet-dispatch" }
func (e *events) Ready() <-chan struct{}              { return e.ready }
func (e *events) Order() int                          { return 80 }
func (e *events) IsRunning() bool                     { return e.running.Load() }

func (p *provider) maintain(ctx context.Context) error {
	for _, stmt := range []string{"DELETE FROM fleet_invite WHERE expires<=$1 OR failures>=5", "DELETE FROM fleet_throttle WHERE expires<=$1", "DELETE FROM fleet_expected WHERE expires<=$1"} {
		if _, err := p.db.ExecContext(ctx, stmt, p.now()); err != nil {
			return unavailable
		}
	}
	rows, err := p.db.QueryContext(ctx, "SELECT account FROM fleet_account ORDER BY account")
	if err != nil {
		return unavailable
	}
	defer rows.Close()
	var accounts []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return unavailable
		}
		accounts = append(accounts, id)
	}
	if rows.Err() != nil {
		return unavailable
	}
	var problem error
	for _, account := range accounts {
		err := p.with(ctx, account, func(s *session) error {
			settings := s.q.Settings(account)
			if _, err := s.tx.ExecContext(ctx, "DELETE FROM fleet_call WHERE account=$1 AND finished<=$2", account, s.now.Add(-time.Duration(settings.ReceiptsFor)*time.Second)); err != nil {
				return unavailable
			}
			_, err := s.tx.ExecContext(ctx, "DELETE FROM fleet_presence WHERE account=$1 AND seen<=$2", account, s.now.Add(-time.Duration(settings.OnlineFor)*time.Second))
			return err
		})
		if err != nil {
			problem = err
		}
	}
	return problem
}

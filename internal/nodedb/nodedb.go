// Package nodedb is the node's database for whoever works on it for as long as the node runs.
//
// When the database does not answer, the Engine opens a new pool of connections and closes the
// one it had. A part that kept the old one fails from then on, until its node is started again.
package nodedb

import (
	"context"
	"database/sql"
	"sync/atomic"

	"github.com/uptrace/bun"
)

// DB is what an app does with its database. A *sql.DB is one too.
type DB interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Of is the database behind open, which is BunDB of the Engine's plug-in context. Each
// operation takes the pool the node has when it begins. None is done again when it fails:
// the database may have kept it and not have said so. It is nil on a node without a database.
func Of(open func() *bun.DB) DB {
	if open == nil {
		return nil
	}
	first := open()
	if first == nil {
		return nil
	}
	c := &current{open: open}
	c.last.Store(first.DB)
	return c
}

type current struct {
	open func() *bun.DB
	last atomic.Pointer[sql.DB]
}

// pool is the last one, which is closed, when the node has none any more because it stops.
func (c *current) pool() *sql.DB {
	now := c.open()
	if now == nil {
		return c.last.Load()
	}
	c.last.Store(now.DB)
	return now.DB
}

func (c *current) BeginTx(ctx context.Context, options *sql.TxOptions) (*sql.Tx, error) {
	return c.pool().BeginTx(ctx, options)
}

func (c *current) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.pool().ExecContext(ctx, query, args...)
}

func (c *current) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return c.pool().QueryContext(ctx, query, args...)
}

func (c *current) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return c.pool().QueryRowContext(ctx, query, args...)
}

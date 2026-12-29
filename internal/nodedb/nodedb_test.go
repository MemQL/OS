package nodedb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// server counts what reaches it, and breaks off a commit when it is told to.
type server struct {
	statements, begun int
	breaks            bool
}

func (s *server) Connect(context.Context) (driver.Conn, error) { return s, nil }
func (*server) Driver() driver.Driver                          { return nil }
func (*server) Close() error                                   { return nil }
func (*server) Prepare(string) (driver.Stmt, error)            { return nil, errors.New("not used") }
func (s *server) Begin() (driver.Tx, error)                    { s.begun++; return s, nil }
func (*server) Rollback() error                                { return nil }
func (s *server) Commit() error {
	if s.breaks {
		return driver.ErrBadConn
	}
	return nil
}
func (s *server) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	s.statements++
	return driver.RowsAffected(1), nil
}

func pool(s *server) *bun.DB { return bun.NewDB(sql.OpenDB(s), pgdialect.New()) }

func TestTheNextOperationTakesThePoolTheNodeHasNow(t *testing.T) {
	first, second := &server{}, &server{}
	now := pool(first)
	db := Of(func() *bun.DB { return now })
	write := func() error { _, err := db.ExecContext(t.Context(), "x"); return err }
	if err := write(); err != nil || first.statements != 1 {
		t.Fatal(err, first.statements)
	}
	// As the Engine does it: the new one is there, and then the old one is closed.
	old := now
	now = pool(second)
	_ = old.Close()
	if err := write(); err != nil || first.statements != 1 || second.statements != 1 {
		t.Errorf("after the change: %v, %d and %d statements", err, first.statements, second.statements)
	}
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil || second.begun != 1 {
		t.Fatalf("a transaction after the change: %v, %d", err, second.begun)
	}
	_ = tx.Rollback()
}

// Nobody knows whether a commit that broke off was kept. So nothing is done a second time.
func TestWhatBrokeOffIsNotDoneAgain(t *testing.T) {
	first, second := &server{breaks: true}, &server{}
	now := pool(first)
	db := Of(func() *bun.DB { return now })
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(t.Context(), "x"); err != nil {
		t.Fatal(err)
	}
	now = pool(second)
	if err := tx.Commit(); err == nil {
		t.Error("a commit that broke off says that it was kept")
	}
	if first.statements != 1 || second.begun != 0 || second.statements != 0 {
		t.Errorf("done again: %d, then %d transactions with %d statements", first.statements, second.begun, second.statements)
	}
}

func TestANodeThatStoppedRefuses(t *testing.T) {
	now := pool(&server{})
	db := Of(func() *bun.DB { return now })
	_ = now.Close()
	now = nil
	if _, err := db.ExecContext(t.Context(), "x"); err == nil {
		t.Error("a statement went through")
	}
	if _, err := db.BeginTx(t.Context(), nil); err == nil {
		t.Error("a transaction began")
	}
	var n int
	if err := db.QueryRowContext(t.Context(), "x").Scan(&n); err == nil {
		t.Error("a question was answered")
	}
}

func TestANodeWithoutADatabaseHasNone(t *testing.T) {
	if Of(nil) != nil || Of(func() *bun.DB { return nil }) != nil {
		t.Error("there is a database")
	}
}

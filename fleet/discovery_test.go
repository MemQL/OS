package fleet

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/queue"
)

// machineTable answers every query with no row, or every connection with err.
type machineTable struct{ err error }

func (m machineTable) Connect(context.Context) (driver.Conn, error) { return m, m.err }
func (machineTable) Driver() driver.Driver                          { return nil }
func (m machineTable) Prepare(string) (driver.Stmt, error)          { return m, nil }
func (machineTable) Close() error                                   { return nil }
func (machineTable) Begin() (driver.Tx, error)                      { return nil, errors.New("no transactions") }
func (machineTable) NumInput() int                                  { return -1 }
func (machineTable) Exec([]driver.Value) (driver.Result, error)     { return nil, errors.New("no writes") }
func (m machineTable) Query([]driver.Value) (driver.Rows, error)    { return m, nil }
func (machineTable) Columns() []string                              { return []string{"payload"} }
func (machineTable) Next([]driver.Value) error                      { return io.EOF }

// Fleet's checks and its inspection record the person's access or the machine
// that could not be read. A machine that is not there is an answer.
func TestAFleetReadThatFailedIsRecorded(t *testing.T) {
	discoverytest.BothWays(t, testAFleetReadThatFailedIsRecorded)
}

func testAFleetReadThatFailedIsRecorded(t *testing.T) {
	broken := errors.New("the database is unreachable")
	const user = "v1:identity:user:u1"
	person := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	person = auth.ContextWithAccess(person, &auth.AccessContext{UserId: user, Role: auth.RoleOwner})
	person = auth.ContextWithCallAccount(person, "self")
	request := discovery.Target{ID: "m1", Kind: "machine"}
	area := func(ctx context.Context, r discovery.Request) { fleetArea(queue.Read)(ctx, r) }
	inspect := func(ctx context.Context, r discovery.Request) { inspectMachine(ctx, r) }
	for _, c := range []struct {
		name            string
		access, machine error
		ask             func(context.Context, discovery.Request)
		want            error
	}{
		{"an area, with the access unread", broken, nil, area, broken},
		{"a machine, with the access unread", broken, nil, inspect, broken},
		{"a machine that could not be read", nil, broken, inspect, broken},
		{"a machine that is not there", nil, nil, inspect, nil},
	} {
		engine, err := memql.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		db := sql.OpenDB(machineTable{c.machine})
		p := &provider{engine: engine, db: db, resolve: func(context.Context, queue.Actor) (queue.Access, error) {
			return queue.Access{Role: "owner"}, c.access
		}}
		if err := engine.RegisterIntegration(p); err != nil {
			t.Fatal(err)
		}
		ctx, failures := auth.ContextWithReadFailures(person)
		ctx = discovery.Asking(ctx)
		c.ask(ctx, discovery.Request{Engine: engine, Target: request,
			Session: memql.DiscoverySession{Person: "u1", Account: memql.PersonAccount{AccountID: "self"}}})
		if got := failures.Err(); !errors.Is(got, c.want) || (got == nil) != (c.want == nil) {
			t.Errorf("%s left %v", c.name, got)
		}
		db.Close()
	}
}

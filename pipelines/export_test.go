package pipelines

import (
	"context"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"

	"github.com/MemQL/Engine/component/memql"
)

// RoundTripFunc and RepositoryArchive stand in for GitHub, and FreeLocks for the
// database, in the tests that need the declarations of the websites, as they do in
// this package's own.
type (
	RoundTripFunc = roundTripFunc
	FreeLocks     = freeLocks
)

var RepositoryArchive = repositoryArchive

// Rechecks are the checks right before a write, by what is written, for a source
// and the site that is built from it. gone is the check for a pipeline whose site
// is not there any more. Their test needs the declarations of the websites, whose
// package imports this one.
func Rechecks(ctx context.Context, e *memql.MemQLEngine, person, source, site string) (checks map[string]func(context.Context) error, gone func(context.Context) error, err error) {
	s := &Sources{engine: e, capable: e.OrganizationCapable}
	row, err := s.packageRow(ctx, source)
	if err != nil {
		return nil, nil, err
	}
	built, err := s.one(ctx, "siteById", map[string]any{"siteId": site})
	if err != nil {
		return nil, nil, err
	}
	tracked, _ := ReviewSourceTracking(ctx, row, person)
	pipeline := func(site string) func(context.Context) error {
		return func(ctx context.Context) error {
			return s.recheckTracking(ctx, tracked, HostedTarget{Package: source, Account: value(row, "accountId")}, person, site, packageVersion(built))
		}
	}
	return map[string]func(context.Context) error{
		"a new connection": func(ctx context.Context) error { return s.connectionAccess(ctx, person, row, true) },
		"a pipeline":       pipeline(site),
	}, pipeline("v1:deployables:site:gone"), nil
}

// freeLocks stands in for a database on which every lock is free, and whose sessions have no
// limit.
type freeLocks struct{ driver.Conn }

func (freeLocks) Connect(context.Context) (driver.Conn, error) { return freeLocks{}, nil }
func (freeLocks) Driver() driver.Driver                        { return nil }
func (freeLocks) Close() error                                 { return nil }
func (freeLocks) Begin() (driver.Tx, error)                    { return freeLocks{}, nil }
func (freeLocks) Commit() error                                { return nil }
func (freeLocks) Rollback() error                              { return nil }
func (freeLocks) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "pg_advisory_xact_lock") {
		return &oneNumber{1, false}, nil
	}
	return &oneNumber{0, false}, nil
}

type oneNumber struct {
	n    int64
	read bool
}

func (*oneNumber) Columns() []string { return []string{"n"} }
func (*oneNumber) Close() error      { return nil }
func (r *oneNumber) Next(out []driver.Value) error {
	if r.read {
		return io.EOF
	}
	r.read, out[0] = true, r.n
	return nil
}

// Hears tells of each statement that these sources give the instance.
func (s *Sources) Hears(heard func(statement string)) {
	s.engine = hearing{s.engine.(*memql.MemQLEngine), heard}
}

type hearing struct {
	*memql.MemQLEngine
	heard func(string)
}

func (h hearing) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	h.heard(statement)
	return h.MemQLEngine.Execute(ctx, statement)
}

// racing is an engine on which somebody else writes the repository first, so many times.
type racing struct {
	*memql.MemQLEngine
	first *int
	calls *int
}

func (r racing) Execute(ctx context.Context, call string) (*memql.ExecuteResult, error) {
	if strings.HasPrefix(call, "mutation setPackageAutoDeploy(") {
		if *r.calls++; *r.first > 0 {
			*r.first--
			return nil, fmt.Errorf("node error %w", memql.ErrRowVersionChanged)
		}
	}
	return r.MemQLEngine.Execute(ctx, call)
}

// Races has the switch for automatic builds lose against another write so many times. It answers how
// often it was written.
func (s *Sources) Races(times int) (calls *int) {
	calls = new(int)
	s.engine = racing{s.engine.(*memql.MemQLEngine), &times, calls}
	return calls
}

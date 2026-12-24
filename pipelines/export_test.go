package pipelines

import (
	"context"

	"github.com/MemQL/Engine/component/memql"
)

// RoundTripFunc and RepositoryArchive stand in for GitHub in the tests that need
// the declarations of the websites, as they do in this package's own.
type RoundTripFunc = roundTripFunc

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
	tracked, _ := ReviewSourceTracking(row, person)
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

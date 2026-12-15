package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
)

// The store's named queries and mutations.
const (
	versionsQuery = "storedInterfaceVersions"
	votesQuery    = "storedInterfaceVotes"
	saveVersion   = "saveInterfaceVersion"
	saveVote      = "saveInterfaceVote"
	saveChoice    = "saveInterfaceChoice"

	saveAppearance = "saveInterfaceAppearance"
	savePreference = "saveInterfacePreference"
	saveOwnChoice  = "saveInterfaceOwnChoice"
)

// writes says which concept each mutation writes.
var writes = map[string]string{
	saveVersion:    versionConcept,
	saveVote:       voteConcept,
	saveChoice:     choiceConcept,
	saveAppearance: appearanceConcept,
	savePreference: preferenceConcept,
	saveOwnChoice:  ownChoiceConcept,
}

// rows is the engine as the store uses it: its queries, a page at a time,
// its mutations, by name, and one row by its id with the time of its newest
// version, as the instance.
type rows interface {
	read(ctx context.Context, query string, args map[string]any, cursor string) (page []map[string]any, next string, err error)
	write(ctx context.Context, mutation string, args map[string]any) error
	row(ctx context.Context, concept, id string) (fields map[string]any, version time.Time, found bool, err error)
}

// reader reads one row by its id as the instance.
type reader interface {
	Get(ctx context.Context, concept, id string) (app.Row, bool, error)
}

// engineRows runs the store's queries and mutations by name on the engine.
type engineRows struct{ engine memql.QueryRunner }

func (e engineRows) read(ctx context.Context, query string, args map[string]any, cursor string) ([]map[string]any, string, error) {
	q, err := parser.RenderCall("query "+query, args)
	if err != nil {
		return nil, "", err
	}
	if cursor != "" {
		ctx = memql.ContextWithCursor(ctx, cursor)
	}
	result, err := e.engine.Execute(ctx, q)
	if err != nil {
		return nil, "", err
	}
	if result == nil {
		return nil, "", errors.New("interface store: a read returned no result")
	}
	next := ""
	if meta := result.GetMeta(); meta != nil {
		next = meta.Cursor
	}
	return memql.MaterializeRows(result.OutputPayload()), next, nil
}

// row reads one row by its id as the instance, fresh and never from a cache,
// as the wiring's reader does, and keeps what that reader drops: the time
// its newest version was written, which a row version fence compares.
func (e engineRows) row(ctx context.Context, concept, id string) (map[string]any, time.Time, bool, error) {
	instance, err := memql.ContextAsInstance(ctx, instanceActor)
	if err != nil {
		return nil, time.Time{}, false, err
	}
	literal, err := json.Marshal(id)
	if err != nil {
		return nil, time.Time{}, false, err
	}
	res, err := e.engine.Execute(memql.ContextWithFreshRead(instance), "concept=="+concept+" && row.id=="+string(literal))
	if err != nil || res == nil || res.Bundle == nil {
		return nil, time.Time{}, false, err
	}
	for _, n := range res.Bundle.Nodes {
		if n.GetId() != id || n.GetCreatedAt() == nil {
			continue
		}
		fields := map[string]any{}
		if p := n.GetPayload(); p != nil {
			fields = p.AsMap()
		}
		return fields, n.GetCreatedAt().AsTime(), true, nil
	}
	return nil, time.Time{}, false, nil
}

func (e engineRows) write(ctx context.Context, mutation string, args map[string]any) error {
	q, err := parser.RenderCall("mutation "+mutation, args)
	if err != nil {
		return err
	}
	_, err = e.engine.Execute(ctx, q)
	return err
}

// readAll reads a query to its end, as the caller, with internal origin.
func readAll(ctx context.Context, r rows, query string, args map[string]any) ([]map[string]any, error) {
	ctx = auth.ContextWithInternalOrigin(ctx)
	var all []map[string]any
	seen := map[string]bool{}
	cursor := ""
	for {
		page, next, err := r.read(ctx, query, args, cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if next == "" {
			return all, nil
		}
		if seen[next] {
			return nil, errors.New("interface store: a read repeated its cursor")
		}
		seen[next] = true
		cursor = next
	}
}

// The permit names the one write the store means; the guard refuses any
// other write to the store's concepts.
type permitKey struct{}
type permit struct {
	account, mutation, id string
	// readAt is the updatedAt of the row as the writer read it, empty for
	// none: a person's look is written only over the row it was read from.
	readAt string
	// fenced and version: the write is fenced on the row's version as read,
	// the zero time for no row (see writeOver).
	fenced  bool
	version time.Time
}

// errStale refuses a write of a person's look whose row changed since it was
// read.
var errStale = fmt.Errorf("%w: the look changed since it was read", memql.ErrInvalidArgument)

// instanceActor is who writes the store's rows: the instance, on behalf of a
// caller the handler has already checked. A viewer may vote, and a viewer
// holds no right to write in the account.
const instanceActor = "system:app:interface"

// write is how the store writes a row with no read to hold it to: as the
// instance, with internal origin and the permit the guard checks. writeOver
// is the store's only other way, and passes the same guard. args carry the
// row's id as recordId and its account as accountId, in full.
func write(ctx context.Context, r rows, mutation string, args map[string]any) error {
	instance, err := memql.ContextAsInstance(ctx, instanceActor)
	if err != nil {
		return err
	}
	ctx = auth.ContextWithInternalOrigin(instance)
	ctx = context.WithValue(ctx, permitKey{}, permit{account: text(args, "accountId"), mutation: mutation, id: text(args, "recordId")})
	return r.write(ctx, mutation, args)
}

// writeOver is write in one atomic step with the read it was decided on: the
// engine's row version fence holds the row while it checks that its newest
// version is still the one read (version, from rows.row; the zero time when
// there was no row) and stores the write, else refuses it with
// memql.ErrRowVersionChanged. readAt is the updatedAt read, which the guard
// checks as well.
func writeOver(ctx context.Context, r rows, mutation string, args map[string]any, readAt string, version time.Time) error {
	instance, err := memql.ContextAsInstance(ctx, instanceActor)
	if err != nil {
		return err
	}
	id := text(args, "recordId")
	ctx = auth.ContextWithInternalOrigin(instance)
	ctx = memql.ContextWithRowVersionFence(ctx, writes[mutation], id, version)
	ctx = context.WithValue(ctx, permitKey{}, permit{account: text(args, "accountId"), mutation: mutation, id: id, readAt: readAt, fenced: true, version: version})
	return r.write(ctx, mutation, args)
}

// attempt is one write as the guard judges it.
type attempt struct {
	concept, id, mutation string
	row, prior            map[string]any
}

func guardWrite(ctx context.Context, w *memql.GuardedWrite) error {
	return checkWrite(ctx, attempt{concept: w.Concept, id: w.ID, mutation: w.Mutation, row: w.Row(), prior: w.Prior}, w.OrganizationCapable)
}

// checkWrite admits only the write the permit names, with internal origin,
// through the mutation of the row's concept, onto a row of the same account,
// by a writer who may use the interface in that account. A version is
// written once, and a person's look only fenced on the row it was read from.
func checkWrite(ctx context.Context, w attempt, capable func(account, verb, resource string) bool) error {
	p, ok := ctx.Value(permitKey{}).(permit)
	account := text(w.row, "accountId")
	if !ok || !auth.OriginFromContext(ctx).IsInternal() || w.mutation == "" || writes[w.mutation] != w.concept ||
		p.mutation != w.mutation || p.id != w.id || p.account != account || account == "" {
		return deniedMember
	}
	if w.prior != nil && text(w.prior, "accountId") != account {
		return deniedMember
	}
	if w.concept == versionConcept && w.prior != nil {
		return invalid("a version is written once")
	}
	if w.concept == preferenceConcept && (!p.fenced || !memql.HasRowVersionFence(ctx, preferenceConcept, w.id)) {
		return deniedMember
	}
	if w.concept == preferenceConcept && text(w.prior, "updatedAt") != p.readAt {
		return errStale
	}
	if !capable(account, "execute", "app:interface") {
		return deniedMember
	}
	return nil
}

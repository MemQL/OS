package wholesale

// rows.go -- the app's reads and writes on the engine, the receipts its
// builtins answer with, and the forms its ids are held in.

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// rows reads one page of a query under ctx, fresh: its rows and the cursor of
// the page after it, "" on the last. A page that says more rows follow and
// names no cursor is refused: nothing could read past it. A visitor's post reads as the
// site's owner, and a row that was not shown because what the owner may see could not be
// read is no answer to it (discovery.Borrowed).
func (p *Provider) rows(ctx context.Context, query string, args map[string]any) ([]map[string]any, string, error) {
	q, err := parser.RenderCall("query "+query, args)
	if err != nil {
		return nil, "", err
	}
	asked, unread := discovery.Borrowed(ctx)
	result, err := p.engine.Execute(memql.ContextWithFreshRead(asked), q)
	if missing := unread(); err == nil && missing != nil {
		err = fmt.Errorf("wholesale: %s could not be read: %w", query, missing)
	}
	if err != nil {
		return nil, "", err
	}
	if result == nil {
		return nil, "", fmt.Errorf("wholesale: %s returned no result", query)
	}
	cursor, more := "", false
	if meta := result.GetMeta(); meta != nil {
		cursor, more = meta.Cursor, meta.HasMore
	}
	if more && cursor == "" {
		return nil, "", fmt.Errorf("wholesale: %s has more rows than one page and no cursor to read them by", query)
	}
	return memql.MaterializeRows(result.OutputPayload()), cursor, nil
}

// allRows reads every page of a query under ctx, from the first.
func (p *Provider) allRows(ctx context.Context, query string, args map[string]any) ([]map[string]any, error) {
	var all []map[string]any
	err := p.pages(ctx, query, args, func(page []map[string]any) (bool, error) {
		all = append(all, page...)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return all, nil
}

// pages reads a query under ctx a page at a time, from the first, for as long
// as each answers that the next is wanted. An empty page is the last, and is
// not handed on.
func (p *Provider) pages(ctx context.Context, query string, args map[string]any, each func(page []map[string]any) (bool, error)) error {
	seen := map[string]bool{}
	cursor := ""
	for {
		page, next, err := p.rows(memql.ContextWithCursor(ctx, cursor), query, args)
		if err != nil || len(page) == 0 {
			return err
		}
		if more, err := each(page); err != nil || !more || next == "" {
			return err
		}
		if seen[next] {
			return fmt.Errorf("wholesale: %s answered one cursor twice", query)
		}
		seen[next] = true
		cursor = next
	}
}

// one is the first row a query answers under ctx, read from its first page,
// or nil when it answers none.
func (p *Provider) one(ctx context.Context, query string, args map[string]any) (map[string]any, error) {
	found, _, err := p.rows(memql.ContextWithCursor(ctx, ""), query, args)
	discovery.NoteReadFailure(ctx, err)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return found[0], nil
}

// write runs one of the app's mutations as the caller, at internal origin,
// under the permit the app's guard admits it by: the mutation, the concept and
// the id of the row it writes.
func (p *Provider) write(ctx context.Context, mutation, concept, id string, args map[string]any) error {
	q, err := parser.RenderCall("mutation "+mutation, args)
	if err != nil {
		return err
	}
	ctx = context.WithValue(auth.ContextWithInternalOrigin(ctx), permitKey{}, permit{mutation: mutation, concept: concept, id: id})
	_, err = p.engine.Execute(ctx, q)
	return err
}

// checks is ctx as the app's own system actor.
func checks(ctx context.Context) context.Context {
	return auth.ContextWithSystemActor(ctx, checksActor)
}

// receipt is the one node a builtin answers with: what was done and against
// what, never the row. It is never stored, so its id and concept name the
// answer and take no "v1:" form a reader would look for a row by.
func receipt(kind string, fields map[string]any) ([]memorynodes.MemoryNode, error) {
	payload, err := json.Marshal(fields)
	if err != nil {
		return nil, fmt.Errorf("wholesale: marshal %s: %w", kind, err)
	}
	now := time.Now().UTC()
	return []memorynodes.MemoryNode{{
		ID:        kind + "@" + strconv.FormatInt(now.UnixNano(), 36),
		Concept:   kind,
		Type:      memorynodes.NodeTypeObject,
		CreatedAt: now,
		Payload:   payload,
	}}, nil
}

const (
	userPrefix    = "v1:identity:user:"
	accountPrefix = "v1:accounts:account:"
)

// userRef is a person's id in canonical form, the form an actor carries and
// the read predicates match. A bare id gains the prefix; an id of another
// kind, a system actor's or another concept's, is left as it is, since
// prefixing it would name a person who does not exist.
func userRef(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.HasPrefix(id, userPrefix) || strings.Contains(id, ":") {
		return id
	}
	return userPrefix + id
}

// accountRef is an account's id in canonical form, or "" for none.
func accountRef(id string) string {
	if bare := bareID(id); bare != "" {
		return accountPrefix + bare
	}
	return ""
}

// bareID is an id without its concept: the form store and site ids are
// stored in, and every id is compared in.
func bareID(id string) string { return memql.BareShortId(strings.TrimSpace(id)) }

// trimmed is a string value without surrounding space, and "" for anything
// that is not a string.
func trimmed(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// rowTime is a row's time value: a time as it is, a string in RFC 3339, and
// the zero time for anything else.
func rowTime(v any) time.Time {
	switch t := v.(type) {
	case time.Time:
		return t
	case string:
		if at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(t)); err == nil {
			return at
		}
	}
	return time.Time{}
}

// stamp is a time as the app writes it: UTC with every fractional digit, so
// its text sorts as the time does.
func stamp(at time.Time) string { return at.UTC().Format("2006-01-02T15:04:05.000000000Z") }

func (p *Provider) log() *slog.Logger {
	if p.logger != nil {
		return p.logger
	}
	return slog.Default()
}

func (p *Provider) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

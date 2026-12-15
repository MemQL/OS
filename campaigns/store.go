package campaigns

// store.go -- the Store, through which the app reads and writes its rows, and
// the helpers its readers share.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/num"
)

// Engine is what the Store needs of the engine: it runs one statement.
type Engine interface {
	Execute(ctx context.Context, query string) (*memql.ExecuteResult, error)
}

// Store issues the domain's named constructs.
type Store struct{ engine Engine }

// NewStore wraps an engine.
func NewStore(e Engine) *Store { return &Store{engine: e} }

// rows runs one query on a fresh read, as the caller.
func (s *Store) rows(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
	res, err := s.execute(memql.ContextWithFreshRead(ctx), "query "+op, args)
	if err != nil {
		return nil, err
	}
	return memql.MaterializeRows(res), nil
}

// serverRows runs one of the app's server-only queries on a fresh read, with
// internal origin on the context of its one Execute and on nothing else.
func (s *Store) serverRows(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
	res, err := s.execute(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(ctx)), "query "+op, args)
	if err != nil {
		return nil, err
	}
	return memql.MaterializeRows(res), nil
}

// serverPage runs one page of a server-only query, from cursor ("" for the
// first page), and answers the cursor of the next page, "" when no more follow.
// The cursor rides the context, as the engine reads it: a query declares its
// page size, and a cursor spelled into a statement would be a caller's choice
// of where a scan starts.
//
// A full page says more may follow, but the engine names where they start only
// for a sort it can key, so a page that says more follow with no cursor is
// refused: taking it for the last page would cut a scan short. A read of one
// row, such as the newest by a field of the row, goes through serverRows.
func (s *Store) serverPage(ctx context.Context, op string, args map[string]any, cursor string) ([]map[string]any, string, error) {
	ctx = memql.ContextWithCursor(memql.ContextWithFreshRead(ctx), cursor)
	res, err := s.execute(auth.ContextWithInternalOrigin(ctx), "query "+op, args)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if meta := res.GetMeta(); meta != nil && meta.HasMore {
		if strings.TrimSpace(meta.Cursor) == "" {
			return nil, "", fmt.Errorf("campaigns: query %s: an incomplete page has no continuation cursor", op)
		}
		next = meta.Cursor
	}
	return memql.MaterializeRows(res), next, nil
}

// write runs one of the app's mutations with a permit for that mutation, row
// and account, and with internal origin, both on the context of its one Execute
// and on nothing else: a permit that flowed on would let a later write pass as
// the app's. id and account may be bare or canonical. The actor is the
// caller's, untouched.
func (s *Store) write(ctx context.Context, mutation, id, account string, args map[string]any) error {
	_, err := s.execute(auth.ContextWithInternalOrigin(context.WithValue(ctx, permitKey{}, permit{mutation: mutation, id: bare(id), account: bare(account)})), "mutation "+mutation, args)
	return err
}

// execute renders one call and runs it. An error names the construct and not
// its arguments, which can carry an address.
func (s *Store) execute(ctx context.Context, construct string, args map[string]any) (*memql.ExecuteResult, error) {
	statement, err := parser.RenderCall(construct, args)
	if err != nil {
		return nil, fmt.Errorf("campaigns: %s: %w", construct, err)
	}
	res, err := s.engine.Execute(ctx, statement)
	if err != nil {
		return nil, fmt.Errorf("campaigns: %s: %w", construct, err)
	}
	return res, nil
}

// asInstance is the context of the instance's own work on one part of the app,
// such as reading the suppression list, under the actor system:campaigns:<part>.
func asInstance(ctx context.Context, part string) (context.Context, error) {
	return memql.ContextAsInstance(ctx, "system:campaigns:"+part)
}

// accountRef is an account id as the app writes it, canonical. alpha.6 writes
// a person's account id in this form and leaves the instance's as given, so the
// app writes it so itself.
func accountRef(id string) string {
	if strings.TrimSpace(id) == "" {
		return ""
	}
	return "v1:accounts:account:" + bare(id)
}

// bare is an id without its concept: the form a query argument takes, and the
// form two ids are compared in.
func bare(v string) string { return memql.BareShortId(v) }

func str(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

// integer reads a row's numeric field. It saturates out of range: every value
// read through here is a count, and a wrapped negative would read as none.
func integer(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case int:
		return v
	case int64:
		return num.ClampInt64(v)
	case float64:
		return num.ClampFloat64(v)
	case string:
		var n int
		_, _ = fmt.Sscanf(v, "%d", &n)
		return n
	default:
		return 0
	}
}

func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// templateTime is a row's time field, such as its revision (createdAt), as read
// in process or from text.
func templateTime(value any) time.Time {
	if instant, ok := value.(time.Time); ok {
		return instant
	}
	instant, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(value))
	return instant
}

// lockedWriteLimit is how long one write made under a gate's locks is waited
// for. Such a write runs on a context its phase's deadline does not reach
// (detachedWrite), and this keeps the wait from being for ever. It is above the
// request pool's statement timeout, so a single slow statement is ended by the
// server before the wait is, and its answer is read while the locks are still
// held.
//
// IT IS A WAIT, NOT A CANCEL. A write still running when it ends is abandoned by
// its client, which gives the locks back; the server may go on and commit it
// afterwards, beside whichever writer has taken the locks since. That takes a
// write that outlasts the limit without the server ending it: several
// statements, a stalled network, a server that has stopped answering.
var lockedWriteLimit = 10 * time.Second

// detachedWrite makes one write the locks protect, on a context neither the
// phase's deadline nor the caller's cancellation reaches, bounded by
// lockedWriteLimit. A write cut mid-flight is not a write that did not happen:
// its client stops waiting and the server goes on and commits it, after the
// locks were given back. Started, a write is waited for, and in the ordinary
// case it commits while the locks are held; the caller asks before starting it
// whether the phase, and the locks, are still there. The one case that is not
// ordinary is a write still running at lockedWriteLimit: it is reported as
// failed, and it may yet commit.
func detachedWrite(phase context.Context, write func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(phase), lockedWriteLimit)
	defer cancel()
	return write(ctx)
}

// visitorMessage is an error whose text is written for the person at a form. It
// is a type rather than an errors.New because the sentence is capitalised and
// ends with a full stop, which is right for a person and not for an error
// string.
type visitorMessage string

func (m visitorMessage) Error() string { return string(m) }

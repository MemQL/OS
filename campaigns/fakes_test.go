package campaigns

import (
	"context"
	"strings"
	"sync"

	"github.com/MemQL/Engine/component/memql"
)

// fakeEngine stands in for the engine behind a Store. It records each
// statement with the context it ran on, and answers a statement by the longest
// prefix it has an answer for, with no rows when it has none.
type fakeEngine struct {
	mu      sync.Mutex
	calls   []engineCall
	answers map[string]fakeAnswer
}

// engineCall is one statement the engine was given, and the context it was
// given on.
type engineCall struct {
	ctx       context.Context
	statement string
}

// fakeAnswer is the engine's answer to a statement: its rows, or its error.
// A page also says whether more follow, and where they start.
type fakeAnswer struct {
	rows    []map[string]any
	hasMore bool
	cursor  string
	err     error
}

func (e *fakeEngine) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, engineCall{ctx: ctx, statement: statement})
	prefix, found := "", false
	for p := range e.answers {
		if strings.HasPrefix(statement, p) && (!found || len(p) > len(prefix)) {
			prefix, found = p, true
		}
	}
	answer := e.answers[prefix]
	if !found {
		answer = fakeAnswer{}
	}
	if answer.err != nil {
		return nil, answer.err
	}
	rows := make([]any, len(answer.rows))
	for i, row := range answer.rows {
		rows[i] = row
	}
	result := memql.NewResultWithOutput(rows)
	if answer.hasMore || answer.cursor != "" {
		result.Meta = &memql.ResultMeta{HasMore: answer.hasMore, Cursor: answer.cursor}
	}
	return result, nil
}

// callsWithPrefix is every statement e was given that starts with prefix, in
// the order it was given.
func callsWithPrefix(e *fakeEngine, prefix string) []engineCall {
	e.mu.Lock()
	defer e.mu.Unlock()
	var found []engineCall
	for _, call := range e.calls {
		if strings.HasPrefix(call.statement, prefix) {
			found = append(found, call)
		}
	}
	return found
}

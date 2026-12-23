package commerce

import (
	"context"
	"net/http"
)

// Connect checks that the shop answering is the one b names, and of its kind, and
// gives a worker outside this package the way to ask it one Admin document at a
// time. An answer with any error in it is none, and the error says nothing of it.
func Connect(ctx context.Context, rt http.RoundTripper, b Binding, token string) (func(ctx context.Context, query string, vars map[string]any, dest any) error, error) {
	s, _, err := connect(ctx, rt, b, token)
	return s.query, err
}

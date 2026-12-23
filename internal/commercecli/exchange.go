package commercecli

import (
	"context"
	"net/http"
)

// Exchange trades an installed app's credential pair for a short-lived Admin
// token of one shop, for a worker outside this package. A grant that allowed does
// not take is refused: a credential that may do more than its job is not used.
func Exchange(ctx context.Context, rt http.RoundTripper, host string, raw []byte, allowed func(scope string) bool) (string, error) {
	token, scope, err := exchangeGrant(ctx, rt, host, raw)
	if err != nil || !allowed(scope) {
		return "", invalid
	}
	return token, nil
}

package deploycmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxOrganizationName = 200 // updateClientAccount's own limit

// OrganizationName changes the name an organization goes by, which the pages an
// email links to, {{accountName}} and an invitation show. It answers the name as
// the instance holds it once that is done: read back, not asked for.
func OrganizationName(ctx context.Context, c Call, accountID, name string) (map[string]any, error) {
	id := normalizeID(accountType, accountID)
	if id == "" {
		return nil, errors.New("expected an account ID")
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxOrganizationName || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, fmt.Errorf("expected a name of 1 to %d characters on one line", maxOrganizationName)
	}
	if _, err := single(ctx, c, "mutation updateClientAccount", map[string]any{"accountId": id, "name": name}); err != nil {
		return nil, err
	}
	row, err := single(ctx, c, "query clientAccountById", map[string]any{"accountId": id})
	if err != nil {
		return nil, err
	}
	if normalizeID(accountType, col(row, "id")) != id || col(row, "name") != name {
		return nil, errors.New("the name read back is not the one given")
	}
	return map[string]any{"accountId": strings.TrimPrefix(id, accountType), "name": name}, nil
}

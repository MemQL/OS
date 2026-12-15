package wholesale

// reveal.go -- the one way a sealed value leaves the row: one field of one
// application, opened for a caller who can read the application and holds the
// reveal part, and recorded by who asked, never by the value.

import (
	"context"
	"errors"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/secret"
)

// RevealedLine is the line a reveal leaves: the application, the field and
// who asked. It never carries the value.
const RevealedLine = "wholesale: a sealed field was revealed"

// revealApplicationField opens one sealed field of one application.
//
// The application is read as the caller, fresh, so what the caller cannot
// read is not revealed, and the sealed values are read only after it: as the
// caller, at internal origin, through the query that alone projects them.
func (p *Provider) revealApplicationField(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	applicationID := bareID(trimmed(args["applicationId"]))
	field := trimmed(args["field"])
	if applicationID == "" || field == "" {
		return nil, errors.New("wholesale: a reveal names an application and one of its sealed fields")
	}
	by := ""
	if ac, ok := auth.AccessFromContext(ctx); ok && ac != nil {
		by = userRef(ac.UserId)
	}
	if by == "" {
		return nil, errors.New("wholesale: a reveal is recorded by who asked, and this call carries no actor")
	}
	readable, err := p.one(ctx, "applicationById", map[string]any{"applicationId": applicationID})
	if err != nil {
		return nil, err
	}
	if readable == nil {
		return nil, fmt.Errorf("wholesale: no application %s this caller can read", applicationID)
	}
	row, err := p.one(auth.ContextWithInternalOrigin(ctx), "applicationSealedById", map[string]any{"applicationId": applicationID})
	if err != nil {
		return nil, err
	}
	sealed, _ := row["sealedDetails"].(map[string]any)
	cipher, _ := sealed[field].(string)
	if cipher == "" {
		return nil, fmt.Errorf("wholesale: application %s seals no field %s", applicationID, field)
	}
	value, err := secret.Decrypt(cipher)
	if err != nil {
		return nil, fmt.Errorf("wholesale: application %s field %s cannot be unsealed: %w", applicationID, field, err)
	}
	p.log().Info(RevealedLine, "component", "wholesale", "applicationId", applicationID, "field", field, "by", by)
	return receipt("wholesale:field:revealed", map[string]any{"applicationId": applicationID, "field": field, "value": value})
}

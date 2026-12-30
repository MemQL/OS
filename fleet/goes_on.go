package fleet

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/internal/goeson"
)

// What becomes of the computers and questions of somebody who has left. Each step of a question
// asks for the rights of now (authority), and they have none. A computer is theirs, so only how
// many there are is said.
func init() { goeson.Register("fleet", goesOn) }

func goesOn(ctx context.Context, db goeson.Reader, people []string, add func(string, memql.GoesOn)) error {
	var there bool
	if err := db.QueryRowContext(ctx, "SELECT to_regclass('fleet_machine') IS NOT NULL AND to_regclass('fleet_call') IS NOT NULL").Scan(&there); err != nil || !there {
		return err
	}
	for _, person := range people {
		for _, of := range []struct{ kind, one, many, says, count string }{
			{"computer", "computer", "computers", "They answer nobody any more.",
				`SELECT count(*) FROM fleet_machine WHERE payload::jsonb->'owner'->>'Person' = $1`},
			{"question", "question", "questions", "Nobody gets the answer any more.",
				`SELECT count(*) FROM fleet_call WHERE finished IS NULL AND payload::jsonb->'actor'->>'Person' = $1`},
		} {
			var count int
			if err := db.QueryRowContext(ctx, of.count, person).Scan(&count); err != nil {
				return fmt.Errorf("each %s of somebody: %w", of.kind, err)
			}
			if count == 1 {
				add(person, memql.GoesOn{Kind: of.kind, Name: "1 " + of.one, Says: of.says})
			} else if count > 1 {
				add(person, memql.GoesOn{Kind: of.kind, Name: fmt.Sprintf("%d %s", count, of.many), Says: of.says})
			}
		}
	}
	return nil
}

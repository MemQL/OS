package branding

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

type queryFunc func(context.Context, string) (*memql.ExecuteResult, error)

func (f queryFunc) Execute(ctx context.Context, query string) (*memql.ExecuteResult, error) {
	return f(ctx, query)
}

func TestReadDuringDefaultReplacement(t *testing.T) {
	const account = "v1:accounts:account:self"
	starter := starterKit(account, "Starter")
	next := starter
	next.ID, next.Name = kitConcept+":new", "Replacement"
	old := kitConcept + ":old"
	// The owner switches from old to new, then deletes old, between the
	// reader's selection lookup and its kit lookup. No writer is needed here.
	for _, op := range []string{"default", "list", "explicit"} {
		t.Run(op, func(t *testing.T) {
			selections := 0
			q := queryFunc(func(_ context.Context, query string) (*memql.ExecuteResult, error) {
				var rows []map[string]any
				switch {
				case strings.Contains(query, "storedBrandDefault"):
					selections++
					rows = append(rows, map[string]any{"id": defaultID(account), "accountId": account, "kitId": next.ID})
				case strings.Contains(query, "storedAccountKits"), strings.Contains(query, next.ID):
					row := next.fields()
					row["id"] = next.ID
					rows = append(rows, row)
				case strings.Contains(query, old):
					rows = append(rows, map[string]any{"id": old, "accountId": account, "status": "archived"})
				default:
					t.Fatalf("unexpected query %s", query)
				}
				return memql.NewResultWithOutput(rows), nil
			})
			c := catalog{ctx: t.Context(), rows: engineRows{q}, starter: starter, selected: old}
			var got []kit
			var err error
			switch op {
			case "default":
				got, err = c.resolve(nil)
			case "list":
				got, err = c.list(nil)
			case "explicit":
				got, err = c.resolve(map[string]any{"kitId": old})
				if !errors.Is(err, unavailable) || len(got) != 0 || selections != 0 {
					t.Fatal("explicit deleted kit fell back to a different kit")
				}
				return
			}
			if err != nil || c.selected != next.ID || len(got) == 0 || got[0].ID != next.ID || selections != 1 {
				t.Fatalf("expected the current default after one new selection lookup, got %q, reads %d, err %v", c.selected, selections, err)
			}
		})
	}
}

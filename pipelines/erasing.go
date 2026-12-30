package pipelines

import (
	"context"
	"database/sql"

	"github.com/MemQL/OS/internal/erasing"
)

// What becomes of the app's records when somebody is erased. Their connection is personal.
func init() {
	erasing.Register("pipelines", erasing.Answer{
		Tables: map[string]string{
			"hosted_pipeline_attempts":      "who started a build stays, by the id",
			"hosted_pipeline_notices":       "goes: what they were told of their builds",
			"hosted_pipeline_subscriptions": "goes: what they wanted to be told, and where",
		},
		Erases: func(ctx context.Context, tx *sql.Tx, person string, _ []string) error {
			return erasing.Rows(ctx, tx, person, map[string]string{
				"public.hosted_pipeline_subscriptions": "owner_id",
				"public.hosted_pipeline_notices":       "owner_id",
			})
		},
	})
}

package pipelines

import "github.com/MemQL/OS/internal/exporting"

func init() {
	exporting.Register("pipelines", exporting.Answer{
		Kinds: map[string]exporting.Line{
			"v1:pipelines:sourceCredential": {Out: "the connection of one person", Personal: true},
		},
		Tables: map[string]exporting.Line{
			"hosted_pipeline_attempts": {
				Account: "account_id",
				In:      []string{"deployment_id", "account_id", "package_id", "owner_id", "revision", "steps", "attempt", "version", "state", "completed", "reused", "failed_step", "requested_at", "updated_at"},
				Left:    map[string]string{"archive": "where the instance keeps the source", "image": "the program that built"},
			},
			"hosted_pipeline_notices":       {Out: "what one person was told of their builds", Personal: true},
			"hosted_pipeline_subscriptions": {Out: "what one person wants to be told, and where", Personal: true},
		},
	})
}

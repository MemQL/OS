package pipelines

import (
	"context"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery"
)

func init() {
	discovery.Register(discovery.App{Protected: []discovery.Protected{
		{ID: "credentials", Title: "Manage personal source credentials", Operations: "sourceCredentialCreate sourceCredentialRevoke", Check: personalSource},
		{ID: "registration", Title: "Register a repository source", Operations: "packageRegisterSource", Check: personalSource},
	},

		ID: "pipelines", Domain: "pipelines", Provider: "pipelines", Name: "Pipelines",
		Purpose:  "Inspect available repositories.",
		Resource: "app:pipelines",
		Tasks: []discovery.Binding{

			{
				Channel: "builtin", Operation: "listPlatformRepositories",
				Subject: "repository", Intent: "list",
				Effect: "List the linked platform repositories.", Shape: "many",
				Outputs: []string{"repositories"},
			},
		}})
}

func personalSource(ctx context.Context, r discovery.Request) bool {
	ac, ok := auth.AccessFromContext(ctx)
	return ok && ac != nil && !ac.Synthetic && ac.UserId != "" && r.Engine.OrganizationCapable(ctx, r.Session.Account.AccountID, "execute", "app:pipelines/repositories")
}

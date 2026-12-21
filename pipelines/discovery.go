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
		Resource: "app:pipelines", Pages: ownPages,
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

// The linked repositories and the protected workflows are the app's own
// pages. Registering keeps its whole title: its object alone would name a
// source.
var ownPages = []discovery.Page{
	{ID: "repositories", Name: "Platform repositories", Tasks: []string{"listPlatformRepositories.list"}},
	{ID: "credentials", Name: "Personal source credentials", Workflows: []string{"pipelines.credentials"}},
	{ID: "registration", Name: "Register a repository source", Workflows: []string{"pipelines.registration"}},
}

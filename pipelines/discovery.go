package pipelines

import "github.com/MemQL/OS/discovery"

func init() {
	discovery.Register(discovery.App{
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

package store

import "github.com/MemQL/OS/discovery"

func init() {
	discovery.Register(discovery.App{
		ID: "interface", Domain: "interface", Provider: PluginName, Name: "Interface",
		Purpose:  "Review your appearance preferences.",
		Resource: "app:interface",
		Excluded: map[string]string{"myApps": "discovery infrastructure", "appForMe": "discovery infrastructure", "appDiscoveryGaps": "discovery infrastructure"},
		Tasks: []discovery.Binding{

			{
				Channel: "builtin", Operation: "interfaceLookRead",
				Subject: "preferences", Intent: "read",
				Effect: "Review your personal display preferences.", Shape: "one",
				Inputs:  map[string]string{"accountId": discovery.Account},
				Outputs: []string{"look", "density", "mode"},
			},
		}})
}

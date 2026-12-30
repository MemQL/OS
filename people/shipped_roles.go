package people

import "github.com/MemQL/Engine/component/auth"

// The roles that are there from the first day. Whoever runs an instance can change one and put
// it back. A permission of an app that the program was built without gives nothing.
func init() {
	auth.RegisterTeamRole("developer", "Developer",
		"deployables/see", "deployables/build", "deployables/publish", "deployables/domains", "pipelines/see", "pipelines/connect", "fleet/see", "fleet/use")
	auth.RegisterTeamRole("marketing", "Marketing",
		"campaigns/see", "campaigns/people", "campaigns/write", "campaigns/send", "deployables/see")
}

package wholesale

import "github.com/MemQL/OS/internal/erasing"

// teams are the addresses where the organization wants its notices. One can be somebody's own.
var teams = erasing.Setting{Kind: "v1:wholesale:wholesaleTeam", Fields: []string{"email"}, Called: func(map[string]any) string {
	return "where the notices of a store go"
}}

// What becomes of the app's records when somebody is erased.
func init() {
	erasing.Register("wholesale", erasing.Answer{
		Kinds: map[string]string{
			"v1:wholesale:applicantEmail":        "of a customer, with no address; who had it sent stays, by the id",
			"v1:wholesale:applicantLink":         "a mark of a customer's link; which of the team it belongs to stays, by the id",
			"v1:wholesale:application":           "of a customer; which of the team it belongs to stays, by the id",
			"v1:wholesale:applicationDecision":   "who decided stays, by the id",
			"v1:wholesale:applicationNotice":     "that the team was told, with no address",
			"v1:wholesale:wholesaleEmails":       "the organization's; who made it stays, by the id",
			"v1:wholesale:wholesaleProgramEvent": "who recorded it stays, by the id",
			"v1:wholesale:wholesaleSettings":     "the organization's; who made it stays, by the id",
			"v1:wholesale:wholesaleTeam":         "where the organization wants its notices; a setting, so it stays as it is now, and goes from its earlier versions",
		},
		Erases: teams.Erases, Names: teams.Names,
	})
}

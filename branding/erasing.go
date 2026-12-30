package branding

import "github.com/MemQL/OS/internal/erasing"

// What becomes of the app's records when somebody is erased.
func init() {
	erasing.Register("branding", erasing.Answer{
		Kinds: map[string]string{
			"v1:branding:brandDefault":    "the organization's, and names nobody",
			"v1:branding:brandKit":        "the organization's, and names nobody",
			"v1:branding:brandKitVersion": "the organization's, and names nobody",
		},
	})
}

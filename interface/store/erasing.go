package store

import "github.com/MemQL/OS/internal/erasing"

// What becomes of the app's records when somebody is erased.
func init() {
	erasing.Register("interface", erasing.Answer{
		Kinds: map[string]string{
			"v1:interface:interfaceAppearance": "the organization's; who set it stays, by the id",
			"v1:interface:interfaceChoice":     "the organization's; who chose it stays, by the id",
			"v1:interface:interfaceVersion":    "the organization's; who made it stays, by the id",
		},
	})
}

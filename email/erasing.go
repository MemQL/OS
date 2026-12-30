package email

import "github.com/MemQL/OS/internal/erasing"

// What becomes of the app's records when somebody is erased.
func init() {
	erasing.Register("email", erasing.Answer{
		Kinds: map[string]string{
			"v1:email:sendOperation": "that a letter was sent, with no address and no text",
		},
	})
}

package identity

import (
	"slices"
	"strings"
)

// accountCodes are the codes that Identity refuses a person with because of
// their account or their address.
var accountCodes = []string{"account_suspended", "address_in_use", "account_not_active", "account_check_unavailable"}

// Refusal is what the pages tell a person whom Identity refuses with the code
// because of their account or their address, or "" for any other code. It is
// for a program that has no pages, so that both say the same. The notice is
// named as its code is, with - for _.
func Refusal(code string) string {
	if !slices.Contains(accountCodes, code) {
		return ""
	}
	name := strings.ReplaceAll(code, "_", "-")
	for _, contents := range append(Screens(), OwnershipContents(true)) {
		for _, step := range AsHere(contents).Steps {
			for _, notice := range step.Notices {
				if notice.ID == name {
					return notice.Text
				}
			}
		}
	}
	return ""
}

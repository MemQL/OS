package branding

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

const (
	accountPrefix  = "v1:accounts:account:"
	kitConcept     = "v1:branding:brandKit"
	defaultConcept = "v1:branding:brandDefault"
)

type kit struct {
	ID, AccountID, Name, Revision, Status string
	Light, Dark                           map[string]any
	Offered                               bool // people of the account may wear it
	Palette                               []swatch
	Assets                                map[string]asset
	Outputs                               map[string]output // stored with the kit, or nil until they are
}

func text(row map[string]any, key string) string {
	s, _ := row[key].(string)
	return s
}
func palette(row map[string]any, key string) map[string]any {
	m, _ := row[key].(map[string]any)
	return m
}

func invalid(message string) error {
	return fmt.Errorf("%w: %s", memql.ErrInvalidArgument, message)
}

func accountID(raw string) (string, error) {
	bare, err := memql.BareAccountID(raw)
	if err != nil || (raw != bare && raw != accountPrefix+bare) {
		return "", invalid("expected an account ID")
	}
	return accountPrefix + bare, nil
}
func kitID(raw string) (string, error) {
	bare := strings.TrimPrefix(raw, kitConcept+":")
	if bare == "" || strings.Contains(bare, ":") || strings.TrimSpace(bare) != bare {
		return "", invalid("expected a brand kit ID")
	}
	return kitConcept + ":" + bare, nil
}

// A kit's identity belongs to its account. Even its initial version depends
// on the account name, so renaming it invalidates an unsaved starter edit.
func starterKit(account, name string) kit {
	light, dark := starterModes()
	return kit{
		ID:        kitConcept + ":" + fmt.Sprintf("starter-%x", sha256.Sum256([]byte(account))),
		AccountID: account, Name: name, Status: "active",
		Revision: fmt.Sprintf("%x", sha256.Sum256([]byte("starter-v1\x00"+account+"\x00"+name))),
		Light:    light, Dark: dark,
	}
}
func defaultID(account string) string {
	return defaultConcept + ":" + strings.TrimPrefix(account, accountPrefix)
}

func (k kit) validate() error {
	if strings.TrimSpace(k.Name) == "" || !utf8.ValidString(k.Name) || utf8.RuneCountInString(k.Name) > 200 || strings.IndexFunc(k.Name, unicode.IsControl) >= 0 {
		return invalid("expected a brand kit name of up to 200 characters")
	}
	return validateModes(k.Light, k.Dark)
}

func (k kit) fields() map[string]any {
	f := map[string]any{
		"kitId": k.ID, "accountId": k.AccountID, "name": k.Name, "status": k.Status,
		"revision": k.Revision, "light": k.Light, "dark": k.Dark,
		"palette": paletteField(k.Palette), "assets": assetsField(k.Assets),
		"offered": k.Offered, "offeredTo": k.offeredTo(),
	}
	if len(k.Outputs) > 0 {
		f["outputs"] = outputsField(k.Outputs)
	}
	return f
}

// offeredTo is the account people of which may wear the kit beside its
// default: its own while it is active and offered, else none. Stored, it lets
// a read find an account's offered kits without reading all its kits.
func (k kit) offeredTo() string {
	if k.Status == "active" && k.Offered {
		return k.AccountID
	}
	return ""
}

// Both checks matter. The storage tier uses the cluster role. A caller
// below that tier would see missing rows and mistake them for a new starter.
// The target account can independently limit that person's access.
func memberAccount(accounts []memql.PersonAccount, account string, role auth.Role, write bool) (memql.PersonAccount, error) {
	allows := func(role auth.Role) bool {
		return role == auth.RoleOwner || !write && role == auth.RoleDeveloper
	}
	var match memql.PersonAccount
	for _, a := range accounts {
		// The Instance Owner's cluster role, by the name it has while somebody
		// else owns the organization. What it opens there follows from their
		// role in it, which the capability checks ask.
		if a.Primary && a.Role == "instance-owner" {
			a.Role = string(auth.RoleOwner)
		}
		if a.Primary && auth.Role(a.Role) != role {
			return memql.PersonAccount{}, denied
		}
		if accountPrefix+a.AccountID == account {
			match = a
		}
	}
	if !allows(role) || !allows(auth.Role(match.Role)) {
		return memql.PersonAccount{}, denied
	}
	return match, nil
}

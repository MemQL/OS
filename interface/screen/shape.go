package screen

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

// Role is a part of a screen an arrangement places.
type Role string

// The roles.
const (
	RoleBrand        Role = "brand"
	RoleTitle        Role = "title"
	RoleLead         Role = "lead"
	RoleNotices      Role = "notices"
	RoleFields       Role = "fields"
	RoleActions      Role = "actions"
	RoleAlternatives Role = "alternatives"
	RoleFacts        Role = "facts"
	RoleProgress     Role = "progress"
	RoleLegal        Role = "legal"
	RoleCollection   Role = "collection"

	// The pieces: each drawn from data the flow hands it.
	RoleFigures  Role = "figures"
	RoleShares   Role = "shares"
	RoleCalendar Role = "calendar"
	RoleLinks    Role = "links"
	RoleProcess  Role = "process"
	RoleGroups   Role = "groups"
)

// AllRoles lists every role, in a fixed order.
var AllRoles = []Role{
	RoleBrand, RoleTitle, RoleLead, RoleNotices, RoleFields, RoleActions,
	RoleAlternatives, RoleFacts, RoleProgress, RoleLegal, RoleCollection,
	RoleFigures, RoleShares, RoleCalendar, RoleLinks, RoleProcess, RoleGroups,
}

// PieceRoles lists the roles of the pieces a step may have, in AllRoles
// order. Each piece's option of the arrangement is named as its role is.
var PieceRoles = []Role{RoleFigures, RoleShares, RoleCalendar, RoleLinks, RoleProcess, RoleGroups}

// Roles lists the roles the contents use: brand and title always, the others
// when any step uses them, in AllRoles order.
func (c Contents) Roles() []Role {
	used := map[Role]bool{RoleBrand: true, RoleTitle: true}
	for _, s := range c.Steps {
		used[RoleLead] = used[RoleLead] || s.Lead != ""
		used[RoleNotices] = used[RoleNotices] || len(s.Notices) > 0
		used[RoleFields] = used[RoleFields] || len(s.Fields) > 0
		used[RoleActions] = used[RoleActions] || len(s.Actions) > 0
		used[RoleFacts] = used[RoleFacts] || len(s.Facts) > 0
		used[RoleCollection] = used[RoleCollection] || s.Collection != nil
		for _, r := range PieceRoles {
			used[r] = used[r] || *s.pieceAt(r) != nil
		}
	}
	var roles []Role
	for _, r := range AllRoles {
		if used[r] {
			roles = append(roles, r)
		}
	}
	return roles
}

// Shape is what an arrangement must fit: a screen and the roles its contents
// use. Two contents with the same roles share their arrangements.
type Shape struct {
	Screen string
	Roles  []Role
	Hash   string // lower-case hex SHA-256 of "shape/1\n" + Screen + "\n" + roles joined by ","
}

// Shape returns the contents' shape.
func (c Contents) Shape() Shape {
	roles := c.Roles()
	names := make([]string, len(roles))
	for i, r := range roles {
		names[i] = string(r)
	}
	sum := sha256.Sum256([]byte("shape/1\n" + c.Screen + "\n" + strings.Join(names, ",")))
	return Shape{Screen: c.Screen, Roles: roles, Hash: hex.EncodeToString(sum[:])}
}

// Has reports whether the shape uses the role.
func (s Shape) Has(r Role) bool {
	return slices.Contains(s.Roles, r)
}

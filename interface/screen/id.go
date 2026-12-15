package screen

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
)

// ID names a version: the lower-case hex SHA-256 of the arrangement as JSON.
// It names one version only when the arrangement is in normal form.
//
// An arrangement that places no piece, with each piece's option at its first
// value, is hashed in its former form: as every arrangement was written
// before the six pieces' options joined, without them. So a version saved
// then keeps its id. Any other arrangement is hashed whole, so no two
// arrangements share an id.
func (a Arrangement) ID() string {
	var v any = a
	if former, ok := formerFormOf(a); ok {
		v = former
	}
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // the types here always marshal
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// formerArrangement is an arrangement as it was written before the pieces
// joined: the same fields in the same order, with the options of then.
type formerArrangement struct {
	Format  int               `json:"format"`
	Screen  string            `json:"screen"`
	Shape   string            `json:"shape"`
	Frame   Frame             `json:"frame"`
	Regions map[Region][]Role `json:"regions"`
	Options formerOptions     `json:"options"`
}

// formerOptions are the eleven options before the pieces' six joined, in
// their order.
type formerOptions struct {
	Align        string `json:"align"`
	Surface      string `json:"surface"`
	Width        string `json:"width"`
	Actions      string `json:"actions"`
	Alternatives string `json:"alternatives"`
	Notices      string `json:"notices"`
	Brand        string `json:"brand"`
	BrandSize    string `json:"brandSize"`
	Progress     string `json:"progress"`
	AsideSide    string `json:"asideSide"`
	Collection   string `json:"collection"`
}

// formerFormOf returns the arrangement in its former form, when it places no
// piece and holds each piece's option at its first value. Each piece's
// option is named as its role is.
func formerFormOf(a Arrangement) (formerArrangement, bool) {
	for _, roles := range a.Regions {
		for _, r := range roles {
			if slices.Contains(PieceRoles, r) {
				return formerArrangement{}, false
			}
		}
	}
	for _, option := range AllOptions {
		if slices.Contains(PieceRoles, Role(option.Name)) && *a.Options.field(option.Name) != option.Values[0] {
			return formerArrangement{}, false
		}
	}
	o := a.Options
	return formerArrangement{
		Format: a.Format, Screen: a.Screen, Shape: a.Shape, Frame: a.Frame, Regions: a.Regions,
		Options: formerOptions{
			Align: o.Align, Surface: o.Surface, Width: o.Width, Actions: o.Actions,
			Alternatives: o.Alternatives, Notices: o.Notices, Brand: o.Brand, BrandSize: o.BrandSize,
			Progress: o.Progress, AsideSide: o.AsideSide, Collection: o.Collection,
		},
	}, true
}

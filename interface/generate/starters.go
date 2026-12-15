// Package generate makes versions of a screen by rules: a fixed set of
// starters, the whole space of valid arrangements for a shape, a distance
// between two arrangements, and a rule that picks more versions far from the
// ones a screen already has. The same call always gives the same versions.
package generate

import (
	"slices"

	"github.com/MemQL/OS/interface/screen"
)

// Generator names these rules in the origin of what they make.
const Generator = "rules/1"

// Origin says how a version was made.
type Origin struct {
	By        string            `json:"by"`        // "rules"
	Generator string            `json:"generator"` // Generator
	Seed      uint64            `json:"seed"`
	Choices   map[string]string `json:"choices"` // {"source":"starter","name":"<name>"} or {"source":"space"}
}

// Made is one version: an arrangement in normal form, its id and its origin.
type Made struct {
	ID          string             `json:"id"`
	Arrangement screen.Arrangement `json:"arrangement"`
	Origin      Origin             `json:"origin"`
}

// recipe is one starter. An option left empty is one Normalize fixes for the
// recipe's frame and brand region.
type recipe struct {
	name           string
	frame          screen.Frame
	brandIn        screen.Region
	noticesFirst   bool // notices directly before title, not before the action
	progressInRail bool
	options        screen.Options
}

// starters are the recipes, in the order Starters returns them.
var starters = []recipe{
	{name: "centered-panel", frame: screen.FrameCenter, brandIn: screen.RegionMain, options: screen.Options{
		Align: "center", Surface: "panel", Width: "narrow", Actions: "full",
		Notices: "inline", Brand: "mark-and-name", BrandSize: "medium"}},
	{name: "centered-plain", frame: screen.FrameCenter, brandIn: screen.RegionMain, noticesFirst: true, options: screen.Options{
		Align: "start", Surface: "plain", Width: "narrow", Actions: "full",
		Notices: "inline", Brand: "mark-and-name", BrandSize: "small"}},
	{name: "split-brand", frame: screen.FrameSplit, brandIn: screen.RegionAside, options: screen.Options{
		Align: "start", Surface: "plain", Width: "narrow", Actions: "full",
		Notices: "inline", Brand: "mark-and-name", BrandSize: "large", AsideSide: "start"}},
	{name: "split-brand-end", frame: screen.FrameSplit, brandIn: screen.RegionAside, options: screen.Options{
		Align: "start", Surface: "panel", Width: "narrow", Actions: "start",
		Notices: "inline", Brand: "mark", BrandSize: "large", AsideSide: "end"}},
	{name: "top-bar", frame: screen.FrameTop, brandIn: screen.RegionBar, options: screen.Options{
		Align: "start", Surface: "plain", Width: "medium", Actions: "start",
		Notices: "inline", Brand: "mark-and-name"}},
	{name: "top-bar-centered", frame: screen.FrameTop, brandIn: screen.RegionBar, noticesFirst: true, options: screen.Options{
		Align: "center", Surface: "panel", Width: "narrow", Actions: "full",
		Notices: "banner", Brand: "name"}},
	{name: "full-backdrop", frame: screen.FrameFull, brandIn: screen.RegionBackdrop, options: screen.Options{
		Align: "center", Width: "narrow", Actions: "full",
		Notices: "inline", Brand: "mark"}},
	{name: "full-panel-brand", frame: screen.FrameFull, brandIn: screen.RegionMain, options: screen.Options{
		Align: "start", Width: "narrow", Actions: "full",
		Notices: "inline", Brand: "mark-and-name", BrandSize: "medium"}},
	{name: "rail-steps", frame: screen.FrameRail, brandIn: screen.RegionMain, progressInRail: true, options: screen.Options{
		Align: "start", Surface: "plain", Width: "medium", Actions: "end",
		Notices: "inline", Brand: "name", BrandSize: "small", AsideSide: "start"}},
}

// Starters returns the starter versions for the shape, in a fixed order. A
// recipe the shape cannot take is left out.
func Starters(s screen.Shape) []Made {
	var made []Made
	for _, r := range starters {
		a := screen.Normalize(r.arrangement(s), s)
		if screen.Check(a, s) != nil {
			continue
		}
		made = append(made, Made{
			ID:          a.ID(),
			Arrangement: a,
			Origin: Origin{
				By: "rules", Generator: Generator, Seed: 0,
				Choices: map[string]string{"source": "starter", "name": r.name},
			},
		})
	}
	return made
}

// arrangement follows the recipe for the shape, before Normalize.
func (r recipe) arrangement(s screen.Shape) screen.Arrangement {
	regions := map[screen.Region][]screen.Role{}
	place := func(role screen.Role, in screen.Region) {
		if s.Has(role) {
			regions[in] = append(regions[in], role)
		}
	}
	progressIn := screen.RegionMain
	if r.progressInRail {
		progressIn = screen.RegionRail
	}
	for _, role := range screen.SideOrder {
		switch {
		case role == screen.RoleBrand && r.brandIn != screen.RegionMain:
			place(role, r.brandIn)
		case role == screen.RoleProgress && progressIn != screen.RegionMain:
			place(role, progressIn)
		}
	}
	for _, role := range screen.MainOrder {
		switch {
		case role == screen.RoleBrand && r.brandIn != screen.RegionMain,
			role == screen.RoleProgress && progressIn != screen.RegionMain:
			continue
		}
		place(role, screen.RegionMain)
	}
	o := r.options
	// A screen with a list keeps its actions above the list, where a long
	// list does not push them out of sight, and uses the width a list needs.
	if s.Has(screen.RoleCollection) && s.Has(screen.RoleActions) {
		main := regions[screen.RegionMain]
		c, a := slices.Index(main, screen.RoleCollection), slices.Index(main, screen.RoleActions)
		main[c], main[a] = main[a], main[c]
		o.Width = "wide"
	}
	if s.Has(screen.RoleNotices) {
		main := regions[screen.RegionMain]
		at := slices.Index(main, screen.RoleTitle)
		if !r.noticesFirst {
			if i := slices.IndexFunc(main, func(x screen.Role) bool {
				return x == screen.RoleFields || x == screen.RoleActions
			}); i >= 0 {
				at = i
			}
		}
		if at >= 0 {
			regions[screen.RegionMain] = slices.Insert(main, at, screen.RoleNotices)
		}
	}

	// A piece is drawn its first way, and takes the width a list does. Each
	// piece's option is named as its role is.
	for _, option := range screen.AllOptions {
		if role := screen.Role(option.Name); slices.Contains(screen.PieceRoles, role) {
			o.Set(option.Name, option.Values[0])
			if s.Has(role) {
				o.Width = "wide"
			}
		}
	}

	o.Alternatives = "divider"
	o.Progress = "dots"
	o.Collection = "cards"
	return screen.Arrangement{
		Format:  screen.Format,
		Screen:  s.Screen,
		Shape:   s.Hash,
		Frame:   r.frame,
		Regions: regions,
		Options: o,
	}
}

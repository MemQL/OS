package screen

import "slices"

// Normalize returns the arrangement in normal form for the shape: each
// option that changes nothing for it takes its fixed value, and every region
// of the frame is listed, an empty one as an empty list. So two versions
// never differ by something a person cannot see. The argument is not changed.
func Normalize(a Arrangement, s Shape) Arrangement {
	regions := make(map[Region][]Role, len(a.Regions))
	for r, roles := range a.Regions {
		regions[r] = append([]Role{}, roles...)
	}
	for _, r := range frameRegions[a.Frame] {
		if _, ok := regions[r]; !ok {
			regions[r] = []Role{}
		}
	}
	a.Regions = regions

	o := &a.Options
	if a.Frame == FrameFull {
		o.Surface = "panel"
	}
	if !s.Has(RoleActions) {
		o.Actions = "full"
	}
	if !s.Has(RoleAlternatives) {
		o.Alternatives = "divider"
	}
	if !s.Has(RoleNotices) {
		o.Notices = "inline"
	}
	switch a.regionOf(RoleBrand) {
	case RegionBar:
		o.BrandSize = "small"
	case RegionBackdrop:
		o.BrandSize = "large"
	}
	switch {
	case !s.Has(RoleProgress):
		o.Progress = "none"
	case a.regionOf(RoleProgress) == RegionRail:
		o.Progress = "steps"
	}
	if a.Frame != FrameSplit && a.Frame != FrameRail {
		o.AsideSide = "start"
	}
	if !s.Has(RoleCollection) {
		o.Collection = "cards"
	}
	// Each piece's option is named as its role is; without the role it
	// takes its first value.
	for _, option := range AllOptions {
		if r := Role(option.Name); slices.Contains(PieceRoles, r) && !s.Has(r) {
			*o.field(option.Name) = option.Values[0]
		}
	}
	return a
}

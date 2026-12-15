package generate

import (
	"slices"

	"github.com/MemQL/OS/interface/screen"
)

// The weights of Distance, for what a person notices most first.
const (
	frameWeight       = 8
	brandRegionWeight = 4
	mainOrderWeight   = 3
)

// optionWeights gives each option's weight in Distance.
var optionWeights = map[string]int{
	"surface": 2, "align": 2, "asideSide": 2, "brand": 2, "collection": 2,
	"figures": 2, "shares": 2, "calendar": 2, "links": 2, "process": 2, "groups": 2,
	"width": 1, "actions": 1, "alternatives": 1,
	"notices": 1, "brandSize": 1, "progress": 1,
}

// Distance says how different two arrangements look: the sum of the weights
// of what differs between them. It is 0 for equal arrangements and the same
// either way round.
func Distance(a, b screen.Arrangement) int {
	d := 0
	if a.Frame != b.Frame {
		d += frameWeight
	}
	if regionOf(a, screen.RoleBrand) != regionOf(b, screen.RoleBrand) {
		d += brandRegionWeight
	}
	if !slices.Equal(a.Regions[screen.RegionMain], b.Regions[screen.RegionMain]) {
		d += mainOrderWeight
	}
	for _, option := range screen.AllOptions {
		x, _ := a.Options.Get(option.Name)
		y, _ := b.Options.Get(option.Name)
		if x != y {
			d += optionWeights[option.Name]
		}
	}
	return d
}

// regionOf returns the region of a's frame that holds the role, or "".
func regionOf(a screen.Arrangement, r screen.Role) screen.Region {
	for _, region := range screen.FrameRegions(a.Frame) {
		if slices.Contains(a.Regions[region], r) {
			return region
		}
	}
	return ""
}

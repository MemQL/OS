package generate

import (
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/MemQL/OS/interface/screen"
)

// space is every valid arrangement of one shape, with their ids. It is never
// changed once made, so it is never handed out without a copy.
type space struct {
	arrangements []screen.Arrangement
	ids          []string
}

// spaces keeps each shape's space once it is walked, by spaceKey.
var spaces sync.Map

// spaceKey names a shape by its hash, and by its screen and roles as well, so
// that two shapes made by hand with the same hash do not share a space.
func spaceKey(s screen.Shape) string {
	roles := make([]string, len(s.Roles))
	for i, r := range s.Roles {
		roles[i] = string(r)
	}
	return s.Hash + "\n" + s.Screen + "\n" + strings.Join(roles, ",")
}

// Space returns every arrangement for the shape that passes screen.Check, in
// normal form and in a fixed order: by frame, placement of the roles, order
// of main, and option values, each in the order of the tables of package
// screen. Each call returns its own copy.
func Space(s screen.Shape) []screen.Arrangement {
	sp := spaceOf(s)
	out := make([]screen.Arrangement, len(sp.arrangements))
	for i, a := range sp.arrangements {
		out[i] = clone(a)
	}
	return out
}

// spaceOf returns the shape's space, walking it the first time.
func spaceOf(s screen.Shape) *space {
	key := spaceKey(s)
	if sp, ok := spaces.Load(key); ok {
		return sp.(*space)
	}
	sp, _ := spaces.LoadOrStore(key, walk(s))
	return sp.(*space)
}

func walk(s screen.Shape) *space {
	sp := &space{}
	for _, f := range screen.AllFrames {
		for _, regions := range placements(s, f) {
			for _, order := range screen.MainOrders(s, regions[screen.RegionMain]) {
				a := screen.Arrangement{
					Format: screen.Format, Screen: s.Screen, Shape: s.Hash, Frame: f,
					Regions: maps.Clone(regions),
				}
				a.Regions[screen.RegionMain] = order
				for _, o := range optionChoices(a, s) {
					a.Options = o
					n := screen.Normalize(a, s)
					if screen.Check(n, s) == nil {
						sp.arrangements = append(sp.arrangements, n)
						sp.ids = append(sp.ids, n.ID())
					}
				}
			}
		}
	}
	return sp
}

// placements returns every way to put the shape's roles into the frame's
// regions, each role in a region that may hold it. Each side region lists
// its roles in SideOrder; main lists its roles in MainOrder, for MainOrders
// to order. Whether each region holds what it must is left to screen.Check.
func placements(s screen.Shape, f screen.Frame) []map[screen.Region][]screen.Role {
	frame := screen.FrameRegions(f)
	var roles []screen.Role
	for _, r := range screen.AllRoles {
		if s.Has(r) {
			roles = append(roles, r)
		}
	}
	var out []map[screen.Region][]screen.Role
	where := make([]screen.Region, len(roles))
	var next func(i int)
	next = func(i int) {
		if i == len(roles) {
			regions := map[screen.Region][]screen.Role{}
			for _, region := range frame {
				regions[region] = []screen.Role{}
			}
			for _, region := range frame {
				order := screen.SideOrder
				if region == screen.RegionMain {
					order = screen.MainOrder
				}
				for _, r := range order {
					if j := slices.Index(roles, r); j >= 0 && where[j] == region {
						regions[region] = append(regions[region], r)
					}
				}
				if region == screen.RegionMain && s.Has(screen.RoleNotices) && where[slices.Index(roles, screen.RoleNotices)] == region {
					regions[region] = append(regions[region], screen.RoleNotices)
				}
			}
			out = append(out, regions)
			return
		}
		for _, region := range frame {
			if region == screen.RegionMain || slices.Contains(screen.RegionMay[region], roles[i]) {
				where[i] = region
				next(i + 1)
			}
		}
	}
	next(0)
	return out
}

// optionChoices returns every combination of option values that Normalize
// leaves as it is for the arrangement's frame and regions, the first option
// of AllOptions changing slowest.
func optionChoices(a screen.Arrangement, s screen.Shape) []screen.Options {
	kept := make([][]string, len(screen.AllOptions))
	for i, option := range screen.AllOptions {
		for _, value := range option.Values {
			probe := a
			probe.Options.Set(option.Name, value)
			if got, _ := screen.Normalize(probe, s).Options.Get(option.Name); got == value {
				kept[i] = append(kept[i], value)
			}
		}
	}
	combos := []screen.Options{{}}
	for i, option := range screen.AllOptions {
		var more []screen.Options
		for _, o := range combos {
			for _, value := range kept[i] {
				o.Set(option.Name, value)
				more = append(more, o)
			}
		}
		combos = more
	}
	return combos
}

// clone returns a copy of a whose regions can be changed without touching a.
func clone(a screen.Arrangement) screen.Arrangement {
	regions := make(map[screen.Region][]screen.Role, len(a.Regions))
	for r, roles := range a.Regions {
		regions[r] = slices.Clone(roles)
	}
	a.Regions = regions
	return a
}

package screen

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// Problem is the first check an arrangement fails.
type Problem struct {
	Rule   int // 1 to 6: the number of the check
	Reason string
}

func (p *Problem) Error() string {
	return fmt.Sprintf("rule %d: %s", p.Rule, p.Reason)
}

// The checks, by number. Each returns why the arrangement fails it, or "".
//
//  1. The format, screen, shape, frame, regions, roles and option values are
//     known ones, and no option combination is refused.
//  2. Every role of the shape is placed once, in a region that may hold it,
//     and each region holds what it must.
//  3. Reading order is kept.
//  4. It is in normal form.
//  5. It obeys the house rules. No arrangement is refused here yet: the
//     drawing tests hold this rule.
//  6. It is at most 8192 bytes as JSON.
var rules = []func(Arrangement, Shape) string{
	1: known,
	2: placed,
	3: ordered,
	4: normal,
	5: func(Arrangement, Shape) string { return "" },
	6: small,
}

// Check applies the checks in order and returns the first that fails, as a
// *Problem, or nil.
func Check(a Arrangement, s Shape) error {
	for rule := 1; rule < len(rules); rule++ {
		if reason := rules[rule](a, s); reason != "" {
			return &Problem{Rule: rule, Reason: reason}
		}
	}
	return nil
}

func known(a Arrangement, s Shape) string {
	if a.Format != Format {
		return fmt.Sprintf("format %d is not %d", a.Format, Format)
	}
	if a.Screen != s.Screen {
		return fmt.Sprintf("made for screen %q, not %q", a.Screen, s.Screen)
	}
	if a.Shape != s.Hash {
		return fmt.Sprintf("made for shape %q, not this screen's %q", a.Shape, s.Hash)
	}
	inFrame, ok := frameRegions[a.Frame]
	if !ok {
		return fmt.Sprintf("frame %q is not one of %v", a.Frame, AllFrames)
	}
	for _, region := range slices.Sorted(maps.Keys(a.Regions)) {
		if !slices.Contains(inFrame, region) {
			return fmt.Sprintf("region %q is not one of frame %s's %v", region, a.Frame, inFrame)
		}
		for _, r := range a.Regions[region] {
			if !slices.Contains(AllRoles, r) {
				return fmt.Sprintf("role %q is not a known role", r)
			}
		}
	}
	o := a.Options
	for _, option := range AllOptions {
		if value := *o.field(option.Name); !slices.Contains(option.Values, value) {
			return fmt.Sprintf("option %s %q is not one of %v", option.Name, value, option.Values)
		}
	}
	if o.Actions == "center" && o.Align != "center" {
		return "actions center needs align center"
	}
	if (o.Actions == "start" || o.Actions == "end") && o.Align != "start" {
		return fmt.Sprintf("actions %s needs align start", o.Actions)
	}
	if s.Has(RoleProgress) && a.regionOf(RoleProgress) != RegionRail && (o.Progress == "none" || o.Progress == "steps") {
		return fmt.Sprintf("progress %s for progress outside a rail", o.Progress)
	}
	return ""
}

func placed(a Arrangement, s Shape) string {
	count := map[Role]int{}
	for _, region := range frameRegions[a.Frame] {
		roles := a.Regions[region]
		if must, ok := RegionMust[region]; ok && !slices.Contains(roles, must) {
			return fmt.Sprintf("region %s does not hold %s", region, must)
		}
		for _, r := range roles {
			if region != RegionMain && !slices.Contains(RegionMay[region], r) {
				return fmt.Sprintf("region %s may not hold %s", region, r)
			}
			count[r]++
		}
	}
	for _, r := range AllRoles {
		switch {
		case s.Has(r) && count[r] == 0:
			return fmt.Sprintf("%s is not placed", r)
		case s.Has(r) && count[r] > 1:
			return fmt.Sprintf("%s is placed %d times", r, count[r])
		case !s.Has(r) && count[r] > 0:
			return fmt.Sprintf("%s is placed but the screen does not use it", r)
		}
	}
	return ""
}

func ordered(a Arrangement, s Shape) string {
	for _, region := range frameRegions[a.Frame] {
		roles := a.Regions[region]
		if region == RegionMain {
			if !slices.ContainsFunc(MainOrders(s, roles), func(o []Role) bool { return slices.Equal(o, roles) }) {
				return fmt.Sprintf("main %v is not in reading order", roles)
			}
			continue
		}
		if !slices.IsSortedFunc(roles, func(x, y Role) int {
			return slices.Index(SideOrder, x) - slices.Index(SideOrder, y)
		}) {
			return fmt.Sprintf("%s %v is not in the order %v", region, roles, SideOrder)
		}
	}
	return ""
}

// MainOrders returns every order of the roles in main that the reading-order
// rule allows: MainOrder, with notices directly before title or directly
// before the first of fields and actions the shape has, and collection and
// actions either way round when the shape has both.
func MainOrders(s Shape, inMain []Role) [][]Role {
	var base []Role
	for _, r := range MainOrder {
		if slices.Contains(inMain, r) {
			base = append(base, r)
		}
	}
	orders := [][]Role{base}
	c, act := slices.Index(base, RoleCollection), slices.Index(base, RoleActions)
	if s.Has(RoleCollection) && s.Has(RoleActions) && c >= 0 && act >= 0 {
		swapped := slices.Clone(base)
		swapped[c], swapped[act] = swapped[act], swapped[c]
		orders = append(orders, swapped)
	}
	if !slices.Contains(inMain, RoleNotices) {
		return orders
	}
	before := []Role{RoleTitle}
	switch {
	case s.Has(RoleFields):
		before = append(before, RoleFields)
	case s.Has(RoleActions):
		before = append(before, RoleActions)
	}
	var withNotices [][]Role
	for _, o := range orders {
		for _, target := range before {
			if i := slices.Index(o, target); i >= 0 {
				withNotices = append(withNotices, slices.Insert(slices.Clone(o), i, RoleNotices))
			}
		}
	}
	return withNotices
}

func normal(a Arrangement, s Shape) string {
	n := Normalize(a, s)
	for _, option := range AllOptions {
		if have, want := *a.Options.field(option.Name), *n.Options.field(option.Name); have != want {
			return fmt.Sprintf("option %s is %q; it changes nothing here, so it is %q", option.Name, have, want)
		}
	}
	if n.ID() != a.ID() {
		return "every region of the frame is listed, an empty one as []"
	}
	return ""
}

func small(a Arrangement, _ Shape) string {
	data, err := json.Marshal(a)
	if err != nil {
		return err.Error()
	}
	if len(data) > MaxArrangementBytes {
		return fmt.Sprintf("%d bytes, more than %d", len(data), MaxArrangementBytes)
	}
	return ""
}

package screen

import (
	"fmt"
	"slices"
)

// MaxArrangementBytes is the most an arrangement may take, as JSON.
const MaxArrangementBytes = 8192

// Frame is how the page is divided.
type Frame string

// The frames.
const (
	FrameCenter Frame = "center"
	FrameSplit  Frame = "split"
	FrameTop    Frame = "top"
	FrameRail   Frame = "rail"
	FrameFull   Frame = "full"
)

// AllFrames lists every frame, in a fixed order.
var AllFrames = []Frame{FrameCenter, FrameSplit, FrameTop, FrameRail, FrameFull}

// Region is a part of a frame that holds roles, in order.
type Region string

// The regions.
const (
	RegionMain     Region = "main"
	RegionAside    Region = "aside"
	RegionBar      Region = "bar"
	RegionRail     Region = "rail"
	RegionBackdrop Region = "backdrop"
)

// frameRegions gives each frame's regions in reading order.
var frameRegions = map[Frame][]Region{
	FrameCenter: {RegionMain},
	FrameSplit:  {RegionAside, RegionMain},
	FrameTop:    {RegionBar, RegionMain},
	FrameRail:   {RegionRail, RegionMain},
	FrameFull:   {RegionBackdrop, RegionMain},
}

// FrameRegions returns the frame's regions, in reading order, or nil for an
// unknown frame.
func FrameRegions(f Frame) []Region {
	return slices.Clone(frameRegions[f])
}

// RegionMay lists the roles each region other than main may hold. Main may
// hold any role.
var RegionMay = map[Region][]Role{
	RegionAside:    {RoleBrand, RoleProgress, RoleLegal},
	RegionBar:      {RoleBrand, RoleProgress},
	RegionRail:     {RoleBrand, RoleProgress, RoleLegal},
	RegionBackdrop: {RoleBrand},
}

// RegionMust gives the role each region must hold. Backdrop must hold none.
var RegionMust = map[Region]Role{
	RegionMain:  RoleTitle,
	RegionAside: RoleBrand,
	RegionBar:   RoleBrand,
	RegionRail:  RoleProgress,
}

// SideOrder is the order of roles inside a region other than main.
var SideOrder = []Role{RoleBrand, RoleProgress, RoleLegal}

// MainOrder is the order of roles inside main, without notices. MainOrders
// gives the freedoms it allows. The pieces read after the facts and before
// the fields, as a report does: what it is, then its figures, then what to
// do. They go in main only.
var MainOrder = []Role{
	RoleBrand, RoleProgress, RoleTitle, RoleLead, RoleFacts,
	RoleFigures, RoleShares, RoleCalendar, RoleLinks, RoleProcess, RoleGroups,
	RoleFields, RoleCollection, RoleActions, RoleAlternatives, RoleLegal,
}

// Option names one option of an arrangement and the values it may take, in a
// fixed order.
type Option struct {
	Name   string
	Values []string
}

// AllOptions lists every option, by its JSON name. The first value of an
// option that serves one role is the one a shape without the role takes.
var AllOptions = []Option{
	{"align", []string{"start", "center"}},
	{"surface", []string{"plain", "panel"}},
	{"width", []string{"narrow", "medium", "wide"}},
	{"actions", []string{"full", "start", "end", "center"}},
	{"alternatives", []string{"divider", "quiet"}},
	{"notices", []string{"inline", "banner"}},
	{"brand", []string{"mark", "name", "mark-and-name"}},
	{"brandSize", []string{"small", "medium", "large"}},
	{"progress", []string{"none", "dots", "bar", "steps"}},
	{"asideSide", []string{"start", "end"}},
	{"collection", []string{"cards", "tiles", "rows"}},
	{"figures", []string{"tiles", "hero", "grid", "table"}},   // counters then charts, one big number, small charts, a table
	{"shares", []string{"pie", "bars", "parts", "table"}},     // parts: one bar in parts
	{"calendar", []string{"month", "week", "agenda", "line"}}, // week: by the hour; line: a timeline
	{"links", []string{"web", "layers", "outline", "table"}},  // layers: left to right
	{"process", []string{"across", "down", "lanes", "steps"}}, // lanes: by who does it; steps: numbered
	{"groups", []string{"board", "panes", "table"}},           // board: people dragged into groups; panes: ticked
}

// Arrangement says where each role of a screen sits and how it is drawn. It
// serves every step of its screen, and never holds text, numbers, colours,
// fonts, sizes, coordinates, addresses or code.
type Arrangement struct {
	Format  int               `json:"format"`
	Screen  string            `json:"screen"`
	Shape   string            `json:"shape"`
	Frame   Frame             `json:"frame"`
	Regions map[Region][]Role `json:"regions"`
	Options Options           `json:"options"`
}

// Options are the arrangement's choices, each one name from AllOptions.
type Options struct {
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
	Collection   string `json:"collection"` // how a list's items are drawn
	Figures      string `json:"figures"`    // how a step's figures are drawn; so for each piece, by its role
	Shares       string `json:"shares"`
	Calendar     string `json:"calendar"`
	Links        string `json:"links"`
	Process      string `json:"process"`
	Groups       string `json:"groups"`
}

// field returns the option of the given JSON name, or nil.
func (o *Options) field(name string) *string {
	switch name {
	case "align":
		return &o.Align
	case "surface":
		return &o.Surface
	case "width":
		return &o.Width
	case "actions":
		return &o.Actions
	case "alternatives":
		return &o.Alternatives
	case "notices":
		return &o.Notices
	case "brand":
		return &o.Brand
	case "brandSize":
		return &o.BrandSize
	case "progress":
		return &o.Progress
	case "asideSide":
		return &o.AsideSide
	case "collection":
		return &o.Collection
	case "figures":
		return &o.Figures
	case "shares":
		return &o.Shares
	case "calendar":
		return &o.Calendar
	case "links":
		return &o.Links
	case "process":
		return &o.Process
	case "groups":
		return &o.Groups
	}
	return nil
}

// Set gives the option of the given JSON name the value, without checking
// the value. It reports false, and changes nothing, for a name that is not an
// option.
func (o *Options) Set(name, value string) bool {
	f := o.field(name)
	if f == nil {
		return false
	}
	*f = value
	return true
}

// Get returns the value of the option of the given JSON name, or false for a
// name that is not an option.
func (o Options) Get(name string) (string, bool) {
	f := o.field(name)
	if f == nil {
		return "", false
	}
	return *f, true
}

// ParseArrangement reads an arrangement strictly: unknown fields and data
// after it are refused, and more than 8192 bytes is a Problem under rule 6. It
// does not check it. A piece's option the data leaves out takes its first
// value, as an arrangement saved before the pieces joined has none of their
// six; one the data gives, even empty, is kept.
func ParseArrangement(data []byte) (Arrangement, error) {
	if len(data) > MaxArrangementBytes {
		return Arrangement{}, &Problem{Rule: 6, Reason: fmt.Sprintf("%d bytes, more than %d", len(data), MaxArrangementBytes)}
	}
	var a Arrangement
	for _, option := range AllOptions {
		if slices.Contains(PieceRoles, Role(option.Name)) {
			a.Options.Set(option.Name, option.Values[0])
		}
	}
	if err := decodeStrict(data, &a); err != nil {
		return Arrangement{}, fmt.Errorf("arrangement: %w", err)
	}
	return a, nil
}

// regionOf returns the region of the frame that holds the role, or "".
func (a Arrangement) regionOf(r Role) Region {
	for _, region := range frameRegions[a.Frame] {
		if slices.Contains(a.Regions[region], r) {
			return region
		}
	}
	return ""
}

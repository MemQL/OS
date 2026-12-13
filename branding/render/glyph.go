package render

import (
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

var goBold = sync.OnceValues(func() (*sfnt.Font, error) { return sfnt.Parse(gobold.TTF) })

// Glyph is the outline of r in the Go Bold typeface, in ems, with the
// baseline at y = 0 and y growing down, and how far it advances. ok is false
// when the typeface has no outline for r. The outline is read in integer
// font units, so it is the same on every machine.
func Glyph(r rune) (p *Path, advance float64, ok bool) {
	f, err := goBold()
	if err != nil {
		return nil, 0, false
	}
	var buf sfnt.Buffer
	idx, err := f.GlyphIndex(&buf, r)
	if err != nil || idx == 0 {
		return nil, 0, false
	}
	units := fixed.I(int(f.UnitsPerEm()))
	segs, err := f.LoadGlyph(&buf, idx, units, nil)
	if err != nil {
		return nil, 0, false
	}
	adv, err := f.GlyphAdvance(&buf, idx, units, font.HintingNone)
	if err != nil {
		return nil, 0, false
	}
	em := float64(units)
	at := func(pt fixed.Point26_6) (float64, float64) { return float64(pt.X) / em, float64(pt.Y) / em }
	p = &Path{}
	for _, s := range segs {
		switch s.Op {
		case sfnt.SegmentOpMoveTo:
			if !p.Empty() {
				p.Close()
			}
			p.MoveTo(at(s.Args[0]))
		case sfnt.SegmentOpLineTo:
			p.LineTo(at(s.Args[0]))
		case sfnt.SegmentOpQuadTo:
			x1, y1 := at(s.Args[0])
			x, y := at(s.Args[1])
			p.QuadTo(x1, y1, x, y)
		case sfnt.SegmentOpCubeTo:
			x1, y1 := at(s.Args[0])
			x2, y2 := at(s.Args[1])
			x, y := at(s.Args[2])
			p.CubeTo(x1, y1, x2, y2, x, y)
		}
	}
	if p.Empty() {
		return nil, 0, false
	}
	p.Close()
	return p, float64(adv) / em, true
}

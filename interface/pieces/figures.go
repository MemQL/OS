package pieces

import (
	"fmt"
	"slices"
)

// Figures is a figures piece's data: the period shown first, and each period
// the flow offers.
type Figures struct {
	Period  string   `json:"period,omitempty"` // the period shown first; the first listed when empty
	Periods []Period `json:"periods"`          // 1 to 3
}

// Period is the figures of one period: "day" (24 hours), "week" (7 days) or
// "month" (30 days).
type Period struct {
	ID       string    `json:"id"`
	Counters []Counter `json:"counters,omitempty"` // at most 8
	Series   []Series  `json:"series,omitempty"`   // at most 4
}

// Counter is one figure. A missing value is missing, never zero.
type Counter struct {
	ID     string   `json:"id"`
	Label  string   `json:"label"`            // 1 to 40 characters
	Value  *float64 `json:"value"`            // null: missing
	Unit   string   `json:"unit,omitempty"`   // at most 12 characters, such as "ms" or "%"
	Before *float64 `json:"before,omitempty"` // the same figure in the period before
	Better string   `json:"better,omitempty"` // "up" or "down": which way is good; none: neither
}

// Series is values over the period, evenly spaced, in order.
type Series struct {
	ID     string  `json:"id"`
	Label  string  `json:"label"` // 1 to 40 characters
	Unit   string  `json:"unit,omitempty"`
	Points []Point `json:"points"`           // 2 to 60
	Before []Point `json:"before,omitempty"` // the period before: none, or as many points as Points
}

// Point is one value and the label of its time, such as "Mon" or "14:00".
type Point struct {
	At    string   `json:"at"`    // 1 to 16 characters
	Value *float64 `json:"value"` // null: missing
}

// periodIDs are the periods a figures piece may offer, in the order they are
// listed.
var periodIDs = []string{"day", "week", "month"}

// The limits on figures.
const (
	maxCounters  = 8
	maxSeries    = 4
	minPoints    = 2
	maxPoints    = 60
	maxFigure    = 40 // a counter's or a series' label
	maxUnit      = 12
	maxTimeLabel = 16
)

// checkFigures reads a figures piece's data strictly and holds it to its
// limits.
func checkFigures(data []byte) error {
	var f Figures
	if err := decode(data, &f); err != nil {
		return err
	}
	return f.check()
}

// check holds the figures to their limits: one to three periods, each of a
// known id, once, in the order day, week, month, the one shown first among
// them; every period of the same counters and series, by id, in the same
// order, so a switch of period changes the figures and not the screen's
// shape. Counters' ids differ from each other, as series' ids do.
func (f Figures) check() error {
	if n := len(f.Periods); n < 1 || n > len(periodIDs) {
		return fmt.Errorf("%d periods, want 1 to %d", n, len(periodIDs))
	}
	last := -1
	for i, p := range f.Periods {
		at := slices.Index(periodIDs, p.ID)
		switch {
		case at < 0:
			return fmt.Errorf("period %d: the id %q is none of day, week and month", i+1, p.ID)
		case at == last:
			return fmt.Errorf("the period %s is listed twice", p.ID)
		case at < last:
			return fmt.Errorf("the period %s is out of order: day, week, month", p.ID)
		}
		last = at
		if err := p.check(); err != nil {
			return fmt.Errorf("period %s: %w", p.ID, err)
		}
		if err := sameShape(f.Periods[0], p); err != nil {
			return fmt.Errorf("period %s: %w", p.ID, err)
		}
	}
	if f.Period != "" && !slices.ContainsFunc(f.Periods, func(p Period) bool { return p.ID == f.Period }) {
		return fmt.Errorf("the period shown first, %q, is none of the periods", f.Period)
	}
	return nil
}

// check holds one period's counters and series to their limits.
func (p Period) check() error {
	if n := len(p.Counters); n > maxCounters {
		return fmt.Errorf("%d counters, want at most %d", n, maxCounters)
	}
	if n := len(p.Series); n > maxSeries {
		return fmt.Errorf("%d series, want at most %d", n, maxSeries)
	}
	ids := map[string]bool{}
	for _, c := range p.Counters {
		if err := newID("counter", c.ID, ids); err != nil {
			return err
		}
		what := "the counter " + c.ID
		if err := firstError(
			chars(what+"'s label", c.Label, 1, maxFigure),
			chars(what+"'s unit", c.Unit, 0, maxUnit),
			value(what+"'s value", c.Value),
			value(what+"'s value before", c.Before),
		); err != nil {
			return err
		}
		if c.Better != "" && c.Better != "up" && c.Better != "down" {
			return fmt.Errorf("%s is better %q, want up, down or neither", what, c.Better)
		}
	}
	ids = map[string]bool{}
	for i, s := range p.Series {
		if err := newID("series", s.ID, ids); err != nil {
			return err
		}
		what := "the series " + s.ID
		if err := firstError(chars(what+"'s label", s.Label, 1, maxFigure), chars(what+"'s unit", s.Unit, 0, maxUnit)); err != nil {
			return err
		}
		if n := len(s.Points); n < minPoints || n > maxPoints {
			return fmt.Errorf("%s has %d points, want %d to %d", what, n, minPoints, maxPoints)
		}
		if first := p.Series[0]; i > 0 && len(s.Points) != len(first.Points) {
			return fmt.Errorf("%s has %d points, and the series %s %d: a period's series have as many", what, len(s.Points), first.ID, len(first.Points))
		}
		if len(s.Before) > 0 && len(s.Before) != len(s.Points) {
			return fmt.Errorf("%s has %d points before and %d points, want none before or as many", what, len(s.Before), len(s.Points))
		}
		for _, pt := range append(slices.Clone(s.Points), s.Before...) {
			if err := firstError(chars(what+"'s time", pt.At, 1, maxTimeLabel), value(what+"'s value at "+pt.At, pt.Value)); err != nil {
				return err
			}
		}
	}
	return nil
}

// newID holds an id of a counter or a series to the contents' form, and to
// once among its kind in the period.
func newID(kind, id string, seen map[string]bool) error {
	if !isID(id) {
		return fmt.Errorf("the %s id %q is not an id", kind, id)
	}
	if seen[id] {
		return fmt.Errorf("the %s id %s is in the period twice", kind, id)
	}
	seen[id] = true
	return nil
}

// value holds a value, when there is one, to a finite number.
func value(what string, v *float64) error {
	if v == nil {
		return nil
	}
	return finite(what, *v)
}

// sameShape reports how the period differs from the first in its counters
// or series, by id and in order.
func sameShape(first, p Period) error {
	ids := func(n int, id func(int) string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = id(i)
		}
		return out
	}
	a := ids(len(first.Counters), func(i int) string { return first.Counters[i].ID })
	b := ids(len(p.Counters), func(i int) string { return p.Counters[i].ID })
	if !slices.Equal(a, b) {
		return fmt.Errorf("counters %v, not the same counters in the same order as the period %s's %v", b, first.ID, a)
	}
	a = ids(len(first.Series), func(i int) string { return first.Series[i].ID })
	b = ids(len(p.Series), func(i int) string { return p.Series[i].ID })
	if !slices.Equal(a, b) {
		return fmt.Errorf("series %v, not the same series in the same order as the period %s's %v", b, first.ID, a)
	}
	return nil
}

// firstError returns the first error that is not nil.
func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

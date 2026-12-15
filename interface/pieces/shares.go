package pieces

import (
	"errors"
	"fmt"
	"math"
)

// Shares is how a whole divides.
type Shares struct {
	Total  float64  `json:"total"`            // the whole, at least the sum of the slices
	Before *float64 `json:"before,omitempty"` // the whole in the period before
	Unit   string   `json:"unit,omitempty"`   // at most 12 characters, such as "visits"
	Slices []Slice  `json:"slices"`           // 1 to 40
}

// Slice is one part of the whole.
type Slice struct {
	ID     string   `json:"id"`
	Label  string   `json:"label"`            // 1 to 40 characters
	Value  float64  `json:"value"`            // at least 0
	Before *float64 `json:"before,omitempty"` // in the period before, at least 0
}

// The limits on shares.
const (
	maxSlices     = 40
	maxSliceLabel = 40
	// sumSlack is how far, relative to the sum, a whole may fall short of
	// the sum of its slices: the error of adding floating-point numbers.
	sumSlack = 1e-9
)

// checkShares reads a shares piece's data strictly and holds it to its
// limits.
func checkShares(data []byte) error {
	var s Shares
	if err := decode(data, &s); err != nil {
		return err
	}
	return s.check()
}

// check holds the shares to their limits: one to forty slices, each of an id
// once and a label; every value, the whole and the period before finite and
// at least 0; the whole at least the sum of its slices, and the whole before
// at least the sum of the slices' values before.
func (s Shares) check() error {
	if n := len(s.Slices); n < 1 || n > maxSlices {
		return fmt.Errorf("%d slices, want 1 to %d", n, maxSlices)
	}
	if err := firstError(
		chars("the unit", s.Unit, 0, maxUnit),
		amount("the total", &s.Total),
		amount("the total before", s.Before),
	); err != nil {
		return err
	}
	ids := map[string]bool{}
	sum, sumBefore := 0.0, 0.0
	for _, sl := range s.Slices {
		if !isID(sl.ID) {
			return fmt.Errorf("the slice id %q is not an id", sl.ID)
		}
		if ids[sl.ID] {
			return fmt.Errorf("the slice id %s is in the data twice", sl.ID)
		}
		ids[sl.ID] = true
		what := "the slice " + sl.ID
		if err := firstError(
			chars(what+"'s label", sl.Label, 1, maxSliceLabel),
			amount(what+"'s value", &sl.Value),
			amount(what+"'s value before", sl.Before),
		); err != nil {
			return err
		}
		sum += sl.Value
		if sl.Before != nil {
			sumBefore += *sl.Before
		}
	}
	if short(s.Total, sum) {
		return fmt.Errorf("the total %v is below the sum of the slices, %v", s.Total, sum)
	}
	if s.Before != nil && short(*s.Before, sumBefore) {
		return fmt.Errorf("the total before %v is below the sum of the slices' values before, %v", *s.Before, sumBefore)
	}
	return nil
}

// amount holds an amount, when there is one, to a finite number of at least
// 0: a missing amount (nil) is allowed.
func amount(what string, v *float64) error {
	if err := value(what, v); err != nil {
		return err
	}
	if v != nil && *v < 0 {
		return errors.New(what + " is negative")
	}
	return nil
}

// short reports whether a whole falls short of the sum of its parts by more
// than the error of adding them. A sum too large for a number holds no
// finite whole.
func short(whole, sum float64) bool {
	return math.IsInf(sum, 1) || sum-whole > sumSlack*sum
}

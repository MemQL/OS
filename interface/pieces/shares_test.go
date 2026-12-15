package pieces

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
)

// goodShares is data every check takes: four slices with their period
// before, a total a little above their sum, and a zero among them.
func goodShares() Shares {
	return Shares{
		Total:  1000,
		Before: v(900),
		Unit:   "visits",
		Slices: []Slice{
			{ID: "search", Label: "Search", Value: 460, Before: v(400)},
			{ID: "direct", Label: "Direct", Value: 300, Before: v(310)},
			{ID: "newsletter", Label: "Newsletter", Value: 200, Before: v(150)},
			{ID: "print", Label: "Printed flyers", Value: 0, Before: v(10)},
		},
	}
}

func sharesJSON(t *testing.T, s Shares) []byte {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestGoodSharesPass(t *testing.T) {
	if err := Check("shares", sharesJSON(t, goodShares())); err != nil {
		t.Fatalf("good shares refused: %v", err)
	}
	plain := goodShares()
	plain.Before, plain.Unit = nil, ""
	for i := range plain.Slices {
		plain.Slices[i].Before = nil
	}
	if err := Check("shares", sharesJSON(t, plain)); err != nil {
		t.Fatalf("no unit and no period before: %v", err)
	}
	// Some slices with a value before and the whole with none: the extra is
	// not drawn, and nothing is wrong.
	some := goodShares()
	some.Before = nil
	some.Slices[1].Before = nil
	if err := Check("shares", sharesJSON(t, some)); err != nil {
		t.Fatalf("some slices before, no whole before: %v", err)
	}
	// The total may equal the sum: here the sum of tenths, which in floating
	// point is a little over 0.3.
	tenths := Shares{Total: 0.3, Slices: []Slice{{ID: "a", Label: "A", Value: 0.1}, {ID: "b", Label: "B", Value: 0.2}}}
	if err := Check("shares", sharesJSON(t, tenths)); err != nil {
		t.Fatalf("a total equal to the sum of its slices: %v", err)
	}
	full := goodShares()
	full.Unit = strings.Repeat("u", 12)
	full.Slices = nil
	for i := range 40 {
		full.Slices = append(full.Slices, Slice{ID: "s" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Label: strings.Repeat("é", 40), Value: 10, Before: v(5)})
	}
	full.Total, full.Before = 400, v(200)
	if err := Check("shares", sharesJSON(t, full)); err != nil {
		t.Fatalf("forty slices at their limits refused: %v", err)
	}
	zero := Shares{Total: 0, Slices: []Slice{{ID: "a", Label: "A", Value: 0}}}
	if err := Check("shares", sharesJSON(t, zero)); err != nil {
		t.Fatalf("a whole of nothing: %v", err)
	}
}

// Every refusal the shares' check makes, one case each, with what its
// error names.
func TestSharesRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		change func(s *Shares)
		raw    string // data as written, when change cannot say it
		says   string
	}{
		"an unknown field": {raw: `{"total":1,"slices":[{"id":"a","label":"A","value":1,"colour":"red"}]}`, says: "colour"},
		"no slice":         {change: func(s *Shares) { s.Slices = nil }, says: "0 slices"},
		"forty-one slices": {change: func(s *Shares) {
			s.Slices = nil
			for i := range 41 {
				s.Slices = append(s.Slices, Slice{ID: "s" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Label: "S", Value: 1})
			}
			s.Total, s.Before = 41, nil
		}, says: "41 slices"},
		"an id that is not an id":      {change: func(s *Shares) { s.Slices[1].ID = "Direct" }, says: `"Direct"`},
		"an id repeated":               {change: func(s *Shares) { s.Slices[2].ID = "search" }, says: "twice"},
		"a label too long":             {change: func(s *Shares) { s.Slices[0].Label = strings.Repeat("a", 41) }, says: "41 characters"},
		"a slice with no label":        {change: func(s *Shares) { s.Slices[0].Label = "" }, says: "0 characters"},
		"a unit too long":              {change: func(s *Shares) { s.Unit = strings.Repeat("u", 13) }, says: "13 characters"},
		"a negative value":             {change: func(s *Shares) { s.Slices[1].Value = -1 }, says: "negative"},
		"a negative value before":      {change: func(s *Shares) { s.Slices[2].Before = v(-5) }, says: "negative"},
		"a negative total":             {change: func(s *Shares) { s.Total = -1 }, says: "negative"},
		"a negative total before":      {change: func(s *Shares) { s.Before = v(-1) }, says: "negative"},
		"a value that is no number":    {raw: `{"total":1,"slices":[{"id":"a","label":"A","value":1e999}]}`, says: "1e999"},
		"a total below the sum":        {change: func(s *Shares) { s.Total = 959 }, says: "below the sum"},
		"a total before below the sum": {change: func(s *Shares) { s.Before = v(869) }, says: "below the sum"},
		"slices that add up past the largest number": {
			raw:  `{"total":1.7e308,"slices":[{"id":"a","label":"A","value":1.7e308},{"id":"b","label":"B","value":1.7e308}]}`,
			says: "below the sum",
		},
		"values before that add up past the largest number": {
			raw:  `{"total":2,"before":1.7e308,"slices":[{"id":"a","label":"A","value":1,"before":1.7e308},{"id":"b","label":"B","value":1,"before":1.7e308}]}`,
			says: "below the sum",
		},
	} {
		t.Run(name, func(t *testing.T) {
			data := []byte(c.raw)
			if c.change != nil {
				s := goodShares()
				c.change(&s)
				data = sharesJSON(t, s)
			}
			err := Check("shares", data)
			if err == nil {
				t.Fatalf("taken: %s", data)
			}
			if !strings.Contains(err.Error(), c.says) {
				t.Fatalf("refused with %q, which does not say %q", err, c.says)
			}
		})
	}
}

// A total below the sum by no more than a relative 1e-9 is taken, as the
// error of adding floating-point numbers; any more is refused.
func TestASharesTotalMayBeShortOfTheSumOnlyByRounding(t *testing.T) {
	s := goodShares()
	s.Total = 960 * (1 - 1e-12)
	if err := s.check(); err != nil {
		t.Errorf("a total short of the sum by a relative 1e-12: %v", err)
	}
	s.Total = 960 * (1 - 1e-8)
	if err := s.check(); err == nil || !strings.Contains(err.Error(), "below the sum") {
		t.Errorf("a total short of the sum by a relative 1e-8: %v", err)
	}
}

// A value that is not finite cannot be written in JSON, but the check holds
// the type itself to it too: a flow in Go may make the data.
func TestSharesRefuseAValueThatIsNotFinite(t *testing.T) {
	for name, change := range map[string]func(s *Shares, x float64){
		"a slice's value":  func(s *Shares, x float64) { s.Slices[0].Value = x },
		"a slice's before": func(s *Shares, x float64) { s.Slices[1].Before = &x },
		"the total":        func(s *Shares, x float64) { s.Total = x },
		"the total before": func(s *Shares, x float64) { s.Before = &x },
	} {
		for _, x := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
			s := goodShares()
			change(&s, x)
			if err := s.check(); err == nil || !strings.Contains(err.Error(), "not a finite number") {
				t.Errorf("%s of %v: %v", name, x, err)
			}
		}
	}
}

// The example's sample data, as the examples hand it to the drawing, passes.
func TestTheSharesSamplePasses(t *testing.T) {
	data, err := os.ReadFile("../examples/samples/shares.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := Check("shares", data); err != nil {
		t.Fatalf("the sample: %v", err)
	}
}

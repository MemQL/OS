package pieces

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
)

// v is a value for a counter or a point.
func v(x float64) *float64 { return &x }

// points returns n points of the labels at0, at1 …, each of the value given.
func points(n int, value float64) []Point {
	out := make([]Point, n)
	for i := range out {
		out[i] = Point{At: "at" + string(rune('a'+i%26)), Value: v(value)}
	}
	return out
}

// goodFigures is data every check takes: two periods of the same counters
// and series, a missing value and a missing point among them.
func goodFigures() Figures {
	period := func(id string) Period {
		return Period{
			ID: id,
			Counters: []Counter{
				{ID: "visits", Label: "Visits", Value: v(1200), Before: v(1100), Better: "up"},
				{ID: "time", Label: "Response time", Value: v(182), Unit: "ms", Better: "down"},
				{ID: "errors", Label: "Errors", Value: nil},
			},
			Series: []Series{
				{ID: "visits", Label: "Visits", Points: points(7, 170), Before: points(7, 150)},
				{ID: "sign-ins", Label: "Sign-ins", Points: append(points(6, 4), Point{At: "Sun"})},
			},
		}
	}
	return Figures{Period: "week", Periods: []Period{period("day"), period("week")}}
}

func asJSON(t *testing.T, f Figures) []byte {
	t.Helper()
	data, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestGoodFiguresPass(t *testing.T) {
	if err := Check("figures", asJSON(t, goodFigures())); err != nil {
		t.Fatalf("good figures refused: %v", err)
	}
	one := goodFigures()
	one.Period = ""
	one.Periods = one.Periods[1:]
	one.Periods[0].Counters = nil
	if err := Check("figures", asJSON(t, one)); err != nil {
		t.Fatalf("one period, no counters, no period named: %v", err)
	}
	full := goodFigures()
	full.Periods = append(full.Periods, full.Periods[1])
	full.Periods[2].ID = "month"
	full.Periods[2].Series[0].Points = points(60, 3)
	full.Periods[2].Series[0].Before = nil
	full.Periods[2].Series[1].Points = points(60, 2)
	full.Periods[2].Counters[0].Label = strings.Repeat("é", 40)
	full.Periods[2].Counters[0].Unit = strings.Repeat("u", 12)
	full.Periods[2].Series[1].Points[59].At = strings.Repeat("t", 16)
	if err := Check("figures", asJSON(t, full)); err != nil {
		t.Fatalf("three periods at their limits refused: %v", err)
	}
}

// Every refusal the figures' check makes, one case each, with what its
// error names.
func TestFiguresRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		change func(f *Figures)
		raw    string // data as written, when change cannot say it
		says   string
	}{
		"an unknown field": {raw: `{"periods":[{"id":"day","counters":[{"id":"a","label":"A","value":1,"colour":"red"}]}]}`, says: "colour"},
		"no period":        {change: func(f *Figures) { f.Periods = nil; f.Period = "" }, says: "0 periods"},
		"four periods": {change: func(f *Figures) {
			f.Periods = append(f.Periods, f.Periods[0], f.Periods[1])
		}, says: "4 periods"},
		"a period that is none of the three": {change: func(f *Figures) { f.Periods[1].ID = "year"; f.Period = "" }, says: `"year"`},
		"a period repeated":                  {change: func(f *Figures) { f.Periods[1].ID = "day"; f.Period = "" }, says: "twice"},
		"periods out of order": {change: func(f *Figures) {
			f.Periods[0].ID, f.Periods[1].ID = "week", "day"
		}, says: "order"},
		"a period shown first that is none of them": {change: func(f *Figures) { f.Period = "month" }, says: `"month"`},
		"nine counters": {change: func(f *Figures) {
			for i := range f.Periods {
				for n := 3; n < 9; n++ {
					f.Periods[i].Counters = append(f.Periods[i].Counters, Counter{ID: "c" + string(rune('a'+n)), Label: "C", Value: v(1)})
				}
			}
		}, says: "9 counters"},
		"five series": {change: func(f *Figures) {
			for i := range f.Periods {
				for n := 2; n < 5; n++ {
					f.Periods[i].Series = append(f.Periods[i].Series, Series{ID: "s" + string(rune('a'+n)), Label: "S", Points: points(7, 1)})
				}
			}
		}, says: "5 series"},
		"a counter id that is not an id": {change: func(f *Figures) { f.Periods[0].Counters[0].ID = "Visits" }, says: `"Visits"`},
		"a series id that is not an id":  {change: func(f *Figures) { f.Periods[0].Series[0].ID = "by day" }, says: `"by day"`},
		"a counter id repeated":          {change: func(f *Figures) { f.Periods[0].Counters[1].ID = "visits" }, says: "twice"},
		"a series id repeated":           {change: func(f *Figures) { f.Periods[0].Series[1].ID = "visits" }, says: "twice"},
		"periods with other counters": {change: func(f *Figures) {
			f.Periods[1].Counters[2].ID = "builds"
		}, says: "same counters"},
		"periods with the counters in another order": {change: func(f *Figures) {
			c := f.Periods[1].Counters
			c[0], c[1] = c[1], c[0]
		}, says: "same counters"},
		"periods with other series": {change: func(f *Figures) {
			f.Periods[1].Series = f.Periods[1].Series[:1]
		}, says: "same series"},
		"a counter's label too long": {change: func(f *Figures) { f.Periods[0].Counters[0].Label = strings.Repeat("a", 41) }, says: "41 characters"},
		"a counter with no label":    {change: func(f *Figures) { f.Periods[0].Counters[0].Label = "" }, says: "0 characters"},
		"a series' label too long":   {change: func(f *Figures) { f.Periods[1].Series[0].Label = strings.Repeat("a", 41) }, says: "41 characters"},
		"a counter's unit too long":  {change: func(f *Figures) { f.Periods[0].Counters[1].Unit = strings.Repeat("u", 13) }, says: "13 characters"},
		"a series' unit too long":    {change: func(f *Figures) { f.Periods[0].Series[0].Unit = strings.Repeat("u", 13) }, says: "13 characters"},
		"a time too long":            {change: func(f *Figures) { f.Periods[0].Series[0].Points[0].At = strings.Repeat("t", 17) }, says: "17 characters"},
		"a time with no words":       {change: func(f *Figures) { f.Periods[0].Series[0].Before[2].At = "" }, says: "0 characters"},
		"a value that is no number":  {raw: `{"periods":[{"id":"day","counters":[{"id":"a","label":"A","value":1e999}]}]}`, says: "1e999"},
		"one point": {change: func(f *Figures) {
			f.Periods[0].Series[0].Points = points(1, 1)
			f.Periods[0].Series[0].Before = nil
			f.Periods[0].Series[1].Points = points(1, 1)
		}, says: "1 points"},
		"sixty-one points": {change: func(f *Figures) {
			f.Periods[0].Series[0].Points = points(61, 1)
			f.Periods[0].Series[0].Before = nil
			f.Periods[0].Series[1].Points = points(61, 1)
		}, says: "61 points"},
		"a period before of another length": {change: func(f *Figures) {
			f.Periods[1].Series[0].Before = f.Periods[1].Series[0].Before[:6]
		}, says: "6 points before"},
		"a better that is neither up nor down": {change: func(f *Figures) { f.Periods[0].Counters[0].Better = "more" }, says: `"more"`},
		"series of one period with other numbers of points": {change: func(f *Figures) {
			f.Periods[1].Series[1].Points = points(8, 1)
		}, says: "8 points"},
	} {
		t.Run(name, func(t *testing.T) {
			data := []byte(c.raw)
			if c.change != nil {
				f := goodFigures()
				c.change(&f)
				data = asJSON(t, f)
			}
			err := Check("figures", data)
			if err == nil {
				t.Fatalf("taken: %s", data)
			}
			if !strings.Contains(err.Error(), c.says) {
				t.Fatalf("refused with %q, which does not say %q", err, c.says)
			}
		})
	}
}

// A value that is not finite cannot be written in JSON, but the check holds
// the type itself to it too: a flow in Go may make the data.
func TestFiguresRefuseAValueThatIsNotFinite(t *testing.T) {
	for name, change := range map[string]func(f *Figures, x float64){
		"a counter's value":  func(f *Figures, x float64) { f.Periods[0].Counters[0].Value = &x },
		"a counter's before": func(f *Figures, x float64) { f.Periods[1].Counters[0].Before = &x },
		"a point's value":    func(f *Figures, x float64) { f.Periods[0].Series[1].Points[3].Value = &x },
		"a point before":     func(f *Figures, x float64) { f.Periods[1].Series[0].Before[6].Value = &x },
	} {
		for _, x := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
			f := goodFigures()
			change(&f, x)
			if err := f.check(); err == nil || !strings.Contains(err.Error(), "not a finite number") {
				t.Errorf("%s of %v: %v", name, x, err)
			}
		}
	}
}

// The example's sample data, as the examples hand it to the drawing, passes.
func TestTheFiguresSamplePasses(t *testing.T) {
	data, err := os.ReadFile("../examples/samples/figures.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := Check("figures", data); err != nil {
		t.Fatalf("the sample: %v", err)
	}
}

func TestFiguresLongHistory(t *testing.T) {
	f := goodFigures()
	for _, p := range []struct {
		id string
		n  int
	}{{"month", 30}, {"quarter", 90}, {"twelve-months", 13}} {
		next := goodFigures().Periods[1]
		next.ID = p.id
		for i := range next.Series {
			next.Series[i].Points = points(p.n, 1)
			next.Series[i].Before = nil
		}
		f.Periods = append(f.Periods, next)
	}
	if err := Check("figures", asJSON(t, f)); err != nil {
		t.Fatal(err)
	}
	f.Periods[3].Series[0].Points = points(91, 1)
	if Check("figures", asJSON(t, f)) == nil {
		t.Fatal("accepted oversized quarter")
	}
}

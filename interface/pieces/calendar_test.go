package pieces

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// goodCalendar is data every check takes: a month with now inside it, an
// event at a time, one of a moment, one over two days, one all-day over three
// days, and one that starts before the range and ends inside it.
func goodCalendar() Calendar {
	return Calendar{
		From: "2026-12-01", To: "2026-12-31", Now: "2026-12-14T09:30",
		Events: []Event{
			{ID: "review", Title: "Layout review", Start: "2026-12-14T10:00", End: "2026-12-14T11:30", Place: "Studio"},
			{ID: "deadline", Title: "Print deadline", Start: "2026-12-17T17:00", End: "2026-12-17T17:00"},
			{ID: "night", Title: "Night print", Start: "2026-12-18T22:00", End: "2026-12-19T02:00"},
			{ID: "fair", Title: "Book fair", Start: "2026-12-08", End: "2026-12-10", AllDay: true},
			{ID: "before", Title: "Training", Start: "2026-11-30T09:00", End: "2026-12-01T12:00"},
		},
	}
}

func calendarJSON(t *testing.T, c Calendar) []byte {
	t.Helper()
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestGoodCalendarPasses(t *testing.T) {
	if err := Check("calendar", calendarJSON(t, goodCalendar())); err != nil {
		t.Fatalf("a good calendar refused: %v", err)
	}
	bare := Calendar{From: "2026-12-01", To: "2026-12-01"}
	if err := Check("calendar", calendarJSON(t, bare)); err != nil {
		t.Fatalf("one day, no now, no event: %v", err)
	}
	full := goodCalendar()
	full.From, full.To = "2026-12-01", "2027-01-12" // 42 days after
	full.Now = "2027-02-01T00:00"                   // outside the range: no marker, still taken
	full.Events = nil
	for i := range 60 {
		full.Events = append(full.Events, Event{
			ID: fmt.Sprintf("e%d", i), Title: strings.Repeat("é", 60), Place: strings.Repeat("p", 60),
			Start: "2027-01-12T23:59", End: "2027-01-13T00:30",
		})
	}
	if err := Check("calendar", calendarJSON(t, full)); err != nil {
		t.Fatalf("a calendar at its limits refused: %v", err)
	}
	leap := Calendar{From: "2028-02-28", To: "2028-03-01", Events: []Event{{ID: "a", Title: "A", Start: "2028-02-29", End: "2028-02-29", AllDay: true}}}
	if err := Check("calendar", calendarJSON(t, leap)); err != nil {
		t.Fatalf("the 29th of February of a leap year refused: %v", err)
	}
}

// Every refusal the calendar's check makes, one case each, with what its
// error names.
func TestCalendarRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		change func(c *Calendar)
		raw    string // data as written, when change cannot say it
		says   string
	}{
		"an unknown field":             {raw: `{"from":"2026-12-01","to":"2026-12-02","events":[],"zone":"UTC"}`, says: "zone"},
		"an unknown field of an event": {raw: `{"from":"2026-12-01","to":"2026-12-02","events":[{"id":"a","title":"A","start":"2026-12-01","end":"2026-12-01","allDay":true,"colour":"red"}]}`, says: "colour"},
		"a from not in its form":       {change: func(c *Calendar) { c.From = "2026-12-1" }, says: `"2026-12-1"`},
		"a from that is no real day":   {change: func(c *Calendar) { c.From = "2026-02-30" }, says: `"2026-02-30"`},
		"a to not in its form":         {change: func(c *Calendar) { c.To = "2026-12-31T00:00" }, says: `"2026-12-31T00:00"`},
		"a to before the from":         {change: func(c *Calendar) { c.From, c.To = "2026-12-02", "2026-12-01" }, says: "before"},
		"a to 43 days after the from":  {change: func(c *Calendar) { c.To = "2027-01-13" }, says: "43 days"},
		"a now not in its form":        {change: func(c *Calendar) { c.Now = "2026-12-14T9:30" }, says: `"2026-12-14T9:30"`},
		"a now that is no real time":   {change: func(c *Calendar) { c.Now = "2026-12-14T24:00" }, says: `"2026-12-14T24:00"`},
		"sixty-one events": {change: func(c *Calendar) {
			for i := len(c.Events); i < 61; i++ {
				c.Events = append(c.Events, Event{ID: fmt.Sprintf("e%d", i), Title: "E", Start: "2026-12-02", End: "2026-12-02", AllDay: true})
			}
		}, says: "61 events"},
		"an id that is not an id":         {change: func(c *Calendar) { c.Events[0].ID = "Review" }, says: `"Review"`},
		"an id used twice":                {change: func(c *Calendar) { c.Events[1].ID = "review" }, says: "the event id review is in the data twice"},
		"a title too long":                {change: func(c *Calendar) { c.Events[0].Title = strings.Repeat("t", 61) }, says: "61 characters"},
		"no title":                        {change: func(c *Calendar) { c.Events[0].Title = "" }, says: "0 characters"},
		"a place too long":                {change: func(c *Calendar) { c.Events[0].Place = strings.Repeat("p", 61) }, says: "61 characters"},
		"a start not in its form":         {change: func(c *Calendar) { c.Events[0].Start = "2026-12-14 10:00" }, says: `"2026-12-14 10:00"`},
		"a start that is no real time":    {change: func(c *Calendar) { c.Events[0].Start = "2026-13-14T10:00" }, says: `"2026-13-14T10:00"`},
		"an end not in its form":          {change: func(c *Calendar) { c.Events[0].End = "11:30" }, says: `"11:30"`},
		"an end before its start":         {change: func(c *Calendar) { c.Events[0].End = "2026-12-14T09:59" }, says: "before it starts"},
		"an all-day end before its start": {change: func(c *Calendar) { c.Events[3].End = "2026-12-07" }, says: "before it starts"},
		"a time on an all-day event":      {change: func(c *Calendar) { c.Events[3].Start = "2026-12-08T09:00" }, says: "not a day"},
		"a day on an event at a time":     {change: func(c *Calendar) { c.Events[0].End = "2026-12-14" }, says: "not a time"},
		"an event wholly before the range": {change: func(c *Calendar) {
			c.Events[4].End = "2026-12-01T00:00"
		}, says: "outside"},
		"an event wholly after the range": {change: func(c *Calendar) {
			c.Events[3].Start, c.Events[3].End = "2027-01-01", "2027-01-02"
		}, says: "outside"},
	} {
		t.Run(name, func(t *testing.T) {
			data := []byte(c.raw)
			if c.change != nil {
				cal := goodCalendar()
				c.change(&cal)
				data = calendarJSON(t, cal)
			}
			err := Check("calendar", data)
			if err == nil {
				t.Fatalf("taken: %s", data)
			}
			if !strings.Contains(err.Error(), c.says) {
				t.Fatalf("refused with %q, which does not say %q", err, c.says)
			}
		})
	}
}

// An event that only touches the range's first moment, or its last day, is
// inside it: it can be drawn.
func TestAnEventTouchingTheRangeIsTaken(t *testing.T) {
	for name, e := range map[string]Event{
		"a moment at the first minute":       {ID: "a", Title: "A", Start: "2026-12-01T00:00", End: "2026-12-01T00:00"},
		"one ending a minute into the range": {ID: "a", Title: "A", Start: "2026-11-30T23:00", End: "2026-12-01T00:01"},
		"one starting on the last evening":   {ID: "a", Title: "A", Start: "2026-12-31T23:59", End: "2027-01-02T10:00"},
		"all-day from before to after":       {ID: "a", Title: "A", Start: "2026-11-01", End: "2027-01-31", AllDay: true},
	} {
		c := Calendar{From: "2026-12-01", To: "2026-12-31", Events: []Event{e}}
		if err := Check("calendar", calendarJSON(t, c)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// What the check takes and the drawing must draw too (its page test, "data
// the check takes ... draws its events"): a now that is empty or null, a place
// that is null, and a year before 100.
func TestTheCheckTakesAnEmptyNowANullPlaceAndAnEarlyYear(t *testing.T) {
	for name, raw := range map[string]string{
		"an empty now":     `{"from":"2026-12-01","to":"2026-12-31","now":"","events":[{"id":"a","title":"A","start":"2026-12-14T10:00","end":"2026-12-14T11:00"}]}`,
		"a now of null":    `{"from":"2026-12-01","to":"2026-12-31","now":null,"events":[{"id":"a","title":"A","start":"2026-12-14T10:00","end":"2026-12-14T11:00"}]}`,
		"a place of null":  `{"from":"2026-12-01","to":"2026-12-31","events":[{"id":"a","title":"A","start":"2026-12-14T10:00","end":"2026-12-14T11:00","place":null}]}`,
		"the year 0050":    `{"from":"0050-12-01","to":"0050-12-31","now":"0050-12-14T09:30","events":[{"id":"a","title":"A","start":"0050-12-14T10:00","end":"0050-12-14T11:00"}]}`,
		"a range of years": `{"from":"0099-12-20","to":"0100-01-10","events":[{"id":"a","title":"A","start":"0100-01-05","end":"0100-01-05","allDay":true}]}`,
	} {
		if err := Check("calendar", []byte(raw)); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}
}

// The example's sample data, as the examples hand it to the drawing, passes.
func TestTheCalendarSamplePasses(t *testing.T) {
	data, err := os.ReadFile("../examples/samples/calendar.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := Check("calendar", data); err != nil {
		t.Fatalf("the sample: %v", err)
	}
}

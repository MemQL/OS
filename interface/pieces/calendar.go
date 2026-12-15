package pieces

import (
	"fmt"
	"regexp"
	"time"
)

// Calendar is the events of a range of days. Times are wall-clock times as
// the flow hands them, with no zone: the page never converts them.
type Calendar struct {
	From   string  `json:"from"`          // the first day, "2026-12-01"
	To     string  `json:"to"`            // the last day, inclusive, at most 42 days after From
	Now    string  `json:"now,omitempty"` // "2026-12-14T09:30": the marker for now, when inside the range
	Events []Event `json:"events"`        // at most 60
}

// Event is one thing on the calendar.
type Event struct {
	ID     string `json:"id"`
	Title  string `json:"title"` // 1 to 60 characters
	Start  string `json:"start"` // "2026-12-14T10:00"; a day, "2026-12-14", when AllDay
	End    string `json:"end"`   // the same form, not before Start; an all-day event's last day, inclusive
	AllDay bool   `json:"allDay,omitempty"`
	Place  string `json:"place,omitempty"` // at most 60 characters
}

// The limits on a calendar.
const (
	maxDays     = 42
	maxEvents   = 60
	maxTitle    = 60
	maxPlace    = 60
	dayMinutes  = 24 * 60
	dayLayout   = "2006-01-02"
	timeLayout  = "2006-01-02T15:04"
	dayExample  = "2026-12-14"
	timeExample = "2026-12-14T10:00"
)

// The forms of a day and of a time, digit for digit: time.Parse alone takes
// an hour of one digit.
var (
	dayForm  = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	timeForm = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}$`)
)

// minutes reads a day, or a time when at is true, as minutes from the first
// day of 1970: a wall-clock time is read as if it were in UTC, so no change
// of clocks moves it.
func minutes(what, s string, at bool) (int64, error) {
	form, layout, kind, like := dayForm, dayLayout, "a day", dayExample
	if at {
		form, layout, kind, like = timeForm, timeLayout, "a time", timeExample
	}
	t, err := time.Parse(layout, s)
	if !form.MatchString(s) || err != nil {
		return 0, fmt.Errorf("%s, %q, is not %s like %s", what, s, kind, like)
	}
	return t.Unix() / 60, nil
}

// checkCalendar reads a calendar's data strictly and holds it to its limits.
func checkCalendar(data []byte) error {
	var c Calendar
	if err := decode(data, &c); err != nil {
		return err
	}
	return c.check()
}

// check holds the calendar to its limits: a range of real days, at most 42
// days long; now, when given, a real time; at most 60 events, each with an
// id of its own, a title and a place of their lengths, a start and an end in
// the event's form (days for an all-day event, times otherwise), the end not
// before the start, and some part of it inside the range, so it can be
// drawn.
func (c Calendar) check() error {
	from, err := minutes("from", c.From, false)
	if err != nil {
		return err
	}
	to, err := minutes("to", c.To, false)
	if err != nil {
		return err
	}
	switch days := (to - from) / dayMinutes; {
	case days < 0:
		return fmt.Errorf("to, %s, is before from, %s", c.To, c.From)
	case days > maxDays:
		return fmt.Errorf("to is %d days after from, want at most %d", days, maxDays)
	}
	if c.Now != "" {
		if _, err := minutes("now", c.Now, true); err != nil {
			return err
		}
	}
	if n := len(c.Events); n > maxEvents {
		return fmt.Errorf("%d events, want at most %d", n, maxEvents)
	}
	ids := map[string]bool{}
	for _, e := range c.Events {
		if !isID(e.ID) {
			return fmt.Errorf("the event id %q is not an id", e.ID)
		}
		if ids[e.ID] {
			return fmt.Errorf("the event id %s is used twice", e.ID)
		}
		ids[e.ID] = true
		what := "the event " + e.ID
		if err := firstError(chars(what+"'s title", e.Title, 1, maxTitle), chars(what+"'s place", e.Place, 0, maxPlace)); err != nil {
			return err
		}
		start, err := minutes(what+"'s start", e.Start, !e.AllDay)
		if err != nil {
			return err
		}
		end, err := minutes(what+"'s end", e.End, !e.AllDay)
		if err != nil {
			return err
		}
		if end < start {
			return fmt.Errorf("%s ends, %s, before it starts, %s", what, e.End, e.Start)
		}
		// Its last minute: an all-day event takes its last day whole, a
		// time's end is not in it, and a moment is its start.
		last := start
		if e.AllDay {
			last = end + dayMinutes - 1
		} else if end > start {
			last = end - 1
		}
		if last < from || start >= to+dayMinutes {
			return fmt.Errorf("%s lies wholly outside %s to %s, so it is never drawn", what, c.From, c.To)
		}
	}
	return nil
}

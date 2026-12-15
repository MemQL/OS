package examples

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/pieces"
	"github.com/MemQL/OS/interface/screen"
)

func calendarKind(t *testing.T) Kind {
	t.Helper()
	k, ok := ByID("calendar")
	if !ok {
		t.Fatal("no kind calendar")
	}
	return k
}

// The calendar kind: its name, group and screen, its ways in order with their
// labels, in All after figures, and not in the welcome's kinds.
func TestCalendarIsAKindOfAllButNotTheWelcomes(t *testing.T) {
	k, ok := ByID("calendar")
	if !ok {
		t.Fatal("no kind calendar")
	}
	if k.Name != "A calendar" || k.Group != "time" || k.Contents.Screen != "example/calendar" || k.Room != "" {
		t.Errorf("calendar is %q, group %q, screen %q, room %q", k.Name, k.Group, k.Contents.Screen, k.Room)
	}
	var ways [][2]string
	for _, w := range k.Ways {
		ways = append(ways, [2]string{w.ID, w.Label})
	}
	want := [][2]string{{"month", "A month"}, {"week", "A week"}, {"agenda", "An agenda"}, {"line", "A timeline"}}
	if !slices.Equal(ways, want) {
		t.Errorf("ways %v, want %v", ways, want)
	}
	var ids []string
	for _, k := range All() {
		ids = append(ids, k.ID)
	}
	if at := slices.Index(ids, "calendar"); at < 0 || at < slices.Index(ids, "figures") {
		t.Errorf("All is %v: calendar is not in it after figures", ids)
	}
	for _, k := range Kinds() {
		if k.ID == "calendar" {
			t.Error("the welcome offers calendar before its own task joins it")
		}
	}
	if _, ok := Known()["calendar"]; ok {
		t.Error("the taste knows calendar")
	}
}

// Each way is the starter top-bar with only calendar changed: it passes the
// checks, and the ways differ from each other in that option alone.
func TestCalendarWaysAreTheTopBarWithOnlyCalendarChanged(t *testing.T) {
	k := calendarKind(t)
	shape := k.Contents.Shape()
	i := slices.IndexFunc(generate.Starters(shape), func(m generate.Made) bool { return m.Origin.Choices["name"] == "top-bar" })
	if i < 0 {
		t.Fatal("no starter top-bar for calendar")
	}
	starter := generate.Starters(shape)[i].Arrangement
	ids := map[string]string{}
	for _, w := range k.Ways {
		if err := screen.Check(w.Arrangement, shape); err != nil {
			t.Errorf("%s: %v", w.ID, err)
		}
		if other, ok := ids[w.Arrangement.ID()]; ok {
			t.Errorf("ways %s and %s are one arrangement", other, w.ID)
		}
		ids[w.Arrangement.ID()] = w.ID
		if got, _ := w.Arrangement.Options.Get("calendar"); got != w.ID {
			t.Errorf("way %s draws the calendar as %q", w.ID, got)
		}
		if w.Arrangement.Frame != starter.Frame {
			t.Errorf("way %s: frame %s, want the starter's %s", w.ID, w.Arrangement.Frame, starter.Frame)
		}
		for _, o := range screen.AllOptions {
			if o.Name == "calendar" {
				continue
			}
			got, _ := w.Arrangement.Options.Get(o.Name)
			was, _ := starter.Options.Get(o.Name)
			if got != was {
				t.Errorf("way %s: option %s is %q, the starter's %q", w.ID, o.Name, got, was)
			}
		}
	}
}

// The example's data is checked as the catalogue is built: data the check
// refuses stops the start.
func TestCalendarDataIsCheckedAtStart(t *testing.T) {
	d := drafts()
	i := slices.IndexFunc(d, func(d draft) bool { return d.kind.ID == "calendar" })
	if i < 0 {
		t.Fatal("no draft calendar")
	}
	if got := build(d); len(got) != len(d) {
		t.Fatalf("the drafts build %d kinds", len(got))
	}
	d[i].kind.State.Pieces = map[string]json.RawMessage{"calendar": json.RawMessage(`{"from":"2026-12-02","to":"2026-12-01","events":[]}`)}
	defer func() {
		if msg, _ := recover().(string); !strings.Contains(msg, `kind "calendar": the data for calendar`) {
			t.Fatalf("build panicked with %q", msg)
		}
	}()
	build(d)
}

// The example, as the page is handed it, is at most 16 KiB of JSON.
func TestCalendarExampleIsAtMost16KiB(t *testing.T) {
	k := calendarKind(t)
	raw, err := json.Marshal(k)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 16*1024 {
		t.Fatalf("the calendar example is %d bytes as JSON, over 16 KiB", len(raw))
	}
	t.Logf("the calendar example is %d bytes as JSON", len(raw))
}

// The contents hold the words the kind needs and the step's piece; the
// sample is one month with now at 09:30 on a working day in its middle, and
// holds what each way shows: two events at once on the day of now, a day of
// four, an all-day event, one over three days, places on some. It holds at
// most 12 events, so the timeline draws them, and no title or place names a
// year.
func TestCalendarSampleAgrees(t *testing.T) {
	k := calendarKind(t)
	for _, w := range screen.PieceWords[screen.RoleCalendar] {
		if k.Contents.Words[w] == "" {
			t.Errorf("the contents lack the word %s", w)
		}
	}
	step := k.Contents.Steps[0]
	if step.Calendar == nil || step.Title != "Schedule" || step.Lead == "" || k.State.Step != step.ID {
		t.Fatalf("the step %+v, the state at %q", step, k.State.Step)
	}
	var c pieces.Calendar
	if err := json.Unmarshal(k.State.Pieces["calendar"], &c); err != nil {
		t.Fatal(err)
	}
	day := func(s string) time.Time {
		d, err := time.Parse("2006-01-02", s[:10])
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	from, to, now := day(c.From), day(c.To), day(c.Now)
	if from.Day() != 1 || to.AddDate(0, 0, 1).Day() != 1 || from.Month() != to.Month() {
		t.Errorf("the range is %s to %s, want one whole month", c.From, c.To)
	}
	if !strings.HasSuffix(c.Now, "T09:30") || now.Weekday() == time.Saturday || now.Weekday() == time.Sunday || now.Day() < 8 || now.Day() > 23 {
		t.Errorf("now is %s, want 09:30 on a working day in the middle of the month", c.Now)
	}
	if n := len(c.Events); n < 10 || n > 12 {
		t.Errorf("%d events, want 10 to 12: the timeline draws at most 12", n)
	}
	perDay := map[string]int{}
	allDay, threeDays, places := 0, 0, 0
	var onNow []pieces.Event
	year := regexp.MustCompile(`\b(19|20)[0-9]{2}\b`)
	for _, e := range c.Events {
		if year.MatchString(e.Title) || year.MatchString(e.Place) {
			t.Errorf("the event %s names a year", e.ID)
		}
		if e.Place != "" {
			places++
		}
		if e.AllDay {
			allDay++
			if day(e.End).Sub(day(e.Start)) == 48*time.Hour {
				threeDays++
			}
			continue
		}
		perDay[e.Start[:10]]++
		if e.Start[:10] == c.Now[:10] {
			onNow = append(onNow, e)
		}
	}
	overlap := false
	for i, a := range onNow {
		for _, b := range onNow[i+1:] {
			overlap = overlap || (a.Start < b.End && b.Start < a.End)
		}
	}
	if len(onNow) < 2 || !overlap {
		t.Errorf("the day of now holds %d events at times, want two that overlap", len(onNow))
	}
	four := false
	for _, n := range perDay {
		four = four || n == 4
	}
	if !four || allDay < 2 || threeDays != 1 || places < 3 {
		t.Errorf("a day of four %v, all-day events %d, over three days %d, with a place %d", four, allDay, threeDays, places)
	}
}

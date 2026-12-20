package health

import (
	"testing"
	"time"
)

func TestCoverageExplainsMissingComparison(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 35, 0, 0, time.UTC)
	hours := map[time.Time]Hour{}
	for i := 0; i < 48; i++ {
		h := Hour{}
		h.Add(200, 1, time.Millisecond)
		h.Classified = h.Requests
		hours[now.Truncate(time.Hour).Add(-time.Duration(i)*time.Hour)] = h
	}
	good, _ := Report(hours, now, "requests")
	if w := good.Periods[0]; w.Sampling != nil || len(w.Series[0].Before) != 24 {
		t.Fatal("complete comparison should show dates")
	}
	degraded := now.Truncate(time.Hour).Add(-26 * time.Hour)
	hours[degraded] = Hour{Requests: 1}
	for _, m := range []string{"bots", "latency"} {
		s, _ := Report(hours, now, m)
		w := s.Periods[0]
		if w.Sampling == nil || *w.Sampling != (Sampling{"hour", 24, 24, 23, 24}) || w.Series[0].Before != nil {
			t.Fatalf("incomplete %s coverage %+v", m, w.Sampling)
		}
	}
	delete(hours, now.Truncate(time.Hour))
	s, _ := Report(hours, now, "requests")
	if c := s.Periods[0].Sampling; c == nil || *c != (Sampling{"hour", 23, 24, 24, 24}) {
		t.Fatalf("hourly coverage %+v", c)
	}
	if c := s.Periods[1].Sampling; c == nil || *c != (Sampling{"hour", 47, 157, 0, 168}) {
		t.Fatalf("calendar coverage %+v", c)
	}
}

func TestVisitorCoverageUsesOnlyMeasuredBuckets(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 35, 0, 0, time.UTC)
	rows := []View{{At: now.AddDate(0, 0, -9), Visitor: "sample"}, {At: now.AddDate(0, 0, -3), Visitor: "sample"}, {At: now, Visitor: "sample"}, {At: now, Visitor: "second"}}
	s, err := AudienceReport(rows, now, "visitors")
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []Sampling{{"hour", 1, 24, 0, 24}, {"day", 2, 7, 1, 7}, {"day", 3, 30, 0, 30}, {"day", 3, 90, 0, 90}, {"month", 1, 13, 0, 13}} {
		w := s.Periods[i]
		if w.Sampling == nil || *w.Sampling != want || w.Series[0].Before != nil {
			t.Fatalf("%s sampling %+v", w.ID, w.Sampling)
		}
	}
}

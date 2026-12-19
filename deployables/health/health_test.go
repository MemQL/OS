package health

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/MemQL/OS/interface/pieces"
)

func TestRollup(t *testing.T) {
	at := time.Date(2026, 11, 7, 15, 30, 0, 0, time.UTC)
	var h Hour
	h.Add(200, 42, 5*time.Millisecond)
	h.Add(404, 4, time.Millisecond)
	h.Add(503, 1, 100*time.Millisecond)
	if h.Requests != 3 || h.Errors != 1 || h.Missing != 1 || h.Bytes != 47 {
		t.Fatal(h)
	}
	for _, key := range []string{"requests", "errors", "latency", "bytes", "missing"} {
		f, err := Report(map[time.Time]Hour{at.Truncate(time.Hour): h}, at, key)
		if err != nil {
			t.Fatal(err)
		}
		var periods []pieces.Period
		for _, w := range f.Periods {
			b, _ := json.Marshal(map[string]any{"id": w.ID, "counters": w.Counters, "series": w.Series})
			var period pieces.Period
			if err := json.Unmarshal(b, &period); err != nil {
				t.Fatal(err)
			}
			periods = append(periods, period)
		}
		data, err := json.Marshal(pieces.Figures{Periods: periods})
		if err != nil {
			t.Fatal(err)
		}
		if err = pieces.Check("figures", data); err != nil {
			t.Fatal(err)
		}
		for i, n := range []int{24, 7, 30, 90, 13} {
			series := f.Periods[i].Series[0]
			if len(series.Points) != n || series.Points[0].Value != nil || series.Points[n-1].Value == nil {
				t.Fatalf("gaps or points for %s", key)
			}
		}
	}
	if _, err := Report(nil, at, "sales"); err == nil {
		t.Fatal("sales")
	}
}
func TestRetrySavesCumulativeSnapshot(t *testing.T) {
	now := time.Now().UTC()
	var attempts []int64
	c := New(func(ctx context.Context, k Key, h Hour) error {
		attempts = append(attempts, h.Requests)
		if len(attempts) == 1 {
			return errors.New("offline")
		}
		return nil
	})
	c.Observe("a", "s", 200, 1, 0)
	c.flush(context.Background(), now)
	c.Observe("a", "s", 200, 2, 0)
	c.flush(context.Background(), now)
	c.flush(context.Background(), now)
	if len(attempts) != 2 || attempts[0] != 1 || attempts[1] != 2 {
		t.Fatal(attempts)
	}
}

func TestLatencyCeilingAndObservedZero(t *testing.T) {
	var h Hour
	if h.value("errors") != nil {
		t.Fatal("missing hour read as zero")
	}
	h.Add(200, 1, time.Millisecond+time.Microsecond)
	if *h.value("median") != 2 || *h.value("errors") != 0 {
		t.Fatal("duration underestimated or observed zero missing")
	}
}

func TestComparisonRequiresCoverage(t *testing.T) {
	now := time.Date(2026, 12, 3, 2, 0, 0, 0, time.UTC)
	hours := map[time.Time]Hour{}
	for i := 0; i < 48; i++ {
		hours[now.Add(-time.Duration(i)*time.Hour)] = Hour{Requests: 1}
	}
	f, _ := Report(hours, now, "requests")
	if p := f.Periods[0]; p.Counters[0].Before == nil || *p.Counters[0].Before != 24 || len(p.Series[0].Before) != 24 {
		t.Fatal("no comparison")
	}
	delete(hours, now.Add(-40*time.Hour))
	f, _ = Report(hours, now, "requests")
	if p := f.Periods[0]; p.Counters[0].Before != nil || p.Series[0].Before != nil {
		t.Fatal("invented prior period")
	}
}

func TestBotHealthPreservesUnknownHistory(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Hour)
	old := Hour{Requests: 3}
	current := Hour{Requests: 5, Classified: 5, Bots: 2}
	if old.value("bots") != nil || current.value("bots") == nil || *current.value("bots") != 2 {
		t.Fatal("classification coverage")
	}
	f, err := Report(map[time.Time]Hour{now: current, now.Add(-time.Hour): old}, now, "bots")
	if err != nil || f.Periods[0].Counters[0].Value != nil || f.Periods[0].Series[0].Points[22].Value != nil || *f.Periods[0].Series[0].Points[23].Value != 2 {
		t.Fatal("invented bot history")
	}
}

func TestAnnualComparisonAndMissingLatency(t *testing.T) {
	now := time.Date(2024, 2, 29, 14, 0, 0, 0, time.UTC)
	hours := map[time.Time]Hour{}
	var h Hour
	h.Add(200, 30, time.Millisecond)
	for at := now.AddDate(-2, 0, -3); !at.After(now); at = at.Add(time.Hour) {
		hours[at] = h
	}
	s, _ := Report(hours, now, "requests")
	w := s.Periods[4]
	if len(w.Series[0].Before) != 13 || w.Series[0].Before[12].At != "Feb 2023" || w.Counters[0].Before == nil {
		t.Fatal("missing annual comparison")
	}
	hours[now.Add(-33*time.Hour)] = Hour{Requests: 2}
	s, _ = Report(hours, now, "latency")
	if s.Periods[0].Series[0].Before != nil {
		t.Fatal("incomplete latency history compared")
	}
}

func TestDashboardObservations(t *testing.T) {
	now := time.Date(2026, 12, 20, 11, 33, 0, 0, time.UTC)
	hours := map[time.Time]Hour{}
	for i := 0; i < 48; i++ {
		var h Hour
		h.Add(200, 2, 5*time.Millisecond)
		if i != 31 {
			h.Classified = 1
		}
		hours[now.Truncate(time.Hour).Add(-time.Duration(i)*time.Hour)] = h
	}
	f, err := Report(hours, now, "requests")
	if err != nil {
		t.Fatal(err)
	}
	day := f.Periods[0]
	if len(day.Counters) != 7 || len(day.Series) != 1 {
		t.Fatal("want all tiles and only requested line")
	}
	want := map[string]float64{"requests": 24, "errors": 0, "missing": 0, "median": 8, "p95": 8, "bytes": 48, "bots": 0}
	for _, c := range day.Counters {
		v, ok := want[c.ID]
		if !ok || c.Value == nil || *c.Value != v || (c.ID == "bots") != (c.Before == nil) {
			t.Fatal(c.ID)
		}
		delete(want, c.ID)
	}
	raw, _ := json.Marshal(day)
	var window struct{ Start, Through, PreviousStart, PreviousEnd string }
	json.Unmarshal(raw, &window)
	if window.Start != "2026-12-19T12:00:00Z" || window.Through != "2026-12-20T11:33:00Z" || window.PreviousStart != "2026-12-18T12:00:00Z" || window.PreviousEnd != "2026-12-19T11:59:59Z" {
		t.Fatal(window)
	}
	if f.Periods[1].Counters[0].Before != nil {
		t.Fatal("partial week compared")
	}
}

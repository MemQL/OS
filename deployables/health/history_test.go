package health

import (
	"math"
	"testing"
	"time"
)

func TestArchiveCoverage(t *testing.T) {
	end := time.Date(2025, 3, 3, 0, 0, 0, 0, time.UTC)
	days := map[time.Time]archiveDay{}
	for i := 0; i < 70; i++ {
		d := archiveDay{requests: 10, bytes: 420, known: i < 40, visitors: 4, visits: 5, views: 7, bounces: 2}
		d.hist[4] = 10
		if i == 0 {
			d.views = 22
			d.visits = 10
			d.bounces = 1
			d.hist[4] = 0
			d.hist[8] = 10
		}
		days[end.AddDate(0, 0, -i)] = d
	}
	for _, m := range []string{"requests", "errors", "missing", "bytes", "bots", "latency", "visitors", "visits", "views", "depth", "bounce"} {
		f, err := archiveReport(days, end, m)
		if err != nil || len(f.Periods) != 3 {
			t.Fatalf("%s: %v", m, err)
		}
		w := f.Periods[0]
		if w.ID != "week" || w.Start != "2025-02-25T00:00:00Z" || w.Through != "2025-03-03T23:59:59Z" || w.PreviousStart != "2025-02-18T00:00:00Z" || w.PreviousEnd != "2025-02-24T23:59:59Z" || len(w.Series[0].Before) != 7 || w.Counters[0].Before == nil {
			t.Fatalf("%s bad comparison", m)
		}
		if (f.Periods[1].PreviousStart == "") != AudienceMetric(m) || f.Periods[2].PreviousStart != "" || f.Periods[2].Series[0].Points[0].Value != nil {
			t.Fatal("missing data compared or zero-filled", m)
		}
		if m == "depth" && *w.Counters[0].Value != 1.6 || m == "bounce" && *w.Counters[0].Value != 32.5 {
			t.Fatal("ratios must be weighted")
		}
		if m == "latency" && (len(w.Series) != 2 || math.Abs(*w.Series[1].Points[0].Value-math.Exp2(.95/4)) > 1e-6 || *w.Series[1].Points[6].Value < 2 || *w.Counters[1].Value < 2) {
			t.Fatal("incorrect merged histogram")
		}
		if m == "errors" && *w.Counters[0].Before != 0 {
			t.Fatal("lost real zero")
		}
	}
	delete(days, end.AddDate(0, 0, -10))
	f, _ := archiveReport(days, end, "visits")
	if w := f.Periods[0]; w.PreviousStart != "" || w.Series[0].Before != nil || w.Counters[0].Before != nil {
		t.Fatal("incomplete previous period")
	}
	if _, err := archiveReport(days, end, "cookies"); err == nil {
		t.Fatal("unknown metric")
	}
}

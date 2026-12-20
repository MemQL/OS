package health

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestConsentedReport(t *testing.T) {
	now := time.Date(2026, 12, 19, 11, 45, 0, 0, time.UTC)
	a := View{At: now.Add(-61 * time.Minute), Visitor: "a", Page: "/", Device: "Desktop", Source: "Direct"}
	b := a
	b.At = a.At.Add(30 * time.Minute)
	b.Page = "/products/one"
	c := a
	c.At = now
	c.Page = "/"
	d := a
	d.At = now
	d.Visitor = "b"
	f := audienceReport([]View{a, b, c, d}, now, "visitors")
	day := f.Periods[0]
	for i, v := range []float64{2, 3, 4, 1.3, 66.7} {
		if day.Counters[i].Value == nil || *day.Counters[i].Value != v {
			t.Fatalf("metric %d", i)
		}
	}
	if day.Series[0].Points[0].Value != nil || len(day.Ranks["pages"]) != 2 || day.Ranks["pages"][0].Count != 3 {
		t.Fatal("missing intervals or rank")
	}
	top := day.Ranks["pages"][0]
	if len(top.Trend) != 24 || top.Trend[22] != 1 || top.Trend[23] != 2 || day.Ranks["devices"][0].Trend[23] != 1 || day.Ranks["sources"][0].Trend[23] != 2 {
		t.Fatal("rank trend must use its own counting rule")
	}
	buf, _ := json.Marshal(f)
	if strings.Contains(string(buf), "visitorId") {
		t.Fatal("identifier in response")
	}
}
func TestRejectPrivateMeasurements(t *testing.T) {
	a := View{Visitor: strings.Repeat("a", 32), Event: strings.Repeat("b", 32), Page: "/", Device: "Desktop", Browser: "Other", OS: "Other", Source: "Direct"}
	if !a.valid() {
		t.Fatal("public page rejected")
	}
	for _, s := range []string{"/?email=name", "/_memql/test", "/account", "/pages/x?a=1", "/reviews/write", "/products/name@person.test", "/pages/../../private"} {
		a.Page = s
		if a.valid() {
			t.Fatal("private page")
		}
	}
}

func TestVisitorPeriodComparison(t *testing.T) {
	now := time.Date(2026, 12, 19, 19, 0, 0, 0, time.UTC)
	rows := []View{}
	for i := 48; i >= 0; i-- {
		rows = append(rows, View{At: now.Add(-time.Duration(i) * time.Hour), Visitor: "one", Page: "/"})
	}
	data, err := AudienceReport(rows, now, "views")
	if err != nil {
		t.Fatal(err)
	}
	current := data.Periods[0]
	if current.Counters[2].Before == nil || *current.Counters[2].Before != 24 || len(current.Series[0].Before) != 24 {
		t.Fatal("missing comparable day")
	}
	if data.Periods[1].Counters[2].Before != nil {
		t.Fatal("incomplete week")
	}
	if _, err = AudienceReport(rows, now, "sales"); err == nil {
		t.Fatal("unsupported metric")
	}
}

func TestAudienceTailRemainsInTotals(t *testing.T) {
	v := observationBins{}
	for i := 0; i < 105; i++ {
		v.add("/"+strings.Repeat("a", i), i%2)
	}
	ranked := rank(v, 2)
	if len(ranked) != 100 || ranked[99].Label != "Other pages" || ranked[99].Count != 6 || ranked[99].Trend[1] != 3 {
		t.Fatal("dropped long tail")
	}
}

func TestRankComparisonTracksLabelsAcrossPeriods(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	var rows []View
	for i := 48; i >= 0; i-- {
		v := View{At: now.Add(-time.Duration(i) * time.Hour), Visitor: "a", Page: "/cart"}
		if i >= 24 && i%2 == 0 {
			v.Page = "/"
		}
		rows = append(rows, v)
	}
	data, err := AudienceReport(rows, now, "views")
	if err != nil {
		t.Fatal(err)
	}
	page := data.Periods[0].Ranks["pages"][0]
	if page.Label != "/cart" || len(page.Before) != 24 || page.Before[0] != 1 || page.Before[1] != 0 {
		t.Fatalf("wrong prior path %+v", page)
	}
	if len(data.Periods[1].Ranks["pages"][0].Before) != 0 {
		t.Fatal("partial period")
	}
}

func TestEveryPublicPageIsReachableAndDriftRestarts(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	var rows []View
	for i := 0; i < 224; i++ {
		rows = append(rows, View{At: now, Visitor: "a", Page: fmt.Sprintf("/pages/a-%03d", i)})
	}
	seen := map[string]bool{}
	after := ""
	for _, want := range []int{0, 99, 198} {
		report, err := audiencePage(rows, now, "views", after)
		if err != nil {
			t.Fatal(err)
		}
		w := report.Periods[0]
		if w.PageStart != want || w.PageTotal != 224 || len(w.Ranks["pages"]) > 100 || report.Periods[1].PageStart != 0 || *w.Counters[2].Value != 224 {
			t.Fatalf("wrong page %d", want)
		}
		for _, r := range w.Ranks["pages"] {
			if r.Label == "Other pages" {
				continue
			}
			if seen[r.Label] || len(r.Trend) != 24 || r.Count != 1 {
				t.Fatalf("bad rank %+v", r)
			}
			seen[r.Label] = true
		}
		after = w.NextPages
	}
	if after != "" || len(seen) != 224 {
		t.Fatalf("got %d", len(seen))
	}
	first, _ := AudienceReport(rows, now, "views")
	cursor := first.Periods[0].NextPages
	if cursor == "" {
		t.Fatal("missing continuation")
	}
	rows = append(rows, rows[len(rows)-1])
	changed, err := audiencePage(rows, now, "views", cursor)
	if err != nil || changed.Periods[0].PageStart != 0 || changed.Periods[0].Ranks["pages"][0].Label != "/pages/a-223" {
		t.Fatal("failed to refresh moved ranks")
	}
	for _, invalid := range []string{"day.-1.f", strings.Repeat("a", 150), "secret", "day.999999999999999999999999999.0000000000000000"} {
		if _, err := audiencePage(rows, now, "views", invalid); err == nil {
			t.Fatal("accepted invalid continuation")
		}
	}
}

func TestComparableYearAndEarlierDailyTraffic(t *testing.T) {
	now := time.Date(2026, 12, 19, 19, 30, 0, 0, time.UTC)
	var rows []View
	for at := now.AddDate(-2, 0, -3); !at.After(now); at = at.AddDate(0, 0, 1) {
		rows = append(rows, View{At: at, Visitor: "one", Page: "/"})
	}
	data, err := AudienceReport(rows, now, "visits")
	if err != nil || len(data.Periods[4].Series[0].Before) != 13 || len(data.Periods[4].Ranks["pages"][0].Before) != 13 {
		t.Fatal("missing comparable year")
	}
	data, err = AudienceReport(rows[len(rows)-14:], now, "visits")
	if err != nil || len(data.Periods[1].Series[0].Before) != 7 {
		t.Fatal("14 observed dates must allow two 7-day windows")
	}
}

func TestVisitorRanksDoNotConfuseViewsOrVisitsWithPeople(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 12, 0, 0, time.UTC)
	var rows []View
	for i := 0; i < 3; i++ {
		rows = append(rows, View{At: now.Add(time.Duration(i-3) * time.Hour), Page: "/cart", Visitor: "returning", Source: "Direct"})
	}
	for _, who := range []string{"one", "two"} {
		rows = append(rows, View{At: now, Page: "/", Visitor: who, Source: "Google"})
	}
	data, err := AudienceReport(rows, now, "visitors")
	if err != nil {
		t.Fatal(err)
	}
	d := data.Periods[0].Ranks
	for dim, label := range map[string]string{"page-visitors": "/", "source-visitors": "Google"} {
		if len(d[dim]) != 2 || d[dim][0].Label != label || d[dim][0].Count != 2 || d[dim][1].Count != 1 || d[dim][1].Trend[20] != 1 {
			t.Fatal(dim)
		}
	}
	if d["pages"][0].Count != 3 || d["sources"][0].Count != 3 {
		t.Fatal("lost existing units")
	}
}

func TestVisitorPageContinuationIsIndependent(t *testing.T) {
	now := time.Date(2026, 12, 19, 11, 0, 0, 0, time.UTC)
	var rows []View
	for i := 0; i < 120; i++ {
		rows = append(rows, View{At: now, Visitor: "one", Page: fmt.Sprintf("/products/p%03d", i)})
	}
	s, err := audiencePage(rows, now, "visitors", "")
	if err != nil {
		t.Fatal(err)
	}
	for dimension, expected := range map[string]int{"pages": 21, "page-visitors": 1} {
		other := s.Periods[0].Ranks[dimension][99]
		if other.Label != "Other pages" || other.Count != expected || other.Trend[len(other.Trend)-1] != expected {
			t.Errorf("%s tail = %+v, want %d", dimension, other, expected)
		}
	}
	page := s.Periods[0].VisitorPages
	if page == nil || page.NextPages == "" {
		t.Fatal("no continuation")
	}
	s, err = audiencePage(rows, now, "visitors", page.NextPages)
	if err != nil || s.Periods[0].PageStart != 0 || s.Periods[0].VisitorPages.PageStart != 99 || len(s.Periods[0].Ranks["page-visitors"]) != 21 {
		t.Fatal("wrong cursor scope")
	}
}

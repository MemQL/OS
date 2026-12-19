package health

import (
	"encoding/json"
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

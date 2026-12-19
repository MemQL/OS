package health

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestTrustedCountry(t *testing.T) {
	r := httptest.NewRequest("POST", "https://shop.test", nil)
	r.RemoteAddr = "192.0.2.10:443"
	r.Header.Set("X-MemQL-Visitor-Country", "US")
	r.Header.Set("X-Forwarded-For", "192.0.2.1")
	if (Store{}).country(r) != "" {
		t.Fatal("unconfigured header accepted")
	}
	var s Store
	if err := s.TrustCountryProxies("0.0.0.0/0"); err == nil {
		t.Fatal("all peers")
	}
	if err := s.TrustCountryProxies("192.0.2.1/32,2001:db8::1/128"); err != nil {
		t.Fatal(err)
	}
	if s.country(r) != "" {
		t.Fatal("accepted forwarded peer")
	}
	r.RemoteAddr = "[2001:db8::1]:442"
	if s.country(r) != "US" {
		t.Fatal("trusted country lost")
	}
	r.Header.Add("X-MemQL-Visitor-Country", "GB")
	if s.country(r) != "" {
		t.Fatal("ambiguous header")
	}
	r.Header.Set("X-MemQL-Visitor-Country", "ZZ")
	if s.country(r) != "" {
		t.Fatal("unknown country")
	}
	now := time.Now().UTC().Truncate(24 * time.Hour).Add(4 * time.Hour)
	rows := []View{{At: now.Add(-time.Hour), Visitor: "a", Country: "US"}, {At: now, Visitor: "a", Country: "GB"}, {At: now, Visitor: "b"}}
	data, err := AudienceReport(rows, now, "views")
	ranks := data.Periods[0].Ranks["countries"]
	if err != nil || len(ranks) != 1 || ranks[0].Label != "US" || ranks[0].Count != 1 {
		t.Fatal("count first observation per visitor and leave unknown absent")
	}
}

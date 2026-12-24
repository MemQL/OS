//go:build live

package live

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/deployables/health"
	"github.com/MemQL/OS/discovery/offeredtest"
	"github.com/uptrace/bun/driver/pgdriver"
)

func TestRequestHealthLive(t *testing.T) {
	if os.Getenv("LIVE_SITES_HTTP") == "" {
		t.Fatal("requires disposable nodes")
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	db.SetMaxOpenConns(1)
	schema, err := os.ReadFile("deployables/health/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err = db.ExecContext(ctx, strings.Replace(string(schema), "CREATE TABLE IF NOT EXISTS", "CREATE TEMP TABLE", 1)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	k := health.Key{Account: "self", Site: "sample", At: now.Truncate(time.Hour)}
	s := health.Store{DB: db, Writer: "a"}
	h := health.Hour{Updated: now}
	h.Add(200, 23, time.Millisecond)
	for _, writer := range []string{"a", "a", "b"} {
		s.Writer = writer
		if err := s.Save(ctx, k, h); err != nil {
			t.Fatal(err)
		}
	}
	h.Add(404, 12, 5*time.Millisecond)
	if err = s.Save(ctx, k, h); err != nil {
		t.Fatal(err)
	}
	data, err := s.Read(ctx, "self", "sample", "requests")
	if err != nil {
		t.Fatal(err)
	}
	f := data["summary"].(health.Summary)
	if n := f.Periods[0].Counters[0].Value; n == nil || *n != 3 {
		t.Fatal("replay or concurrent writer counted incorrectly")
	}
	for _, scope := range [][2]string{{"other", "sample"}, {"self", "other"}} {
		data, err = s.Read(ctx, scope[0], scope[1], "requests")
		if err != nil || data["summary"] != nil {
			t.Fatal("unrelated request data")
		}
	}
}

func TestRequestHealthCutoverLive(t *testing.T) {
	if os.Getenv("LIVE_SITES_HTTP") == "" {
		t.Fatal("requires disposable nodes")
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	schema, err := os.ReadFile("deployables/health/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, strings.Replace(string(schema), "CREATE TABLE IF NOT EXISTS", "CREATE TEMP TABLE", 1)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	k := health.Key{Account: "self", Site: "shop", At: now.Truncate(time.Hour).Add(-time.Hour)}
	h := health.Hour{Updated: k.At}
	h.Add(200, 10, time.Millisecond)
	s := health.Store{DB: db, Writer: "a"}
	if err := s.Save(ctx, k, h); err != nil {
		t.Fatal(err)
	}
	s.Writer = "ingress-v1"
	h.Add(404, 1, time.Millisecond)
	for i := 0; i < 2; i++ {
		if err := s.Save(ctx, k, h); err != nil {
			t.Fatal(err)
		}
	}
	s.Writer = "z"
	if err := s.Save(ctx, k, h); err != nil {
		t.Fatal(err)
	}
	k.At = now.Truncate(time.Hour)
	h.Updated = now
	if err := s.Save(ctx, k, h); err != nil {
		t.Fatal(err)
	}
	result, err := s.Read(ctx, "self", "shop", "requests")
	if err != nil {
		t.Fatal(err)
	}
	f := result["summary"].(health.Summary)
	if n := f.Periods[0].Counters[0].Value; n == nil || *n != 4 {
		t.Fatal("ingress history overlaps live writers")
	}
}

func TestAudienceLive(t *testing.T) {
	if os.Getenv("LIVE_SITES_HTTP") == "" {
		t.Fatal("requires disposable nodes")
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	db.SetMaxOpenConns(1)
	schema, err := os.ReadFile("deployables/health/audience.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, strings.Replace(string(schema), "CREATE TABLE IF NOT EXISTS", "CREATE TEMP TABLE", 1)); err != nil {
		t.Fatal(err)
	}
	s := health.Store{DB: db}
	if err := s.TrustCountryProxies("192.0.2.1/32"); err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{"https://unrelated.test", "https://shop.test", "https://shop.test"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "https://shop.test/_memql/audience", strings.NewReader(`{"visitor":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","event":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","page":"/","source":"Direct","device":"Desktop","browser":"Chrome","os":"Other"}`))
		req.RemoteAddr = "192.0.2.1:443"
		req.Header.Set("X-MemQL-Visitor-Country", "CA")
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		s.CollectAudience(w, req, "a", "one")
		if origin == "https://shop.test" && w.Code != 204 || origin != "https://shop.test" && w.Code != 404 {
			t.Fatal("origin or write", w.Code)
		}
	}
	data, err := s.ReadAudience(ctx, "a", "one", "visits")
	if err != nil {
		t.Fatal(err)
	}
	if n := data["summary"].(health.Summary).Periods[0].Counters[2].Value; n == nil || *n != 1 {
		t.Fatal("duplicate event")
	}
	if ranks := data["summary"].(health.Summary).Periods[0].Ranks["countries"]; len(ranks) != 1 || ranks[0].Label != "CA" || ranks[0].Count != 1 {
		t.Fatal("missing trusted country")
	}
	for _, scope := range [][2]string{{"b", "one"}, {"a", "other"}} {
		d, err := s.ReadAudience(ctx, scope[0], scope[1], "views")
		if err != nil || d["summary"] != nil {
			t.Fatal("scope")
		}
	}

	// A continuation can reveal only the authorized site's next page.
	if _, err := db.ExecContext(ctx, `INSERT INTO deployables_audience
 (account_id,site_id,at,visitor,event,page,source,device,browser,os)
 SELECT 'a','one',now(),'v',n::text,'/pages/p-'||n::text,'Direct','Mobile','Safari','iOS'
 FROM generate_series(1,113) n`); err != nil {
		t.Fatal(err)
	}
	d, err := s.ReadAudience(ctx, "a", "one", "views")
	if err != nil {
		t.Fatal(err)
	}
	first := d["summary"].(health.Summary).Periods[0]
	if first.NextPages == "" || first.PageTotal != 114 {
		t.Fatal("no continuation")
	}
	d, err = s.ReadAudiencePage(ctx, "a", "one", "views", first.NextPages)
	if err != nil {
		t.Fatal(err)
	}
	tail := d["summary"].(health.Summary).Periods[0]
	if tail.PageStart != 99 || len(tail.Ranks["pages"]) != 15 || tail.NextPages != "" {
		t.Fatal("missing tail")
	}
	for _, scope := range [][2]string{{"b", "one"}, {"a", "other"}} {
		d, err := s.ReadAudiencePage(ctx, scope[0], scope[1], "views", first.NextPages)
		if err != nil || d["summary"] != nil {
			t.Fatal("continuation crossed scope")
		}
	}
}

func TestAudienceOverviewLive(t *testing.T) {
	if os.Getenv("LIVE_SITES_HTTP") == "" {
		t.Fatal("requires isolated nodes")
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, "CREATE TEMP TABLE deployables_audience(account_id text, site_id text, at timestamptz, visitor text, event text, page text, source text, device text, browser text, os text, country text)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO deployables_audience SELECT a,s,now(), 'same','one','/','Direct','Mobile','Safari','iOS','' FROM (values ('a','first'),('a','second'),('a','hidden'),('b','first')) AS sites(a,s)`); err != nil {
		t.Fatal(err)
	}
	store := health.Store{DB: db}
	data, err := store.ReadOverview(ctx, "a", []string{"first", "second"}, "visitors")
	if err != nil {
		t.Fatal(err)
	}
	day := data["summary"].(health.Summary).Periods[0]
	if len(day.Counters) != 3 || *day.Counters[0].Value != 2 || len(day.Ranks["sites"]) != 2 || len(day.Ranks["pages"]) != 0 {
		t.Fatal("scope or counters")
	}
	if _, err = store.ReadOverview(ctx, "a", nil, "visitors"); err == nil {
		t.Fatal("missing scope")
	}
}

func TestHistoryLive(t *testing.T) {
	if os.Getenv("LIVE_SITES_HTTP") == "" {
		t.Fatal("requires disposable nodes")
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	db.SetMaxOpenConns(1)
	schema, err := os.ReadFile("deployables/health/history.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err = db.ExecContext(ctx, strings.Replace(string(schema), "CREATE TABLE IF NOT EXISTS", "CREATE TEMP TABLE", 1)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO deployables_history
 SELECT 'a','one',current_date-i,64,0,0,123,0,array_fill(1::bigint,ARRAY[64]),4,5,6,2 FROM generate_series(1,14) i`); err != nil {
		t.Fatal(err)
	}
	var last string
	if err = db.QueryRowContext(ctx, "SELECT to_char(max(day), 'DD Mon YYYY') FROM deployables_history").Scan(&last); err != nil {
		t.Fatal(err)
	}
	offeredtest.Says(t, "deployableHealth.read", "updated", "or the last day of imported ones")
	s := health.Store{DB: db}
	for _, id := range []string{"requests", "visitors", "latency"} {
		d, err := s.ReadHistory(ctx, "a", "one", id)
		if err != nil {
			t.Fatal(err)
		}
		if d["updated"] != last {
			t.Fatal("last imported day", last, "and not", d["updated"])
		}
		if w := d["summary"].(health.Summary).Periods[0]; len(w.Series[0].Before) != 7 || id == "visitors" && *w.Counters[0].Value != 28 {
			t.Fatal("archive series", id)
		}
		for _, scope := range [][2]string{{"a", "two"}, {"b", "one"}} {
			d, err := s.ReadHistory(ctx, scope[0], scope[1], id)
			if err != nil || d["summary"] != nil {
				t.Fatal("wrong scope", err)
			}
		}
	}
	if _, err = db.ExecContext(ctx, "UPDATE deployables_history SET bounces=visits+1"); err == nil {
		t.Fatal("impossible rates")
	}
}

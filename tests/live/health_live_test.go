//go:build live

package live

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/deployables/health"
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

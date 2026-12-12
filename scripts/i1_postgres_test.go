//go:build i1

package scripts

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uptrace/bun/driver/pgdriver"
)

// Use the credentials given to the two instances, through one forwarded
// PostgreSQL endpoint. Only the database name changes for the refused login.
func TestInstanceDatabaseRoles(t *testing.T) {
	host := os.Getenv("I1_DATABASE_ADDRESS")
	ip, _, err := net.SplitHostPort(host)
	if err != nil || !net.ParseIP(ip).IsLoopback() {
		t.Fatal("missing loopback PostgreSQL forward")
	}
	dir := os.Getenv("I1_STATE_DIR")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for _, pair := range [][2]string{{"a", "b"}, {"b", "a"}} {
		t.Run(pair[0], func(t *testing.T) {
			own, other := "i1_"+pair[0], "i1_"+pair[1]
			raw, err := os.ReadFile(filepath.Join(dir, pair[0]+".dsn"))
			if err != nil {
				t.Fatal("instance connection file unavailable")
			}
			dsn, err := url.Parse(strings.TrimSpace(string(raw)))
			if err != nil || dsn.Scheme != "postgres" || dsn.Host != "postgres.i1-postgres.svc:5432" ||
				dsn.User == nil || dsn.User.Username() != own || dsn.Path != "/"+own {
				t.Fatal("instance DSN does not identify its assigned role and database on the shared server")
			}
			dsn.Host = host
			db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn.String())))
			defer db.Close()
			var role, database string
			var ordinaryLogin, extensions bool
			err = db.QueryRowContext(ctx, `SELECT current_user, current_database(),
				rolcanlogin AND NOT (rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication OR rolbypassrls),
				(SELECT count(*) = 2 FROM pg_extension WHERE extname IN ('timescaledb', 'vector'))
				FROM pg_roles WHERE rolname = current_user`).Scan(&role, &database, &ordinaryLogin, &extensions)
			if err != nil || role != own || database != own || !ordinaryLogin || !extensions {
				t.Fatal("own database must accept its unprivileged role and contain both extensions")
			}

			dsn.Path = "/" + other
			foreign := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn.String())))
			defer foreign.Close()
			err = foreign.PingContext(ctx)
			var pgErr pgdriver.Error
			switch {
			case err == nil:
				t.Fatalf("role %s connected to the other instance's database", own)
			case !errors.As(err, &pgErr) || pgErr.Field('C') != "42501":
				t.Fatalf("role %s did not receive SQLSTATE 42501 from the other database", own)
			}
		})
	}
}

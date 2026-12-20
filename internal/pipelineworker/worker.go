package pipelineworker

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/MemQL/OS/pipelines"
	"github.com/uptrace/bun/driver/pgdriver"
)

const (
	configPath = "/etc/pipeline"
	snapshots  = "/var/lib/pipeline/source"
	records    = "/var/lib/pipeline/state/records"
	marker     = "/run/pipeline/ready"
)

func load(dir string) (map[string]string, error) {
	fields := map[string]string{
		"account": "v1:accounts:account:[a-zA-Z0-9_-]{1,128}", "owner": "v1:identity:user:[a-zA-Z0-9_-]{1,128}", "package": "v1:deployables:package:[a-zA-Z0-9_-]{1,128}",
		"host": "[a-z0-9][a-z0-9.-]{0,252}", "user": "[a-z_][a-z0-9_]{0,62}", "database": "[a-z_][a-z0-9_]{0,62}", "password": "[!-~]{1,512}",
	}
	for k, pattern := range fields {
		b, err := os.ReadFile(filepath.Join(dir, k))
		if err != nil || !regexp.MustCompile("^"+pattern+"$").Match(b) {
			return nil, invalid
		}
		fields[k] = string(b)
	}
	return fields, nil
}

// Main is the isolated operator entry point. Never print provider errors,
// credentials, package identifiers or source data to container output.
func Main() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "pipeline dispatcher unavailable")
		return 1
	}
	return 0
}

func Ready() bool {
	info, err := os.Lstat(marker)
	return err == nil && info.Mode().IsRegular()
}

func serve(ctx context.Context) error {
	if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
		return unavailable
	}
	defer os.Remove(marker)
	cfg, err := load(configPath)
	if err != nil {
		return err
	}
	ca, err := os.ReadFile(configPath + "/ca.crt")
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(ca) {
		return invalid
	}
	c, err := inCluster(os.Getenv("MEMQL_PIPELINE_NAMESPACE"), os.Getenv("MEMQL_HOSTED_PIPELINE_IMAGE"), os.Getenv("MEMQL_PIPELINE_POOL"))
	if err != nil {
		return err
	}
	if info, err := os.Stat(snapshots); err != nil || !info.IsDir() {
		return invalid
	}
	if err := os.Mkdir(records, 0700); err != nil && !os.IsExist(err) {
		return unavailable
	}
	db := sql.OpenDB(pgdriver.NewConnector(
		pgdriver.WithAddr(cfg["host"]+":5432"), pgdriver.WithTLSConfig(&tls.Config{RootCAs: roots, ServerName: cfg["host"], MinVersion: tls.VersionTLS12}),
		pgdriver.WithDatabase(cfg["database"]), pgdriver.WithUser(cfg["user"]), pgdriver.WithPassword(cfg["password"]),
		pgdriver.WithApplicationName("pipeline-worker"), pgdriver.WithTimeout(10*time.Second)))
	defer db.Close()
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	if db.PingContext(ctx) != nil {
		return unavailable
	}
	d := pipelines.HostedDispatcher{
		Runner: pipelines.Runner{Namespace: c.namespace, Image: c.image, Records: records},
		Queue:  pipelines.HostedQueue{DB: db}, Account: cfg["account"], Owner: cfg["owner"], Package: cfg["package"],
		Control: c.call, Read: func(ctx context.Context, t pipelines.HostedTarget) ([]byte, error) {
			if ctx.Err() != nil || t.Package != cfg["package"] || t.Account != cfg["account"] || t.Owner != cfg["owner"] || t.Image != c.image {
				return nil, invalid
			}
			return readArchive(snapshots, t.Revision)
		}}
	for ctx.Err() == nil {
		handled, err := d.Dispatch(ctx)
		delay := 5 * time.Second
		switch {
		case err != nil:
			if e := os.Remove(marker); e != nil && !os.IsNotExist(e) {
				return unavailable
			}
			fmt.Fprintln(os.Stderr, "pipeline dispatch incomplete, inspect the reviewed queue and private records")
			delay = 30 * time.Second
		default:
			if !Ready() && os.WriteFile(marker, nil, 0600) != nil {
				return unavailable
			}
			if handled {
				fmt.Println("pipeline dispatch finished")
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
	}
	return nil
}

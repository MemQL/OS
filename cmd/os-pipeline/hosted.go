package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/MemQL/OS/pipelines"
	"github.com/uptrace/bun/driver/pgdriver"
)

const queueEnv = "MEMQL_PIPELINE_QUEUE_DSN"

// A partial hosted command must never fall through to an untracked run.
func validSelection(pkg string, version int64, configured, explicit bool) bool {
	if !explicit {
		return !configured && pkg == "" && version == 0
	}
	return configured && version > 0 && strings.HasPrefix(pkg, "v1:deployables:package:") && strings.TrimPrefix(pkg, "v1:deployables:package:") != ""
}

// The driver panics on malformed DSNs. Never print the parser's error.
func openQueue(dsn string) (db *sql.DB) {
	defer func() {
		if recover() != nil {
			db = nil
		}
	}()
	if dsn == "" {
		return nil
	}
	return sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
}

func hosted(ctx context.Context, r pipelines.Runner, pkg string, version int64, archive []byte) bool {
	dsn := os.Getenv(queueEnv)
	if os.Unsetenv(queueEnv) != nil {
		return false
	}
	db := openQueue(dsn)
	if db == nil {
		return false
	}
	defer db.Close()
	queue := pipelines.HostedQueue{DB: db}
	read, stop := context.WithTimeout(ctx, 10*time.Second)
	target, status, err := queue.Queued(read, pkg, version)
	stop()
	if err != nil || target.Image != r.Image {
		return false
	}
	return r.RunHosted(ctx, queue, target, status, archive) == nil
}

func runSelected(ctx context.Context, r pipelines.Runner, pkg string, version int64, archive []byte) int {
	if !hosted(ctx, r, pkg, version, archive) {
		fmt.Fprintln(os.Stderr, "hosted attempt did not succeed; check its state and private operator records")
		return 1
	}
	fmt.Println(`{"status":"succeeded"}`)
	return 0
}

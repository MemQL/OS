package pipelines

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

// HostedDispatcher is a dedicated operator for one explicitly allowed source.
// Read must return its immutable snapshot. Control must be bound to the
// Runner's isolated namespace. Neither callback receives the queue connection.
// Keep the same private record volume across restarts.
type HostedDispatcher struct {
	Runner                  Runner
	Queue                   HostedQueue
	Account, Package, Owner string
	Read                    func(context.Context, HostedTarget) ([]byte, error)
	Control                 func(context.Context, []byte, ...string) ([]byte, error)
}

type dispatchStore interface {
	HostedStore
	Queued(context.Context, string, int64) (HostedTarget, HostedStatus, error)
}

// Dispatch checks one scope once. It returns true when an active attempt was
// found. An interrupted attempt goes exclusively through recovery, never back
// to the runner. Callers can poll again after a delay.
func (d HostedDispatcher) Dispatch(ctx context.Context) (bool, error) {
	return d.poll(ctx, HostedTarget{}, HostedStatus{}, false)
}

// ConfirmCleanup is only for a trusted operator who has independently checked
// the original worker exited and all in-flight creates have settled. Pin the
// precise row inspected. The method never claims, starts or resumes work.
func (d HostedDispatcher) ConfirmCleanup(ctx context.Context, target HostedTarget, expected HostedStatus) error {
	if !d.allows(target) || !expected.valid() || !recoverable(expected.State) {
		return hostedUnavailable
	}
	handled, err := d.poll(ctx, target, expected, true)
	if err != nil {
		return err
	}
	if !handled {
		return hostedUnavailable
	}
	return nil
}

func (d HostedDispatcher) allows(t HostedTarget) bool {
	return t.valid() && d.Account == t.Account && d.Package == t.Package && d.Owner == t.Owner && d.Runner.Image == t.Image
}

func (r Runner) isolatedTarget() bool {
	return jobImage.MatchString(r.Image) && jobNamespace.MatchString(r.Namespace) && r.Namespace != "default" && r.Namespace != "argocd" && !strings.HasPrefix(r.Namespace, "kube-")
}

func (d HostedDispatcher) poll(ctx context.Context, target HostedTarget, expected HostedStatus, confirm bool) (bool, error) {
	db := d.Queue.DB
	if db == nil || db.Stats().MaxOpenConnections == 1 || !hostedQualified(accountConcept, d.Account) || !hostedQualified(packageConcept, d.Package) ||
		!hostedQualified("v1:identity:user", d.Owner) || !d.Runner.isolatedTarget() || d.Control == nil || d.Read == nil {
		return false, invalidPipeline
	}
	records, err := openRecords(d.Runner.Records)
	if err != nil {
		return false, recordFailed
	}
	defer records.close()
	// This lock also outlives any lost database connection during shutdown.
	if !records.lockWorker() {
		return false, hostedUnavailable
	}
	read, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	unlock, err := lockPackage(read, db, d.Package)
	if err != nil || unlock == nil {
		return false, err
	}
	defer unlock()
	t, s, err := readHosted(db.QueryRowContext(read, hostedRead+`
 WHERE account_id=$1 AND package_id=$2 AND owner_id=$3 AND image=$4
 AND state IN ('queued','running','cancelling','cleanup')`, d.Account, d.Package, d.Owner, d.Runner.Image))
	stop()
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || confirm && (t != target || s != expected) {
		return false, hostedUnavailable
	}
	return true, d.process(ctx, records, d.Queue, t, s, confirm)
}

// Use a separate session so queue progress commits remain visible. Never
// return a connection with an uncertain lock to the pool.
func lockPackage(ctx context.Context, db *sql.DB, pkg string) (func(), error) {
	digest := sha256.Sum256([]byte("hosted-pipeline:" + pkg))
	key := int64(binary.BigEndian.Uint64(digest[:8]))
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, hostedUnavailable
	}
	discard := func() {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	}
	var locked bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&locked); err != nil {
		discard()
		return nil, hostedUnavailable
	}
	if !locked {
		_ = conn.Close()
		return nil, nil
	}
	return func() {
		release, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var released bool
		if err := conn.QueryRowContext(release, "SELECT pg_advisory_unlock($1)", key).Scan(&released); err != nil || !released {
			discard()
			return
		}
		_ = conn.Close()
	}, nil
}

type dispatchedRun struct {
	records *runRecords
	id      string
	steps   int
}

func (d HostedDispatcher) process(ctx context.Context, records *runRecords, q dispatchStore, t HostedTarget, s HostedStatus, confirm bool) error {
	if ctx.Err() != nil || !d.allows(t) || !s.valid() || s.Completed > t.Steps {
		return hostedUnavailable
	}
	// A private record name binds all immutable fields. It cannot be confused
	// with another deployment of the same bytes or a standalone operator run.
	digest := sha256.Sum256([]byte(fmt.Sprintf("dispatch-v1|%s|%s|%s|%s|%s|%s|%s|%d|%d|%s",
		t.Account, t.Package, t.Owner, t.Deployment, t.Revision, t.Archive, t.Image, t.Steps, s.Attempt, d.Runner.Namespace)))
	attempt := &dispatchedRun{records: records, id: fmt.Sprintf("run-%x", digest[:16]), steps: t.Steps}
	if recoverable(s.State) {
		return d.recoverAttempt(ctx, q, t, s, attempt, confirm)
	}
	if confirm || s.State != "queued" {
		return hostedUnavailable
	}
	read, stop := context.WithTimeout(ctx, 10*time.Second)
	target, status, err := q.Queued(read, t.Package, s.Version)
	stop()
	if err != nil || target != t || status != s {
		return hostedUnavailable
	}
	if !attempt.fresh() {
		return recordFailed
	}
	archive, err := d.Read(ctx, t)
	if err != nil {
		return hostedUnavailable
	}
	runner := d.Runner
	runner.automatic = attempt
	return runner.runHosted(ctx, q, t, s, archive, d.Control, time.Second)
}

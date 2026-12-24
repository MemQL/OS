package pipelines

import (
	"context"
	"database/sql"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery"
)

// A website's tracking section goes on without a queue it could not read; the
// failure is kept all the same.
func TestAQueueThatCouldNotBeReadIsRecorded(t *testing.T) {
	db := sql.OpenDB(&queueRefuseConnection{})
	defer db.Close()
	ctx, failures := auth.ContextWithReadFailures(context.Background())
	ctx = discovery.Asking(ctx)
	target := queueTestTarget()
	target.Archive = ""
	_, _, err := (HostedQueue{DB: db}).lookup(ctx, target, true)
	if err == nil || failures.Err() == nil {
		t.Fatal("the failure was not kept", err, failures.Err())
	}
}

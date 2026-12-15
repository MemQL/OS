//go:build live

package email

// receipt_lock_live_test.go -- a receipt's lock on a real gate pool. `make
// test-live` names the database server in MEMQL_DATABASE_DSN.

import (
	"database/sql"
	"testing"

	"github.com/MemQL/Engine/component/database"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/memql"
)

// TestAReceiptLockTakesATransactionOfItsOwn: a gate's hold can lend its
// transaction to the gates taken on its context (GateHold.Context), which then
// end with it. A receipt's lock never takes that loan: it is taken in a
// transaction of its own, so it is still held, and verifies, after the hold
// whose context it was taken on is given up.
func TestAReceiptLockTakesATransactionOfItsOwn(t *testing.T) {
	pool, err := database.NewGatePool(dbtest.EmptyDatabase(t, "email receipt lock"), 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	ctx := t.Context()
	outer, err := memql.AcquireGateHold(ctx, pool, 0, "email-test:outer")
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Release()
	receipt, err := poolHold(func() *sql.DB { return pool })(outer.Context(ctx), "email-operation:"+operationKey("client", "live:lent"))
	if err != nil {
		t.Fatal(err)
	}
	defer receipt.Release()
	outer.Release()
	if err := receipt.Verify(ctx); err != nil {
		t.Fatalf("the receipt's lock, taken on the context of a hold that lent its transaction, ended with that hold: %v", err)
	}
}

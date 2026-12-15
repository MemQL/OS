package email

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
)

// TestStoredReceiptsAreSealedAndWrittenAsTheInstance: a receipt is written as
// one row whose open fields are what the sweep and the row's owner need, and
// whose content is sealed under the master key; it is read back as written.
// Both run as the instance, a cluster owner, at internal origin, and the read
// is a fresh one, never answered from the node's cache.
func TestStoredReceiptsAreSealedAndWrittenAsTheInstance(t *testing.T) {
	t.Setenv(secret.EnvMasterKey, strings.Repeat("ac", 32))
	var calls []string
	var stored map[string]any
	call := func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
		calls = append(calls, op)
		ac, ok := auth.AccessFromContext(ctx)
		if !ok || ac.UserId != "system:email:receipts" || !ac.IsClusterOwner() || !auth.OriginFromContext(ctx).IsInternal() {
			t.Errorf("%s ran as %+v at origin %v, want the instance (system:email:receipts, a cluster owner) at internal origin", op, ac, auth.OriginFromContext(ctx))
		}
		switch op {
		case "mutation storeEmailSendOperation":
			stored = args
			return nil, nil
		case "query emailSendOperationById":
			if !memql.FreshReadFromContext(ctx) {
				t.Error("a receipt was read through this node's cache, not fresh")
			}
			if want := map[string]any{"operationId": stored["id"]}; !maps.Equal(args, want) {
				t.Errorf("the read asked with %v, want %v", args, want)
			}
			if stored == nil || args["operationId"] != stored["id"] {
				return nil, nil
			}
			return []map[string]any{{
				"id": stored["id"], "createdAt": stored["versionTime"], "accountId": stored["accountId"],
				"status": stored["status"], "nextPollAt": stored["nextPollAt"], "encryptedValue": stored["encryptedValue"],
			}}, nil
		}
		t.Errorf("an unexpected call: %s", op)
		return nil, nil
	}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	ops := &storedACSOperations{call: call, now: func() time.Time { return now }}
	op := acsOperation{
		ID: "12345678-1234-1234-1234-123456789012", AccountID: "client", Intent: "stored:one",
		Endpoint: "https://client.communication.azure.com", Digest: strings.Repeat("d1", 32),
		RecipientDigest: strings.Repeat("r2", 32), SenderDigest: strings.Repeat("s3", 32),
		Status: "unknown", Detail: "Azure has not confirmed whether it accepted this message.",
		SubmittedAt: now, CheckedAt: now.Add(time.Second), NextPollAt: now.Add(15 * time.Second),
	}
	key := operationKey("client", op.Intent)

	version, err := ops.write(context.Background(), key, op, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if !version.Equal(now) {
		t.Errorf("the receipt's version is %v, want %v", version, now)
	}
	names := slices.Sorted(maps.Keys(stored))
	if want := []string{"accountId", "encryptedValue", "id", "nextPollAt", "providerMessageId", "status", "versionTime"}; !slices.Equal(names, want) {
		t.Fatalf("storeEmailSendOperation was sent %v, want exactly %v", names, want)
	}
	for name, want := range map[string]any{
		"id": key, "accountId": "client", "status": "unknown", "providerMessageId": op.ID,
		"nextPollAt": op.NextPollAt.Format(time.RFC3339Nano), "versionTime": version.Format(time.RFC3339Nano),
	} {
		if stored[name] != want {
			t.Errorf("%s is %v, want %v", name, stored[name], want)
		}
	}
	for name, value := range stored {
		for _, private := range []string{op.Endpoint, op.Digest} {
			if strings.Contains(fmt.Sprint(value), private) {
				t.Errorf("%s holds the receipt's %q in the clear", name, private)
			}
		}
	}

	got, prior, found, err := ops.read(context.Background(), key)
	if err != nil || !found {
		t.Fatalf("the receipt written was not read back: found %v, %v", found, err)
	}
	if !reflect.DeepEqual(got, op) {
		t.Errorf("the receipt read back is\n%+v\nwant\n%+v", got, op)
	}
	if !prior.Equal(version) {
		t.Errorf("the receipt read back is at version %v, want %v", prior, version)
	}
	if want := []string{"mutation storeEmailSendOperation", "query emailSendOperationById"}; !slices.Equal(calls, want) {
		t.Errorf("the calls were %v, want %v", calls, want)
	}
}

// TestAReceiptsLockIsTakenOnItsCallersContext: a receipt's lock is the gate of
// its key, taken on the context its caller gives, so the hold ends when that
// context ends. A sender bounds the context it locks on; a hold taken on any
// other context would outlive that bound.
func TestAReceiptsLockIsTakenOnItsCallersContext(t *testing.T) {
	var held context.Context
	var heldKey string
	ops := &storedACSOperations{hold: func(ctx context.Context, key string) (acsOperationGate, error) {
		held, heldKey = ctx, key
		return nil, errors.New("the gate is not taken here")
	}}
	ctx, cancel := context.WithCancel(context.Background())
	_, _ = ops.lock(ctx, "some-operation")
	if heldKey != "email-operation:some-operation" {
		t.Errorf("the lock is the gate %q, want email-operation:some-operation", heldKey)
	}
	cancel()
	if held == nil || held.Err() == nil {
		t.Error("the gate was taken on a context that did not end with its caller's")
	}
}

// TestAStoreFailureLogsItsCauseFirst: a failed call of the receipts' store is
// answered with a fixed text, which its callers keep, once its cause is logged
// at Warn, with the receipt's key where there is one, so the sweep's warning
// can be told apart as an outage or a refusal. The sealed receipt never reaches
// the log, not even from a cause that quotes it.
func TestAStoreFailureLogsItsCauseFirst(t *testing.T) {
	t.Setenv(secret.EnvMasterKey, strings.Repeat("ac", 32))
	outage := errors.New("the database is unreachable")
	var sealed string
	var logs bytes.Buffer
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	ops := &storedACSOperations{
		call: func(_ context.Context, _ string, args map[string]any) ([]map[string]any, error) {
			if value, ok := args["encryptedValue"].(string); ok {
				sealed = value
				return nil, fmt.Errorf("%w: storeEmailSendOperation(encryptedValue: %q)", outage, value)
			}
			return nil, outage
		},
		now:    func() time.Time { return now },
		logger: slog.New(slog.NewTextHandler(&logs, nil)),
	}
	key := operationKey("client", "stored:failing")
	op := acsOperation{ID: "12345678-1234-1234-1234-123456789012", AccountID: "client", Intent: "stored:failing", Status: "unknown", NextPollAt: now}
	for _, tc := range []struct {
		name, fixed, cause string
		keyed              bool // whether the warning names the receipt
		run                func() error
	}{
		{"a read", "could not read Azure send receipts", outage.Error(), true, func() error {
			_, _, _, err := ops.read(context.Background(), key)
			return err
		}},
		{"a listing", "could not read Azure send receipts", outage.Error(), false, func() error {
			_, err := ops.pending(context.Background(), now)
			return err
		}},
		{"a write", "could not persist Azure send receipt", outage.Error(), true, func() error {
			_, err := ops.write(context.Background(), key, op, time.Time{})
			return err
		}},
		{"a seal", "could not encrypt Azure send receipt", secret.EnvMasterKey + " is not set", true, func() error {
			t.Setenv(secret.EnvMasterKey, "")
			_, err := ops.write(context.Background(), key, op, time.Time{})
			return err
		}},
	} {
		logs.Reset()
		if err := tc.run(); err == nil || err.Error() != tc.fixed {
			t.Errorf("%s answered %v, want %q", tc.name, err, tc.fixed)
		}
		logged := logs.String()
		if !strings.Contains(logged, "level=WARN") || !strings.Contains(logged, tc.cause) || strings.Contains(logged, key) != tc.keyed {
			t.Errorf("%s logged %q, want a warning with its cause %q that names the receipt: %v", tc.name, logged, tc.cause, tc.keyed)
		}
		if sealed != "" && strings.Contains(logged, sealed) {
			t.Errorf("%s logged the sealed receipt: %s", tc.name, logged)
		}
	}
	if sealed == "" {
		t.Error("the write never reached the store, so nothing showed the sealed receipt kept out of the log")
	}
}

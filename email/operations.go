package email

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
)

// receiptsActor is the system actor the instance reads and writes its send
// receipts as.
const receiptsActor = "system:email:receipts"

// storedACSOperations keeps the receipts as rows of v1:email:sendOperation, one
// a delivery, read and written as the instance at internal origin. A row's open
// fields are its account, its status, its Operation-Id and when it is next due;
// the receipt itself is sealed under the master key.
type storedACSOperations struct {
	call   func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error)
	hold   func(ctx context.Context, key string) (acsOperationGate, error)
	now    func() time.Time
	logger *slog.Logger // nil: nothing is logged
}

// lock takes the gate of a receipt's key on the context it is given, so the hold
// ends when that context does.
func (s *storedACSOperations) lock(ctx context.Context, key string) (acsOperationGate, error) {
	return s.hold(ctx, "email-operation:"+key)
}

// read reads a receipt fresh, never from this node's cache: the last holder of
// its lock may have written it on another node a moment ago.
func (s *storedACSOperations) read(ctx context.Context, key string) (acsOperation, time.Time, bool, error) {
	var operation acsOperation
	instance, err := memql.ContextAsInstance(ctx, receiptsActor)
	if err != nil {
		return operation, time.Time{}, false, err
	}
	rows, err := s.call(memql.ContextWithFreshRead(auth.ContextWithInternalOrigin(instance)), "query emailSendOperationById", map[string]any{"operationId": key})
	if err != nil {
		s.warn("an email send receipt could not be read", key, err.Error())
		return operation, time.Time{}, false, fmt.Errorf("could not read Azure send receipts")
	}
	if len(rows) == 0 {
		return operation, time.Time{}, false, nil
	}
	row := rows[0]
	prior, ok := row["createdAt"].(time.Time)
	if !ok {
		prior, err = time.Parse(time.RFC3339Nano, fmt.Sprint(row["createdAt"]))
	}
	if err != nil {
		return operation, prior, false, fmt.Errorf("Azure send receipt revision is invalid")
	}
	sealed, _ := row["encryptedValue"].(string)
	plain, err := secret.Decrypt(sealed)
	if err != nil || json.Unmarshal([]byte(plain), &operation) != nil {
		return operation, prior, false, fmt.Errorf("could not decrypt Azure send receipt")
	}
	return operation, prior, true, nil
}

// pending lists the receipts due by dueBefore through
// emailPendingSendOperations, as the instance at internal origin: its first
// page, by the bare ids the receipts are keyed, locked and read by.
func (s *storedACSOperations) pending(ctx context.Context, dueBefore time.Time) ([]string, error) {
	instance, err := memql.ContextAsInstance(ctx, receiptsActor)
	if err != nil {
		return nil, err
	}
	rows, err := s.call(auth.ContextWithInternalOrigin(instance), "query emailPendingSendOperations", map[string]any{"dueBefore": dueBefore.Format(time.RFC3339Nano)})
	if err != nil {
		s.warn("the email send receipts due could not be listed", "", err.Error())
		return nil, fmt.Errorf("could not read Azure send receipts")
	}
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, memql.BareShortId(fmt.Sprint(row["id"])))
	}
	return keys, nil
}

// byMessage finds the receipts of an account that hold a provider's message id
// through emailSendOperationByProviderId, fresh, as the instance at internal
// origin: the receipts a delivery report names, by the bare ids they are keyed,
// locked and read by. One is the report's; more say nothing of which.
func (s *storedACSOperations) byMessage(ctx context.Context, account, messageID string) ([]string, error) {
	instance, err := memql.ContextAsInstance(ctx, receiptsActor)
	if err != nil {
		return nil, err
	}
	rows, err := s.call(memql.ContextWithFreshRead(auth.ContextWithInternalOrigin(instance)), "query emailSendOperationByProviderId",
		map[string]any{"accountId": account, "providerMessageId": messageID})
	if err != nil {
		s.warn("the email send receipts of a delivery report could not be read", "", err.Error())
		return nil, fmt.Errorf("could not read Azure send receipts")
	}
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, memql.BareShortId(fmt.Sprint(row["id"])))
	}
	return keys, nil
}

// write seals a receipt and writes it as a new version of its row, later than
// prior.
func (s *storedACSOperations) write(ctx context.Context, key string, operation acsOperation, prior time.Time) (time.Time, error) {
	data, err := json.Marshal(operation)
	if err != nil {
		return prior, err
	}
	sealed, _, err := secret.Encrypt(string(data))
	if err != nil {
		s.warn("an email send receipt could not be sealed", key, err.Error())
		return prior, fmt.Errorf("could not encrypt Azure send receipt")
	}
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	version := memql.VersionTimeAfter(prior, now())
	instance, err := memql.ContextAsInstance(ctx, receiptsActor)
	if err != nil {
		return prior, err
	}
	_, err = s.call(auth.ContextWithInternalOrigin(instance), "mutation storeEmailSendOperation", map[string]any{
		"id": key, "accountId": operation.AccountID, "status": operation.Status,
		"providerMessageId": operation.ID,
		"nextPollAt":        operation.NextPollAt.Format(time.RFC3339Nano), "encryptedValue": sealed, "versionTime": version.Format(time.RFC3339Nano),
	})
	if err != nil {
		// The cause may quote what the call was sent: the sealed receipt is kept
		// out of the log.
		s.warn("an email send receipt could not be written", key, strings.ReplaceAll(err.Error(), sealed, "[sealed]"))
		return prior, fmt.Errorf("could not persist Azure send receipt")
	}
	return version, nil
}

// warn logs at Warn the cause of a failure the store answers with a fixed text,
// before it answers, so that a warning about the receipt tells an outage from a
// refusal. key names the receipt; "" names none. The cause is given as text,
// and never with the sealed receipt in it.
func (s *storedACSOperations) warn(message, key, cause string) {
	if s.logger == nil {
		return
	}
	attrs := []any{"component", "email"}
	if key != "" {
		attrs = append(attrs, "receipt", key)
	}
	s.logger.Warn(message, append(attrs, "error", cause)...)
}

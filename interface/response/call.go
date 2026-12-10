// Package response prepares operation results on the trusted server before
// they are sent to an interface. An operation returns only authorized public
// data on success and reports failures through its error result.
package response

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
)

// Reply is ready for transport. It retains neither a failed operation's
// partial result nor its error. Re-encoding it preserves its reference.
type Reply struct {
	value   json.RawMessage
	errorID string
}

// Failed tells the transport whether the operation produced a public error.
func (r Reply) Failed() bool { return r.errorID != "" }

func (r Reply) MarshalJSON() ([]byte, error) {
	if r.Failed() {
		type failure struct {
			Message string `json:"message"`
			ID      string `json:"error_id"`
		}
		return json.Marshal(struct {
			Error failure `json:"error"`
		}{failure{"Something went wrong. Contact an administrator with this reference.", r.errorID}})
	}
	return json.Marshal(struct {
		Value json.RawMessage `json:"value"`
	}{r.value})
}

type loggerKey struct{}

// Logger returns the operator logger for an operation, tagged with the
// reference used if the call fails. Record diagnostic categories chosen by
// the server. An unrelated context uses the process's default logger.
func Logger(ctx context.Context) *slog.Logger {
	if logger, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok {
		return logger
	}
	return slog.Default()
}

// Call runs an operation and encodes its result before releasing any bytes.
// Use a server logger with the operation name or trace attached. A nil logger
// uses the process default. Caller input never supplies the error reference.
func Call[T any](ctx context.Context, logger *slog.Logger, operation func(context.Context) (T, error)) Reply {
	var nonce [16]byte
	rand.Read(nonce[:])
	id := "ERR-" + hex.EncodeToString(nonce[:])
	if logger == nil {
		logger = slog.Default()
	}
	logger = logger.With("error_id", id)
	ctx = context.WithValue(ctx, loggerKey{}, logger)
	data, stage, kind := encode(ctx, operation)
	if kind == "" {
		return Reply{value: data}
	}
	logger.ErrorContext(ctx, "interface operation failed", "stage", stage, "failure_kind", kind)
	return Reply{errorID: id}
}

// Keep application code and its JSON marshaler inside the same boundary.
// Neither panic values nor user-defined error formatters are needed here.
func encode[T any](ctx context.Context, operation func(context.Context) (T, error)) (data json.RawMessage, stage, kind string) {
	// Every normal return sets kind explicitly. On unwinding, keep "panic"
	// even if the runtime is configured to let recover return nil.
	stage, kind = "operation", "panic"
	defer func() { _ = recover() }()
	value, err := operation(ctx)
	if err != nil {
		return nil, stage, "error"
	}
	stage = "encoding"
	data, err = json.Marshal(value)
	if err != nil {
		return nil, stage, "error"
	}
	return data, stage, ""
}

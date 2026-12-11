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
	"sync"

	"github.com/MemQL/OS/interface/access"
)

// Reply is ready for transport. It retains neither a failed operation's
// partial result nor its error. Re-encoding it preserves its reference.
type Reply struct {
	value    json.RawMessage
	errorID  string
	delivery *scopedDelivery
}

// Copies of a buffered reply share its access lifetime and failure receipt.
type scopedDelivery struct {
	scope  *access.Scope
	report func() string
}

func (d *scopedDelivery) retired() bool { return d != nil && !d.scope.Valid() }

func (r Reply) failureID() string {
	if r.delivery.retired() {
		return r.delivery.report()
	}
	return r.errorID
}

// Failed also checks whether a buffered result still belongs to the caller.
func (r Reply) Failed() bool { return r.failureID() != "" }

func (r Reply) MarshalJSON() ([]byte, error) {
	id := r.failureID()
	if id == "" {
		data, err := json.Marshal(struct {
			Value json.RawMessage `json:"value"`
		}{r.value})
		// Preparing a large reply can outlast its scope.
		if id = r.failureID(); id == "" {
			return data, err
		}
	}
	type failure struct {
		Message string `json:"message"`
		ID      string `json:"error_id"`
	}
	return json.Marshal(struct {
		Error failure `json:"error"`
	}{failure{"Something went wrong. Contact an administrator with this reference.", id}})
}

type loggerKey struct{}

// Logger returns the operator logger for an operation, tagged with the
// local reference for this call. A referenced Engine failure links the local
// reference to its public reference in the final log. Record categories chosen by
// the server. An unrelated context uses the process's default logger.
func Logger(ctx context.Context) *slog.Logger {
	if logger, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok {
		return logger
	}
	return slog.Default()
}

// Call runs an operation and encodes its result before releasing any bytes.
// Bind the request to the authenticated session's access scope for protected
// reads. Retiring that scope withholds both in-flight and buffered results.
// Use a server logger with the operation name or trace attached. A nil logger
// uses the process default. Caller input never supplies the error reference.
func Call[T any](ctx context.Context, logger *slog.Logger, operation func(context.Context) (T, error)) Reply {
	var nonce [16]byte
	rand.Read(nonce[:])
	id := "ERR-" + hex.EncodeToString(nonce[:])
	if logger == nil {
		logger = slog.Default()
	}
	local := logger.With("error_id", id)
	ctx = context.WithValue(ctx, loggerKey{}, local)
	var delivery *scopedDelivery
	if scope := access.FromContext(ctx); scope != nil {
		delivery = &scopedDelivery{scope: scope, report: sync.OnceValue(func() string {
			local.Error("interface operation failed", "stage", "delivery", "failure_kind", "access_changed")
			return id
		})}
	}
	data, stage, kind, reference := encode(ctx, operation, delivery)
	if kind == "" {
		return Reply{value: data, delivery: delivery}
	}
	if reference != "" {
		if delivery.retired() {
			return Reply{errorID: delivery.report()}
		}
		logger.ErrorContext(ctx, "interface operation failed", "stage", stage, "failure_kind", kind,
			"error_id", reference, "local_error_id", id)
		return Reply{errorID: reference, delivery: delivery}
	}
	local.ErrorContext(ctx, "interface operation failed", "stage", stage, "failure_kind", kind)
	return Reply{errorID: id}
}

// Keep application code and its JSON marshaler inside the same boundary.
// Neither panic values nor user-defined error formatters are needed here.
func encode[T any](ctx context.Context, operation func(context.Context) (T, error), delivery *scopedDelivery) (data json.RawMessage, stage, kind, reference string) {
	// Every normal return sets kind explicitly. On unwinding, keep "panic"
	// even if the runtime is configured to let recover return nil.
	stage, kind = "operation", "panic"
	defer func() { _ = recover() }()
	if delivery.retired() {
		return nil, stage, "access_changed", ""
	}
	value, err := operation(ctx)
	if delivery.retired() {
		return nil, stage, "access_changed", ""
	}
	if err != nil {
		if failure, ok := err.(*engineFailure); ok {
			return nil, stage, "error", failure.reference
		}
		return nil, stage, "error", ""
	}
	stage = "encoding"
	data, err = json.Marshal(value)
	if delivery.retired() {
		return nil, stage, "access_changed", ""
	}
	if err != nil {
		return nil, stage, "error", ""
	}
	return data, stage, "", ""
}

// Package response prepares operation results on the trusted server before
// they are sent to an interface. An operation returns only authorized public
// data on success and reports failures through its error result.
package response

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/internal/publicerror"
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
	return publicerror.Marshal(id)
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

type referenceKey struct{}

// Reference is the reference the caller is given when the operation fails with
// err, for an operation that writes down its own failure: the Engine's if err
// carries one (WithEngineReference), and otherwise the one of this call. It
// cannot foresee that the caller's access ends before the reply, which then
// gives the call's. An unrelated context has none.
func Reference(ctx context.Context, err error) string {
	if reference := engineReference(err); reference != "" {
		return reference
	}
	reference, _ := ctx.Value(referenceKey{}).(string)
	return reference
}

// Call runs an operation and encodes its result before releasing any bytes.
// Bind the request to the authenticated session's access scope for protected
// reads. Retiring that scope withholds both in-flight and buffered results.
// Use a server logger with the operation name or trace attached. A nil logger
// uses the process default. Caller input never supplies the error reference.
func Call[T any](ctx context.Context, logger *slog.Logger, operation func(context.Context) (T, error)) Reply {
	id := publicerror.NewID()
	if logger == nil {
		logger = slog.Default()
	}
	local := logger.With("error_id", id)
	ctx = context.WithValue(ctx, loggerKey{}, local)
	ctx = context.WithValue(ctx, referenceKey{}, id)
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
		return nil, stage, "error", engineReference(err)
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

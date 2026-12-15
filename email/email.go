package email

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
)

//go:embed *.memql memql.toml
var tree embed.FS

// The instance's one connection is two instance secrets: the endpoint of its
// ACS resource and the resource's access key.
const endpointSecret, accessKeySecret = "EMAIL_ACS_ENDPOINT", "EMAIL_ACS_ACCESS_KEY"

func init() {
	dsl.RegisterTree("email", tree)
	memql.RegisterPlugin("email", func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		// The receipts take write gates on the gate pool and on nothing else: a
		// context without it is refused here, not by the first send.
		if p.GateDB == nil {
			return nil, errors.New("email: no GateDB in the plug-in context: send receipts take write gates on the gate pool (PluginContext.GateDB)")
		}
		call := func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
			text, err := parser.RenderCall(op, args)
			if err != nil {
				return nil, err
			}
			res, err := p.Engine.Execute(ctx, text)
			if err != nil {
				return nil, err
			}
			return memql.MaterializeRows(res), nil
		}
		hold := poolHold(p.GateDB)
		return &Service{
			call: call,
			hold: hold,
			find: func(ctx context.Context, name string) ([]string, error) {
				res, err := p.Engine.Execute(ctx, "concept==v1:platform:globalSecret&&payload.name=="+parser.QuoteString(name))
				if err != nil {
					return nil, err
				}
				return secretIDs(memql.MaterializeRows(res), name), nil
			},
			receipts: &storedACSOperations{call: call, hold: hold, now: time.Now},
			now:      time.Now,
			logger:   p.Logger,
		}, nil
	})
	app.RegisterWiring("email", func(w *app.Wiring) error {
		s, ok := w.Plugin("email").(*Service)
		if !ok {
			return errors.New("email provider unavailable")
		}
		secrets, err := w.Secrets("EMAIL_ACS_*")
		if err != nil {
			return err
		}
		s.secret = secrets.Resolve
		return nil
	})
}

// Service is how another app sends email: Sender, Reserver, DeliveryOutcomes
// and AcceptanceTimes, called in-process. A send reads the instance's
// connection when it is made, so a connection stored since applies without a
// restart; what became of a message is read from its receipt alone, which the
// schedule's pass settles (operationSweep).
type Service struct {
	call      func(context.Context, string, map[string]any) ([]map[string]any, error)
	hold      func(context.Context, string) (acsOperationGate, error)
	find      func(ctx context.Context, name string) ([]string, error) // the ids of the instance secrets named name
	receipts  acsOperationStore
	secret    func(ctx context.Context, name string) (string, error) // set by the wiring; nil: no connection
	transport http.RoundTripper                                      // nil: http.DefaultTransport, read at each request
	now       func() time.Time
	logger    *slog.Logger // nil: nothing is logged
}

func (*Service) IntegrationName() string { return "email" }

// Capabilities: the schedule's pass over the send receipts, and the owner's
// connection of the instance.
func (s *Service) Capabilities() []memql.IntegrationCapability {
	return []memql.IntegrationCapability{
		{Name: "operationSweep", Handler: s.operationSweep},
		{Name: "setConnection", Handler: s.connect},
	}
}

// Send sends a message through the connection stored now (Sender).
func (s *Service) Send(ctx context.Context, msg Message, as SendAs) error {
	sender, err := s.sender(ctx)
	if err != nil {
		return err
	}
	return sender.Send(ctx, msg, as)
}

// Reserve takes a delivery's receipt lock through the connection stored now
// (Reserver). An instance with no connection is refused before any lock.
func (s *Service) Reserve(ctx context.Context, msg Message, as SendAs) (context.Context, func(), error) {
	sender, err := s.sender(ctx)
	if err != nil {
		return nil, nil, err
	}
	return sender.Reserve(ctx, msg, as)
}

// DeliveryOutcome reads what a delivery's receipt says (DeliveryOutcomes). It
// needs no connection.
func (s *Service) DeliveryOutcome(ctx context.Context, msg Message, as SendAs) (Outcome, error) {
	return deliveryOutcome(ctx, s.receipts, msg, as)
}

// AcceptedAt is when a delivery's receipt says the message was submitted, for a
// message it records as accepted (AcceptanceTimes). It needs no connection.
func (s *Service) AcceptedAt(ctx context.Context, msg Message, as SendAs) (time.Time, error) {
	return acceptedAt(ctx, s.receipts, msg, as)
}

// sender is an ACS sender for the connection stored now, keeping its receipts
// in the Service's store. An instance with no connection, or with one that
// cannot be read or used, is refused for good (notConfigured); a read that
// failed otherwise may pass on its own, and nothing was submitted.
func (s *Service) sender(ctx context.Context) (*ACSSender, error) {
	if s.secret == nil {
		return nil, notConfigured()
	}
	endpoint, err := s.stored(ctx, endpointSecret)
	if err != nil {
		return nil, err
	}
	key, err := s.stored(ctx, accessKeySecret)
	if err != nil {
		return nil, err
	}
	sender, err := NewACSSender(ACSConfig{Endpoint: endpoint, AccessKey: key})
	if err != nil {
		return nil, notConfigured()
	}
	sender.operations, sender.client.Transport = s.receipts, s.transport
	if s.now != nil {
		sender.now = s.now
	}
	return sender, nil
}

// stored reads one of the connection's secrets. One nobody stored, one the
// master key cannot open, or a name outside the app's is no connection.
func (s *Service) stored(ctx context.Context, name string) (string, error) {
	value, err := s.secret(ctx, name)
	switch {
	case err == nil:
		return value, nil
	case memql.IsVariableNotFound(err), memql.IsSecretUndecryptable(err), errors.Is(err, app.ErrSecretOutOfScope):
		return "", notConfigured()
	}
	return "", notSubmitted(err)
}

// poolHold takes a receipt's gate on the gate pool, on the context it is given,
// so the hold ends when that context does. With no pool it says which wiring
// is missing.
func poolHold(gateDB func() *sql.DB) func(context.Context, string) (acsOperationGate, error) {
	return func(ctx context.Context, key string) (acsOperationGate, error) {
		db, err := memql.ResolveWriteGatePool(gateDB, "email", "PluginContext.GateDB")
		if err != nil {
			return nil, err
		}
		hold, err := memql.AcquireGateHold(ctx, db, 0, key)
		if err != nil {
			return nil, err // a nil gate, never a nil *GateHold in the interface
		}
		return hold, nil
	}
}

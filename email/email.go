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
	"github.com/MemQL/Engine/core/gatecontext"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/discovery"
)

//go:embed *.memql memql.toml
var tree embed.FS

// The instance's one connection is two instance secrets: the endpoint of its
// ACS resource and the resource's access key.
const EndpointSecret, AccessKeySecret = "EMAIL_ACS_ENDPOINT", "EMAIL_ACS_ACCESS_KEY"

func init() {
	dsl.RegisterTree("email", tree)
	memql.RegisterShownBy("v1:email:sendOperation", "email/connection") // it says what was sent to whom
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
		rights, _ := p.Engine.(discovery.Asker)
		letters, ok := p.Engine.(lettersBack)
		if !ok {
			return nil, errors.New("email: this engine does not hear of a letter that came back")
		}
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
			receipts: &storedACSOperations{call: call, hold: hold, now: time.Now, logger: p.Logger},
			rights:   rights,
			letters:  letters,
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
// restart; what became of a message is read from its receipt, which the
// schedule's pass settles (operationSweep).
type Service struct {
	call      func(context.Context, string, map[string]any) ([]map[string]any, error)
	hold      func(context.Context, string) (acsOperationGate, error)
	find      func(ctx context.Context, name string) ([]string, error) // the ids of the instance secrets named name
	receipts  acsOperationStore
	secret    func(ctx context.Context, name string) (string, error) // set by the wiring; nil: no connection
	transport http.RoundTripper                                      // nil: http.DefaultTransport, read at each request
	rights    discovery.Asker                                        // what whoever acts holds; nil: nothing
	letters   lettersBack                                            // nil: nobody hears of a letter that came back
	goesUnder func() string                                          // a test's own id of the letter that is sent
	now       func() time.Time
	passLimit time.Duration // how long one pass of the sweep may run; 0: sweepPassLimit
	logger    *slog.Logger  // nil: nothing is logged

	// Waits is told how long Azure asked to wait, 0 when it did not say,
	// whichever app the email was of: Azure counts them all together. It hears
	// of this node's emails alone, so not of a sign-in email, which another
	// node sends. Set by the wiring; nil: nobody is told.
	Waits func(asked time.Duration)
}

func (*Service) IntegrationName() string { return "email" }

// Capabilities: the schedule's pass over the send receipts, and the owner's
// connection of the instance.
func (s *Service) Capabilities() []memql.IntegrationCapability {
	return []memql.IntegrationCapability{
		{Name: "operationSweep", Handler: s.operationSweep},
		{Name: "setConnection", Handler: s.connect},
		{Name: "setFeedbackReceiver", Handler: s.setReceiver},
		{Name: "clearFeedbackReceiver", Handler: s.clearReceiver},
	}
}

// Send sends a message through the connection stored now (Sender).
func (s *Service) Send(ctx context.Context, msg Message, as SendAs) error {
	sender, err := s.sender(ctx)
	if err != nil {
		return err
	}
	err = sender.Send(ctx, msg, as)
	if asked, throttled := IsThrottled(err); throttled && s.Waits != nil {
		s.Waits(asked)
	}
	return err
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

// Connected says why nothing could be sent through the stored connection, or nil.
// It asks the provider nothing.
func (s *Service) Connected(ctx context.Context) error {
	_, err := s.sender(ctx)
	return err
}

// DeliveryOutcome reads what a delivery's receipt says (DeliveryOutcomes). It
// reads the stored connection's endpoint only for a receipt that another
// resource may hold (heldElsewhere), which then reads unknown unless the
// connection names the resource it went to; with no connection stored, it reads
// unknown. Every other receipt answers with no connection.
func (s *Service) DeliveryOutcome(ctx context.Context, msg Message, as SendAs) (Outcome, error) {
	return deliveryOutcome(ctx, s.receipts, msg, as, s.endpoint)
}

// AcceptedAt is when a delivery's receipt says the message was submitted, for a
// message it records as accepted (AcceptanceTimes). It needs no connection.
func (s *Service) AcceptedAt(ctx context.Context, msg Message, as SendAs) (time.Time, error) {
	return acceptedAt(ctx, s.receipts, msg, as)
}

// DeliveryStatus is what the delivery report of a message said, as its receipt
// keeps it: "delivered", "bounced" or another of azureDeliveryStatus's names,
// and when. "" while no report came, or for a receipt of another account than
// the caller's. It needs no connection.
func (s *Service) DeliveryStatus(ctx context.Context, msg Message, as SendAs) (string, time.Time, error) {
	account := sendAccount(as)
	op, _, found, err := s.receipts.read(ctx, operationKey(account, msg.IntentID))
	if err != nil || !found || op.AccountID != account {
		return "", time.Time{}, err
	}
	return op.DeliveryStatus, op.DeliveryAt, nil
}

// sender is an ACS sender for the connection stored now, keeping its receipts
// in the Service's store. An instance with no connection, or with one that
// cannot be read or used, is refused for good (notConfigured); a read that
// failed otherwise may pass on its own, and nothing was submitted.
func (s *Service) sender(ctx context.Context) (*ACSSender, error) {
	if s.secret == nil {
		return nil, notConfigured()
	}
	endpoint, err := s.stored(ctx, EndpointSecret)
	if err != nil {
		return nil, err
	}
	key, err := s.stored(ctx, AccessKeySecret)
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

// stored reads one of the connection's secrets. A read that finds no
// connection (unconnected) is refused for good.
func (s *Service) stored(ctx context.Context, name string) (string, error) {
	value, err := s.secret(ctx, name)
	switch {
	case err == nil:
		return value, nil
	case unconnected(err):
		return "", notConfigured()
	}
	return "", notSubmitted(err)
}

// unconnected says whether a failed read of one of the connection's secrets
// found no connection: one nobody stored, one the master key cannot open, or a
// name outside the app's.
func unconnected(err error) bool {
	return memql.IsVariableNotFound(err) || memql.IsSecretUndecryptable(err) || errors.Is(err, app.ErrSecretOutOfScope)
}

// endpoint is the stored connection's endpoint, which DeliveryOutcome compares a
// receipt's with: "" when there is no connection. Only the endpoint's secret is
// read; a read that fails otherwise is its error.
func (s *Service) endpoint(ctx context.Context) (string, error) {
	if s.secret == nil {
		return "", nil
	}
	endpoint, err := s.secret(ctx, EndpointSecret)
	switch {
	case err == nil:
		return endpoint, nil
	case unconnected(err):
		return "", nil
	}
	return "", err
}

// poolHold takes a gate on the gate pool in a transaction of its own, begun on
// the context it is given, so the hold ends when that context does or when it
// is released. A transaction the context lends for this pool
// (GateHold.Context) is not taken, so the hold never ends with the lender's;
// the context's deadline, cancellation and other values are kept. That is safe
// because the email code takes no other key while it holds one of its own.
// With no pool it says which wiring is missing.
func poolHold(gateDB func() *sql.DB) func(context.Context, string) (acsOperationGate, error) {
	return func(ctx context.Context, key string) (acsOperationGate, error) {
		db, err := memql.ResolveWriteGatePool(gateDB, "email", "PluginContext.GateDB")
		if err != nil {
			return nil, err
		}
		hold, err := memql.AcquireGateHold(gatecontext.WithTransaction(ctx, db, nil), db, 0, key)
		if err != nil {
			return nil, err // a nil gate, never a nil *GateHold in the interface
		}
		return hold, nil
	}
}

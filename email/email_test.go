package email

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
)

// The Service is each kind of sender a caller asks for.
var (
	_ Sender           = (*Service)(nil)
	_ Reserver         = (*Service)(nil)
	_ DeliveryOutcomes = (*Service)(nil)
	_ AcceptanceTimes  = (*Service)(nil)
)

// storedKey is the access key of the connection the fixture's instance holds:
// the ACS fixture's key, as it is stored.
var storedKey = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))

// fixtureNow is the fixture's clock.
func fixtureNow() time.Time { return time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC) }

// serviceFixture is the Service of an instance whose stored connection is the
// ACS fixture's endpoint and key, with its receipts in ops.
func serviceFixture(t *testing.T, ops *memoryACSOperations, transport http.RoundTripper, now func() time.Time) *Service {
	t.Helper()
	return &Service{
		receipts: ops,
		secret: func(_ context.Context, name string) (string, error) {
			switch name {
			case EndpointSecret:
				return "https://client.communication.azure.com", nil
			case AccessKeySecret:
				return storedKey, nil
			}
			return "", fmt.Errorf("secret %q: %w", name, memql.ErrVariableNotFound)
		},
		transport: transport,
		now:       now,
	}
}

// signedWith reports whether a request carries ACS's signature of its body
// under key.
func signedWith(r *http.Request, body, key []byte) bool {
	digest := sha256.Sum256(body)
	hash := base64.StdEncoding.EncodeToString(digest[:])
	mac := hmac.New(sha256.New, key)
	_, _ = io.WriteString(mac, r.Method+"\n"+r.URL.RequestURI()+"\n"+r.Header.Get("x-ms-date")+";"+r.URL.Host+";"+hash)
	want := "HMAC-SHA256 SignedHeaders=x-ms-date;host;x-ms-content-sha256&Signature=" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return r.Header.Get("x-ms-content-sha256") == hash && r.Header.Get("Authorization") == want
}

// TestTheEmailPluginRefusesAContextWithNoGatePool: the send receipts take write
// gates on the gate pool, so a plug-in context without one is refused when the
// plug-in is built, not by the first send.
func TestTheEmailPluginRefusesAContextWithNoGatePool(t *testing.T) {
	for _, p := range memql.RegisteredPlugins() {
		if p.Name != "email" {
			continue
		}
		provider, err := p.Factory(memql.PluginContext{})
		if err == nil || provider != nil {
			t.Fatalf("the email plug-in materialized without a gate pool: %v", provider)
		}
		if !strings.Contains(err.Error(), "GateDB") {
			t.Errorf("the refusal does not name PluginContext.GateDB: %v", err)
		}
		return
	}
	t.Fatal("the email plug-in is not registered")
}

// TestEmailGatesWithNoPoolNameTheWiringTheyLack: a receipt's lock with no gate
// pool says which wiring it lacks, and hands back no gate.
func TestEmailGatesWithNoPoolNameTheWiringTheyLack(t *testing.T) {
	gate, err := (&storedACSOperations{hold: poolHold(nil)}).lock(context.Background(), "some-operation")
	if gate != nil || !errors.Is(err, memql.ErrWriteGatePoolMissing) || !strings.Contains(err.Error(), "PluginContext.GateDB") {
		t.Errorf("an unwired send-receipt lock answered %v (gate %v), want ErrWriteGatePoolMissing naming PluginContext.GateDB and no gate", err, gate)
	}
}

// TestAGateOnAnEndedContextIsRefusedAsNoGate: a receipt's gate is taken on the
// context its caller gives, so asking on one that has ended is refused with
// that end, and a refused gate comes back as no gate at all.
func TestAGateOnAnEndedContextIsRefusedAsNoGate(t *testing.T) {
	pool := sql.OpenDB(unreachableDB{})
	defer pool.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	gate, err := poolHold(func() *sql.DB { return pool })(ctx, "email-operation:some-operation")
	if gate != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("a gate asked for on an ended context answered %v (gate %#v), want the context's end and no gate", err, gate)
	}
}

// unreachableDB is a gate pool whose every connection fails.
type unreachableDB struct{}

func (unreachableDB) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("the gate pool is unreachable")
}
func (unreachableDB) Driver() driver.Driver { return nil }

// TestAnUnconnectedInstanceRefusesEverySend: with no connection stored, or one
// that cannot be read or used, every send is refused for good, as not accepted,
// before any lock, receipt or request. A read that failed for another reason
// may pass on its own: nothing was submitted, and the refusal is not permanent.
func TestAnUnconnectedInstanceRefusesEverySend(t *testing.T) {
	msg := Message{IntentID: "unconnected:one", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
	answers := func(endpoint string, err error) func(context.Context, string) (string, error) {
		return func(_ context.Context, name string) (string, error) {
			switch {
			case err != nil:
				return "", err
			case name == EndpointSecret:
				return endpoint, nil
			}
			return storedKey, nil
		}
	}
	for _, tc := range []struct {
		name      string
		secret    func(context.Context, string) (string, error)
		permanent bool
	}{
		{"no secrets wired", nil, true},
		{"nothing stored", answers("", fmt.Errorf("secret %q: %w", EndpointSecret, memql.ErrVariableNotFound)), true},
		{"a value the master key cannot open", answers("", fmt.Errorf("secret %q: %w", EndpointSecret, memql.ErrSecretUndecryptable)), true},
		{"a name outside the app's secrets", answers("", fmt.Errorf("app email: secret %q: %w", EndpointSecret, app.ErrSecretOutOfScope)), true},
		{"an endpoint outside Azure", answers("https://example.com", nil), true},
		{"a read that failed", answers("", errors.New("unavailable")), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ops := &memoryACSOperations{}
			requests := 0
			s := serviceFixture(t, ops, acsRoundTrip(func(*http.Request) (*http.Response, error) {
				requests++
				return nil, errors.New("an unconnected instance reached the network")
			}), fixtureNow)
			s.secret = tc.secret
			sent := s.Send(context.Background(), msg, asClient)
			_, _, reserved := s.Reserve(context.Background(), msg, asClient)
			for call, err := range map[string]error{"Send": sent, "Reserve": reserved, "Connected": s.Connected(context.Background())} {
				switch {
				case !IsNotAccepted(err):
					t.Errorf("%s answered %v, want a refusal of a message not accepted", call, err)
				case tc.permanent && (!errors.Is(err, ErrNotConfigured) || !IsPermanent(err)):
					t.Errorf("%s answered %v, want the permanent refusal of an unconnected instance", call, err)
				case !tc.permanent && (errors.Is(err, ErrNotConfigured) || IsPermanent(err)):
					t.Errorf("%s answered %v, want a refusal that may pass on its own", call, err)
				}
			}
			if requests != 0 || ops.locks != 0 || ops.writes != 0 {
				t.Errorf("%d requests, %d locks and %d receipt writes, want none", requests, ops.locks, ops.writes)
			}
		})
	}
}

// TestTheServiceSendsThroughTheStoredConnection: a send goes to the stored
// endpoint, signed with the stored key, under a receipt in the Service's store.
// The connection is read on every send: once another key is stored, the next
// send is signed with it, by the same Service.
func TestTheServiceSendsThroughTheStoredConnection(t *testing.T) {
	first, second := []byte(strings.Repeat("k", 32)), []byte(strings.Repeat("s", 32))
	var signers []string
	transport := acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.URL.String() != "https://client.communication.azure.com/emails:send?api-version=2025-09-01" {
			t.Errorf("the send went to %s %s", r.Method, r.URL)
		}
		if date := r.Header.Get("x-ms-date"); date != "Thu, 01 Oct 2026 12:00:00 GMT" {
			t.Errorf("the request is dated %q, not by the Service's clock", date)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case signedWith(r, body, first):
			signers = append(signers, "first")
		case signedWith(r, body, second):
			signers = append(signers, "second")
		default:
			signers = append(signers, "neither")
		}
		return accepted(), nil
	})
	ops := &memoryACSOperations{}
	s := serviceFixture(t, ops, transport, fixtureNow)
	msg := Message{IntentID: "stored:one", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
	if err := s.Send(context.Background(), msg, asClient); err != nil {
		t.Fatal(err)
	}
	stored := s.secret
	s.secret = func(ctx context.Context, name string) (string, error) {
		if name == AccessKeySecret {
			return base64.StdEncoding.EncodeToString(second), nil
		}
		return stored(ctx, name)
	}
	msg.IntentID = "stored:two"
	if err := s.Send(context.Background(), msg, asClient); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(signers, []string{"first", "second"}) {
		t.Errorf("the sends were signed with the keys %v, want the first stored key and then the second", signers)
	}
	for _, intent := range []string{"stored:one", "stored:two"} {
		if op := ops.rows[operationKey("client", intent)]; op.Status != "accepted" {
			t.Errorf("the receipt of %s says %q, want accepted", intent, op.Status)
		}
	}
}

// TestTheServiceSaysWhenAzureAsksToWait: whichever app the email was of, since
// Azure counts them all together.
func TestTheServiceSaysWhenAzureAsksToWait(t *testing.T) {
	answers := []*http.Response{accepted(),
		{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"90"}}, Body: http.NoBody},
		{StatusCode: http.StatusUnauthorized, Body: http.NoBody}}
	s := serviceFixture(t, &memoryACSOperations{}, acsRoundTrip(func(*http.Request) (*http.Response, error) {
		answer := answers[0]
		answers = answers[1:]
		return answer, nil
	}), fixtureNow)
	var waits []time.Duration
	s.Waits = func(asked time.Duration) { waits = append(waits, asked) }
	for _, intent := range []string{"taken", "busy", "refused"} {
		_ = s.Send(context.Background(), Message{IntentID: intent, To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}, asClient)
	}
	if !slices.Equal(waits, []time.Duration{90 * time.Second}) {
		t.Errorf("told of the waits %v, want the one of 90 seconds", waits)
	}
}

// TestOutcomesAnswerFromTheReceiptWithoutAConnection: what became of a message
// is read from its receipt, on an instance with no connection, with no lock and
// no request. Only a receipt that another resource than the connected one may
// hold (heldElsewhere) reads the connection, its endpoint alone: with none
// stored, it reads unknown, as the sender would hold it. A refusal of no
// recorded class may have followed a POST Azure took, so it may be held. A
// receipt that provably took nothing, or that Azure recorded failed, reads not
// accepted wherever it went.
func TestOutcomesAnswerFromTheReceiptWithoutAConnection(t *testing.T) {
	ops := &memoryACSOperations{}
	s := serviceFixture(t, ops, acsRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("reading an outcome reached the network")
		return nil, errors.New("unreachable")
	}), fixtureNow)
	var read []string
	s.secret = func(_ context.Context, name string) (string, error) {
		read = append(read, name)
		return "", fmt.Errorf("secret %q: %w", name, memql.ErrVariableNotFound)
	}
	submitted := time.Date(2026, 9, 30, 8, 0, 0, 0, time.UTC)
	ops.rows = map[string]acsOperation{
		operationKey("client", "outcome:accepted"): {AccountID: "client", Status: "accepted", SubmittedAt: submitted},
		operationKey("client", "outcome:rejected"): {AccountID: "client", Status: "rejected", SubmittedAt: submitted},
		operationKey("client", "outcome:untaken"):  {AccountID: "client", Status: "rejected", Refusal: "client", Untaken: true, SubmittedAt: submitted},
		operationKey("client", "outcome:failed"):   {AccountID: "client", Status: "failed", SubmittedAt: submitted},
	}
	for _, tc := range []struct {
		intent  string
		outcome Outcome
		at      time.Time
		read    []string // the connection's secrets its outcome reads
	}{
		{"outcome:accepted", OutcomeAccepted, submitted, nil},
		{"outcome:rejected", OutcomeUnknown, time.Time{}, []string{EndpointSecret}},
		{"outcome:untaken", OutcomeNotAccepted, time.Time{}, nil},
		{"outcome:failed", OutcomeNotAccepted, time.Time{}, nil},
		{"outcome:none", OutcomeUnknown, time.Time{}, nil},
	} {
		msg := Message{IntentID: tc.intent}
		read = nil
		if outcome, err := s.DeliveryOutcome(context.Background(), msg, asClient); err != nil || outcome != tc.outcome {
			t.Errorf("the outcome of %s is %v (%v), want %v", tc.intent, outcome, err, tc.outcome)
		}
		if !slices.Equal(read, tc.read) {
			t.Errorf("the outcome of %s read the secrets %v, want %v", tc.intent, read, tc.read)
		}
		if at, err := s.AcceptedAt(context.Background(), msg, asClient); err != nil || !at.Equal(tc.at) {
			t.Errorf("%s was accepted at %v (%v), want %v", tc.intent, at, err, tc.at)
		}
	}
	if ops.locks != 0 || ops.writes != 0 {
		t.Errorf("reading outcomes took %d locks and made %d receipt writes, want none", ops.locks, ops.writes)
	}
}

// TestTheServiceSaysWhatADeliveryReportSaid: a message's receipt keeps the
// status its delivery report gave and when; "" while none came. A receipt kept
// under another account reads as none, and a read that fails is the answer's
// error.
func TestTheServiceSaysWhatADeliveryReportSaid(t *testing.T) {
	reported := time.Date(2026, 9, 30, 8, 1, 0, 0, time.UTC)
	ops := &memoryACSOperations{rows: map[string]acsOperation{
		operationKey("client", "report:bounced"):  {AccountID: "client", Status: "succeeded", DeliveryStatus: "bounced", DeliveryAt: reported},
		operationKey("client", "report:awaited"):  {AccountID: "client", Status: "accepted"},
		operationKey("client", "report:stranger"): {AccountID: "another", Status: "succeeded", DeliveryStatus: "delivered", DeliveryAt: reported},
	}, failRead: map[string]bool{operationKey("client", "report:unread"): true}}
	s := serviceFixture(t, ops, nil, fixtureNow)
	for _, tc := range []struct {
		intent, status string
		at             time.Time
		fails          bool
	}{
		{intent: "report:bounced", status: "bounced", at: reported},
		{intent: "report:awaited"},
		{intent: "report:stranger"},
		{intent: "report:none"},
		{intent: "report:unread", fails: true},
		{intent: ""},
	} {
		status, at, err := s.DeliveryStatus(context.Background(), Message{IntentID: tc.intent}, asClient)
		if status != tc.status || !at.Equal(tc.at) || (err != nil) != tc.fails {
			t.Errorf("%s was reported %q at %v (%v), want %q at %v", tc.intent, status, at, err, tc.status, tc.at)
		}
	}
	if ops.locks != 0 || ops.writes != 0 {
		t.Errorf("reading a report took %d locks and made %d receipt writes, want none", ops.locks, ops.writes)
	}
}

// TestAReceiptAnotherResourceMayHoldReadsUnknown: a receipt that may be
// submitted again, but that the resource its POST went to may hold
// (heldElsewhere), reads not accepted while the connection names that
// resource, and unknown while it names another, as the sender then holds it.
// Its outcome reads the connection's endpoint alone. A read of it that fails is
// that outcome's error; an outcome that needs no connection still answers.
func TestAReceiptAnotherResourceMayHoldReadsUnknown(t *testing.T) {
	ops := &memoryACSOperations{}
	s := serviceFixture(t, ops, acsRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("reading an outcome reached the network")
		return nil, errors.New("unreachable")
	}), fixtureNow)
	stored := s.secret
	var read []string
	s.secret = func(ctx context.Context, name string) (string, error) {
		read = append(read, name)
		return stored(ctx, name)
	}
	// A server error: Azure may have taken the POST.
	here := acsOperation{AccountID: "client", Endpoint: "https://client.communication.azure.com", Status: "rejected", Refusal: "server"}
	elsewhere := here
	elsewhere.Endpoint = "https://old.communication.azure.com"
	ops.rows = map[string]acsOperation{
		operationKey("client", "held:here"):       here,
		operationKey("client", "held:elsewhere"):  elsewhere,
		operationKey("client", "taken:elsewhere"): {AccountID: "client", Endpoint: elsewhere.Endpoint, Status: "accepted"},
	}
	for intent, want := range map[string]Outcome{"held:here": OutcomeNotAccepted, "held:elsewhere": OutcomeUnknown} {
		read = nil
		if outcome, err := s.DeliveryOutcome(context.Background(), Message{IntentID: intent}, asClient); err != nil || outcome != want {
			t.Errorf("the outcome of %s is %v (%v), want %v", intent, outcome, err, want)
		}
		if !slices.Equal(read, []string{EndpointSecret}) {
			t.Errorf("the outcome of %s read the secrets %v, want the endpoint's alone", intent, read)
		}
	}
	unreadable := errors.New("the instance secrets could not be read")
	s.secret = func(context.Context, string) (string, error) { return "", unreadable }
	if outcome, err := s.DeliveryOutcome(context.Background(), Message{IntentID: "held:here"}, asClient); !errors.Is(err, unreadable) || outcome != OutcomeUnknown {
		t.Errorf("with the connection unreadable, a receipt a resource may hold reads %v (%v), want unknown and the read's error", outcome, err)
	}
	if outcome, err := s.DeliveryOutcome(context.Background(), Message{IntentID: "taken:elsewhere"}, asClient); err != nil || outcome != OutcomeAccepted {
		t.Errorf("with the connection unreadable, an accepted receipt reads %v (%v), want accepted", outcome, err)
	}
	if ops.locks != 0 || ops.writes != 0 {
		t.Errorf("reading outcomes took %d locks and made %d receipt writes, want none", ops.locks, ops.writes)
	}
}

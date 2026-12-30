package email

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// The delivery reports Azure Event Grid posts for the instance's ACS
// resource: the receiver's authentication, the batch it takes, and what a
// report it matched with its send receipt records.

// The receiver the tests configure, and the send its reports are about. Every
// value is a test value.
const (
	feedbackAccount      = "self"
	feedbackBearer       = "test-feedback-bearer-0123456789abcdef"
	feedbackSubscription = "test-feedback-subscription"
	feedbackTopic        = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/test/providers/Microsoft.Communication/CommunicationServices/test"
	feedbackMessage      = "0d2c1f6e-5b4a-4c3d-9e8f-7a6b5c4d3e2f"
	feedbackRecipient    = "person@example.test"
	feedbackSender       = "news@example.test"
	feedbackKey          = "receipt-1"
)

// feedbackNow is the receiver's clock.
var feedbackNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// sealedReceiver is the sealed receiver's plaintext, as the owner's builtin
// writes it.
func sealedReceiver(account, bearer, subscription, topic string) string {
	value, _ := json.Marshal(map[string]string{"accountId": account, "secret": bearer, "subscription": subscription, "topic": topic})
	return string(value)
}

// feedbackLog is the order of what a report took, wrote and gave back, across
// the receipt store and the outcomes.
type feedbackLog struct {
	mu     sync.Mutex
	events []string
}

func (l *feedbackLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func (l *feedbackLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

// feedbackStore is the receipt store a report is matched in: its receipts by
// key, and a lock per key that waits, as the write gate does. A read hands out
// a copy, so only a write changes a receipt. The failWrite-th write fails, and
// a lookup fails with failFind.
type feedbackStore struct {
	log *feedbackLog

	mu        sync.Mutex
	rows      map[string]acsOperation
	locks     map[string]*sync.Mutex
	writes    int
	failWrite int
	failFind  error
}

func copyReceipt(op acsOperation) acsOperation {
	op.DeliveryEvents = maps.Clone(op.DeliveryEvents)
	return op
}

func (s *feedbackStore) lock(ctx context.Context, key string) (acsOperationGate, error) {
	s.mu.Lock()
	if s.locks == nil {
		s.locks = map[string]*sync.Mutex{}
	}
	lock := s.locks[key]
	if lock == nil {
		lock = &sync.Mutex{}
		s.locks[key] = lock
	}
	s.mu.Unlock()
	lock.Lock()
	s.log.add("lock " + key)
	var once sync.Once
	return connectionGate{
		verify:  func(context.Context) error { return ctx.Err() },
		release: func() { once.Do(func() { s.log.add("release " + key); lock.Unlock() }) },
	}, nil
}

func (s *feedbackStore) read(_ context.Context, key string) (acsOperation, time.Time, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, found := s.rows[key]
	return copyReceipt(op), time.Time{}, found, nil
}

func (s *feedbackStore) write(_ context.Context, key string, op acsOperation, _ time.Time) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if s.writes == s.failWrite {
		return time.Time{}, errors.New("lost write")
	}
	s.rows[key] = copyReceipt(op)
	s.log.add("write " + key)
	return time.Now(), nil
}

func (s *feedbackStore) pending(context.Context, time.Time) ([]string, error) { return nil, nil }

func (s *feedbackStore) byMessage(_ context.Context, account, messageID string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failFind != nil {
		return nil, s.failFind
	}
	var keys []string
	for key, op := range s.rows {
		if op.AccountID == account && op.ID == messageID {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys, nil
}

func (s *feedbackStore) receipt(key string) acsOperation {
	s.mu.Lock()
	defer s.mu.Unlock()
	return copyReceipt(s.rows[key])
}

// feedbackOutcomes records what a report says outside its receipt: each
// report applied, whether its locks were held then, and the errors scripted
// for the next applies.
type feedbackOutcomes struct {
	log *feedbackLog

	mu      sync.Mutex
	applied []DeliveryReport
	engaged []EngagementReport
	unheld  int
	fail    []error
	holdErr error
}

func (o *feedbackOutcomes) HoldDelivery(_ context.Context, r DeliveryReport) (DeliveryGate, error) {
	o.log.add("hold outcomes " + r.Status)
	if o.holdErr != nil {
		return nil, o.holdErr
	}
	var once sync.Once
	return connectionGate{
		verify:  func(ctx context.Context) error { return ctx.Err() },
		release: func() { once.Do(func() { o.log.add("release outcomes") }) },
	}, nil
}

func (o *feedbackOutcomes) ApplyDelivery(ctx context.Context, r DeliveryReport) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if r.Held == nil || r.Held(ctx) != nil {
		o.unheld++
	}
	o.applied = append(o.applied, r)
	if len(o.fail) > 0 {
		err := o.fail[0]
		o.fail = o.fail[1:]
		return err
	}
	return nil
}

func (o *feedbackOutcomes) ApplyEngagement(_ context.Context, r EngagementReport) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.engaged = append(o.engaged, r)
	if len(o.fail) > 0 {
		err := o.fail[0]
		o.fail = o.fail[1:]
		return err
	}
	return nil
}

func (o *feedbackOutcomes) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.applied)
}

// feedbackFixture is a receiver configured for feedbackAccount, whose store
// holds the receipt of one send, accepted: the message feedbackMessage from
// feedbackSender to feedbackRecipient, a journey's step whose delivery row is
// delivery-1.
type feedbackFixture struct {
	service  *Service
	store    *feedbackStore
	outcomes *feedbackOutcomes
	log      *feedbackLog
	logs     *bytes.Buffer
	receiver string // the sealed receiver's plaintext; "" when none is stored
	handler  http.Handler
}

// feedbackSend is the receipt the fixture's store holds.
func feedbackSend() acsOperation {
	return acsOperation{
		ID: feedbackMessage, AccountID: feedbackAccount, Endpoint: "https://x.communication.azure.com",
		Intent: "campaign-single:receipt-r1", DeliveryID: "delivery-1",
		RecipientDigest: azureMailboxDigest(feedbackRecipient), SenderDigest: azureMailboxDigest(feedbackSender),
		Status: "accepted", SubmittedAt: feedbackNow.Add(-2 * time.Hour), NextPollAt: feedbackNow.Add(5 * time.Minute),
	}
}

func newFeedbackFixture(t *testing.T) *feedbackFixture {
	t.Helper()
	log := &feedbackLog{}
	f := &feedbackFixture{
		store:    &feedbackStore{log: log, rows: map[string]acsOperation{feedbackKey: feedbackSend()}},
		outcomes: &feedbackOutcomes{log: log},
		log:      log,
		logs:     &bytes.Buffer{},
		receiver: sealedReceiver(feedbackAccount, feedbackBearer, feedbackSubscription, feedbackTopic),
	}
	f.service = &Service{
		receipts: f.store,
		now:      func() time.Time { return feedbackNow },
		logger:   slog.New(slog.NewJSONHandler(f.logs, nil)),
		secret: func(_ context.Context, name string) (string, error) {
			if name != FeedbackSecret || f.receiver == "" {
				return "", fmt.Errorf("secret %q: %w", name, memql.ErrVariableNotFound)
			}
			return f.receiver, nil
		},
	}
	f.handler = f.service.FeedbackHandler(f.outcomes)
	return f
}

// notification is the headers Event Grid sends with each delivery of the
// subscription the receiver is configured for.
func notification() http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+feedbackBearer)
	h.Set("X-Memql-Email-Account", feedbackAccount)
	h.Set("Aeg-Subscription-Name", feedbackSubscription)
	h.Set("Aeg-Event-Type", "Notification")
	h.Set("Content-Type", "application/json")
	return h
}

// handshake is notification's headers for the subscription's validation.
func handshake() http.Header {
	h := notification()
	h.Set("Aeg-Event-Type", "SubscriptionValidation")
	return h
}

func (f *feedbackFixture) send(t *testing.T, method string, header http.Header, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "https://os.example.test"+FeedbackPath, body)
	r.Header = header
	answer := httptest.NewRecorder()
	f.handler.ServeHTTP(answer, r)
	return answer
}

func (f *feedbackFixture) post(t *testing.T, header http.Header, body string) *httptest.ResponseRecorder {
	t.Helper()
	return f.send(t, http.MethodPost, header, strings.NewReader(body))
}

// deliveryEvent is Event Grid's event for one delivery report about the
// fixture's send: the provider's status, at the attempt's time.
func deliveryEvent(status string, at time.Time) map[string]any {
	return map[string]any{
		"id": "event-" + status + "-" + at.Format(time.RFC3339Nano), "topic": feedbackTopic,
		"eventType": "Microsoft.Communication.EmailDeliveryReportReceived", "eventTime": at, "dataVersion": "1.0",
		"subject": "sender/" + feedbackSender + "/message/" + feedbackMessage,
		"data": map[string]any{
			"sender": feedbackSender, "recipient": feedbackRecipient, "messageId": feedbackMessage,
			"status": status, "deliveryAttemptTimeStamp": at,
		},
	}
}

// engagementEvent is Event Grid's event for the fixture's message opened, or a
// link of it followed.
func engagementEvent(kind, link string) map[string]any {
	return map[string]any{
		"id": "event-" + kind, "topic": feedbackTopic,
		"eventType": "Microsoft.Communication.EmailEngagementTrackingReportReceived", "eventTime": feedbackNow, "dataVersion": "1.0",
		"data": map[string]any{
			"sender": feedbackSender, "messageId": feedbackMessage, "userActionTimeStamp": feedbackNow,
			"engagementContext": link, "userAgent": "Example/1.0", "engagementType": kind,
		},
	}
}

// validationEvent is Event Grid's event asking the receiver to prove itself.
func validationEvent(code string) map[string]any {
	return map[string]any{
		"id": "event-validation", "topic": feedbackTopic, "eventType": "Microsoft.EventGrid.SubscriptionValidationEvent",
		"eventTime": feedbackNow, "data": map[string]any{"validationCode": code},
	}
}

func batch(t *testing.T, events ...map[string]any) string {
	t.Helper()
	body, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// untouched fails the test if a report took a lock, applied an outcome or
// wrote its receipt.
func (f *feedbackFixture) untouched(t *testing.T, what string) {
	t.Helper()
	if events, applied := f.log.list(), f.outcomes.count(); len(events) != 0 || applied != 0 {
		t.Errorf("%s: the receiver did %v and applied %d reports, want nothing", what, events, applied)
	}
	if got := f.store.receipt(feedbackKey); got.DeliveryStatus != "" || len(got.DeliveryEvents) != 0 {
		t.Errorf("%s: the receipt says %q %v, want no outcome", what, got.DeliveryStatus, got.DeliveryEvents)
	}
}

// TestFeedbackAnswersPostAlone: any other method is answered 405, with Allow:
// POST, before anything is read.
func TestFeedbackAnswersPostAlone(t *testing.T) {
	f := newFeedbackFixture(t)
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
		answer := f.send(t, method, notification(), strings.NewReader(batch(t, deliveryEvent("Delivered", feedbackNow))))
		if answer.Code != http.StatusMethodNotAllowed || answer.Header().Get("Allow") != http.MethodPost || answer.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s answered %d with Allow %q and Cache-Control %q, want 405, POST and no-store", method, answer.Code, answer.Header().Get("Allow"), answer.Header().Get("Cache-Control"))
		}
	}
	f.untouched(t, "other methods")
}

// TestFeedbackRefusesWhatItCannotAuthenticate: each of the four headers must
// come exactly once, not empty and not combined; the account must be a bare
// id and the one the receiver is configured for; the scheme Bearer, with the
// configured secret byte for byte; and the subscription the configured one.
// Without a receiver, or with a cleared one, every report is refused. Each
// refusal is 401, takes no lock and applies nothing.
func TestFeedbackRefusesWhatItCannotAuthenticate(t *testing.T) {
	for name, change := range map[string]func(http.Header, *feedbackFixture){
		"no Authorization":   func(h http.Header, _ *feedbackFixture) { h.Del("Authorization") },
		"no account":         func(h http.Header, _ *feedbackFixture) { h.Del("X-Memql-Email-Account") },
		"no subscription":    func(h http.Header, _ *feedbackFixture) { h.Del("Aeg-Subscription-Name") },
		"no event type":      func(h http.Header, _ *feedbackFixture) { h.Del("Aeg-Event-Type") },
		"two Authorizations": func(h http.Header, _ *feedbackFixture) { h.Add("Authorization", "Bearer "+feedbackBearer) },
		"two accounts":       func(h http.Header, _ *feedbackFixture) { h.Add("X-Memql-Email-Account", feedbackAccount) },
		"two subscriptions":  func(h http.Header, _ *feedbackFixture) { h.Add("Aeg-Subscription-Name", feedbackSubscription) },
		"two event types":    func(h http.Header, _ *feedbackFixture) { h.Add("Aeg-Event-Type", "Notification") },
		"an empty account":   func(h http.Header, _ *feedbackFixture) { h.Set("X-Memql-Email-Account", "") },
		"combined Authorizations": func(h http.Header, _ *feedbackFixture) {
			h.Set("Authorization", "Bearer "+feedbackBearer+", Bearer other")
		},
		"an account with a slash":   func(h http.Header, _ *feedbackFixture) { h.Set("X-Memql-Email-Account", "self/other") },
		"an account with a space":   func(h http.Header, _ *feedbackFixture) { h.Set("X-Memql-Email-Account", "self other") },
		"a canonical account":       func(h http.Header, _ *feedbackFixture) { h.Set("X-Memql-Email-Account", "v1:accounts:account:self") },
		"another account":           func(h http.Header, _ *feedbackFixture) { h.Set("X-Memql-Email-Account", "client-b") },
		"the account in capitals":   func(h http.Header, _ *feedbackFixture) { h.Set("X-Memql-Email-Account", "SELF") },
		"the Basic scheme":          func(h http.Header, _ *feedbackFixture) { h.Set("Authorization", "Basic "+feedbackBearer) },
		"a scheme alone":            func(h http.Header, _ *feedbackFixture) { h.Set("Authorization", "Bearer") },
		"a scheme and a space":      func(h http.Header, _ *feedbackFixture) { h.Set("Authorization", "Bearer ") },
		"a tab after the scheme":    func(h http.Header, _ *feedbackFixture) { h.Set("Authorization", "Bearer\t"+feedbackBearer) },
		"no space after the scheme": func(h http.Header, _ *feedbackFixture) { h.Set("Authorization", "Bearer"+feedbackBearer) },
		"an over-long credential":   func(h http.Header, _ *feedbackFixture) { h.Set("Authorization", "Bearer "+strings.Repeat("a", 600)) },
		"the wrong secret":          func(h http.Header, _ *feedbackFixture) { h.Set("Authorization", "Bearer wrong-"+feedbackBearer) },
		"the secret in capitals": func(h http.Header, _ *feedbackFixture) {
			h.Set("Authorization", "Bearer "+strings.ToUpper(feedbackBearer))
		},
		"a space after the secret": func(h http.Header, _ *feedbackFixture) { h.Set("Authorization", "Bearer "+feedbackBearer+" ") },
		"the wrong subscription":   func(h http.Header, _ *feedbackFixture) { h.Set("Aeg-Subscription-Name", "other-subscription") },
		"no receiver":              func(_ http.Header, f *feedbackFixture) { f.receiver = "" },
		"a cleared receiver":       func(_ http.Header, f *feedbackFixture) { f.receiver = "{}" },
		"a receiver of another account": func(_ http.Header, f *feedbackFixture) {
			f.receiver = sealedReceiver("client-b", feedbackBearer, feedbackSubscription, feedbackTopic)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFeedbackFixture(t)
			h := notification()
			change(h, f)
			answer := f.post(t, h, batch(t, deliveryEvent("Bounced", feedbackNow)))
			if answer.Code != http.StatusUnauthorized || answer.Body.String() != "invalid email feedback authorization\n" {
				t.Errorf("answered %d %q, want 401 invalid email feedback authorization", answer.Code, answer.Body.String())
			}
			f.untouched(t, name)
		})
	}
}

// TestFeedbackAuthenticatesAsEventGridSends: the scheme is matched in any
// case and may be followed by more than one space, the subscription's name
// and the event's topic are matched in any case, and the topic percent-
// encoded.
func TestFeedbackAuthenticatesAsEventGridSends(t *testing.T) {
	for name, change := range map[string]func(http.Header, map[string]any){
		"as configured":            func(http.Header, map[string]any) {},
		"the scheme in mixed case": func(h http.Header, _ map[string]any) { h.Set("Authorization", "bEaReR "+feedbackBearer) },
		"spaces after the scheme":  func(h http.Header, _ map[string]any) { h.Set("Authorization", "Bearer   "+feedbackBearer) },
		"the subscription in capitals": func(h http.Header, _ map[string]any) {
			h.Set("Aeg-Subscription-Name", strings.ToUpper(feedbackSubscription))
		},
		"the topic in lower case": func(_ http.Header, e map[string]any) { e["topic"] = strings.ToLower(feedbackTopic) },
		"the topic with an encoded byte": func(_ http.Header, e map[string]any) {
			e["topic"] = strings.Replace(feedbackTopic, "/test", "/%74est", 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFeedbackFixture(t)
			h, event := handshake(), validationEvent("test-validation-code")
			change(h, event)
			answer := f.post(t, h, batch(t, event))
			if answer.Code != http.StatusOK || answer.Body.String() != `{"validationResponse":"test-validation-code"}`+"\n" {
				t.Errorf("answered %d %q, want 200 with the validation code", answer.Code, answer.Body.String())
			}
		})
	}
}

// countingReader counts the bytes read from it.
type countingReader struct {
	r    io.Reader
	read int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += n
	return n, err
}

// TestFeedbackRefusesBeforeReadingTheBody: a request it cannot authenticate is
// refused with 401 whatever its size, and its body is never read.
func TestFeedbackRefusesBeforeReadingTheBody(t *testing.T) {
	f := newFeedbackFixture(t)
	h := notification()
	h.Set("Authorization", "Bearer wrong-"+feedbackBearer)
	body := &countingReader{r: strings.NewReader(strings.Repeat("x", 2<<20))}
	if answer := f.send(t, http.MethodPost, h, body); answer.Code != http.StatusUnauthorized || body.read != 0 {
		t.Errorf("answered %d having read %d bytes, want 401 having read none", answer.Code, body.read)
	}
	f.untouched(t, "an unauthenticated body of 2 MiB")
}

// TestFeedbackRefusesMalformedBatches: an authenticated batch over 1 MiB is
// 413; one that is not a JSON array of 1 to 5,000 events, Event Grid's largest
// batch, is 400. None of them applies anything. 100 events are taken.
func TestFeedbackRefusesMalformedBatches(t *testing.T) {
	many := func(n int) string {
		events := make([]map[string]any, n)
		for i := range events {
			events[i] = deliveryEvent("Delivered", feedbackNow.Add(-time.Duration(n-i)*time.Second))
		}
		return batch(t, events...)
	}
	for name, c := range map[string]struct {
		body string
		code int
	}{
		"over 1 MiB":   {"[" + strings.Repeat(" ", 1<<20) + "]", http.StatusRequestEntityTooLarge},
		"not JSON":     {"[", http.StatusBadRequest},
		"an object":    {`{}`, http.StatusBadRequest},
		"no events":    {`[]`, http.StatusBadRequest},
		"5,001 events": {"[" + strings.Repeat("{},", 5000) + "{}]", http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFeedbackFixture(t)
			if answer := f.post(t, notification(), c.body); answer.Code != c.code {
				t.Errorf("answered %d %q, want %d", answer.Code, answer.Body.String(), c.code)
			}
			f.untouched(t, name)
		})
	}
	f := newFeedbackFixture(t)
	if answer := f.post(t, notification(), many(100)); answer.Code != http.StatusNoContent {
		t.Errorf("100 events answered %d %q, want 204", answer.Code, answer.Body.String())
	}
}

// TestFeedbackSetsAsideEventsItCannotTake: in an authenticated batch, an
// event with no id, an id over 256 bytes, or a topic that is not the
// configured resource's is not one the receiver takes. It is set aside:
// answered 204, so Event Grid neither sends it again nor counts a failed
// delivery, with nothing applied, and its cause logged once a minute.
func TestFeedbackSetsAsideEventsItCannotTake(t *testing.T) {
	for name, c := range map[string]struct {
		change func(map[string]any)
		cause  string
	}{
		"an event with no id":   {func(e map[string]any) { e["id"] = "" }, "invalid_event"},
		"an id over 256 bytes":  {func(e map[string]any) { e["id"] = strings.Repeat("e", 257) }, "invalid_event"},
		"another resource":      {func(e map[string]any) { e["topic"] = feedbackTopic + "-other" }, "foreign_event"},
		"no topic":              {func(e map[string]any) { delete(e, "topic") }, "foreign_event"},
		"a topic badly encoded": {func(e map[string]any) { e["topic"] = feedbackTopic + "%zz" }, "foreign_event"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFeedbackFixture(t)
			event := deliveryEvent("Bounced", feedbackNow)
			c.change(event)
			for range 2 {
				if answer := f.post(t, notification(), batch(t, event)); answer.Code != http.StatusNoContent {
					t.Errorf("answered %d %q, want 204", answer.Code, answer.Body.String())
				}
			}
			f.untouched(t, name)
			if logs := f.logs.String(); strings.Count(logs, `"cause":"`+c.cause+`"`) != 1 {
				t.Errorf("logged %q, want the cause %s once", logs, c.cause)
			}
		})
	}
}

// TestFeedbackAnswersTheSubscriptionHandshake: a lone validation event, sent
// as a SubscriptionValidation, is answered with its code, and only once the
// request is authenticated. A validation event sent as a Notification, with
// no code, or beside another event is refused.
func TestFeedbackAnswersTheSubscriptionHandshake(t *testing.T) {
	f := newFeedbackFixture(t)
	answer := f.post(t, handshake(), batch(t, validationEvent("test-validation-code")))
	if answer.Code != http.StatusOK || answer.Header().Get("Content-Type") != "application/json" ||
		answer.Body.String() != `{"validationResponse":"test-validation-code"}`+"\n" {
		t.Errorf("the handshake answered %d %q %q, want 200 with the code as JSON", answer.Code, answer.Header().Get("Content-Type"), answer.Body.String())
	}
	wrong := handshake()
	wrong.Set("Authorization", "Bearer wrong-"+feedbackBearer)
	if answer := f.post(t, wrong, batch(t, validationEvent("test-validation-code"))); answer.Code != http.StatusUnauthorized || strings.Contains(answer.Body.String(), "test-validation-code") {
		t.Errorf("an unauthenticated handshake answered %d %q, want 401 without the code", answer.Code, answer.Body.String())
	}
	for name, body := range map[string]string{
		"sent as a notification": batch(t, validationEvent("test-validation-code")),
		"with no code":           batch(t, validationEvent("")),
		"with a code over 512":   batch(t, validationEvent(strings.Repeat("c", 513))),
		"beside a report":        batch(t, validationEvent("test-validation-code"), deliveryEvent("Delivered", feedbackNow)),
	} {
		h := handshake()
		if name == "sent as a notification" {
			h = notification()
		}
		if answer := f.post(t, h, body); answer.Code != http.StatusBadRequest || strings.Contains(answer.Body.String(), "test-validation-code") {
			t.Errorf("a handshake %s answered %d %q, want 400 without the code", name, answer.Code, answer.Body.String())
		}
	}
	f.untouched(t, "the handshakes")
}

// TestFeedbackTakesNotificationsAlone: delivery reports sent under any event
// type but Notification are refused, and applied nowhere.
func TestFeedbackTakesNotificationsAlone(t *testing.T) {
	for _, kind := range []string{"SubscriptionValidation", "SubscriptionDeletion", "notification"} {
		f := newFeedbackFixture(t)
		h := notification()
		h.Set("Aeg-Event-Type", kind)
		if answer := f.post(t, h, batch(t, deliveryEvent("Bounced", feedbackNow))); answer.Code != http.StatusBadRequest {
			t.Errorf("reports sent as %s answered %d, want 400", kind, answer.Code)
		}
		f.untouched(t, kind)
	}
}

// TestFeedbackClassifiesProviderStatuses: the seven statuses ACS reports are
// the receiver's; any other, a report not about delivery, or one whose
// message id, addresses or time it cannot take, is set aside: answered 204,
// applied nowhere, and logged as an invalid event.
func TestFeedbackClassifiesProviderStatuses(t *testing.T) {
	for provider, want := range map[string]string{
		"Delivered": "delivered", "Suppressed": "suppressed", "Bounced": "bounced", "Quarantined": "quarantined",
		"FilteredSpam": "filtered-spam", "Expanded": "expanded", "Failed": "failed",
	} {
		if got := azureDeliveryStatus(provider); got != want {
			t.Errorf("the status %s classifies as %q, want %q", provider, got, want)
		}
	}
	for name, change := range map[string]func(event, data map[string]any){
		"a status ACS does not report": func(_, d map[string]any) { d["status"] = "Succeeded" },
		"a running status":             func(_, d map[string]any) { d["status"] = "Running" },
		"a complaint":                  func(_, d map[string]any) { d["status"] = "Complaint" },
		"a soft bounce":                func(_, d map[string]any) { d["status"] = "SoftBounce" },
		"a status in lower case":       func(_, d map[string]any) { d["status"] = "delivered" },
		"no status":                    func(_, d map[string]any) { d["status"] = "" },
		"an engagement report": func(e, _ map[string]any) {
			e["eventType"] = "Microsoft.Communication.EmailEngagementTrackingReportReceived"
		},
		"a message id that is no UUID": func(_, d map[string]any) { d["messageId"] = "not-a-uuid" },
		"a named recipient":            func(_, d map[string]any) { d["recipient"] = "Person <" + feedbackRecipient + ">" },
		"no recipient":                 func(_, d map[string]any) { d["recipient"] = "" },
		"a sender that is no address":  func(_, d map[string]any) { d["sender"] = "news" },
		"no attempt time":              func(_, d map[string]any) { delete(d, "deliveryAttemptTimeStamp") },
		"an attempt 11 minutes ahead":  func(_, d map[string]any) { d["deliveryAttemptTimeStamp"] = feedbackNow.Add(11 * time.Minute) },
		"data that is no object":       func(e, _ map[string]any) { e["data"] = "Bounced" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFeedbackFixture(t)
			event := deliveryEvent("Bounced", feedbackNow)
			data, _ := event["data"].(map[string]any)
			change(event, data)
			if answer := f.post(t, notification(), batch(t, event)); answer.Code != http.StatusNoContent {
				t.Errorf("answered %d %q, want 204", answer.Code, answer.Body.String())
			}
			f.untouched(t, name)
			if logs := f.logs.String(); !strings.Contains(logs, `"cause":"invalid_event"`) {
				t.Errorf("logged %q, want the cause invalid_event", logs)
			}
		})
	}
}

// TestFeedbackHandsEngagementToTheOutcomes: a message opened and a link
// followed, in either spelling of the kind, with what the receipt says of the
// message; no lock is taken and the receipt stays as it was.
func TestFeedbackHandsEngagementToTheOutcomes(t *testing.T) {
	f := newFeedbackFixture(t)
	const link = "https://shop.example.test/new"
	if answer := f.post(t, notification(), batch(t, engagementEvent("view", ""), engagementEvent("Click", link))); answer.Code != http.StatusNoContent {
		t.Fatalf("answered %d %q, want 204", answer.Code, answer.Body.String())
	}
	opened := EngagementReport{AccountID: feedbackAccount, DeliveryID: "delivery-1", MessageID: feedbackMessage, Kind: EngagementOpened}
	clicked := opened
	clicked.Kind, clicked.Link = EngagementClicked, link
	if !reflect.DeepEqual(f.outcomes.engaged, []EngagementReport{opened, clicked}) {
		t.Errorf("handed over %+v", f.outcomes.engaged)
	}
	f.untouched(t, "two engagement reports")

	f.outcomes.fail = []error{ErrDeliveryNotRecorded}
	if answer := f.post(t, notification(), batch(t, engagementEvent("View", ""))); answer.Code != http.StatusServiceUnavailable || answer.Header().Get("Retry-After") != "15" {
		t.Errorf("before the delivery is recorded it answered %d, want 503", answer.Code)
	}
	for name, change := range map[string]func(data map[string]any){
		"a kind ACS does not report":   func(d map[string]any) { d["engagementType"] = "Forward" },
		"a message id that is no UUID": func(d map[string]any) { d["messageId"] = "not-a-uuid" },
		"another sender's":             func(d map[string]any) { d["sender"] = "other@client.test" },
		"a message no receipt holds":   func(d map[string]any) { d["messageId"] = "11111111-2222-4333-8444-555555555555" },
	} {
		f := newFeedbackFixture(t)
		event := engagementEvent("View", "")
		change(event["data"].(map[string]any))
		if answer := f.post(t, notification(), batch(t, event)); answer.Code != http.StatusNoContent || len(f.outcomes.engaged) != 0 {
			t.Errorf("%s: answered %d and handed over %+v, want 204 and nothing", name, answer.Code, f.outcomes.engaged)
		}
	}
}

// TestFeedbackWarnsOncePerReasonAndNamesNothing: each reason for a refusal is
// logged once a minute on a node, however often it comes, with nothing beside
// it: no header, secret, account, subscription, length or address.
func TestFeedbackWarnsOncePerReasonAndNamesNothing(t *testing.T) {
	f := newFeedbackFixture(t)
	reasons := map[string]func(http.Header){
		"invalid_headers":       func(h http.Header) { h.Del("Aeg-Event-Type") },
		"invalid_account":       func(h http.Header) { h.Set("X-Memql-Email-Account", "private-account/x") },
		"invalid_bearer_scheme": func(h http.Header) { h.Set("Authorization", "Basic private-credential") },
		"receiver_unconfigured": func(h http.Header) { h.Set("X-Memql-Email-Account", "private-account") },
		"credential_mismatch":   func(h http.Header) { h.Set("Authorization", "Bearer private-credential") },
		"subscription_mismatch": func(h http.Header) { h.Set("Aeg-Subscription-Name", "private-subscription") },
	}
	for range 3 {
		for _, change := range reasons {
			h := notification()
			change(h)
			if answer := f.post(t, h, batch(t, deliveryEvent("Bounced", feedbackNow))); answer.Code != http.StatusUnauthorized {
				t.Fatalf("answered %d, want 401", answer.Code)
			}
		}
	}
	logged := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(f.logs.String()), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("the log line %q is not JSON: %v", line, err)
		}
		if keys := slices.Sorted(maps.Keys(entry)); !slices.Equal(keys, []string{"level", "msg", "reason", "time"}) {
			t.Errorf("a refusal was logged with the fields %v, want level, msg, reason and time", keys)
		}
		for _, private := range []string{"private-", feedbackBearer, feedbackSubscription, feedbackRecipient} {
			if strings.Contains(line, private) {
				t.Errorf("a refusal's log line holds %q", private)
			}
		}
		logged[fmt.Sprint(entry["reason"])]++
	}
	for reason := range reasons {
		if logged[reason] != 1 {
			t.Errorf("the reason %s was logged %d times, want once", reason, logged[reason])
		}
	}
	if len(logged) != len(reasons) {
		t.Errorf("the reasons logged are %v, want the six", logged)
	}
}

// TestFeedbackSetsAsideAReportItCanNeverMatch: a report is applied only to the
// one receipt of the configured account that holds its message id, and only
// while that receipt names the report's recipient and sender. A receipt is
// written before its message is posted, so a report that matches none now
// never will: a sign-in's, another organization's, one sent before the
// receiver. Such a report is set aside: answered 204, so Event Grid neither
// sends it again nor slows its deliveries, with nothing applied or written,
// and its cause logged with nothing beside it.
func TestFeedbackSetsAsideAReportItCanNeverMatch(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*feedbackFixture)
		cause  string
	}{
		"no receipt":   {func(f *feedbackFixture) { delete(f.store.rows, feedbackKey) }, "receipt_missing"},
		"two receipts": {func(f *feedbackFixture) { f.store.rows["receipt-2"] = feedbackSend() }, "receipt_ambiguous"},
		"another account's receipt": {func(f *feedbackFixture) {
			op := feedbackSend()
			op.AccountID = "client-b"
			f.store.rows[feedbackKey] = op
		}, "receipt_missing"},
		"another recipient": {func(f *feedbackFixture) {
			op := feedbackSend()
			op.RecipientDigest = azureMailboxDigest("other@example.test")
			f.store.rows[feedbackKey] = op
		}, "receipt_mismatch"},
		"another sender": {func(f *feedbackFixture) {
			op := feedbackSend()
			op.SenderDigest = azureMailboxDigest("other@example.test")
			f.store.rows[feedbackKey] = op
		}, "receipt_mismatch"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFeedbackFixture(t)
			c.change(f)
			before := f.store.receipt(feedbackKey)
			answer := f.post(t, notification(), batch(t, deliveryEvent("Bounced", feedbackNow)))
			if answer.Code != http.StatusNoContent || answer.Header().Get("Retry-After") != "" {
				t.Errorf("answered %d with Retry-After %q, want 204 and none", answer.Code, answer.Header().Get("Retry-After"))
			}
			if applied, writes := f.outcomes.count(), f.store.writes; applied != 0 || writes != 0 {
				t.Errorf("%d reports were applied and %d receipts written, want none", applied, writes)
			}
			if after := f.store.receipt(feedbackKey); after.DeliveryStatus != before.DeliveryStatus || len(after.DeliveryEvents) != 0 {
				t.Errorf("the receipt says %q %v, want it as it was", after.DeliveryStatus, after.DeliveryEvents)
			}
			if logs := f.logs.String(); !strings.Contains(logs, `"cause":"`+c.cause+`"`) ||
				strings.Contains(logs, feedbackRecipient) || strings.Contains(logs, feedbackBearer) || strings.Contains(logs, feedbackMessage) {
				t.Errorf("logged %q, want the cause %s and no address, secret or message", logs, c.cause)
			}
		})
	}
}

// A letter of the sign-in node has no receipt: it is posted under its own id. The Engine hears
// that it did not arrive, once and of that alone, and is told again when it could not be.
func TestFeedbackTellsOfALetterThatCameBack(t *testing.T) {
	for name, c := range map[string]struct {
		status string
		engine back
		code   int
		heard  bool
		aside  bool
	}{
		"it bounced":               {"Bounced", back{knows: true}, http.StatusNoContent, true, false},
		"it was suppressed":        {"Suppressed", back{knows: true}, http.StatusNoContent, true, false},
		"it was taken for spam":    {"FilteredSpam", back{knows: true}, http.StatusNoContent, true, false},
		"it failed":                {"Failed", back{knows: true}, http.StatusNoContent, true, false},
		"it arrived":               {"Delivered", back{knows: true}, http.StatusNoContent, false, true},
		"it is no such letter":     {"Bounced", back{}, http.StatusNoContent, true, true},
		"the Engine can't be told": {"Bounced", back{broken: errors.New("the database is unreachable")}, http.StatusServiceUnavailable, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFeedbackFixture(t)
			delete(f.store.rows, feedbackKey)
			f.service.letters = &c.engine
			answer := f.post(t, notification(), batch(t, deliveryEvent(c.status, feedbackNow)))
			if answer.Code != c.code {
				t.Errorf("answered %d, want %d", answer.Code, c.code)
			}
			if heard := slices.Equal(c.engine.heard, []string{feedbackMessage}); heard != c.heard || !heard && len(c.engine.heard) != 0 {
				t.Errorf("the Engine heard of %v", c.engine.heard)
			}
			if aside := strings.Contains(f.logs.String(), "receipt_missing"); aside != c.aside || strings.Contains(f.logs.String(), feedbackMessage) {
				t.Errorf("logged %s", f.logs.String())
			}
			f.untouched(t, name)
		})
	}
	// Of a message that has a receipt the Engine hears nothing.
	f, engine := newFeedbackFixture(t), &back{knows: true}
	f.service.letters = engine
	if answer := f.post(t, notification(), batch(t, deliveryEvent("Bounced", feedbackNow))); answer.Code != http.StatusNoContent || len(engine.heard) != 0 {
		t.Errorf("answered %d, and the Engine heard of %v", answer.Code, engine.heard)
	}
}

// TestFeedbackRetriesWhenItCannotSearchReceipts: a search for the receipts
// that fails may succeed later: the report is answered 503 with Retry-After:
// 15, and nothing is applied or written.
func TestFeedbackRetriesWhenItCannotSearchReceipts(t *testing.T) {
	f := newFeedbackFixture(t)
	f.store.failFind = errors.New("could not read Azure send receipts")
	answer := f.post(t, notification(), batch(t, deliveryEvent("Bounced", feedbackNow)))
	if answer.Code != http.StatusServiceUnavailable || answer.Header().Get("Retry-After") != "15" {
		t.Errorf("answered %d with Retry-After %q, want 503 and 15", answer.Code, answer.Header().Get("Retry-After"))
	}
	f.untouched(t, "a search that fails")
}

// TestFeedbackSetsAsideADeliveryItCanNeverMatch: outcomes that answer
// ErrReportUnmatched, as a delivery row of another organization or address
// does, can never apply the report: it is answered 204, the receipt is not
// written, and the cause is logged.
func TestFeedbackSetsAsideADeliveryItCanNeverMatch(t *testing.T) {
	f := newFeedbackFixture(t)
	f.outcomes.fail = []error{fmt.Errorf("campaigns: the delivery row is another's: %w", ErrReportUnmatched)}
	answer := f.post(t, notification(), batch(t, deliveryEvent("Bounced", feedbackNow)))
	if answer.Code != http.StatusNoContent || answer.Header().Get("Retry-After") != "" {
		t.Fatalf("answered %d with Retry-After %q, want 204 and none", answer.Code, answer.Header().Get("Retry-After"))
	}
	if got := f.store.receipt(feedbackKey); got.DeliveryStatus != "" || f.store.writes != 0 {
		t.Errorf("the receipt says %q after %d writes, want it unwritten", got.DeliveryStatus, f.store.writes)
	}
	if logs := f.logs.String(); !strings.Contains(logs, `"cause":"delivery_mismatch"`) || strings.Contains(logs, feedbackRecipient) {
		t.Errorf("logged %q, want the cause delivery_mismatch and no address", logs)
	}
}

// TestFeedbackAppliesEachReportOfABatchOnItsOwn: Event Grid answers for a
// batch as a whole, so one report decides nothing for the others. A report
// set aside, or an event that is not one, leaves the rest to be applied; one
// to be retried leaves them applied too, and the batch is answered 503, sent
// again whole, and what was applied is not applied twice. A batch may hold
// more than 100 events, as Event Grid's may.
func TestFeedbackAppliesEachReportOfABatchOnItsOwn(t *testing.T) {
	orphan := deliveryEvent("Delivered", feedbackNow.Add(-time.Minute))
	orphan["id"] = "event-orphan"
	orphan["data"].(map[string]any)["messageId"] = "11111111-2222-4333-8444-555555555555"
	unknown := deliveryEvent("Delivered", feedbackNow.Add(-time.Minute))
	unknown["id"] = "event-unknown"
	unknown["data"].(map[string]any)["status"] = "SomeNewStatus"
	foreign := deliveryEvent("Delivered", feedbackNow.Add(-time.Minute))
	foreign["id"] = "event-foreign"
	foreign["topic"] = feedbackTopic + "-other"
	for name, first := range map[string]map[string]any{
		"a report no receipt holds": orphan, "a status ACS does not report": unknown, "another resource's event": foreign,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFeedbackFixture(t)
			answer := f.post(t, notification(), batch(t, first, deliveryEvent("Bounced", feedbackNow)))
			if answer.Code != http.StatusNoContent {
				t.Errorf("answered %d %q, want 204", answer.Code, answer.Body.String())
			}
			if got := f.store.receipt(feedbackKey); got.DeliveryStatus != "bounced" || f.outcomes.count() != 1 {
				t.Errorf("the receipt says %q after %d applies, want bounced after 1", got.DeliveryStatus, f.outcomes.count())
			}
		})
	}
	t.Run("a report to retry", func(t *testing.T) {
		f := newFeedbackFixture(t)
		f.outcomes.fail = []error{errors.New("the outcomes cannot be written now")}
		body := batch(t, deliveryEvent("Delivered", feedbackNow.Add(-time.Minute)), deliveryEvent("Bounced", feedbackNow))
		if answer := f.post(t, notification(), body); answer.Code != http.StatusServiceUnavailable || answer.Header().Get("Retry-After") != "15" {
			t.Fatalf("answered %d with Retry-After %q, want 503 and 15", answer.Code, answer.Header().Get("Retry-After"))
		}
		if got := f.store.receipt(feedbackKey); got.DeliveryStatus != "bounced" {
			t.Fatalf("the receipt says %q, want the bounce behind the failed report applied", got.DeliveryStatus)
		}
		if answer := f.post(t, notification(), body); answer.Code != http.StatusNoContent {
			t.Fatalf("the batch sent again answered %d, want 204", answer.Code)
		}
		got := f.store.receipt(feedbackKey)
		if got.DeliveryStatus != "bounced" || !got.DeliveryEvents["delivered"].Equal(feedbackNow.Add(-time.Minute)) || f.outcomes.count() != 2 {
			t.Errorf("the receipt says %q %v after %d applies, want bounced, the delivery recorded and the bounce applied once",
				got.DeliveryStatus, got.DeliveryEvents, f.outcomes.count())
		}
	})
	t.Run("150 events", func(t *testing.T) {
		f := newFeedbackFixture(t)
		events := make([]map[string]any, 150)
		for i := range events {
			events[i] = deliveryEvent("Delivered", feedbackNow.Add(-time.Duration(150-i)*time.Second))
		}
		if answer := f.post(t, notification(), batch(t, events...)); answer.Code != http.StatusNoContent {
			t.Errorf("150 events answered %d %q, want 204", answer.Code, answer.Body.String())
		}
	})
}

// TestFeedbackRecordsTheRankedOutcome: the receipt keeps each status's latest
// attempt, and as its outcome the status of highest rank -- expanded, then
// failed, quarantined and filtered-spam, then delivered, then bounced and
// suppressed -- at its latest attempt. A report that changes the outcome is
// applied first; a later one of lower rank, or of the same rank and no later,
// is not applied. The receipt's send status and its next poll stay as they
// were.
func TestFeedbackRecordsTheRankedOutcome(t *testing.T) {
	f := newFeedbackFixture(t)
	t0 := feedbackNow.Add(-time.Hour)
	for i, step := range []struct {
		status    string
		at        time.Time
		applied   int
		outcome   string
		outcomeAt time.Time
	}{
		{"Failed", t0, 1, "failed", t0},
		{"Quarantined", t0.Add(-time.Minute), 1, "failed", t0},
		{"Delivered", t0.Add(time.Minute), 2, "delivered", t0.Add(time.Minute)},
		{"Delivered", t0.Add(2 * time.Minute), 3, "delivered", t0.Add(2 * time.Minute)},
		{"Delivered", t0.Add(time.Minute), 3, "delivered", t0.Add(2 * time.Minute)},
		{"Bounced", t0.Add(-time.Minute), 4, "bounced", t0.Add(-time.Minute)},
		{"Delivered", t0.Add(3 * time.Minute), 4, "bounced", t0.Add(-time.Minute)},
		{"Expanded", t0.Add(4 * time.Minute), 4, "bounced", t0.Add(-time.Minute)},
		{"Suppressed", t0.Add(5 * time.Minute), 5, "suppressed", t0.Add(5 * time.Minute)},
	} {
		if answer := f.post(t, notification(), batch(t, deliveryEvent(step.status, step.at))); answer.Code != http.StatusNoContent {
			t.Fatalf("report %d (%s) answered %d %q, want 204", i, step.status, answer.Code, answer.Body.String())
		}
		got := f.store.receipt(feedbackKey)
		if applied := f.outcomes.count(); applied != step.applied || got.DeliveryStatus != step.outcome || !got.DeliveryAt.Equal(step.outcomeAt) {
			t.Errorf("after report %d (%s), %d were applied and the receipt says %q at %s, want %d and %q at %s",
				i, step.status, applied, got.DeliveryStatus, got.DeliveryAt, step.applied, step.outcome, step.outcomeAt)
		}
	}
	got := f.store.receipt(feedbackKey)
	for status, at := range map[string]time.Time{
		"failed": t0, "quarantined": t0.Add(-time.Minute), "delivered": t0.Add(3 * time.Minute), "bounced": t0.Add(-time.Minute),
		"expanded": t0.Add(4 * time.Minute), "suppressed": t0.Add(5 * time.Minute),
	} {
		if !got.DeliveryEvents[status].Equal(at) {
			t.Errorf("the receipt's latest %s is %s, want %s", status, got.DeliveryEvents[status], at)
		}
	}
	send := feedbackSend()
	if got.Status != send.Status || !got.NextPollAt.Equal(send.NextPollAt) || got.ID != send.ID || got.Intent != send.Intent || got.DeliveryID != send.DeliveryID {
		t.Errorf("the receipt's send now says %s, next poll %s, want %s and %s, the rest unchanged", got.Status, got.NextPollAt, send.Status, send.NextPollAt)
	}
	last := f.outcomes.applied[len(f.outcomes.applied)-1]
	if !last.At.Equal(t0.Add(5 * time.Minute)) {
		t.Errorf("the last report applied was at %s, want %s", last.At, t0.Add(5*time.Minute))
	}
	last.At, last.Held = time.Time{}, nil
	want := DeliveryReport{AccountID: feedbackAccount, DeliveryID: "delivery-1", Intent: "campaign-single:receipt-r1", Recipient: feedbackRecipient, Status: "suppressed"}
	if !reflect.DeepEqual(last, want) {
		t.Errorf("the last report applied was %+v, want %+v", last, want)
	}
	if f.outcomes.unheld != 0 {
		t.Errorf("%d reports were applied with their locks not held", f.outcomes.unheld)
	}
}

// TestFeedbackWritesNothingForAReportItHolds: a report the receipt already
// holds, or one older than the latest of its status, answers 204 and changes
// nothing.
func TestFeedbackWritesNothingForAReportItHolds(t *testing.T) {
	f := newFeedbackFixture(t)
	report := batch(t, deliveryEvent("Delivered", feedbackNow))
	for i := range 2 {
		if answer := f.post(t, notification(), report); answer.Code != http.StatusNoContent {
			t.Fatalf("the report, sent %d times, answered %d, want 204", i+1, answer.Code)
		}
	}
	if answer := f.post(t, notification(), batch(t, deliveryEvent("Delivered", feedbackNow.Add(-time.Minute)))); answer.Code != http.StatusNoContent {
		t.Fatalf("an older report answered %d, want 204", answer.Code)
	}
	if applied, writes := f.outcomes.count(), f.store.writes; applied != 1 || writes != 1 {
		t.Errorf("%d reports were applied and %d receipts written, want 1 and 1", applied, writes)
	}
}

// TestFeedbackRetriesWhenAnOutcomeIsNotRecorded: an outcome that could not be
// recorded answers 503 with Retry-After and leaves the receipt as it was, so
// the report sent again is applied again, and then recorded.
func TestFeedbackRetriesWhenAnOutcomeIsNotRecorded(t *testing.T) {
	f := newFeedbackFixture(t)
	f.outcomes.fail = []error{fmt.Errorf("campaigns: %w", ErrDeliveryNotRecorded)}
	report := batch(t, deliveryEvent("Bounced", feedbackNow))
	if answer := f.post(t, notification(), report); answer.Code != http.StatusServiceUnavailable || answer.Header().Get("Retry-After") != "15" {
		t.Fatalf("answered %d with Retry-After %q, want 503 and 15", answer.Code, answer.Header().Get("Retry-After"))
	}
	if got := f.store.receipt(feedbackKey); got.DeliveryStatus != "" || len(got.DeliveryEvents) != 0 || f.store.writes != 0 {
		t.Fatalf("the receipt says %q %v after %d writes, want it unwritten", got.DeliveryStatus, got.DeliveryEvents, f.store.writes)
	}
	if answer := f.post(t, notification(), report); answer.Code != http.StatusNoContent {
		t.Fatalf("the report sent again answered %d, want 204", answer.Code)
	}
	if got := f.store.receipt(feedbackKey); got.DeliveryStatus != "bounced" || f.outcomes.count() != 2 {
		t.Errorf("the receipt says %q after %d applies, want bounced after 2", got.DeliveryStatus, f.outcomes.count())
	}
	if logs := f.logs.String(); strings.Contains(logs, feedbackRecipient) || strings.Contains(logs, feedbackBearer) || !strings.Contains(logs, "delivery_not_recorded") {
		t.Errorf("the retry was logged as %q, want its cause and no address or secret", logs)
	}
}

// TestFeedbackRetriesAReceiptItCouldNotWrite: a receipt whose write fails
// answers 503 with Retry-After, and the report sent again is recorded.
func TestFeedbackRetriesAReceiptItCouldNotWrite(t *testing.T) {
	f := newFeedbackFixture(t)
	f.store.failWrite = 1
	report := batch(t, deliveryEvent("Delivered", feedbackNow))
	if answer := f.post(t, notification(), report); answer.Code != http.StatusServiceUnavailable || answer.Header().Get("Retry-After") != "15" {
		t.Fatalf("answered %d with Retry-After %q, want 503 and 15", answer.Code, answer.Header().Get("Retry-After"))
	}
	if answer := f.post(t, notification(), report); answer.Code != http.StatusNoContent {
		t.Fatalf("the report sent again answered %d, want 204", answer.Code)
	}
	if got := f.store.receipt(feedbackKey); got.DeliveryStatus != "delivered" || !got.DeliveryAt.Equal(feedbackNow) {
		t.Errorf("the receipt says %q at %s, want delivered at %s", got.DeliveryStatus, got.DeliveryAt, feedbackNow)
	}
}

// TestFeedbackHoldsTheSendBeforeItsReceipt: the outcomes' locks are taken
// before the receipt's, as a send takes them, and both are given back once the
// receipt is written. Outcomes that cannot be held answer 503, before the
// receipt's lock is asked for.
func TestFeedbackHoldsTheSendBeforeItsReceipt(t *testing.T) {
	f := newFeedbackFixture(t)
	if answer := f.post(t, notification(), batch(t, deliveryEvent("Bounced", feedbackNow))); answer.Code != http.StatusNoContent {
		t.Fatalf("answered %d, want 204", answer.Code)
	}
	want := []string{"hold outcomes bounced", "lock " + feedbackKey, "write " + feedbackKey, "release " + feedbackKey, "release outcomes"}
	if got := f.log.list(); !slices.Equal(got, want) {
		t.Errorf("the report did %v, want %v", got, want)
	}
	f = newFeedbackFixture(t)
	f.outcomes.holdErr = memql.ErrWriteGateBusy
	if answer := f.post(t, notification(), batch(t, deliveryEvent("Bounced", feedbackNow))); answer.Code != http.StatusServiceUnavailable {
		t.Fatalf("with the send's lock busy the report answered %d, want 503", answer.Code)
	}
	if got := f.log.list(); !slices.Equal(got, []string{"hold outcomes bounced"}) || f.outcomes.count() != 0 {
		t.Errorf("with the send's lock busy the report did %v and applied %d, want only the hold asked for", got, f.outcomes.count())
	}
}

// TestFeedbackAppliesConcurrentReportsOnce: the same report delivered twice at
// once is applied once and written once: the second waits for the receipt's
// lock, and then finds the report recorded.
func TestFeedbackAppliesConcurrentReportsOnce(t *testing.T) {
	f := newFeedbackFixture(t)
	report := batch(t, deliveryEvent("Bounced", feedbackNow))
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Go(func() { codes[i] = f.post(t, notification(), report).Code })
	}
	wg.Wait()
	if codes[0] != http.StatusNoContent || codes[1] != http.StatusNoContent {
		t.Fatalf("the two deliveries answered %v, want 204 each", codes)
	}
	if applied, writes := f.outcomes.count(), f.store.writes; applied != 1 || writes != 1 {
		t.Errorf("%d reports were applied and %d receipts written, want 1 and 1", applied, writes)
	}
}

// TestFeedbackFindsReceiptsByTheirMessage: the receipts a report names are
// found through emailSendOperationByProviderId, fresh, as the instance at
// internal origin, by the account and the provider's message id, and named by
// their keys. The instance's stored receipts are such a store.
func TestFeedbackFindsReceiptsByTheirMessage(t *testing.T) {
	first, second := operationKey("self", "campaign-single:one"), operationKey("self", "campaign-single:two")
	var asked map[string]any
	ops := &storedACSOperations{call: func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
		ac, ok := auth.AccessFromContext(ctx)
		if !ok || ac.UserId != "system:email:receipts" || !ac.IsClusterOwner() || !auth.OriginFromContext(ctx).IsInternal() || !memql.FreshReadFromContext(ctx) {
			t.Errorf("%s ran as %+v at origin %v, want the instance (system:email:receipts, a cluster owner) at internal origin, fresh", op, ac, auth.OriginFromContext(ctx))
		}
		if op != "query emailSendOperationByProviderId" {
			t.Errorf("the receipts were found with %s, want query emailSendOperationByProviderId", op)
		}
		asked = args
		return []map[string]any{{"id": "v1:email:sendOperation:" + first}, {"id": second}}, nil
	}}
	var store acsOperationStore = ops
	finder, ok := store.(receiptsByMessage)
	if !ok {
		t.Fatal("the stored receipts cannot be found by their message")
	}
	keys, err := finder.byMessage(context.Background(), feedbackAccount, feedbackMessage)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"accountId": feedbackAccount, "providerMessageId": feedbackMessage}; !maps.Equal(asked, want) {
		t.Errorf("the lookup asked with %v, want %v", asked, want)
	}
	if want := []string{first, second}; !slices.Equal(keys, want) {
		t.Errorf("the receipts found are %v, want their keys %v", keys, want)
	}
}

// TestFeedbackRetriesWhenItsReceiverCannotBeRead: a receiver that could not be
// read, rather than one nobody set, answers 503 with Retry-After, and nothing
// is applied.
func TestFeedbackRetriesWhenItsReceiverCannotBeRead(t *testing.T) {
	f := newFeedbackFixture(t)
	f.service.secret = func(context.Context, string) (string, error) { return "", errors.New("the store is unavailable") }
	answer := f.post(t, notification(), batch(t, deliveryEvent("Bounced", feedbackNow)))
	if answer.Code != http.StatusServiceUnavailable || answer.Header().Get("Retry-After") != "15" {
		t.Errorf("answered %d with Retry-After %q, want 503 and 15", answer.Code, answer.Header().Get("Retry-After"))
	}
	f.untouched(t, "a receiver that cannot be read")
}

// TestFeedbackRetriesWhenItsReceiverCannotBeOpened: a receiver this node
// cannot open -- sealed under another master key, outside the secrets the
// email app may read, or not a receiver at all -- is the node's fault, not the
// sender's: the report is answered 503 with Retry-After: 15, so Event Grid
// sends it again once the node is mended, never 401, which it drops.
func TestFeedbackRetriesWhenItsReceiverCannotBeOpened(t *testing.T) {
	for name, change := range map[string]func(*feedbackFixture){
		"sealed under another key": func(f *feedbackFixture) {
			f.service.secret = func(context.Context, string) (string, error) {
				return "", fmt.Errorf("resolve: %w", memql.ErrSecretUndecryptable)
			}
		},
		"outside the app's secrets": func(f *feedbackFixture) {
			f.service.secret = func(context.Context, string) (string, error) {
				return "", fmt.Errorf("app email: %w", app.ErrSecretOutOfScope)
			}
		},
		"not a receiver":  func(f *feedbackFixture) { f.receiver = "not a receiver" },
		"half a receiver": func(f *feedbackFixture) { f.receiver = `{"accountId":"` + feedbackAccount + `"}` },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFeedbackFixture(t)
			change(f)
			answer := f.post(t, notification(), batch(t, deliveryEvent("Bounced", feedbackNow)))
			if answer.Code != http.StatusServiceUnavailable || answer.Header().Get("Retry-After") != "15" {
				t.Errorf("answered %d with Retry-After %q, want 503 and 15", answer.Code, answer.Header().Get("Retry-After"))
			}
			f.untouched(t, name)
		})
	}
}

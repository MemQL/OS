//go:build live

package live

// email_sending_live_test.go -- the email app on a fresh instance. The owner
// connects it with os-deploy email-connection, which sends no mail. A message
// whose answer was lost is posted once, whichever node sends it and however
// often; its receipt is a row the instance reads and only the server writes,
// and it holds no part of the message. The schedule's pass settles it from
// ACS's record, asking once however many nodes sweep at once.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/email"
)

// liveACSHost is the ACS resource the instance is connected to.
const liveACSHost = "live.communication.azure.com"

// fakeACS answers for the ACS resource at liveACSHost and hands every other
// host to next. It notes every request it receives. It checks each request's
// signature against the resource's key and answers 401 Denied to one it cannot
// verify. A signed POST of an empty object with no Operation-Id, which names
// nothing to send, it refuses with 400 BadRequest and does not take, as ACS did
// when measured. It takes every other signed POST and loses its answer. It
// answers a GET for an operation it took with Running, until it is told
// another status (answer), and one for any other id with 504, as ACS did
// (there after about 30 s), never 404.
type fakeACS struct {
	key  []byte
	next http.RoundTripper

	mu     sync.Mutex
	seen   []string       // each request received, as "<method> <path>", in order
	taken  []string       // the Operation-Id of each POST taken, in order
	status string         // what a GET for an operation it took is answered; "" is Running
	told   map[string]int // how many of those GETs it answered with each status
}

func (f *fakeACS) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != liveACSHost {
		return f.next.RoundTrip(r)
	}
	f.mu.Lock()
	f.seen = append(f.seen, r.Method+" "+r.URL.Path)
	f.mu.Unlock()
	var body []byte
	if r.Body != nil {
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
		_ = r.Body.Close()
	}
	if !f.signed(r, body) {
		return fakeAnswer(r, http.StatusUnauthorized, `{"error":{"code":"Denied"}}`), nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch operation, asked := strings.CutPrefix(r.URL.Path, "/emails/operations/"); {
	case r.Method == http.MethodPost && r.URL.Path == "/emails:send" && string(body) == "{}" && len(r.Header.Values("Operation-Id")) == 0:
		return fakeAnswer(r, http.StatusBadRequest, `{"error":{"code":"BadRequest","message":"Request body validation error. See property 'content'"}}`), nil
	case r.Method == http.MethodPost && r.URL.Path == "/emails:send":
		f.taken = append(f.taken, r.Header.Get("Operation-Id"))
		return nil, errors.New("the answer to the POST was lost")
	case r.Method == http.MethodGet && asked && slices.Contains(f.taken, operation):
		status := cmp.Or(f.status, "Running")
		if f.told == nil {
			f.told = map[string]int{}
		}
		f.told[status]++
		return fakeAnswer(r, http.StatusOK, fmt.Sprintf(`{"id":%q,"status":%q}`, operation, status)), nil
	}
	return fakeAnswer(r, http.StatusGatewayTimeout, ``), nil
}

// signed says whether r carries the signature ACS checks: its date, the hash
// of its body, and their HMAC under the resource's key.
func (f *fakeACS) signed(r *http.Request, body []byte) bool {
	digest := sha256.Sum256(body)
	hash := base64.StdEncoding.EncodeToString(digest[:])
	date := r.Header.Get("x-ms-date")
	if _, err := http.ParseTime(date); err != nil || r.Header.Get("x-ms-content-sha256") != hash {
		return false
	}
	mac := hmac.New(sha256.New, f.key)
	_, _ = io.WriteString(mac, r.Method+"\n"+r.URL.RequestURI()+"\n"+date+";"+r.URL.Host+";"+hash)
	want := "HMAC-SHA256 SignedHeaders=x-ms-date;host;x-ms-content-sha256&Signature=" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(r.Header.Get("Authorization")), []byte(want))
}

// requests are the requests the fake received, as "<method> <path>", in
// order.
func (f *fakeACS) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

// posts are the Operation-Ids of the POSTs the fake took, in order.
func (f *fakeACS) posts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.taken)
}

// answer has the fake answer a GET for an operation it took with status.
func (f *fakeACS) answer(status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = status
}

// answered is how many GETs the fake answered with status.
func (f *fakeACS) answered(status string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.told[status]
}

func fakeAnswer(r *http.Request, code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func TestEmailSendingLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	// 1. A fresh instance, whose ACS resource is the fake.
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "email sending"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	master := make([]byte, 32)
	rand.Read(master)
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(master))
	key := make([]byte, 32)
	rand.Read(key)
	acs := &fakeACS{key: key, next: http.DefaultTransport}
	http.DefaultTransport = acs
	t.Cleanup(func() { http.DefaultTransport = acs.next })

	// 2. The sign-in, workbench and API nodes, and the connection, made with
	// os-deploy email-connection and the key in MEMQL_ACS_ACCESS_KEY. An
	// enrolled developer is refused with no request made. The owner's run prints
	// one JSON object, connected: ACS saw one POST, of an empty object it
	// refused, and took none. No output holds the key.
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	workbench, build, _ := startSourceTestNode(t, ctx, "workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+build)
	bff, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	developer := enrol(t, ctx, identity, owner, "developer")
	accessKey := base64.StdEncoding.EncodeToString(key)
	refused := slices.Clone(key)
	refused[len(refused)-1] ^= 0xff // a key the resource refuses, whose fingerprint differs
	refusedKey := base64.StdEncoding.EncodeToString(refused)
	connectAs := func(person *livePerson, envKey string) (string, error) {
		t.Helper()
		cmd := exec.CommandContext(ctx, binary, "email-connection", "--endpoint", "https://"+liveACSHost)
		cmd.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + person.token, "MEMQL_ACS_ACCESS_KEY=" + envKey}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		for _, private := range []string{accessKey, refusedKey} {
			if strings.Contains(stdout.String(), private) || strings.Contains(stderr.String(), private) {
				t.Fatal("os-deploy email-connection printed an access key")
			}
		}
		return stdout.String(), err
	}
	if _, err := connectAs(developer, accessKey); err == nil {
		t.Fatal("an enrolled developer connected the instance")
	}
	if requests := acs.requests(); len(requests) != 0 {
		t.Fatalf("the developer's refused connection made the requests %v, want none", requests)
	}
	out, err := connectAs(owner, accessKey)
	if err != nil {
		t.Fatalf("the owner's connection: %v", err)
	}
	var connected map[string]any
	printed := json.NewDecoder(strings.NewReader(out))
	if err := printed.Decode(&connected); err != nil || printed.Decode(new(any)) != io.EOF || connected["status"] != "connected" ||
		connected["endpoint"] != "https://"+liveACSHost || connected["fingerprint"] != secret.Fingerprint(accessKey) {
		t.Fatalf("the owner's connection printed %q, want one JSON object: the endpoint, connected, and the key's fingerprint", out)
	}
	if requests, taken := acs.requests(), acs.posts(); !slices.Equal(requests, []string{"POST /emails:send"}) || len(taken) != 0 {
		t.Fatalf("connecting made the requests %v and ACS took the POSTs %v, want one POST, of an empty object it refused, and none taken", requests, taken)
	}

	// 3. The answer to the POST is lost, so ACS may hold the message. The API
	// node's send, then the workbench's, each say so for good: it is posted once.
	service := func(name string, node *app.Node) *email.Service {
		t.Helper()
		s, ok := node.Engine().IntegrationByName("email").(*email.Service)
		if !ok {
			t.Fatalf("the %s node has no email service", name)
		}
		return s
	}
	senders := []struct {
		node    string
		service *email.Service
	}{{"bff", service("bff", bff)}, {"workbench", service("workbench", workbench)}}
	msg := email.Message{IntentID: "live:one", To: "private-recipient@example.test", Subject: "Private subject", TextBody: "private body"}
	as := email.SendAs{Address: "news@live.test"}
	for _, s := range senders {
		if err := s.service.Send(ctx, msg, as); !email.IsPermanent(err) || email.IsNotAccepted(err) {
			t.Fatalf("the %s node's send answered %v, want a permanent refusal of a message that may have been accepted", s.node, err)
		}
	}
	posts := acs.posts()
	if len(posts) != 1 {
		t.Fatalf("%d POSTs for one message, want 1", len(posts))
	}

	// 4. Its receipt, read as the instance, is one row: the account self, the
	// status in doubt and the Operation-Id posted, and nothing of the message.
	// It is read fresh, never from the API node's cache: another node may have
	// written it a moment ago.
	instance, err := memql.ContextAsInstance(ctx, "system:email-test")
	if err != nil {
		t.Fatal(err)
	}
	receipts := func() []map[string]any {
		t.Helper()
		res, err := bff.Engine().Execute(memql.ContextWithFreshRead(instance), "concept==v1:email:sendOperation")
		if err != nil {
			t.Fatalf("read the receipts: %v", err)
		}
		var rows []map[string]any
		for _, row := range memql.MaterializeRows(res) {
			if strings.HasPrefix(fmt.Sprint(row["id"]), "v1:email:sendOperation:") && row["deleted"] != true {
				rows = append(rows, row)
			}
		}
		return rows
	}
	fields := func(row map[string]any) map[string]any {
		if payload, ok := row["payload"].(map[string]any); ok {
			return payload
		}
		return row
	}
	rows := receipts()
	if len(rows) != 1 {
		t.Fatalf("%d receipts for one message, want 1", len(rows))
	}
	if f := fields(rows[0]); f["accountId"] != "self" || f["status"] != "unknown" || f["providerMessageId"] != posts[0] {
		t.Fatalf("the receipt says account %v, status %v and operation %v, want self, unknown and %s", f["accountId"], f["status"], f["providerMessageId"], posts[0])
	}
	raw, err := json.Marshal(rows[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{msg.To, msg.Subject, msg.TextBody} {
		if strings.Contains(string(raw), private) {
			t.Errorf("the receipt holds %q", private)
		}
	}

	// 5. No caller from outside writes a receipt or runs its queries: not even
	// the owner, to mark this one refused so that it is sent again.
	receipt := memql.BareShortId(fmt.Sprint(rows[0]["id"]))
	forged, err := json.Marshal(map[string]any{"accountId": "self", "status": "rejected", "providerMessageId": posts[0], "nextPollAt": "2026-10-01T00:00:00Z", "encryptedValue": "forged"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := owner.queries.ExecuteNamed(ctx, "insert", fmt.Sprintf("insert(%s, id=%s, payload=%s)",
		parser.QuoteString("v1:email:sendOperation"), parser.QuoteString(receipt), forged)); err == nil {
		t.Error("the owner wrote a send receipt")
	}
	if _, err := owner.queries.ExecuteNamed(ctx, "emailSendOperationById", call(t, "query emailSendOperationById", map[string]any{"operationId": receipt})); err == nil {
		t.Error("the owner read a send receipt through its query")
	}

	// 6. The same delivery with another body is not sent either: ACS may hold
	// the first, and the receipt stays as it was.
	changed := msg
	changed.TextBody = "another private body"
	if err := senders[0].service.Send(ctx, changed, as); !email.IsPermanent(err) || email.IsNotAccepted(err) {
		t.Fatalf("a changed message under the same intent answered %v, want a permanent refusal", err)
	}
	if posts := acs.posts(); len(posts) != 1 {
		t.Fatalf("%d POSTs, want still 1", len(posts))
	}
	if rows := receipts(); len(rows) != 1 || fields(rows[0])["status"] != "unknown" || fields(rows[0])["providerMessageId"] != posts[0] {
		t.Fatalf("the receipts changed: %d rows", len(rows))
	}

	// 7. ACS now says it processed the message. The schedule's pass runs on the
	// API and the workbench nodes at once, every 2 s, until the receipt is
	// settled: it is due 15 s after its POST. ACS is asked about it once, and
	// the message is still posted once.
	acs.answer("Succeeded")
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "email-operations-schedule"))
	sweep := func(node *app.Node) error {
		res, err := node.Engine().Execute(schedule, "builtin emailOperationSweep()")
		if err != nil {
			return err
		}
		rows := memql.MaterializeRows(res)
		if len(rows) != 1 {
			return fmt.Errorf("the pass answered %v", rows)
		}
		if failed := fields(rows[0])["failed"]; fmt.Sprint(failed) != "0" {
			return fmt.Errorf("the pass failed %v receipts: %v", failed, rows[0])
		}
		return nil
	}
	nodes := []*app.Node{bff, workbench}
	for deadline := time.Now().Add(time.Minute); ; {
		passes := make([]error, len(nodes))
		var wg sync.WaitGroup
		for i, node := range nodes {
			wg.Go(func() { passes[i] = sweep(node) })
		}
		wg.Wait()
		for i, err := range passes {
			if err != nil {
				t.Fatalf("the %s node's pass: %v", nodes[i].Type(), err)
			}
		}
		if rows := receipts(); len(rows) == 1 && fields(rows[0])["status"] == "succeeded" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the receipt is not settled a minute on: %v", receipts())
		}
		time.Sleep(2 * time.Second)
	}
	if told := acs.answered("Succeeded"); told != 1 {
		t.Fatalf("ACS was asked %d times for an operation it had processed, want once", told)
	}
	if posts := acs.posts(); len(posts) != 1 {
		t.Fatalf("%d POSTs, want still 1", len(posts))
	}

	// 8. The message is known accepted, on either node, and sending it again
	// posts nothing.
	for _, s := range senders {
		if outcome, err := s.service.DeliveryOutcome(ctx, msg, as); err != nil || outcome != email.OutcomeAccepted {
			t.Fatalf("the %s node's outcome is %v (%v), want accepted", s.node, outcome, err)
		}
		if err := s.service.Send(ctx, msg, as); err != nil {
			t.Fatalf("the %s node's send of the accepted message answered %v, want nil", s.node, err)
		}
	}
	if posts := acs.posts(); len(posts) != 1 {
		t.Fatalf("%d POSTs, want still 1", len(posts))
	}

	// 9. Only the schedule settles receipts: the owner's call of the pass,
	// through the client, is refused by its gate.
	_, err = owner.queries.ExecuteNamed(ctx, "emailOperationSweep", call(t, "builtin emailOperationSweep", nil))
	var refusal *client.QueryError
	if !errors.As(err, &refusal) || refusal.Code != "PermissionDenied" || refusal.ProtocolCode != "capability_not_held" {
		t.Errorf("the owner's call of the receipts' pass answered %v, want PermissionDenied capability_not_held", err)
	}

	// 10. Connecting again writes over the connection's rows, never beside
	// them: one instance secret of each name. With a key the resource refuses,
	// the command fails after one more POST, which ACS answers 401 and does not
	// take, and stores nothing: the EMAIL_ACS_ACCESS_KEY row, read as the
	// instance, keeps the first run's fingerprint.
	secretRows := func(name string) []map[string]any {
		t.Helper()
		res, err := bff.Engine().Execute(memql.ContextWithFreshRead(instance), "concept==v1:platform:globalSecret&&payload.name=="+parser.QuoteString(name))
		if err != nil {
			t.Fatalf("read the instance secrets named %s: %v", name, err)
		}
		var rows []map[string]any
		for _, row := range memql.MaterializeRows(res) {
			if strings.HasPrefix(fmt.Sprint(row["id"]), "v1:platform:globalSecret:") && row["deleted"] != true && fields(row)["name"] == name {
				rows = append(rows, fields(row))
			}
		}
		return rows
	}
	if _, err := connectAs(owner, accessKey); err != nil {
		t.Fatalf("the owner's second connection: %v", err)
	}
	for _, name := range []string{"EMAIL_ACS_ENDPOINT", "EMAIL_ACS_ACCESS_KEY"} {
		if rows := secretRows(name); len(rows) != 1 {
			t.Fatalf("%d instance secrets named %s after a second connection, want 1", len(rows), name)
		}
	}
	before := len(acs.requests())
	if _, err := connectAs(owner, refusedKey); err == nil {
		t.Fatal("a key the resource refuses was connected")
	}
	if again := acs.requests()[before:]; !slices.Equal(again, []string{"POST /emails:send"}) {
		t.Fatalf("the refused connection made the requests %v, want one POST", again)
	}
	if posts := acs.posts(); len(posts) != 1 {
		t.Fatalf("%d POSTs, want still 1", len(posts))
	}
	if kept := secretRows("EMAIL_ACS_ACCESS_KEY"); len(kept) != 1 || kept[0]["fingerprint"] != connected["fingerprint"] {
		fingerprints := make([]any, 0, len(kept))
		for _, row := range kept {
			fingerprints = append(fingerprints, row["fingerprint"])
		}
		t.Fatalf("the instance holds access keys of the fingerprints %v, want one, the first run's %v", fingerprints, connected["fingerprint"])
	}
}

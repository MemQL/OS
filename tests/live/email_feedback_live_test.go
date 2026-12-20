//go:build live

package live

// email_feedback_live_test.go -- the receiver of the delivery reports Azure
// Event Grid posts for the instance's ACS resource, on a fresh instance. The
// owner connects the resource and sets the receiver with os-deploy, which
// never prints its secret; a developer cannot. One message is sent through the
// API node, for a person of the organization's whose delivery row is written.
// Then a stand-in for Event Grid posts to the sites node at the interface's
// host, which answers every other method 405: a validation with the wrong
// secret is refused, with the right one answered; a delivered report and then
// a bounce are recorded on the message's receipt and its delivery row, and the
// bounce suppresses the mailbox, with nothing mailed and the person still
// subscribed. Once cleared, the receiver refuses every report.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/email"
)

func TestEmailFeedbackLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	// The receiver's test values, and the message's addresses.
	const (
		bearer       = "live-feedback-bearer-0123456789abcdefghij"
		subscription = "live-feedback"
		topic        = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/live/providers/Microsoft.Communication/CommunicationServices/live"
		recipient    = "person@example.test"
		sender       = "news@example.test"
	)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	// 1. A fresh instance, whose ACS resource is the fake, and its sign-in,
	// API and sites nodes.
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "email feedback"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	key := make([]byte, 32)
	rand.Read(key)
	acs := &endToEndACS{key: key, next: http.DefaultTransport}
	http.DefaultTransport = acs
	t.Cleanup(func() { http.DefaultTransport = acs.next })
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	bff, _, api := startSourceTestNode(t, ctx, "bff")
	_, sites, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	developer := enrol(t, ctx, signIn, owner, "developer")

	// osDeploy runs os-deploy as person, with env added, and fails the test if
	// it prints the receiver's secret.
	osDeploy := func(person *livePerson, env []string, args ...string) (map[string]any, error) {
		t.Helper()
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Env = append([]string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + person.token}, env...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if strings.Contains(stdout.String()+stderr.String(), bearer) {
			t.Fatalf("os-deploy %s printed the receiver's secret", args[0])
		}
		var out map[string]any
		_ = json.Unmarshal(stdout.Bytes(), &out)
		return out, err
	}

	// 2. The owner connects the resource and sets the receiver; a developer
	// cannot set it. The receiver prints itself and its secret's fingerprint.
	if out, err := osDeploy(owner, []string{"MEMQL_ACS_ACCESS_KEY=" + base64.StdEncoding.EncodeToString(key)},
		"email-connection", "--endpoint", "https://"+liveACSHost); err != nil || out["status"] != "connected" {
		t.Fatalf("email-connection printed %v: %v", out, err)
	}
	receiver := []string{"email-feedback", "--account", "self", "--subscription", subscription, "--topic", topic}
	withSecret := []string{"MEMQL_ACS_FEEDBACK_SECRET=" + bearer}
	if out, err := osDeploy(developer, withSecret, receiver...); err == nil {
		t.Fatalf("a developer set the receiver: %v", out)
	}
	set, err := osDeploy(owner, withSecret, receiver...)
	if want := map[string]any{"accountId": "self", "subscription": subscription, "topic": topic, "status": "set", "fingerprint": secret.Fingerprint(bearer)}; err != nil || !mapsEqual(set, want) {
		t.Fatalf("email-feedback printed %v (%v), want %v", set, err, want)
	}

	// 3. A person of self's, in an audience the owner saves, and the delivery
	// row of a message to them, as a step's send writes it; then the message,
	// sent through the API node under that row: ACS keeps it under the
	// Operation-Id its receipt holds.
	me := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(me) != 1 {
		t.Fatalf("the owner reads itself as %v", me)
	}
	ownerID := fmt.Sprint(me[0]["id"])
	ownerCtx := auth.ContextWithAccess(auth.ContextWithUserActor(ctx, ownerID), &auth.AccessContext{UserId: ownerID, Role: auth.RoleOwner})
	if saved := owner.mustRows(t, ctx, "campaignSaveAudience", call(t, "builtin campaignSaveAudience",
		map[string]any{"audienceId": "live-feedback", "accountId": "self", "name": "Feedback", "status": "active"})); len(saved) != 1 || saved[0]["saved"] != true {
		t.Fatalf("saving the audience answered %v", saved)
	}
	front := campaigns.NewStore(bff.Engine())
	if err := front.AddRecipient(ownerCtx, "live-person", "live-feedback", recipient, "", "manual", "self", "subscribed", nil); err != nil {
		t.Fatalf("adding the person: %v", err)
	}
	if err := front.RecordDelivery(ownerCtx, campaigns.Delivery{RequestID: "live-request", RecipientID: "live-person", Email: recipient,
		AccountID: "self", Status: "sent", Attempts: 1, SentAt: time.Now()}); err != nil {
		t.Fatalf("writing the delivery row: %v", err)
	}
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	deliveryID := hash(hash("live-request") + hash("v1:campaigns:recipient:live-person"))
	mail, ok := bff.Engine().IntegrationByName("email").(*email.Service)
	if !ok {
		t.Fatal("the API node has no email service")
	}
	if err := mail.Send(ctx, email.Message{IntentID: "live:feedback", DeliveryID: deliveryID, To: recipient, Subject: "Hello", TextBody: "Hello."}, email.SendAs{Address: sender}); err != nil {
		t.Fatalf("the send: %v", err)
	}
	acs.mu.Lock()
	operations := slices.Clone(acs.operations)
	acs.mu.Unlock()
	if len(operations) != 1 {
		t.Fatalf("ACS kept the operations %v, want one", operations)
	}
	message := operations[0]
	instance, err := memql.ContextAsInstance(ctx, "system:email-feedback-test")
	if err != nil {
		t.Fatal(err)
	}
	// receipt is the message's receipt, found by its Operation-Id as the
	// receiver finds it, fresh, and opened.
	receipt := func() map[string]any {
		t.Helper()
		query, err := parser.RenderCall("query emailSendOperationByProviderId", map[string]any{"accountId": "self", "providerMessageId": message})
		if err != nil {
			t.Fatal(err)
		}
		res, err := bff.Engine().Execute(memql.ContextWithFreshRead(auth.ContextWithInternalOrigin(instance)), query)
		if err != nil {
			t.Fatal(err)
		}
		rows := memql.MaterializeRows(res)
		if len(rows) != 1 {
			t.Fatalf("the message's receipts are %v, want one", rows)
		}
		plain, err := secret.Decrypt(rows[0]["encryptedValue"].(string))
		if err != nil {
			t.Fatal(err)
		}
		var op map[string]any
		if err := json.Unmarshal([]byte(plain), &op); err != nil {
			t.Fatal(err)
		}
		return op
	}
	sent := receipt()
	// delivery is the message's delivery row, read fresh as the instance, as
	// the report reads it and as a step's settle does.
	delivery := func() map[string]any {
		t.Helper()
		row := map[string]any{}
		for _, name := range []string{"reportedDeliveryById", "providerDeliveryById"} {
			query, err := parser.RenderCall("query "+name, map[string]any{"deliveryId": deliveryID})
			if err != nil {
				t.Fatal(err)
			}
			res, err := bff.Engine().Execute(memql.ContextWithFreshRead(auth.ContextWithInternalOrigin(instance)), query)
			if err != nil {
				t.Fatal(err)
			}
			rows := memql.MaterializeRows(res)
			if len(rows) != 1 {
				t.Fatalf("%s read the message's delivery rows %v, want one", name, rows)
			}
			for k, v := range rows[0] {
				if _, ok := row[k]; !ok {
					row[k] = v
				}
			}
		}
		return row
	}

	// 4. Event Grid, standing in, posts to the sites node at the interface's
	// host, with the subscription's static delivery attributes.
	home, err := url.Parse(identity.ShellHomeURL("", os.Getenv("MEMQL_IDENTITY_BASE_URL")))
	if err != nil || home.Hostname() == "" {
		t.Fatalf("the interface's host is not known: %v", err)
	}
	post := func(eventType, authorization string, events ...map[string]any) (int, string) {
		t.Helper()
		body, err := json.Marshal(events)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+sites+email.FeedbackPath, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = home.Hostname()
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", authorization)
		req.Header.Set("X-Memql-Email-Account", "self")
		req.Header.Set("Aeg-Subscription-Name", subscription)
		req.Header.Set("Aeg-Event-Type", eventType)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		answer, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(answer)
	}
	// Only POST is taken: GET, which the interface's pages would otherwise
	// answer, and any other method are answered 405.
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		req, err := http.NewRequestWithContext(ctx, method, "http://"+sites+email.FeedbackPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = home.Hostname()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("a %s answered %d, want 405", method, resp.StatusCode)
		}
	}
	validation := map[string]any{
		"id": "live-validation", "topic": topic, "eventType": "Microsoft.EventGrid.SubscriptionValidationEvent",
		"eventTime": time.Now().UTC(), "data": map[string]any{"validationCode": "live-validation-code"},
	}
	if code, body := post("SubscriptionValidation", "Bearer wrong-"+bearer, validation); code != http.StatusUnauthorized || strings.Contains(body, "live-validation-code") {
		t.Fatalf("a validation with the wrong secret answered %d %q, want 401 without the code", code, body)
	}
	if code, body := post("SubscriptionValidation", "Bearer "+bearer, validation); code != http.StatusOK || body != `{"validationResponse":"live-validation-code"}`+"\n" {
		t.Fatalf("the validation answered %d %q, want 200 with the code", code, body)
	}
	report := func(status string, at time.Time) map[string]any {
		return map[string]any{
			"id": "live-" + status, "topic": topic, "eventType": "Microsoft.Communication.EmailDeliveryReportReceived", "eventTime": at,
			"data": map[string]any{"sender": sender, "recipient": recipient, "messageId": message, "status": status, "deliveryAttemptTimeStamp": at},
		}
	}

	// 5. A delivered report, then a bounce, each recorded on the receipt,
	// whose send status stays as it was; the bounce suppresses the mailbox in
	// the organization. The bounce sent again changes nothing. Nothing is
	// mailed.
	delivered := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	if code, body := post("Notification", "Bearer "+bearer, report("Delivered", delivered)); code != http.StatusNoContent {
		t.Fatalf("the delivered report answered %d %q, want 204", code, body)
	}
	if got := receipt(); got["DeliveryStatus"] != "delivered" || got["Status"] != sent["Status"] {
		t.Fatalf("after the delivered report the receipt says %v and %v, want delivered and %v", got["DeliveryStatus"], got["Status"], sent["Status"])
	}
	if row := delivery(); row["providerStatus"] != "delivered" || row["status"] != "sent" {
		t.Fatalf("after the delivered report the delivery row says %v and %v, want delivered and sent", row["providerStatus"], row["status"])
	}
	bounced := delivered.Add(30 * time.Second)
	for range 2 {
		if code, body := post("Notification", "Bearer "+bearer, report("Bounced", bounced)); code != http.StatusNoContent {
			t.Fatalf("the bounce answered %d %q, want 204", code, body)
		}
	}
	if got := receipt(); got["DeliveryStatus"] != "bounced" || got["Status"] != sent["Status"] {
		t.Fatalf("after the bounce the receipt says %v and %v, want bounced and %v", got["DeliveryStatus"], got["Status"], sent["Status"])
	}
	if row := delivery(); row["providerStatus"] != "bounced" || row["status"] != "sent" {
		t.Fatalf("after the bounce the delivery row says %v and %v, want bounced and sent", row["providerStatus"], row["status"])
	}
	blocked, found, err := front.BlockingSuppression(ctx, "self", campaigns.EmailDigest(recipient))
	if err != nil || !found || blocked.Reason != "hard_bounce" {
		t.Fatalf("the mailbox's suppression is %+v (%v, %v), want a hard bounce", blocked, found, err)
	}
	if n := acs.posts(); n != 1 {
		t.Fatalf("ACS was sent %d POSTs, want only the message's", n)
	}
	if person, found, err := front.RecipientByID(memql.ContextWithFreshRead(ownerCtx), "live-person"); err != nil || !found || person.SubscriptionStatus != "subscribed" {
		t.Fatalf("after the bounce the person reads %+v (%v, %v), want still subscribed", person, found, err)
	}

	// 6. Cleared, the receiver refuses every report.
	if out, err := osDeploy(owner, nil, "email-feedback-clear"); err != nil || out["status"] != "cleared" {
		t.Fatalf("email-feedback-clear printed %v: %v", out, err)
	}
	if code, _ := post("SubscriptionValidation", "Bearer "+bearer, validation); code != http.StatusUnauthorized {
		t.Fatalf("once cleared, the validation answered %d, want 401", code)
	}
}

// mapsEqual compares two printed JSON objects of strings.
func mapsEqual(got, want map[string]any) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

package campaigns

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

// What a provider's delivery report records here once email matched it with
// its send receipt: the outcome on the delivery's row, and for a bounce or the
// provider's suppression, the organization's opt-out of the mailbox.

// reportedAddress is the address of r1, the person the reports are about.
const reportedAddress = "person@example.test"

// reportedDelivery is the delivery row of the step that sent r1 the email the
// reports are about, as the send wrote it: sent, by owner-1, in self.
const reportedDelivery = "delivery-r1"

func reportedDeliveryRow() map[string]any {
	return map[string]any{
		"id": "v1:campaigns:delivery:" + reportedDelivery, "ownerUserId": stepOwner, "accountId": "v1:accounts:account:self",
		"recipientId": "v1:campaigns:recipient:r1", "email": reportedAddress, "status": "sent", "requestId": stepRequest,
		"templateId": "v1:campaigns:template:t1", "senderIdentityId": "v1:campaigns:senderIdentity:snd1", "attempts": 1,
		"sentAt": signupNow.Add(-time.Hour).Format(time.RFC3339Nano), "createdAt": signupNow.Add(-time.Hour).Format(time.RFC3339Nano),
	}
}

// reportWorld is a worker over the send engine, with the row of the
// reported delivery, its gate, and a mailer that must never be asked.
type reportWorld struct {
	e *sendEngine
	g *fakeGate
	m *fakeMailer
	w *Worker
}

func newReportWorld(t *testing.T) *reportWorld {
	t.Helper()
	g := &fakeGate{wait: 50 * time.Millisecond}
	e := newSendEngine(t, g)
	e.setRow("delivery", reportedDeliveryRow())
	m := newFakeMailer()
	return &reportWorld{e: e, g: g, m: m, w: sendWorker(t, e, g, m)}
}

// report is a delivery report of status at at about the reported delivery,
// its locks held.
func report(status string, at time.Time) email.DeliveryReport {
	return email.DeliveryReport{
		AccountID: "self", DeliveryID: reportedDelivery, Intent: "campaign-single:receipt-r1",
		Recipient: reportedAddress, Status: status, At: at,
		Held: func(ctx context.Context) error { return ctx.Err() },
	}
}

// writes are the mutations the engine was given, by name, in order.
func (rw *reportWorld) writes() []string {
	var names []string
	for _, s := range rw.e.writes() {
		names = append(names, s.name)
	}
	return names
}

// quiet fails the test if anything was mailed.
func (rw *reportWorld) quiet(t *testing.T) {
	t.Helper()
	if calls := rw.m.callsTo(""); len(calls) != 0 {
		t.Errorf("a delivery report asked the mailer %d times, want never", len(calls))
	}
}

// TestADeliveredReportIsRecordedOnItsRow: a report is recorded on the
// delivery's row as the provider's status and the attempt's time, written by
// the instance; the row's outcome, writer, organization and date are kept,
// and nothing else is written or mailed.
func TestADeliveredReportIsRecordedOnItsRow(t *testing.T) {
	rw := newReportWorld(t)
	at := signupNow.Add(-30 * time.Minute)
	if err := rw.w.ApplyDelivery(context.Background(), report("delivered", at)); err != nil {
		t.Fatal(err)
	}
	if got, want := rw.writes(), []string{"recordProviderDelivery"}; !slices.Equal(got, want) {
		t.Fatalf("the report wrote %v, want %v", got, want)
	}
	if s := rw.e.writes()[0]; !s.synthetic || !s.internal {
		t.Errorf("the row was written as %q (synthetic %v, internal %v), want the instance at internal origin", s.user, s.synthetic, s.internal)
	}
	row, prior := rw.e.row("delivery", reportedDelivery), reportedDeliveryRow()
	if str(row, "providerStatus") != "delivered" || !templateTime(row["providerAt"]).Equal(at) {
		t.Errorf("the row says the provider's %q at %v, want delivered at %s", row["providerStatus"], row["providerAt"], at)
	}
	for _, field := range []string{"status", "sentAt", "ownerUserId", "accountId", "recipientId", "email", "attempts"} {
		if str(row, field) != str(prior, field) {
			t.Errorf("the row's %s is %v, want it kept: %v", field, row[field], prior[field])
		}
	}
	if !templateTime(row["createdAt"]).After(templateTime(prior["createdAt"])) {
		t.Errorf("the row's version %v is not after the one it replaced, %v", row["createdAt"], prior["createdAt"])
	}
	rw.quiet(t)
}

// TestABounceSuppressesTheMailboxOnce: a bounce, and the provider's own
// suppression, record the organization's opt-out of the mailbox as a hard
// bounce, with the address's domain and a fixed note, never the provider's
// text, and the outcome on the row. The same report again writes nothing.
func TestABounceSuppressesTheMailboxOnce(t *testing.T) {
	for _, status := range []string{"bounced", "suppressed"} {
		t.Run(status, func(t *testing.T) {
			rw := newReportWorld(t)
			r := report(status, signupNow.Add(-30*time.Minute))
			for range 2 {
				if err := rw.w.ApplyDelivery(context.Background(), r); err != nil {
					t.Fatal(err)
				}
			}
			if got, want := rw.writes(), []string{"recordOrganizationSuppression", "recordProviderDelivery"}; !slices.Equal(got, want) {
				t.Fatalf("the report, applied twice, wrote %v, want %v", got, want)
			}
			opt := rw.e.row("suppression", organizationSuppressionID("self", EmailDigest(reportedAddress)))
			if str(opt, "reason") != "hard_bounce" || str(opt, "domain") != "example.test" || str(opt, "emailDigest") != EmailDigest(reportedAddress) ||
				str(opt, "liftedAt") != "" || str(opt, "note") != hardBounceNote {
				t.Errorf("the opt-out is %v, want a hard bounce of the mailbox in example.test with the fixed note", opt)
			}
			if row := rw.e.row("delivery", reportedDelivery); str(row, "providerStatus") != status {
				t.Errorf("the row says the provider's %q, want %s", row["providerStatus"], status)
			}
			if blocked, found, err := rw.w.store.BlockingSuppression(context.Background(), "self", EmailDigest(reportedAddress)); err != nil || !found || blocked.Reason != "hard_bounce" {
				t.Errorf("the mailbox's blocking suppression is %+v (%v, %v), want the hard bounce", blocked, found, err)
			}
			rw.quiet(t)
		})
	}
}

// TestABounceKeepsAReasonThatAlreadyBlocks: a mailbox already blocked by a
// complaint, an operator's block or a hard bounce keeps its opt-out as it is;
// an unsubscribe, which stops only a list's mail, becomes a hard bounce.
func TestABounceKeepsAReasonThatAlreadyBlocks(t *testing.T) {
	for reason, kept := range map[string]bool{"complaint": true, "manual": true, "hard_bounce": true, "unsubscribed": false} {
		rw := newReportWorld(t)
		id := organizationSuppressionID("self", EmailDigest(reportedAddress))
		rw.e.setRow("suppression", map[string]any{"id": "v1:campaigns:suppression:" + id, "accountId": "v1:accounts:account:self",
			"emailDigest": EmailDigest(reportedAddress), "reason": reason, "suppressedAt": signupNow.Add(-time.Hour).Format(time.RFC3339Nano), "liftedAt": ""})
		if err := rw.w.ApplyDelivery(context.Background(), report("bounced", signupNow)); err != nil {
			t.Fatal(err)
		}
		wrote := slices.Contains(rw.writes(), "recordOrganizationSuppression")
		if got := str(rw.e.row("suppression", id), "reason"); wrote == kept || (kept && got != reason) || (!kept && got != "hard_bounce") {
			t.Errorf("a bounce over %s wrote the opt-out %v and left it %s, want it kept %v", reason, wrote, got, kept)
		}
	}
}

// TestABounceWithoutItsRowSuppressesAndWaits: a bounce whose delivery row is
// not written yet still records the opt-out, and answers that the delivery is
// not recorded, so the report is sent again; once the row is written, the
// report sent again records the outcome and writes no second opt-out.
func TestABounceWithoutItsRowSuppressesAndWaits(t *testing.T) {
	rw := newReportWorld(t)
	rw.e.mu.Lock()
	delete(rw.e.rows["delivery"], reportedDelivery)
	rw.e.mu.Unlock()
	r := report("bounced", signupNow)
	if err := rw.w.ApplyDelivery(context.Background(), r); !errors.Is(err, email.ErrDeliveryNotRecorded) {
		t.Fatalf("with no delivery row the report answered %v, want the delivery not recorded", err)
	}
	if got, want := rw.writes(), []string{"recordOrganizationSuppression"}; !slices.Equal(got, want) {
		t.Fatalf("with no delivery row the report wrote %v, want %v", got, want)
	}
	rw.e.setRow("delivery", reportedDeliveryRow())
	if err := rw.w.ApplyDelivery(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if got, want := rw.writes(), []string{"recordOrganizationSuppression", "recordProviderDelivery"}; !slices.Equal(got, want) {
		t.Errorf("once the row was written the report wrote %v in all, want %v", got, want)
	}
	rw.quiet(t)
}

// TestADeliveryReportMustMatchItsRow: a row of another organization, or about
// another address, is not the report's: nothing is written to it, and the
// answer is email.ErrReportUnmatched, as no later report can match the row
// either, so the receiver sets the report aside rather than have it sent again.
func TestADeliveryReportMustMatchItsRow(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"another organization": func(row map[string]any) { row["accountId"] = "v1:accounts:account:client-b" },
		"another address":      func(row map[string]any) { row["email"] = "other@example.test" },
	} {
		rw := newReportWorld(t)
		row := reportedDeliveryRow()
		change(row)
		rw.e.setRow("delivery", row)
		if err := rw.w.ApplyDelivery(context.Background(), report("delivered", signupNow)); !errors.Is(err, email.ErrReportUnmatched) {
			t.Errorf("a row of %s answered %v, want email.ErrReportUnmatched", name, err)
		}
		if got := rw.writes(); len(got) != 0 {
			t.Errorf("a row of %s was written %v", name, got)
		}
	}
}

// TestADeliveryReportWritesOnlyUnderItsLocks: a report whose locks are lost
// writes nothing.
func TestADeliveryReportWritesOnlyUnderItsLocks(t *testing.T) {
	rw := newReportWorld(t)
	r := report("bounced", signupNow)
	r.Held = func(context.Context) error { return memql.ErrWriteGateLost }
	if err := rw.w.ApplyDelivery(context.Background(), r); !errors.Is(err, memql.ErrWriteGateLost) {
		t.Errorf("with its locks lost the report answered %v, want the loss", err)
	}
	if got := rw.writes(); len(got) != 0 {
		t.Errorf("with its locks lost the report wrote %v", got)
	}
}

// TestADeliveryReportRetriesAFailedWrite: a write that fails is the report's
// error, and the report sent again records it.
func TestADeliveryReportRetriesAFailedWrite(t *testing.T) {
	rw := newReportWorld(t)
	rw.e.failOnce("mutation recordProviderDelivery", errors.New("the store is unavailable"))
	r := report("delivered", signupNow)
	if err := rw.w.ApplyDelivery(context.Background(), r); err == nil {
		t.Fatal("a failed write answered nothing")
	}
	if err := rw.w.ApplyDelivery(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if row := rw.e.row("delivery", reportedDelivery); str(row, "providerStatus") != "delivered" {
		t.Errorf("the row says the provider's %q, want delivered", row["providerStatus"])
	}
}

// TestADeliveryReportWithNoRowOfItsOwn: a send that keeps no delivery row, as
// a pipeline's notice, records the opt-out of a bounce and nothing else.
func TestADeliveryReportWithNoRowOfItsOwn(t *testing.T) {
	rw := newReportWorld(t)
	r := report("bounced", signupNow)
	r.DeliveryID, r.Intent = "", "hosted-pipeline:3"
	if err := rw.w.ApplyDelivery(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if got, want := rw.writes(), []string{"recordOrganizationSuppression"}; !slices.Equal(got, want) {
		t.Errorf("the report wrote %v, want %v", got, want)
	}
	r.Status = "delivered"
	if err := rw.w.ApplyDelivery(context.Background(), r); err != nil || len(rw.writes()) != 1 {
		t.Errorf("a delivered report with no row answered %v and wrote %v, want nothing more", err, rw.writes())
	}
}

// TestADeliveryReportHoldsTheSendsLocks: a report holds the lock every write
// about its send is made under, and for a bounce or a suppression the
// mailbox's too, in one hold; a send that keeps no row of its own holds only
// the mailbox's. A report that holds nothing takes no hold.
func TestADeliveryReportHoldsTheSendsLocks(t *testing.T) {
	mailbox := mailboxDigestLock("self", EmailDigest(reportedAddress))
	for name, c := range map[string]struct {
		status, intent string
		keys           []string
	}{
		"a delivery":           {"delivered", "campaign-single:receipt-r1", []string{singleSendLock("receipt-r1")}},
		"a bounce":             {"bounced", "campaign-single:receipt-r1", []string{singleSendLock("receipt-r1"), mailbox}},
		"a suppression":        {"suppressed", "campaign-single:receipt-r1", []string{singleSendLock("receipt-r1"), mailbox}},
		"a notice's bounce":    {"bounced", "hosted-pipeline:3", []string{mailbox}},
		"a notice's delivery":  {"delivered", "hosted-pipeline:3", nil},
		"an intent with no id": {"delivered", "campaign-single:", nil},
	} {
		rw := newReportWorld(t)
		r := report(c.status, signupNow)
		r.Intent = c.intent
		gate, err := rw.w.HoldDelivery(context.Background(), r)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		took := ""
		for _, event := range rw.g.events() {
			if after, ok := strings.CutPrefix(event, "take "); ok {
				took = after
			}
		}
		if took != strings.Join(c.keys, " ") || (gate == nil) != (len(c.keys) == 0) {
			t.Errorf("%s took %q (gate %v), want %v in that order", name, took, gate != nil, c.keys)
		}
		if gate != nil {
			if err := gate.Verify(context.Background()); err != nil {
				t.Errorf("%s: its hold says %v", name, err)
			}
			gate.Release()
		}
		if held := rw.g.held(); len(held) != 0 {
			t.Errorf("%s left %v held", name, held)
		}
	}
	rw := newReportWorld(t)
	rw.g.hold(context.Background(), singleSendLock("receipt-r1"))
	if _, err := rw.w.HoldDelivery(context.Background(), report("delivered", signupNow)); !memql.IsWriteGateBusy(err) {
		t.Errorf("with the send's lock held the report answered %v, want busy", err)
	}
}

// TestADeliveryReportChangesNoRunOrPerson: a bounce, the strongest report,
// changes no run, person, consent or list: its two writes are all it makes.
func TestADeliveryReportChangesNoRunOrPerson(t *testing.T) {
	rw := newReportWorld(t)
	before := rw.e.row("recipient", "r1")
	if err := rw.w.ApplyDelivery(context.Background(), report("bounced", signupNow)); err != nil {
		t.Fatal(err)
	}
	for _, s := range rw.e.writes() {
		if s.name != "recordOrganizationSuppression" && s.name != "recordProviderDelivery" {
			t.Errorf("the report wrote %s", s.name)
		}
	}
	if person := rw.e.row("recipient", "r1"); !reflect.DeepEqual(person, before) {
		t.Errorf("the person now reads %v, want %v", person, before)
	}
	rw.quiet(t)
}

// TestDeliveryReportsAreTakenOnTheInterfaceHost: the receiver is served on
// the sites node alone, public, at the interface's host, which the sign-in
// node's base URL names: Event Grid's static Bearer is no instance session,
// which the API node's routes require. Every method reaches it, to be
// answered 405 unless it is POST: GET would otherwise reach the interface's
// pages, and any other method the node's sign-in check. On any other node
// there is no route. A sites node that cannot name the interface's host serves
// none and says why, as the interface's page does: the receiver never stops the
// node from starting.
func TestDeliveryReportsAreTakenOnTheInterfaceHost(t *testing.T) {
	handler := http.NotFoundHandler()
	routes, why := deliveryReportRoutes("sites", "https://identity.example.test", handler)
	var patterns []string
	for _, route := range routes {
		if route.Surface != app.Public || route.Handler == nil {
			t.Errorf("the route %s is not public, or has no handler", route.Pattern)
		}
		patterns = append(patterns, route.Pattern)
	}
	var want []string
	for _, method := range []string{"POST", "GET", "PUT", "PATCH", "DELETE", "OPTIONS", "TRACE", "CONNECT"} {
		want = append(want, method+" os.example.test/email/events/azure")
	}
	if why != "" || !slices.Equal(patterns, want) {
		t.Errorf("on the sites node the routes are %v (%q), want %v", patterns, why, want)
	}
	for _, node := range []string{"bff", "workbench", "identity"} {
		if routes, why := deliveryReportRoutes(node, "https://identity.example.test", handler); len(routes) != 0 || why != "" {
			t.Errorf("the %s node serves the receiver, or says %q", node, why)
		}
	}
	for _, base := range []string{"", "https://login.example.test", "https://identity.exa mple.test"} {
		if routes, why := deliveryReportRoutes("sites", base, handler); len(routes) != 0 || why == "" {
			t.Errorf("a sites node whose sign-in base URL is %q serves the receiver, or does not say why it cannot", base)
		}
	}
}

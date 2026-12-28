package campaigns

import (
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// single_send_test.go -- one request names one message, and the receipt
// under its key is what keeps it from going twice: across replicas, through a
// lost answer, a lost write and a connection that moved.

// replicaPair is two workers, two replicas of the instance, over one engine,
// one gate and one mailer.
func replicaPair(t *testing.T) (*sendWorld, *Worker) {
	t.Helper()
	sw := newSendWorld(t)
	return sw, sendWorker(t, sw.e, sw.g, sw.m)
}

// sendAs sends the step's email under request on w, as a step does
// (journeySendStep).
func sendAs(t *testing.T, w *Worker, args map[string]any) (map[string]any, error) {
	t.Helper()
	nodes, err := journeySendStep(t, w, args, singleSend{})
	if err != nil {
		return nil, err
	}
	return sendResult(t, nodes), nil
}

func TestSingleSendReceiptAcrossReplicas(t *testing.T) {
	t.Run("two sends at once post once", func(t *testing.T) {
		sw, other := replicaPair(t)
		var wg sync.WaitGroup
		nodes := make([][]memorynodes.MemoryNode, 2)
		errs := make([]error, 2)
		for i, w := range []*Worker{sw.w, other} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				nodes[i], errs[i] = journeySendStep(t, w, stepArgs(stepRequest), singleSend{})
			}()
		}
		wg.Wait()
		replayed, sent := 0, 0
		for i := range nodes {
			switch {
			case errs[i] != nil && errors.Is(errs[i], memql.ErrWriteGateBusy):
			case errs[i] != nil:
				t.Fatalf("replica %d: %v", i, errs[i])
			default:
				got := sendResult(t, nodes[i])
				if got["sent"] != true {
					t.Fatalf("replica %d answered %v", i, got)
				}
				sent++
				if got["replayed"] == true {
					replayed++
				}
			}
		}
		if sw.m.postCount() != 1 {
			t.Fatalf("two replicas posted %d messages", sw.m.postCount())
		}
		if sent == 0 || replayed != sent-1 {
			t.Errorf("%d sends answered sent and %d of them replayed, want one sent and any other replayed", sent, replayed)
		}
	})

	sw, other := replicaPair(t)
	if _, err := sendAs(t, sw.w, stepArgs(stepRequest)); err != nil {
		t.Fatal(err)
	}
	t.Run("a replay posts nothing", func(t *testing.T) {
		got, err := sendAs(t, other, stepArgs(stepRequest))
		if err != nil || got["sent"] != true || got["replayed"] != true {
			t.Fatalf("replay: %v %v", got, err)
		}
		if sw.m.postCount() != 1 {
			t.Errorf("the replay posted: %d POSTs", sw.m.postCount())
		}
		if as := sw.m.callsTo("Send")[0].as; as.Address != "news@shop.example.test" {
			t.Errorf("sent as %+v", as)
		}
	})

	sw.e.setRow("recipient", sendRecipientRow("r2", "self", "other@example.test", "subscribed"))
	conflicting := stepArgs(stepRequest)
	conflicting["recipientId"] = "r2"
	for _, status := range []string{receiptComplete, receiptAttempting} {
		t.Run("another message under a "+status+" receipt is refused", func(t *testing.T) {
			sw.e.change("singleSendReceipt", stepReceiptID(stepRequest), func(r map[string]any) { r["status"] = status })
			calls := len(sw.m.callsTo(""))
			_, err := sendAs(t, other, conflicting)
			if err == nil || !strings.Contains(err.Error(), "already names a different message") {
				t.Fatalf("err = %v, want the request refused for another message", err)
			}
			if after := len(sw.m.callsTo("")); after != calls {
				t.Errorf("the refused send called the sender %d times", after-calls)
			}
		})
	}
	sw.e.change("singleSendReceipt", stepReceiptID(stepRequest), func(r map[string]any) { r["status"] = receiptComplete })

	t.Run("another message goes as revised once the receipt failed", func(t *testing.T) {
		const request = "journey-e1-revise"
		sw.m.answer(postRefused(400))
		if _, err := sendAs(t, sw.w, stepArgs(request)); err == nil {
			t.Fatal("the refused send succeeded")
		}
		if receipt := sw.stepReceipt(request); receipt == nil || receipt["status"] != receiptFailed {
			t.Fatalf("the receipt is %v, want failed", receipt)
		}
		changedArgs := stepArgs(request)
		changedArgs["recipientId"] = "r2"
		got, err := sendAs(t, other, changedArgs)
		if err != nil || got["sent"] != true {
			t.Fatalf("the revised send: %v %v", got, err)
		}
		sends := sw.m.callsTo("Send")
		last := sends[len(sends)-1]
		if !last.message.Revised || last.message.To != "other@example.test" || last.message.IntentID != singleSendIntent(stepReceiptID(request)) {
			t.Errorf("the revised send was handed over as %+v", last.message)
		}
	})

	t.Run("an organization that is not active", func(t *testing.T) {
		status := func(status string) {
			sw.e.change("account", "self", func(row map[string]any) { row["status"] = status })
		}
		status("archived")
		defer status("active")
		calls := len(sw.m.callsTo(""))
		var held sendHeld
		if _, err := sendAs(t, sw.w, stepArgs(stepRequest)); !errors.As(err, &held) {
			t.Fatalf("err = %v, want the send held", err)
		}
		if after := len(sw.m.callsTo("")); after != calls {
			t.Errorf("a send of a closed organization called the sender %d times", after-calls)
		}
	})

	t.Run("a lost answer is uncertain on the other replica", func(t *testing.T) {
		const request = "journey-e1-lost"
		sw.m.answer(postLost)
		var uncertain uncertainSend
		if _, err := sendAs(t, sw.w, stepArgs(request)); !errors.As(err, &uncertain) {
			t.Fatalf("a lost answer reported %v, want it uncertain", err)
		}
		posts := sw.m.postCount()
		got, err := sendAs(t, other, stepArgs(request))
		if err != nil || got["uncertain"] != true || got["replayed"] != true || got["recorded"] != true || got["sent"] != false {
			t.Fatalf("the other replica answered %v %v, want it uncertain", got, err)
		}
		receipt := sw.stepReceipt(request)
		if got["attemptedAt"] != templateTime(receipt["createdAt"]).UTC().Format(time.RFC3339Nano) {
			t.Errorf("attemptedAt is %v, want the receipt's attempt %v", got["attemptedAt"], receipt["createdAt"])
		}
		if sw.m.postCount() != posts {
			t.Errorf("the other replica posted it again")
		}
	})

	t.Run("a receipt that could not say an attempt began posts nothing", func(t *testing.T) {
		const request = "journey-e1-unsaved"
		sw.e.failWhen(func(s sendStatement) bool {
			return s.name == "recordCampaignSingleSend" && s.args["status"] == receiptAttempting
		}, errors.New("the write timed out"))
		sends := len(sw.m.callsTo("Send"))
		_, err := sendAs(t, sw.w, stepArgs(request))
		if err == nil || !isUndecided(err) {
			t.Fatalf("err = %v, want it undecided", err)
		}
		if after := len(sw.m.callsTo("Send")); after != sends {
			t.Errorf("a send with no attempt recorded was handed over")
		}
	})

	t.Run("an accepted send whose receipt could not be completed", func(t *testing.T) {
		for _, tc := range []struct {
			name, request string
			answer        mailAnswer
			want          string
		}{
			{"the provider's record says accepted", "journey-e1-accepted", postAccepted, "sent"},
			{"the provider's record is in doubt", "journey-e1-doubted", postUnsaved, "uncertain"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				request := tc.request
				sw.m.answer(tc.answer)
				sw.e.failWhen(func(s sendStatement) bool {
					return s.name == "recordCampaignSingleSend" && s.args["status"] == receiptComplete && s.args["receiptId"] == stepReceiptID(request)
				}, errors.New("the write timed out"))
				got, err := sendAs(t, sw.w, stepArgs(request))
				if err != nil || got["sent"] != true {
					t.Fatalf("the accepted send answered %v %v", got, err)
				}
				posts := sw.m.postCount()
				got, err = sendAs(t, other, stepArgs(request))
				if err != nil || got[tc.want] != true || got["replayed"] != true {
					t.Fatalf("the other replica answered %v %v, want %s", got, err, tc.want)
				}
				if sw.m.postCount() != posts {
					t.Errorf("the other replica posted it again")
				}
			})
		}
	})
}

// TestSingleSendRefusesUnpublishedCopy: a template that is not published holds
// the step with a sentence that names it, and posts nothing.
func TestSingleSendRefusesUnpublishedCopy(t *testing.T) {
	for status, want := range map[string]string{
		"draft":    "Publish “News” to send this email.",
		"archived": "“News” is archived. Restore and publish it to send this email.",
		"":         "Publish “News” to send this email.",
	} {
		sw := newSendWorld(t)
		sw.e.change("template", "t1", func(r map[string]any) { r["status"] = status })
		_, err := sw.step(stepRequest, singleSend{})
		var held sendHeld
		if !errors.As(err, &held) || err.Error() != want {
			t.Errorf("a %q template: %v, want the hold %q", status, err, want)
		}
		if err.Error() != templateHeld(Template{Name: "News", Status: status}).Error() {
			t.Errorf("a %q template is held as %q, not as templateHeld says", status, err)
		}
		if sw.m.postCount() != 0 {
			t.Errorf("a %q template was sent", status)
		}
	}
}

// TestAHeldReceiptIsNeverSentUnderAFreshIntent: a send whose answer was lost,
// on a connection that then moved to another resource, is held where it went.
// Every later send of the step asks the provider's record and is told nothing
// new, so each is uncertain, under the same receipt and intent, and nothing is
// reserved or posted again.
func TestAHeldReceiptIsNeverSentUnderAFreshIntent(t *testing.T) {
	sw := newSendWorld(t)
	sw.m.answer(postLost)
	if _, err := sw.step(stepRequest, singleSend{}); err == nil {
		t.Fatal("a lost answer reported success")
	}
	sw.m.move("resource-b")
	reserves, sends := len(sw.m.callsTo("Reserve")), len(sw.m.callsTo("Send"))

	for range 3 {
		got, err := sw.step(stepRequest, singleSend{})
		if err != nil {
			t.Fatalf("a later send of the step: %v", err)
		}
		if got["uncertain"] != true || got["sent"] != false {
			t.Fatalf("a later send answered %v, want it uncertain", got)
		}
		if reason, _ := got["reason"].(string); strings.Contains(reason, errPriorSendNotAccepted.Error()) || reason != uncertainSendReason {
			t.Errorf("a later send says %q", reason)
		}
	}
	if len(sw.m.callsTo("Reserve")) != reserves || len(sw.m.callsTo("Send")) != sends {
		t.Errorf("the later sends reserved or handed over the message again")
	}
	sw.e.mu.Lock()
	receipts := len(sw.e.rows["singleSendReceipt"])
	sw.e.mu.Unlock()
	if receipt := sw.stepReceipt(stepRequest); receipts != 1 || receipt["status"] != receiptAttempting {
		t.Errorf("%d receipts, and the step's is %v; want the one, attempting", receipts, receipt)
	}
	intent := singleSendIntent(stepReceiptID(stepRequest))
	for _, call := range sw.m.callsTo("") {
		if call.message.IntentID != intent {
			t.Errorf("a %s carried the intent %q, want %q", call.op, call.message.IntentID, intent)
		}
	}
	if sw.m.postCount() != 1 {
		t.Errorf("%d POSTs, want 1", sw.m.postCount())
	}
}

// TestReceiptsAndOutcomesAreReadFresh: every read of a receipt or a delivery
// is fresh, and the provider's own receipts are never read by the campaigns
// code. Another node's cache serves a receipt as it was before its last
// write; a send that read it would act on an attempt that has ended.
func TestReceiptsAndOutcomesAreReadFresh(t *testing.T) {
	sw, other := replicaPair(t)
	// An accepted send whose receipt was left attempting: the other replica
	// settles it, reading the receipt and the delivery.
	const settled = "journey-e1-settled"
	sw.e.failWhen(func(s sendStatement) bool {
		return s.name == "recordCampaignSingleSend" && s.args["status"] == receiptComplete
	}, errors.New("the write timed out"))
	if _, err := sendAs(t, sw.w, stepArgs(settled)); err != nil {
		t.Fatal(err)
	}
	if got, err := sendAs(t, other, stepArgs(settled)); err != nil || got["sent"] != true || got["replayed"] != true {
		t.Fatalf("the settling replica answered %v %v", got, err)
	}
	if len(sw.e.statements("query providerDeliveryById")) == 0 {
		t.Fatal("the delivery was never read; the test is not checking what it says")
	}

	// The engine answers a read that is not fresh with the receipt before its
	// last write: attempting. Read fresh, it is complete, and the other
	// replica replays it without asking the provider anything.
	if _, err := sendAs(t, sw.w, stepArgs(stepRequest)); err != nil {
		t.Fatal(err)
	}
	calls := len(sw.m.callsTo(""))
	got, err := sendAs(t, other, stepArgs(stepRequest))
	if err != nil || got["sent"] != true || got["replayed"] != true {
		t.Fatalf("the other replica answered %v %v", got, err)
	}
	if after := len(sw.m.callsTo("")); after != calls {
		t.Errorf("a completed receipt was read as an attempt: the sender was called %d times", after-calls)
	}

	for _, read := range []string{"query campaignSingleSendById", "query providerDeliveryById"} {
		for _, s := range sw.e.statements(read) {
			if !s.fresh {
				t.Errorf("%.60s was not read fresh", s.statement)
			}
		}
	}
	if reads := sw.e.statements("query emailSendOperationById"); len(reads) != 0 {
		t.Errorf("the campaigns code read the provider's receipts: %v", reads)
	}
}

// TestASendHeldAtAnotherResourceIsInDoubt: a send the provider refused at one
// resource, on a connection that then moved, may be held where it went. The
// next send of the step is refused at its reservation for good, and is in
// doubt: it answers uncertain, dated by the receipt of the refused attempt,
// writes nothing and hands nothing over.
func TestASendHeldAtAnotherResourceIsInDoubt(t *testing.T) {
	sw := newSendWorld(t)
	sw.m.answer(postRefused(503))
	if _, err := sw.step(stepRequest, singleSend{}); err == nil {
		t.Fatal("a refused send reported success")
	}
	receipt := sw.stepReceipt(stepRequest)
	if receipt["status"] != receiptFailed {
		t.Fatalf("the receipt is %v, want failed", receipt)
	}
	sw.m.move("resource-b")
	writes, sends := len(sw.e.writes()), len(sw.m.callsTo("Send"))

	got, err := sw.step(stepRequest, singleSend{})
	if err != nil {
		t.Fatalf("the next send: %v", err)
	}
	if got["uncertain"] != true || got["sent"] != false || got["reason"] != uncertainSendReason || got["recorded"] != true ||
		got["attemptedAt"] != templateTime(receipt["createdAt"]).UTC().Format(time.RFC3339Nano) {
		t.Errorf("the next send answered %v, want it in doubt since the refused attempt", got)
	}
	if n := len(sw.e.writes()); n != writes {
		t.Errorf("the next send wrote %d rows", n-writes)
	}
	if after := sw.stepReceipt(stepRequest); !reflect.DeepEqual(after, receipt) {
		t.Errorf("the receipt became %v", after)
	}
	if len(sw.m.callsTo("Send")) != sends || sw.m.postCount() != 1 {
		t.Error("the message was handed over again")
	}
}

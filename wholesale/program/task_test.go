package program

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/MemQL/OS/wholesale/decisions"
)

// One synthetic append-only application. Re-read every emitted row using
// the same stream validator that the generated actions use.
type applicationLog struct {
	t      *testing.T
	rows   map[string][]map[string]any
	events []string
	scope  Scope
	now    time.Time
}

func fixture(t *testing.T) *applicationLog {
	return &applicationLog{t: t, rows: map[string][]map[string]any{}, scope: Scope{"v1:accounts:account:self", "web", "shop", "v1:identity:user:merchant"}, now: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
}
func (l *applicationLog) read(app string) (Review, error) {
	state := decisions.Assess(l.events)
	v, err := Read(l.scope, app, state.Decision, decisions.Key(app, len(l.events)), func(stream string) ([]map[string]any, error) {
		rows := l.rows[stream]
		return rows[:min(4, len(rows))], nil
	})
	v.Access = state
	return v, err
}
func (l *applicationLog) current() Review {
	v, err := l.read("submission")
	if err != nil {
		l.t.Fatal(err)
	}
	return v
}
func (l *applicationLog) append(app, operation, reference string) map[string]any {
	l.t.Helper()
	v, err := l.read(app)
	if err != nil {
		l.t.Fatal(err)
	}
	version, body := "", ""
	switch operation {
	case "publishTerms", "publishMapPolicy", "publishPriceSheet":
		version, body = reference, "Content for "+reference
		reference = ""
	}
	row, err := v.Append(operation, version, body, reference, l.scope.Owner, l.now)
	if err != nil {
		l.t.Fatal(operation, err)
	}
	row["id"] = Concept + ":" + row["eventId"].(string)
	stream := row["streamId"].(string)
	l.rows[stream] = append([]map[string]any{row}, l.rows[stream]...)
	return row
}
func (l *applicationLog) prepare(operation string) Task {
	l.t.Helper()
	l.append("submission", operation, "")
	v := l.current()
	job, ok := v.Prepared()
	if !ok || v.Allows(operation) || !v.Allows("withdrawTask") {
		l.t.Fatal("task not held", operation)
	}
	return job
}

func TestAttestedCurrentDocuments(t *testing.T) {
	l := fixture(t)
	l.append("", "publishTerms", "Terms")
	l.append("", "publishMapPolicy", "Map")
	l.append("", "requireTerms", "")
	l.append("submission", "recordTerms", "manual")
	l.append("", "requireSignedTerms", "")
	if v := l.current(); !v.Waiting() || v.Allows("recordTerms") || !v.Allows("recordSignedTerms") {
		t.Fatal("ordinary check accepted as signed evidence")
	}
	signed := l.append("submission", "recordSignedTerms", "case-123")
	if v := l.current(); v.Waiting() || v.Allows("recordSignedTerms") || len(v.Check.Digest) != 64 {
		t.Fatal("unbound check")
	}
	for _, field := range []string{"recordedBy", "termsHash", "mapHash", "evidenceKey", "digest", "basis"} {
		old := signed[field]
		signed[field] = map[string]string{"recordedBy": "v1:identity:user:other", "termsHash": Digest("other"), "mapHash": Digest("other"), "evidenceKey": "case-124", "digest": Digest("other"), "basis": Digest("other")}[field]
		if _, err := l.read("submission"); err == nil {
			t.Fatal("changed attestation", field)
		}
		signed[field] = old
	}
	l.append("", "publishTerms", "Terms v2")
	if !l.current().Waiting() {
		t.Fatal("old confirmation carried forward")
	}
}

func TestHeldTasksRespectDecisionAndDocumentChanges(t *testing.T) {
	l := fixture(t)
	l.append("", "publishTerms", "Terms")
	l.append("", "publishMapPolicy", "Map")
	l.append("", "requireTerms", "")
	l.append("", "enableFollowUp", "")
	first := l.prepare("prepareTermsNotice")
	l.append("submission", "withdrawTask", "")
	if _, ok := l.current().Prepared(); ok {
		t.Fatal("withdrawal ignored")
	}
	second := l.prepare("prepareTermsNotice")
	if first.Key != second.Key || first.Review == second.Review {
		t.Fatal("withdrawal lost idempotency or retained old approval")
	}
	l.append("", "publishMapPolicy", "Map2")
	if _, ok := l.current().Prepared(); ok {
		t.Fatal("stale document")
	}
	if changed := l.prepare("prepareTermsNotice"); changed.Key == first.Key {
		t.Fatal("new terms require a distinct request")
	}
	l.append("submission", "recordTerms", "case")
	if _, ok := l.current().Prepared(); ok {
		t.Fatal("completed terms notice")
	}
	l.events = []string{"approve"}
	if l.current().Allows("prepareApprovalNotice") {
		t.Fatal("premature approval")
	}
	l.prepare("prepareGrant")
	l.events = append(l.events, "grantVerified")
	if l.current().Allows("prepareApprovalNotice") {
		t.Fatal("approval requires a price sheet")
	}
	l.append("", "publishPriceSheet", "Prices")
	l.prepare("prepareApprovalNotice")
	l.events = append(l.events, "revoke")
	if _, ok := l.current().Prepared(); ok {
		t.Fatal("revoked approval")
	}
	l.prepare("prepareRemoval")
	l.events = append(l.events, "removalVerified")
	l.prepare("prepareRevocationNotice")
	l.append("submission", "suppressNotice", "")
	if _, ok := l.current().Prepared(); ok || l.current().Allows("recordFollowUp") {
		t.Fatal("suppression ignored")
	}
	l.events = []string{"reject"}
	l.prepare("prepareRejectionNotice")
	l.append("", "disableFollowUp", "")
	if _, ok := l.current().Prepared(); ok {
		t.Fatal("disabled delivery")
	}
}

type carrier struct {
	receipt      Receipt
	result       string
	sends, reads int
}

func (c *carrier) Check(ctx context.Context, task Task) (Receipt, error) {
	c.reads++
	return c.receipt, nil
}
func (c *carrier) Apply(ctx context.Context, task Task) error {
	c.sends++
	if c.result == "unknown" {
		return errors.New("unknown delivery")
	}
	c.receipt.State = c.result
	return nil
}

func TestReconciledProviderRetries(t *testing.T) {
	l := fixture(t)
	l.events = []string{"approve"}
	job := l.prepare("prepareGrant")
	c := &carrier{receipt: Receipt{Key: job.Key, State: "ready"}, result: "granted"}
	current := func(ctx context.Context, task Task) bool {
		seen, ok := l.current().Prepared()
		return ok && seen == task
	}
	run := func(want string) {
		t.Helper()
		if got := Reconcile(context.Background(), job, l.now, current, c); got != want {
			t.Fatal(got, want)
		}
	}
	if got := Reconcile(context.Background(), job, l.now, current, nil); got != "held" {
		t.Fatal("no carrier")
	}
	c.receipt.Key = "other"
	run("held")
	c.receipt.Key = job.Key
	run("grantVerified")
	run("grantVerified")
	if c.sends != 1 || c.reads != 4 {
		t.Fatal("missing independent verification or duplicate grant")
	}
	l.events = append(l.events, "revoke")
	run("held")
	job = l.prepare("prepareRemoval")
	c.receipt = Receipt{Key: job.Key, State: "ready"}
	c.result = "failed"
	run("removalFailed")
	l.events = append(l.events, "removalFailed", "removalRetry")
	again := l.prepare("prepareRemoval")
	if job.Key != again.Key || job.Review == again.Review {
		t.Fatal("retry identity")
	}
	job = again
	c.receipt = Receipt{Key: job.Key, State: "retryable", After: l.now.Add(time.Minute)}
	run("held")
	l.now = l.now.Add(time.Minute)
	c.result = "absent"
	run("removalVerified")
	if c.sends != 3 {
		t.Fatal("early or repeated dispatch")
	}
	l.events = append(l.events, "removalVerified")
	l.append("", "enableFollowUp", "")
	job = l.prepare("prepareRevocationNotice")
	c.receipt = Receipt{Key: job.Key, State: "suppressed"}
	run("suppressNotice")
	c.receipt.State = "uncertain"
	run("held")
	c.receipt.State = "ready"
	c.result = "unknown"
	run("held")
	c.receipt.State = "delivered"
	run("recordFollowUp")
	if c.sends != 4 {
		t.Fatal("repeated or suppressed message")
	}
	if got := Reconcile(context.Background(), job, l.now, func(context.Context, Task) bool { return false }, c); got != "held" {
		t.Fatal("revoked permission")
	}
}

// Recover a receipt after a lost local acknowledgement. The same reviewed
// key is used to reconcile the provider and to record the outcome.
func TestNoticeLifecycleAfterLostAcknowledgement(t *testing.T) {
	l := fixture(t)
	l.append("", "enableFollowUp", "")
	l.events = []string{"reject"}
	first := l.prepare("prepareRejectionNotice")
	current := func(ctx context.Context, task Task) bool {
		seen, ok := l.current().Prepared()
		return ok && seen == task
	}
	c := &carrier{receipt: Receipt{Key: first.Key, State: "ready"}, result: "failed"}
	reconcile := func(task Task) string { return Reconcile(context.Background(), task, l.now, current, c) }
	if failed := reconcile(first); failed != "followUpFailed" {
		t.Fatal("missing notification failure")
	} else {
		l.append("submission", failed, first.Key)
	}
	if reconcile(first) != "held" {
		t.Fatal("stale failure repeated")
	}
	retry := l.prepare("prepareRejectionNotice")
	if retry.Key != first.Key || retry.Review == first.Review {
		t.Fatal("incorrect retry scope")
	}
	c.receipt = Receipt{Key: retry.Key, State: "retryable", After: l.now}
	c.result = "delivered"
	if reconcile(retry) != "recordFollowUp" {
		t.Fatal("retry failed")
	}
	// The provider accepted the retry, but the first local write did not land.
	if ack := reconcile(retry); ack != "recordFollowUp" {
		t.Fatal("missing prior receipt")
	} else {
		l.append("submission", ack, retry.Key)
	}
	if reconcile(retry) != "held" || l.current().Allows("prepareRejectionNotice") || c.sends != 2 {
		t.Fatal("duplicate delivery after acknowledgement loss")
	}
}

func TestAttestationCanonicalTimestamp(t *testing.T) {
	l := fixture(t)
	l.append("", "publishTerms", "Terms")
	l.append("", "publishMapPolicy", "Map")
	l.append("", "requireSignedTerms", "")
	e := l.append("submission", "recordSignedTerms", "case")
	e["recordedAt"] = l.now.Format("2006-01-02T15:04:05.000000-07:00")
	if _, err := l.read("submission"); err != nil {
		t.Fatal("equivalent time broke evidence")
	}
}

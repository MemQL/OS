package program

import (
	"context"
	"time"
)

// The merchant records an attestation about external evidence. Its digest
// binds the case, actor and document hashes to this application. It is not
// a shopper signature and contains no signed document or contact details.
// An applicant's acceptance is bound the same way, with all of its Assent.
func (v Review) attestation(e Event) string {
	stamp, err := time.Parse(time.RFC3339Nano, e.At)
	if err != nil {
		return ""
	}
	said := []string{"signed-evidence", v.Account, v.Site, v.Store, v.Owner, v.Application, e.ID, e.Basis, e.Reference, e.By, stamp.UTC().Format(time.RFC3339Nano), e.TermsHash, e.MapHash}
	if e.By == Applicant {
		said = append(said, e.SignedName, e.Statement, instant(e.LinkIssued), e.Address, e.Agent)
	}
	return hash(said...)
}

// instant is a time in the one form its digest is made over, whatever the row
// kept of its fraction and its zone, or "" for none.
func instant(text string) string {
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return ""
	}
	return at.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
}

// Task contains only references to the reviewed work. A provider must
// resolve the buyer from the current authorized application itself.
type Task struct {
	Scope
	Application, Kind, Key, Review, Merchant string
}

// A decision alone never authorizes an approval or removal notice. Verify
// the store change first. A failed check requires a reviewed reopening.
func (v Review) nextTask() string {
	if v.Application == "" || v.Access.Decision != v.Decision || v.Access.Queue == "accessFailed" {
		return ""
	}
	if v.Access.Queue == "accessPending" {
		switch v.Decision {
		case "Approved":
			return "prepareGrant"
		case "Revoked":
			return "prepareRemoval"
		}
		return ""
	}
	if v.Access.Queue != "" || !v.Allows("recordFollowUp") {
		return ""
	}
	switch v.Decision {
	case "Submitted":
		return "prepareTermsNotice"
	case "Rejected":
		return "prepareRejectionNotice"
	case "Approved":
		if v.Access.Access != "" && v.Price.ID != "" {
			return "prepareApprovalNotice"
		}
	case "Revoked":
		if v.Access.Access != "" {
			return "prepareRevocationNotice"
		}
	}
	return ""
}

func (v Review) taskKey(kind string) string {
	inputs := []string{"wholesale", v.Account, v.Site, v.Store, v.Owner, v.Application, kind}
	if kind == "prepareTermsNotice" {
		inputs = append(inputs, v.Basis("recordTerms"))
	}
	return hash(inputs...)
}

func (v Review) taskBasis(kind string) string {
	evidence := []string{v.taskKey(kind), v.Position, v.Decision}
	if kind != "prepareGrant" && kind != "prepareRemoval" {
		evidence = append(evidence, v.Contact.ID, v.Follow.ID)
		if kind == "prepareTermsNotice" {
			evidence = append(evidence, v.Rule.ID, v.Check.ID)
		}
		if kind == "prepareApprovalNotice" {
			evidence = append(evidence, v.Price.ID)
		}
	}
	return hash(evidence...)
}

// Prepared is a held instruction. A changed binding, decision, document,
// withdrawal or later contact evidence invalidates it on the next read.
func (v Review) Prepared() (Task, bool) {
	kind := v.nextTask()
	if kind == "" || v.Work.Action != kind || v.Work.Basis != v.taskBasis(kind) || v.Work.ID == "" {
		return Task{}, false
	}
	return Task{Scope: v.Scope, Application: v.Application, Kind: kind, Key: v.taskKey(kind), Review: v.Work.ID, Merchant: v.Work.By}, true
}

type Receipt struct {
	Key, State string
	After      time.Time
}

// Carrier.Check reads the authoritative receipt and suppression policy.
// Apply must atomically deduplicate by task.Key, including after a timeout,
// and enforce the current recipient and suppression policy at handoff.
// No production carrier or dispatch route is registered.
type Carrier interface {
	Check(context.Context, Task) (Receipt, error)
	Apply(context.Context, Task) error
}

// Reconcile returns a proposed existing merchant transition. Persisting it
// requires the normal access and version fences. The current callback must
// check the merchant grant and exact held task again before any side effect.
// An uncertain outcome stays held for reconciliation by the same key.
func Reconcile(ctx context.Context, job Task, now time.Time, current func(context.Context, Task) bool, c Carrier) string {
	if c == nil || current == nil || now.IsZero() || !digest.MatchString(job.Key) || job.Review == "" || !qualified(job.Merchant, "v1:identity:user") {
		return "held"
	}
	switch job.Kind {
	case "prepareGrant", "prepareRemoval", "prepareTermsNotice", "prepareApprovalNotice", "prepareRejectionNotice", "prepareRevocationNotice":
	default:
		return "held"
	}
	valid := func() bool { return ctx.Err() == nil && current(ctx, job) }
	if !valid() {
		return "held"
	}
	r, err := c.Check(ctx, job)
	if err != nil || r.Key != job.Key {
		return "held"
	}
	if r.State == "ready" || r.State == "retryable" && !r.After.IsZero() && !now.Before(r.After) {
		if !valid() || c.Apply(ctx, job) != nil {
			return "held"
		}
		r, err = c.Check(ctx, job)
		if err != nil || r.Key != job.Key {
			return "held"
		}
	}
	if !valid() {
		return "held"
	}
	switch job.Kind {
	case "prepareGrant":
		if r.State == "granted" {
			return "grantVerified"
		}
		if r.State == "failed" {
			return "grantFailed"
		}
	case "prepareRemoval":
		if r.State == "absent" {
			return "removalVerified"
		}
		if r.State == "failed" {
			return "removalFailed"
		}
	default:
		switch r.State {
		case "delivered":
			return "recordFollowUp"
		case "failed":
			return "followUpFailed"
		case "suppressed":
			return "suppressNotice"
		}
	}
	return "held"
}

package domains

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// The sweep: one pass over every binding that is not settled.
//
//	pending_dns --both checks pass--> issuing --certificate Ready--> live
//	     ^                               |
//	     +------ verifying <-------------+ (a check missed; typed reason on the row)
//
//	<any> --removeCustomDomain--> removing --unbind applied--> removed (the row stays)
//
// NOTHING ISSUES BEFORE BOTH CHECKS PASS. A certificate authority's rate limits
// are shared by everyone under a registered domain, and a hostname that merely
// points at this instance must not be claimable by whoever asks first. So
// issuing is reached from exactly one place in this file.
//
// A refused issuance keeps the row issuing: an instance with no ACME issuer
// refuses on every pass, forever, and the row says so. Walking back to
// verifying would re-run lookups that already passed and read as losing
// ground. Re-applying is cheap and safe, because the apply is idempotent.
//
// A PASS THAT SEES NOTHING NEW WRITES NOTHING. The engine keeps every write as
// a new version of the row, the schedule runs every two minutes, and a binding
// can wait days for its DNS records. What a pass records short of a move
// forward -- a check that missed, a refusal, a certificate on its way -- is
// written only when it is not what the row says (the status, the reason, the
// detail with the DNS answers or the cluster's words), or once the row's
// lastCheckedAt is lastCheckedEvery old. A waiting binding so stores one
// version an hour rather than one a pass, and while the sweep runs its
// lastCheckedAt is never much older than that: much older, nothing is looking.

// lastCheckedEvery is how old a binding's lastCheckedAt may grow before a pass
// that sees nothing new writes it again.
const lastCheckedEvery = time.Hour

// Reconciler walks custom-domain bindings.
type Reconciler struct {
	store       *Store
	resolver    Resolver
	provisioner Provisioner
	logger      *slog.Logger
	release     func(ctx context.Context, hostname, domainID string) error

	edgeHost     string
	acmeIssuer   string
	namespace    string
	ingressClass string
	service      string
	port         int

	// now is injectable so a test can assert the exact times written.
	now func() time.Time
}

// NewReconciler builds the sweep. release is called once a binding is marked
// removed, with its hostname and id as the row has them, to free the hostname
// in the instance's register.
//
// A nil resolver is the system's. A nil provisioner refuses every bind and
// unbind with the reason, recorded on the row, as a node with no cluster access
// does. A nil release frees nothing.
func NewReconciler(store *Store, cfg Config, resolver Resolver, provisioner Provisioner, logger *slog.Logger, release func(ctx context.Context, hostname, domainID string) error) *Reconciler {
	if resolver == nil {
		resolver = NewSystemResolver()
	}
	if provisioner == nil {
		provisioner = NewLazyProvisioner(nil)
	}
	return &Reconciler{
		store:        store,
		resolver:     resolver,
		provisioner:  provisioner,
		logger:       logger,
		release:      release,
		edgeHost:     cfg.EdgeHost,
		acmeIssuer:   cfg.ACMEIssuer,
		namespace:    cfg.Namespace,
		ingressClass: cfg.IngressClass,
		service:      cfg.Service,
		port:         cfg.Port,
		now:          func() time.Time { return time.Now().UTC() },
	}
}

// PassResult is what one pass did.
type PassResult struct {
	Checked  int `json:"checked"`
	Verified int `json:"verified"`
	Issued   int `json:"issued"`
	Removed  int `json:"removed"`
	Failed   int `json:"failed"`
}

// Run performs one pass.
//
// One row's failure never stops the pass: a binding whose DNS provider is
// timing out must not keep another binding's certificate from being noticed
// Ready. A failed row is counted, logged and tried again on the next pass.
//
// A stopped context does stop it, between rows, with the context's error: the
// lookups and writes of every remaining row would fail on it, and those
// failures would land on the rows as if they were about the domains.
func (r *Reconciler) Run(ctx context.Context) (PassResult, error) {
	var out PassResult
	if r == nil || r.store == nil {
		return out, fmt.Errorf("domains: reconciler has no store")
	}
	bindings, err := r.store.ToReconcile(ctx)
	if err != nil {
		return out, err
	}
	for _, b := range bindings {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if !NonTerminal(b.Status) {
			continue
		}
		out.Checked++
		if err := r.step(ctx, b, &out); err != nil {
			out.Failed++
			r.warn("custom domain reconciliation step failed", "hostname", b.Hostname, "status", b.Status, "error", err)
		}
	}
	return out, nil
}

// step advances one binding by at most one state.
//
// One state per pass, on purpose. Writing issuing and acting on it in the same
// pass would drive the bind from a variable here rather than from the row, and
// two passes would both act on a binding each had just written. The next pass
// reads the row, which is the only coordination point there is.
func (r *Reconciler) step(ctx context.Context, b Binding, out *PassResult) error {
	switch b.Status {
	case StatusPendingDNS, StatusVerifying:
		return r.verify(ctx, b, out)
	case StatusIssuing:
		return r.provision(ctx, b, out)
	case StatusRemoving:
		return r.unprovision(ctx, b, out)
	default:
		return nil
	}
}

// verify runs both DNS checks and promotes only when both pass.
//
// Ownership first, because its miss is the one a person can act on at once --
// "publish this TXT record" is a complete instruction, while "your domain does
// not point here yet" often means waiting for propagation.
func (r *Reconciler) verify(ctx context.Context, b Binding, out *PassResult) error {
	now := r.now()

	if res := CheckOwnership(ctx, r.resolver, b.Hostname, b.Token); !res.OK {
		if b.says(StatusVerifying, res.Reason, res.Detail, now) {
			return nil
		}
		return r.store.RecordCheck(ctx, b.ID, res.Reason, res.Detail, now)
	}
	if res := CheckPointing(ctx, r.resolver, b.Hostname, r.edgeHost); !res.OK {
		if b.says(StatusVerifying, res.Reason, res.Detail, now) {
			return nil
		}
		return r.store.RecordCheck(ctx, b.ID, res.Reason, res.Detail, now)
	}

	// Both passed. This is the only line that reaches issuing.
	if err := r.store.MarkVerified(ctx, b.ID, now); err != nil {
		return err
	}
	out.Verified++
	r.info("custom domain verified", "hostname", b.Hostname, "site", b.SiteID)
	return nil
}

// provision applies the Certificate and the Ingress, idempotently, and promotes
// to live only when the certificate is Ready.
func (r *Reconciler) provision(ctx context.Context, b Binding, out *PassResult) error {
	now := r.now()
	res, err := r.provisioner.Bind(ctx, r.request(b))
	if err != nil {
		// The provisioner could not run at all. That is a fault on this side
		// rather than a statement about the domain, and it is recorded on the
		// row all the same.
		if b.says(StatusIssuing, ReasonIssuanceFailed, err.Error(), now) {
			return nil
		}
		return r.store.RecordIssuanceFailure(ctx, b.ID, ReasonIssuanceFailed, err.Error(), now)
	}
	if res.Reason != "" {
		if b.says(StatusIssuing, res.Reason, res.Detail, now) {
			return nil
		}
		return r.store.RecordIssuanceFailure(ctx, b.ID, res.Reason, res.Detail, now)
	}
	if !res.CertificateReady {
		// Applied, not yet Ready: the ordinary first minute of an HTTP-01
		// order. Not a failure, and not recorded as one. The note is the
		// certificate's own message, so a new one is written as it comes.
		if b.says(StatusIssuing, "", res.Note, now) {
			return nil
		}
		return r.store.RecordIssuingProgress(ctx, b.ID, res.Note, now)
	}
	if err := r.store.MarkLive(ctx, b.ID, now); err != nil {
		return err
	}
	out.Issued++
	r.info("custom domain live", "hostname", b.Hostname, "site", b.SiteID)
	return nil
}

// unprovision removes the pair and closes the walk.
//
// The row stopped serving when it was written removing; this is the cleanup.
// A removal only ever ends at removed: a failed unbind stays removing under
// removal_failed, and the next pass tries again.
//
// A binding that was never verified has nothing to take away. The bind is
// dispatched from issuing alone, reached only through MarkVerified, which
// stamps verifiedAt: no verifiedAt, no objects. So an unbind failure cannot
// hold such a binding -- most bindings that come down never served, and a node
// that cannot reach the cluster must not keep their hostnames claimed. The
// unbind is still attempted, because it is idempotent and costs one call.
//
// Once the row says removed, the hostname is released. A failed release fails
// the row, which stays removed: its objects are gone and the walk is closed.
func (r *Reconciler) unprovision(ctx context.Context, b Binding, out *PassResult) error {
	now := r.now()
	res, err := r.provisioner.Unbind(ctx, r.request(b))
	reason, detail := res.Reason, res.Detail
	if err != nil {
		reason, detail = ReasonRemovalFailed, err.Error()
	}
	if reason != "" && strings.TrimSpace(b.VerifiedAt) != "" {
		if b.says(StatusRemoving, ReasonRemovalFailed, detail, now) {
			return nil
		}
		return r.store.RecordRemovalFailure(ctx, b.ID, ReasonRemovalFailed, detail, now)
	}
	if err := r.store.MarkRemoved(ctx, b.ID, now); err != nil {
		return err
	}
	out.Removed++
	r.info("custom domain removed", "hostname", b.Hostname, "site", b.SiteID)
	if r.release != nil {
		if err := r.release(ctx, b.Hostname, b.ID); err != nil {
			return fmt.Errorf("release the hostname of a removed binding: %w", err)
		}
	}
	return nil
}

// says reports whether the row already says what a pass saw, so that writing
// it would store nothing new: the same status, reason and detail, last checked
// less than lastCheckedEvery ago. The detail is compared trimmed, as the row
// gives it back. A lastCheckedAt that cannot be read, or that is ahead of this
// clock, says nothing: a stamp from a clock running ahead would otherwise hold
// the hourly write back until this one caught up.
func (b Binding) says(status, reason, detail string, now time.Time) bool {
	if b.Status != status || b.FailureReason != reason || b.FailureDetail != strings.TrimSpace(detail) {
		return false
	}
	checked, err := time.Parse(time.RFC3339, b.LastCheckedAt)
	if err != nil || checked.After(now) {
		return false
	}
	return now.Sub(checked) < lastCheckedEvery
}

// request describes one binding's cluster objects.
func (r *Reconciler) request(b Binding) BindRequest {
	return BindRequest{
		Hostname:     b.Hostname,
		DomainID:     b.ID,
		SiteID:       b.SiteID,
		Namespace:    r.namespace,
		Issuer:       r.acmeIssuer,
		IngressClass: r.ingressClass,
		Service:      r.service,
		Port:         r.port,
	}
}

func (r *Reconciler) info(msg string, args ...any) {
	if r.logger != nil {
		r.logger.Info(msg, append([]any{"component", "customDomain"}, args...)...)
	}
}

func (r *Reconciler) warn(msg string, args ...any) {
	if r.logger != nil {
		r.logger.Warn(msg, append([]any{"component", "customDomain"}, args...)...)
	}
}

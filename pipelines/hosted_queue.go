package pipelines

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"

	"github.com/MemQL/OS/discovery"
)

// HostedTarget identifies the exact declaration reviewed by the operator.
// The caller verifies authority and source bytes before requesting or claiming.
type HostedTarget struct {
	Account, Package, Owner, Deployment, Revision, Image, Archive string
	Steps                                                         int
}

var hostedID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

var hostedArchive = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func hostedQualified(concept, value string) bool {
	id, ok := strings.CutPrefix(value, concept+":")
	return ok && hostedID.MatchString(id)
}

func (t HostedTarget) declarationValid() bool {
	return hostedQualified(accountConcept, t.Account) && hostedQualified(packageConcept, t.Package) &&
		hostedQualified("v1:identity:user", t.Owner) && hostedQualified(deploymentConcept, t.Deployment) &&
		commitSHA.MatchString(t.Revision) && jobImage.MatchString(t.Image) && t.Steps >= 1 && t.Steps <= 64
}

func (t HostedTarget) valid() bool {
	return t.declarationValid() && hostedArchive.MatchString(t.Archive)
}

// HostedStatus is zero before the first request. Attempt counts requests for
// one deployment. Version changes on every transition and is unique across
// targets, so two queued deployments cannot share a confirmation or a claim.
type HostedStatus struct {
	Attempt   int64
	Version   int64
	State     string
	Completed int
	// Reused counts successful steps inherited from the previous attempt.
	// FailedStep is one-based and only set on a verified workload failure.
	Reused     int
	FailedStep int
}

func (s HostedStatus) valid() bool {
	if s.Attempt <= 0 || s.Version <= 0 || s.Completed < 0 || s.Completed > 64 {
		return false
	}
	if s.Reused < 0 || s.Reused >= 64 || (s.Reused != 0 && s.Attempt == 1) ||
		(s.Completed < s.Reused && !(s.Completed == 0 && (s.State == "queued" || s.State == "cancelled"))) ||
		(s.FailedStep != 0 && (s.State != "failed" || s.FailedStep != s.Completed+1 || s.FailedStep > 64)) {
		return false
	}
	switch s.State {
	case "queued":
		return s.Completed == 0
	case "succeeded":
		return s.Completed > 0
	case "running", "cancelling", "cancelled", "failed", "cleanup":
		return true
	}
	return false
}

// ValidFor checks status data against the bound declaration before exposing
// actions. A zero status represents a declaration with no previous attempts.
func (s HostedStatus) ValidFor(steps int) bool {
	return steps >= 1 && steps <= 64 && (s == (HostedStatus{}) ||
		s.valid() && s.Completed <= steps && s.Reused < steps && s.FailedStep <= steps &&
			(s.State != "succeeded" || s.Completed == steps))
}

// Allows describes which actions can be requested for this attempt. A
// concurrent change or another active deployment can still block the write.
func (s HostedStatus) Allows(action string) bool {
	switch action {
	case "runPipeline":
		return s == (HostedStatus{})
	case "rerunPipeline":
		return s.valid() && (s.State == "succeeded" || s.State == "failed" || s.State == "cancelled")
	case "rerunFailedPipeline":
		return s.valid() && s.FailedStep > 1
	case "cancelPipeline":
		return s.valid() && (s.State == "queued" || s.State == "running")
	}
	return false
}

func (s HostedStatus) permitsReport(state string, completed, steps int) bool {
	if !s.valid() || completed < s.Completed || completed > steps {
		return false
	}
	switch s.State {
	case "running":
		switch state {
		case "running":
			return completed > s.Completed
		case "succeeded":
			return completed == steps
		case "failed", "cancelled", "cleanup":
			return true
		}
	case "cancelling":
		return state == "cancelled" || state == "cleanup"
	case "cleanup":
		return completed == s.Completed && (state == "failed" || state == "cancelled")
	}
	return false
}

// HostedQueue persists requests in a separately provisioned instance table.
// Each operation is one statement. No timeout releases a claimed attempt.
type HostedQueue struct{ DB *sql.DB }

var errQueueChange = errors.New("hosted pipeline target or attempt unavailable")

// Keep every write bound to both the immutable target and the exact observed
// status. A later attempt permanently closes the earlier record to changes.
const hostedMatch = `
 deployment_id=$1 AND account_id=$2 AND package_id=$3 AND owner_id=$4
 AND revision=$5 AND image=$6 AND steps=$7 AND archive=$8
 AND attempt=$9 AND version=$10 AND state=$11 AND completed=$12 AND reused=$13 AND failed_step=$14
 AND attempt=(SELECT MAX(attempt) FROM public.hosted_pipeline_attempts WHERE deployment_id=$1)`

const hostedResult = ` RETURNING attempt,version,state,completed,reused,failed_step`

func (t HostedTarget) args() []any {
	return []any{t.Deployment, t.Account, t.Package, t.Owner, t.Revision, t.Image, t.Steps, t.Archive}
}

// installed reports whether the instance has the table of the queue, which is
// optional. Whoever asks needs no setting that says so.
func (q HostedQueue) installed(ctx context.Context) (there bool, err error) {
	if q.DB == nil {
		return false, errQueueChange
	}
	err = q.DB.QueryRowContext(ctx, "SELECT to_regclass('public.hosted_pipeline_attempts') IS NOT NULL").Scan(&there)
	return there, err
}

// Busy is a scheduling hint. The unique index enforces exclusion even if
// the package becomes busy between displaying the action and confirmation.
func (q HostedQueue) Busy(ctx context.Context, packageID string) (bool, error) {
	if q.DB == nil || !hostedQualified(packageConcept, packageID) {
		return false, errQueueChange
	}
	var busy bool
	err := q.DB.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM public.hosted_pipeline_attempts
 WHERE package_id=$1 AND state IN ('queued','running','cancelling','cleanup'))`, packageID).Scan(&busy)
	return busy, err
}

const hostedRead = `SELECT deployment_id,account_id,package_id,owner_id,revision,image,steps,archive,
 attempt,version,state,completed,reused,failed_step FROM public.hosted_pipeline_attempts `

func readHosted(row *sql.Row) (HostedTarget, HostedStatus, error) {
	var t HostedTarget
	var s HostedStatus
	err := row.Scan(&t.Deployment, &t.Account, &t.Package, &t.Owner, &t.Revision, &t.Image, &t.Steps, &t.Archive,
		&s.Attempt, &s.Version, &s.State, &s.Completed, &s.Reused, &s.FailedStep)
	if err != nil {
		return HostedTarget{}, HostedStatus{}, err
	}
	if !t.valid() || s == (HostedStatus{}) || !s.ValidFor(t.Steps) {
		return HostedTarget{}, HostedStatus{}, errQueueChange
	}
	return t, s, nil
}

// Queued is an operator lookup for one explicit package and queue version.
// The caller must still verify the archive, authority and successful claim.
func (q HostedQueue) Queued(ctx context.Context, packageID string, version int64) (HostedTarget, HostedStatus, error) {
	if q.DB == nil || !hostedQualified(packageConcept, packageID) || version <= 0 {
		return HostedTarget{}, HostedStatus{}, errQueueChange
	}
	return readHosted(q.DB.QueryRowContext(ctx, hostedRead+`AS a
 WHERE package_id=$1 AND version=$2 AND state='queued'
 AND attempt=(SELECT MAX(attempt) FROM public.hosted_pipeline_attempts WHERE deployment_id=a.deployment_id)`, packageID, version))
}

// Lookup recovers the archive digest for an otherwise exact declaration.
// A mismatched scope cannot be mistaken for a new deployment.
func (q HostedQueue) Lookup(ctx context.Context, t HostedTarget) (HostedTarget, HostedStatus, error) {
	return q.lookup(ctx, t, false)
}

// A drained attempt on a previous image remains visible to the same owner.
// Only the generated read path can request this. Claims, status reports and
// reruns always require the original image as well as the archive digest.
func (q HostedQueue) lookup(ctx context.Context, t HostedTarget, history bool) (HostedTarget, HostedStatus, error) {
	if q.DB == nil || t.Archive != "" || !t.declarationValid() {
		return HostedTarget{}, HostedStatus{}, errQueueChange
	}
	stored, s, err := readHosted(q.DB.QueryRowContext(ctx, hostedRead+`
 WHERE deployment_id=$1 ORDER BY attempt DESC LIMIT 1`, t.Deployment))
	if errors.Is(err, sql.ErrNoRows) {
		return t, HostedStatus{}, nil
	}
	if err != nil {
		discovery.NoteReadFailure(ctx, err)
		return HostedTarget{}, HostedStatus{}, err
	}
	if history && s.Allows("rerunPipeline") {
		t.Image = stored.Image
	}
	t.Archive = stored.Archive
	if stored != t {
		return HostedTarget{}, HostedStatus{}, errQueueChange
	}
	return stored, s, nil
}

// Latest is strict, including the exact archive approved for the worker.
func (q HostedQueue) Latest(ctx context.Context, t HostedTarget) (HostedStatus, error) {
	if !t.valid() {
		return HostedStatus{}, errQueueChange
	}
	declaration := t
	declaration.Archive = ""
	stored, s, err := q.Lookup(ctx, declaration)
	if err != nil {
		return HostedStatus{}, err
	}
	if s != (HostedStatus{}) && stored != t {
		return HostedStatus{}, errQueueChange
	}
	return s, nil
}

// Request adds an attempt without replacing its predecessor. Concurrent
// requests for the same next attempt contend on its primary key. The partial
// unique index also covers first requests against different deployments.
func (q HostedQueue) Request(ctx context.Context, t HostedTarget, expected HostedStatus, action string) (HostedStatus, error) {
	if !expected.ValidFor(t.Steps) || !expected.Allows(action) {
		return HostedStatus{}, errQueueChange
	}
	if action == "cancelPipeline" {
		next := "cancelling"
		if expected.State == "queued" {
			next = "cancelled"
		}
		return q.transition(ctx, t, expected, next, expected.Completed, 0)
	}
	const insert = `INSERT INTO public.hosted_pipeline_attempts
 (deployment_id,account_id,package_id,owner_id,revision,image,steps,archive,attempt,state,completed,reused) `
	const result = ` ON CONFLICT DO NOTHING` + hostedResult
	if action == "runPipeline" {
		return q.write(ctx, t, insert+`VALUES ($1,$2,$3,$4,$5,$6,$7,$8,1,'queued',0,0)`+result)
	}
	return q.write(ctx, t, insert+`
 SELECT deployment_id,account_id,package_id,owner_id,revision,image,steps,archive,attempt+1,'queued',0,CASE WHEN $15 THEN completed ELSE 0 END
 FROM public.hosted_pipeline_attempts WHERE `+hostedMatch+result,
		expected.Attempt, expected.Version, expected.State, expected.Completed, expected.Reused, expected.FailedStep, action == "rerunFailedPipeline")
}

// Claim never resumes running work, even after a worker restart.
func (q HostedQueue) Claim(ctx context.Context, t HostedTarget, expected HostedStatus) (HostedStatus, error) {
	if !expected.ValidFor(t.Steps) || expected.State != "queued" {
		return HostedStatus{}, errQueueChange
	}
	return q.transition(ctx, t, expected, "running", expected.Reused, 0)
}

// CloseQueued cancels every attempt that no worker has claimed. What a worker has begun is its own
// to end.
func (q HostedQueue) CloseQueued(ctx context.Context) error {
	if there, err := q.installed(ctx); err != nil || !there {
		return err
	}
	_, err := q.DB.ExecContext(ctx, `UPDATE public.hosted_pipeline_attempts
 SET state='cancelled', version=DEFAULT, updated_at=now() WHERE state='queued'`)
	return err
}

// Report requires an explicit stop acknowledgement after cancellation.
// Only report cancelled after the worker has stopped. Resolve cleanup with
// failed or cancelled only after an operator verifies the jobs are gone.
func (q HostedQueue) Report(ctx context.Context, t HostedTarget, expected HostedStatus, state string, completed int) (HostedStatus, error) {
	if !expected.permitsReport(state, completed, t.Steps) {
		return HostedStatus{}, errQueueChange
	}
	return q.transition(ctx, t, expected, state, completed, 0)
}

// ReportStepFailure is the worker's explicit acknowledgement of a failed
// workload after verified cleanup. Never infer the failure from progress,
// interruption, a lost control connection or manual cleanup resolution.
func (q HostedQueue) ReportStepFailure(ctx context.Context, t HostedTarget, expected HostedStatus) (HostedStatus, error) {
	if !expected.ValidFor(t.Steps) || expected.State != "running" || expected.Completed >= t.Steps {
		return HostedStatus{}, errQueueChange
	}
	return q.transition(ctx, t, expected, "failed", expected.Completed, expected.Completed+1)
}

func (q HostedQueue) transition(ctx context.Context, t HostedTarget, s HostedStatus, state string, completed, failedStep int) (HostedStatus, error) {
	return q.write(ctx, t, `UPDATE public.hosted_pipeline_attempts
 SET state=$15, completed=$16, failed_step=$17, version=DEFAULT, updated_at=now()
 WHERE `+hostedMatch+hostedResult,
		s.Attempt, s.Version, s.State, s.Completed, s.Reused, s.FailedStep, state, completed, failedStep)
}

func (q HostedQueue) write(ctx context.Context, t HostedTarget, query string, args ...any) (HostedStatus, error) {
	if q.DB == nil || !t.valid() {
		return HostedStatus{}, errQueueChange
	}
	var next HostedStatus
	err := q.DB.QueryRowContext(ctx, query, append(t.args(), args...)...).Scan(&next.Attempt, &next.Version, &next.State, &next.Completed, &next.Reused, &next.FailedStep)
	if errors.Is(err, sql.ErrNoRows) {
		return HostedStatus{}, errQueueChange
	}
	if err != nil {
		return HostedStatus{}, err
	}
	return next, nil
}

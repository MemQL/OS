package pipelines

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// trackedSource is an engine that knows one source and the organization it is in, whoever added it,
// the GitHub connection that they stored, and the source's runs, newest first. It refuses a write
// that is made on the source as it was last read once somebody else has written it.
type trackedSource struct {
	mu                         sync.Mutex
	source, person, connection map[string]any
	organization               map[string]any
	runs                       []map[string]any
	changed                    bool
	before                     func(write string) error // hears of each write, and of the status that it sets
	unread                     string                   // the query that is not answered now
	partly                     string                   // the query that is answered with nothing now, which is said beside the answer
	opened                     string                   // the call that opened the newest run
	inTheNameOf                map[string]bool          // the people under whose name something was read or written
	written                    map[string]int           // how often each write was made
	keptFrom                   string                   // the account whose content nobody may see
}

// ContextForPerson and OrganizationReadContext are what the Engine offers to ask what somebody else
// may do.
func (*trackedSource) ContextForPerson(ctx context.Context, person string, role auth.Role) context.Context {
	return auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: person, Role: role})
}
func (*trackedSource) OrganizationReadContext(ctx context.Context) (context.Context, *auth.ReadFailures) {
	return auth.ContextWithReadFailures(ctx)
}

func (e *trackedSource) MayAccessAccountContent(_ context.Context, account string) bool {
	return !same(account, e.keptFrom)
}

// StandingOf is asked where places decide. The Owner and, in the place of a
// developer, a Manager may connect repositories there.
func (e *trackedSource) StandingOf(ctx context.Context, person string) (auth.Standing, error) {
	if err := e.placeUnread(ctx); err != nil {
		return auth.Standing{}, err
	}
	if !same(value(e.person, "id"), person) {
		return auth.Standing{}, nil
	}
	return auth.Standing{Place: placeFor(e.person)}, nil
}

// placeUnread fails a place as the query for the person that has it fails.
func (e *trackedSource) placeUnread(ctx context.Context) error {
	err := errors.New("the database does not answer")
	if e.partly == "userByIdSystem" {
		auth.NoteReadFailure(ctx, err)
	}
	if e.unread == "userByIdSystem" {
		return err
	}
	return nil
}

func placeFor(person map[string]any) auth.Place {
	if person["active"] == false || person["suspendedAt"] != nil {
		return auth.PlaceNone
	}
	switch value(person, "role") {
	case "owner":
		return auth.PlaceOwner
	case "developer":
		return auth.PlaceManager
	case "":
		return auth.PlaceNone
	}
	return auth.PlaceMember
}

// technical is a developer, and a Manager where places decide.
func technical(role auth.Role) bool { return role == auth.RoleDeveloper || role == auth.RoleManager }

var textArgument = regexp.MustCompile(`\b(\w+)"?: ?"([^"]*)"`)

func (e *trackedSource) Execute(ctx context.Context, call string) (*memql.ExecuteResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	asked, with := runCall.FindStringSubmatch(call), map[string]string{}
	if asked == nil {
		return nil, errors.New("not a call: " + call)
	}
	if ac, _ := auth.AccessFromContext(ctx); ac == nil || !ac.Synthetic {
		e.inTheNameOf[ac.UserId] = true
	}
	if asked[2] == e.unread {
		return nil, errors.New("the database does not answer")
	}
	if asked[2] == e.partly {
		auth.NoteReadFailure(ctx, errors.New("the database does not answer"))
		return memql.NewResultWithOutput([]map[string]any{}), nil
	}
	for _, argument := range textArgument.FindAllStringSubmatch(call, -1) {
		with[argument[1]] = argument[2]
	}
	run := map[string]any{}
	if at := slices.IndexFunc(e.runs, func(run map[string]any) bool { return same(value(run, "id"), with["deploymentId"]) }); at >= 0 {
		run = e.runs[at]
	}
	rows := func(rows ...map[string]any) (*memql.ExecuteResult, error) {
		for i := range rows {
			rows[i] = maps.Clone(rows[i])
		}
		return memql.NewResultWithOutput(rows), nil
	}
	switch asked[2] {
	case "packageById":
		e.changed = false
		return rows(e.source)
	case "userByIdSystem":
		if e.person["active"] == false {
			return rows()
		}
		return rows(e.person)
	case "clientAccountById":
		return rows(e.organization)
	case "sourceCredentialSealedById":
		if e.connection == nil || !same(value(e.connection, "id"), with["credentialId"]) || !same(value(e.connection, "ownerUserId"), with["ownerUserId"]) {
			return rows()
		}
		return rows(e.connection)
	case "packageDeployments":
		return rows(slices.Clone(e.runs)...)
	case "packageDeploymentById":
		return rows(run)
	}
	if e.before != nil {
		if err := e.before(strings.TrimSpace(asked[2] + " " + asked[3])); err != nil {
			return nil, err
		}
	}
	fenced := memql.HasRowVersionFence(ctx, packageConcept, value(e.source, "id"))
	if e.changed && fenced {
		return nil, memql.ErrRowVersionChanged
	}
	if (asked[2] == "recordPackageUpstreamVersion" || asked[2] == "recordSourceConnectionEnded") && !fenced {
		return nil, errors.New("not written on the source as it was read: " + call)
	}
	e.written[asked[2]]++
	switch asked[2] {
	case "openPackageDeployment":
		e.opened = call
		run = map[string]any{"id": with["deploymentId"], "packageId": with["packageId"], "accountId": with["accountId"], "status": "analyzing", "automatic": strings.Contains(call, "automatic: true")}
		e.runs = append([]map[string]any{run}, e.runs...)
	case "recordPackageDeploymentReport":
		run["sourceVersion"] = with["sourceVersion"]
	case "advancePackageDeployment", "closePackageDeployment":
		run["status"], run["error"] = asked[3], map[string]any{"code": with["code"], "scope": with["scope"]}
	case "recordPackageUpstreamVersion":
		e.source["latestKnownVersion"], e.source["updateAvailable"] = with["latestKnownVersion"], strings.Contains(call, "updateAvailable: true")
		delete(e.source, "connectionEnded")
		delete(e.source, "connectionEndedAt")
		delete(e.source, "connectionToldAt")
	case "recordSourceConnectionEnded":
		e.source["connectionEnded"], e.source["connectionEndedAt"] = with["connectionEnded"], with["connectionEndedAt"]
	case "recordSourceConnectionTold":
		e.source["connectionToldAt"] = with["connectionToldAt"]
	}
	run["createdAt"] = now()
	return nil, nil
}

// keptNowhere is a file store for a test that never reads what it wrote.
type keptNowhere struct{}

func (keptNowhere) PutImmutable(context.Context, string, []byte) error { return nil }

// sourceOf is one public source, added by a developer, that builds by itself. Its website was built
// from an earlier version, and GitHub has the version now. asked counts what GitHub was asked for.
// The instance itself is let do nothing that goes by a person's right.
func sourceOf(t *testing.T) (e *trackedSource, s *Sources, asked *int) {
	t.Helper()
	t.Setenv(hostedImage, "")
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const pid, account = packageConcept + ":p1", "v1:accounts:account:self"
	files := map[string]string{"repo/memql-package.yaml": "formatVersion: 1\nname: sample\ndeployables: [{name: site, kind: static, path: site}]", "repo/site/dist/index.html": "page"}
	archive := repositoryArchive(t, files)
	key, err := snapshotKey(pid, versionBefore)
	if err != nil {
		t.Fatal(err)
	}
	built, err := analyzeSnapshot(archive, key, versionBefore, false)
	if err != nil {
		t.Fatal(err)
	}
	defer built.Close()
	var report map[string]any
	if data, err := json.Marshal(built.Report); err != nil || json.Unmarshal(data, &report) != nil {
		t.Fatal("the report of the earlier version", err)
	}
	e = &trackedSource{
		source: map[string]any{"id": pid, "accountId": account, "ownerUserId": "v1:identity:user:u1", "sourceKind": "repo", "status": "active", "autoDeploy": true,
			"repoUrl": "https://github.com/example/sample", "repoRef": "main", "deployedVersion": versionBefore, "createdAt": "2026-01-02T03:04:05Z"},
		person:       map[string]any{"id": "v1:identity:user:u1", "role": "developer", "active": true},
		organization: map[string]any{"id": account, "status": "active"},
		inTheNameOf:  map[string]bool{}, written: map[string]int{},
		runs: []map[string]any{{"id": deploymentConcept + ":before", "packageId": pid, "accountId": account, "status": "succeeded", "sourceVersion": versionBefore,
			"createdAt": "2026-01-02T03:04:05Z", "report": report, "deployables": []any{map[string]any{"name": "site"}}}},
	}
	asked = new(int)
	gates := sql.OpenDB(freeLocks{})
	t.Cleanup(func() { gates.Close() })
	s = &Sources{engine: e, writer: keptNowhere{}, logger: slog.New(slog.DiscardHandler), gateDB: func() *sql.DB { return gates }, hostedDB: func() *sql.DB { return gates },
		capable: func(ctx context.Context, _, _, _ string) bool {
			ac, _ := auth.AccessFromContext(ctx)
			return ac != nil && technical(ac.Role)
		},
		client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			*asked++
			body := archive
			if strings.Contains(r.URL.Path, "/commits/") {
				body = []byte(`{"sha":"` + versionNow + `"}`)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
		})}}
	return e, s, asked
}

const (
	versionBefore = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	versionNow    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// The moments of a run at which something happens.
const (
	fetched  = "recordPackageDeployables"
	built    = "the build"
	written  = "setSiteCandidate"
	recorded = "closePackageDeployment succeeded"
)

// check is the schedule's look at the source.
func (e *trackedSource) check(t *testing.T, s *Sources) error {
	t.Helper()
	instance, err := memql.ContextAsInstance(context.Background(), pollActor)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.pollOne(instance, value(e.source, "id"), time.Now())
	return err
}

// publishes stands in for the publisher of one website. The builds are not held to the source as it
// was before them, and the website is written on the source as it is after them.
func (e *trackedSource) publishes(t *testing.T, s *Sources, wrote *int) PublishFunc {
	return func(ctx context.Context, run Run) ([]map[string]any, error) {
		if memql.HasRowVersionFence(ctx, packageConcept, run.PackageID) {
			t.Error("the builds are held to the source as it was before them")
		}
		if err := e.before(built); err != nil {
			return nil, err
		}
		ctx, err := run.Publishing(ctx)
		if err != nil {
			return nil, err
		}
		if run.Automatic {
			if err := s.OrganizationActive(ctx, run.AccountID); err != nil {
				return nil, err
			}
		} else if !s.mayDeploy(ctx, run.AccountID) {
			return nil, memql.ErrCapabilityNotHeld
		}
		if !memql.HasRowVersionFence(ctx, packageConcept, run.PackageID) || !memql.HasRowVersionFence(ctx, deploymentConcept, run.DeploymentID) {
			t.Error("the website is not written on the source and the run as they are")
		}
		if err := s.write(ctx, written, map[string]any{"siteId": "site"}); err != nil {
			return nil, err
		}
		*wrote++
		return []map[string]any{{"name": "site"}}, nil
	}
}

// An automatic build that something else than its version ended is begun again by itself: a change to
// the source, a build node that was not there, an organization that could not be read. What stops it
// is looked at again after the build and before a website is written. While its organization is closed
// or automatic builds are off, nothing is begun.
func TestAnAutomaticBuildThatWasInterruptedIsBegunAgain(t *testing.T) {
	for what, c := range map[string]struct {
		at, phase string
		happens   func(e *trackedSource) error
		over      func(e *trackedSource)
		waits     bool // for what stopped it
	}{
		"the organization cannot be read": {at: fetched, phase: "confirm", waits: true,
			happens: func(e *trackedSource) error { e.unread = "clientAccountById"; return nil },
			over:    func(e *trackedSource) { e.unread = "" }},
		"the organization is closed once it is fetched": {at: fetched, phase: "confirm", waits: true,
			happens: func(e *trackedSource) error { e.organization["status"] = "archived"; return nil },
			over:    func(e *trackedSource) { e.organization["status"] = "active" }},
		"the organization is closed once it is built": {at: built, phase: "publish", waits: true,
			happens: func(e *trackedSource) error { e.organization["status"] = "archived"; return nil },
			over:    func(e *trackedSource) { e.organization["status"] = "active" }},
		"automatic builds are off for a while": {at: fetched, phase: "confirm", waits: true,
			happens: func(e *trackedSource) error { e.source["autoDeploy"] = false; return nil },
			over:    func(e *trackedSource) { e.source["autoDeploy"] = true }},
		"automatic builds are off for a while once it is built": {at: built, phase: "publish", waits: true,
			happens: func(e *trackedSource) error { e.source["autoDeploy"] = false; return nil },
			over:    func(e *trackedSource) { e.source["autoDeploy"] = true }},
		"the source follows another branch once it is built": {at: built, phase: "publish",
			happens: func(e *trackedSource) error { e.source["repoRef"] = "other"; return nil }, over: func(*trackedSource) {}},
		"the source is written beside its website": {at: written, phase: "publish",
			happens: func(e *trackedSource) error { e.changed = true; return nil }, over: func(*trackedSource) {}},
		"nobody can build": {at: built, phase: "publish", happens: func(*trackedSource) error { return errors.New("workbench is busy") }, over: func(*trackedSource) {}},
	} {
		e, s, _ := sourceOf(t)
		interrupted, wrote := false, 0
		once := func(at string) error {
			if at != c.at || interrupted {
				return nil
			}
			interrupted = true
			return c.happens(e)
		}
		e.before = once
		s.SetPublisher(e.publishes(t, s, &wrote))
		poll := func() string {
			err := e.check(t, s)
			failure, _ := e.runs[0]["error"].(map[string]any)
			return fmt.Sprintf("%d runs, the newest %v %v in %v, wrote %d, %v", len(e.runs)-1, e.runs[0]["status"], failure["code"], failure["scope"], wrote, err != nil)
		}
		if got, want := poll(), fmt.Sprintf("1 runs, the newest failed deployment_interrupted in %s, wrote 0, true", c.phase); got != want {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
		if FailedPhase(e.runs[0]) != c.phase {
			t.Errorf("%s: it failed in the phase %q", what, FailedPhase(e.runs[0]))
		}
		if c.waits {
			if poll(); len(e.runs) != 2 || wrote != 0 {
				t.Errorf("%s: it is begun again meanwhile", what)
			}
		}
		c.over(e)
		if got, want := poll(), "2 runs, the newest succeeded  in , wrote 1, false"; got != want {
			t.Errorf("%s, and then no more: %s, want %s", what, got, want)
		}
		if poll(); len(e.runs) != 3 || wrote != 1 {
			t.Errorf("%s: the version that was built is begun again", what)
		}
	}
}

// An automatic build is the instance's, in nobody's name. Whatever becomes of whoever added the
// source, before the build or while it is made, their websites are built all the same, and nothing is
// read or written in their name. That they added it stays on the record, and nobody is said to have
// asked for the build.
func TestAnAutomaticBuildGoesOnWithoutWhoeverAddedTheSource(t *testing.T) {
	discoverytest.BothWays(t, testAnAutomaticBuildGoesOnWithoutWhoeverAddedTheSource)
}

func testAnAutomaticBuildGoesOnWithoutWhoeverAddedTheSource(t *testing.T) {
	for what, leaves := range map[string]func(e *trackedSource){
		"they only look":      func(e *trackedSource) { e.person["role"] = "viewer" },
		"they are gone":       func(e *trackedSource) { e.person["active"] = false },
		"they cannot be read": func(e *trackedSource) { e.unread = "userByIdSystem" },
	} {
		for _, at := range []string{"before it is begun", fetched, built, written} {
			e, s, _ := sourceOf(t)
			wrote := 0
			s.SetPublisher(e.publishes(t, s, &wrote))
			e.before = func(moment string) error {
				if moment == at {
					leaves(e)
				}
				return nil
			}
			if at == "before it is begun" {
				leaves(e)
			}
			if err := e.check(t, s); err != nil || wrote != 1 || e.runs[0]["status"] != "succeeded" {
				t.Errorf("%s, %s: %v, the build %v, wrote %d", what, at, err, e.runs[0]["status"], wrote)
			}
			if len(e.inTheNameOf) != 0 {
				t.Errorf("%s, %s: it acts in the name of %v", what, at, e.inTheNameOf)
			}
			if !strings.Contains(e.opened, `ownerUserId: "v1:identity:user:u1"`) || strings.Contains(e.opened, "requestedBy") {
				t.Errorf("%s, %s: the record says %s", what, at, e.opened)
			}
		}
	}
}

// A build can take long, and meanwhile somebody checks the repository, or puts another version of a
// website live that the run leaves out. What that notes of the source does not end the build,
// whoever began it.
func TestWhatIsNotedOfASourceDoesNotEndItsBuild(t *testing.T) {
	discoverytest.BothWays(t, testWhatIsNotedOfASourceDoesNotEndItsBuild)
}

func testWhatIsNotedOfASourceDoesNotEndItsBuild(t *testing.T) {
	for _, automatic := range []bool{true, false} {
		for _, at := range []string{built, recorded} {
			e, s, _ := sourceOf(t)
			e.before = func(moment string) error {
				if moment == at {
					e.source["latestKnownVersion"], e.changed = "cccccccccccccccccccccccccccccccccccccccc", true
				}
				return nil
			}
			wrote := 0
			var err error
			if automatic {
				s.SetPublisher(e.publishes(t, s, &wrote))
				err = e.check(t, s)
			} else {
				person := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "v1:identity:user:u1", Role: auth.RoleDeveloper})
				_, err = s.run(person, e.source, "", true, nil, nil, e.publishes(t, s, &wrote))
			}
			if err != nil || wrote != 1 || e.runs[0]["status"] != "succeeded" {
				t.Errorf("automatic %v, noted at %s: %v, the run is %v, wrote %d", automatic, at, err, e.runs[0]["status"], wrote)
			}
		}
	}
}

// A version that cannot be built is not begun again by itself, and neither is one whose websites
// are written already. One that is interrupted each time is not begun for ever.
func TestAnAutomaticBuildEnds(t *testing.T) {
	for _, c := range []struct {
		at       string
		err      error
		code     string
		attempts int
	}{
		{built, fmt.Errorf("%w: no index.html", packages.ErrUnbuildable), "deployment_failed", 1},
		{recorded, errors.New("the database does not answer"), "deployment_failed", 1},
		{built, errors.New("workbench is busy"), "deployment_interrupted", automaticAttempts},
	} {
		e, s, _ := sourceOf(t)
		e.before = func(write string) error {
			if write == c.at {
				return c.err
			}
			return nil
		}
		s.SetPublisher(func(context.Context, Run) ([]map[string]any, error) {
			return []map[string]any{{"name": "site"}}, e.before(built)
		})
		for range automaticAttempts + 2 {
			_ = e.check(t, s)
		}
		failure, _ := e.runs[0]["error"].(map[string]any)
		if len(e.runs)-1 != c.attempts || value(e.runs[0], "status") != "failed" || failure["code"] != c.code {
			t.Errorf("%s, %v: %d attempts, the last %v with %v; want %d with %s", c.at, c.err, len(e.runs)-1, e.runs[0]["status"], failure, c.attempts, c.code)
		}
	}
}

// Builds are made one at a time. A check that finds another one at work, here or for somebody who
// deploys by hand, notes the version and begins nothing. A source whose organization is closed is left
// alone until it is open again: GitHub is not asked, and nothing is noted. So a version loses no attempt
// while it waits, however long that takes.
func TestAnAutomaticBuildWaitsUntilItCanBeMade(t *testing.T) {
	for what, c := range map[string]struct {
		waits, goesOn func(e *trackedSource, s *Sources)
		alone         bool // nothing is asked or noted meanwhile
	}{
		"another check builds": {func(_ *trackedSource, s *Sources) { s.building.Lock() }, func(_ *trackedSource, s *Sources) { s.building.Unlock() }, false},
		"somebody else builds": {func(_ *trackedSource, s *Sources) { s.SetTaken(func() bool { return true }) },
			func(_ *trackedSource, s *Sources) { s.SetTaken(func() bool { return false }) }, false},
		"its organization is closed": {func(e *trackedSource, _ *Sources) { e.organization["status"] = "archived" },
			func(e *trackedSource, _ *Sources) { e.organization["status"] = "active" }, true},
	} {
		e, s, asked := sourceOf(t)
		e.before = func(string) error { return nil }
		wrote := 0
		s.SetPublisher(e.publishes(t, s, &wrote))
		c.waits(e, s)
		for range automaticAttempts + 2 {
			if err := e.check(t, s); err != nil {
				t.Errorf("%s: %v", what, err)
			}
		}
		if noted := e.source["updateAvailable"] == true; len(e.runs) != 1 || noted == c.alone || (*asked == 0) != c.alone {
			t.Errorf("%s: %d runs, a new version is noted: %v, GitHub was asked %d times", what, len(e.runs)-1, noted, *asked)
		}
		c.goesOn(e, s)
		if err := e.check(t, s); err != nil || len(e.runs) != 2 || value(e.runs[0], "status") != "succeeded" || wrote != 1 {
			t.Errorf("%s, and then no more: %d runs, the newest %v, %d websites written, %v", what, len(e.runs)-1, e.runs[0]["status"], wrote, err)
		}
	}
}

// What a person began they begin again themselves, whatever ended it.
func TestABuildByHandIsNotBegunAgain(t *testing.T) {
	discoverytest.BothWays(t, testABuildByHandIsNotBegunAgain)
}

func testABuildByHandIsNotBegunAgain(t *testing.T) {
	e, s, _ := sourceOf(t)
	s.client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("no answer") })}
	person := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "v1:identity:user:u1", Role: auth.RoleDeveloper})
	if _, err := s.run(person, e.source, "", false, nil, nil, nil); err == nil {
		t.Error("the build ended well without a source")
	}
	if failure, _ := e.runs[0]["error"].(map[string]any); e.runs[0]["status"] != "failed" || failure["code"] != "deployment_failed" || FailedPhase(e.runs[0]) != "source" {
		t.Errorf("the build by hand reads %v", e.runs[0])
	}
}

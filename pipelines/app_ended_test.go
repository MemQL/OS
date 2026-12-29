package pipelines

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/internal/licensetest"
)

// Without the app nothing is asked at GitHub, noted or built, a run whose node is gone is closed
// all the same, and with the app the newest version is built, as ever.
func TestTheScheduleStopsWithTheApp(t *testing.T) {
	e, s, asked := sourceOf(t)
	e.before = func(string) error { return nil }
	wrote := 0
	s.SetPublisher(e.publishes(t, s, &wrote))
	e.runs = append([]map[string]any{{"id": deploymentConcept + ":lost", "packageId": e.source["id"], "accountId": e.source["accountId"], "status": "building",
		"sourceVersion": versionBefore, "createdAt": "2026-01-02T03:04:05Z"}}, e.runs...)
	license := licensetest.Names(t)
	for range automaticAttempts + 2 {
		if err := e.check(t, s); err != nil {
			t.Fatal(err)
		}
	}
	if len(e.runs) != 2 || *asked != 0 || e.source["updateAvailable"] == true || wrote != 0 {
		t.Errorf("without the app: %d runs, GitHub was asked %d times, the source %v", len(e.runs), *asked, e.source)
	}
	if value(e.runs[0], "status") != "abandoned" {
		t.Errorf("the run that nobody works on is %v", e.runs[0]["status"])
	}
	license.Change("deployables")
	if err := e.check(t, s); err != nil || value(e.runs[0], "status") != "succeeded" || wrote != 1 {
		t.Errorf("with the app: %v, the newest run is %v, %d websites written", err, e.runs[0]["status"], wrote)
	}
}

// Until something is decided the schedule goes on.
func TestTheScheduleGoesOnWhileNothingIsDecided(t *testing.T) {
	e, s, _ := sourceOf(t)
	e.before = func(string) error { return nil }
	wrote := 0
	s.SetPublisher(e.publishes(t, s, &wrote))
	licensetest.Names(t).Undecided()
	if err := e.check(t, s); err != nil || wrote != 1 {
		t.Errorf("%v, %d websites written", err, wrote)
	}
}

// A build that is under way when the app ends writes no website. Its run is closed, and with the
// app the version is built after all.
func TestABuildEndsWithTheApp(t *testing.T) {
	for _, at := range []string{fetched, built} {
		e, s, _ := sourceOf(t)
		license := licensetest.Names(t, "deployables")
		ended := false
		e.before = func(write string) error {
			if write == at && !ended {
				ended = true
				license.Change()
			}
			return nil
		}
		wrote := 0
		s.SetPublisher(e.publishes(t, s, &wrote))
		if err := e.check(t, s); err == nil || value(e.runs[0], "status") != "failed" || wrote != 0 {
			t.Errorf("%s: %v, the run is %v, %d websites written", at, err, e.runs[0]["status"], wrote)
		}
		if err := e.check(t, s); err != nil || len(e.runs) != 2 {
			t.Errorf("%s: %v, %d runs", at, err, len(e.runs))
		}
		license.Change("deployables")
		if err := e.check(t, s); err != nil || value(e.runs[0], "status") != "succeeded" || wrote != 1 {
			t.Errorf("%s, and the app is there again: %v, the run is %v, %d websites written", at, err, e.runs[0]["status"], wrote)
		}
	}
}

func TestNobodyIsToldOfEndedConnectionsWithoutTheApp(t *testing.T) {
	_, s, p, instance := endedSources(t)
	license := licensetest.Names(t)
	if err := s.tellOfEnded(instance); err != nil || p.handed != 0 {
		t.Errorf("without the app: %v, %d letters", err, p.handed)
	}
	license.Change("deployables")
	if err := s.tellOfEnded(instance); err != nil || p.handed != 2 {
		t.Errorf("with it: %v, %d letters", err, p.handed)
	}
}

// The notices of builds aren't even looked for.
func TestNoNoticeOfABuildGoesOutWithoutTheApp(t *testing.T) {
	t.Setenv("MEMQL_HOSTED_PIPELINE_NOTIFICATIONS", "on")
	t.Setenv("MEMQL_HOSTED_PIPELINE_DELIVERY", "on")
	t.Setenv("MEMQL_HOSTED_PIPELINE_ROUTES_FILE", t.TempDir()+"/none")
	_, s, _, instance := endedSources(t)
	license := licensetest.Names(t, "deployables")
	if _, err := s.DeliverNotifications(instance, 10); !errors.Is(err, errNotice) {
		t.Fatal("with the app its routes are read", err)
	}
	license.Change()
	if n, err := s.DeliverNotifications(instance, 10); n != 0 || err != nil {
		t.Error("without it", n, err)
	}
}

// changedInSQL notes what is changed in the database besides the Engine.
type changedInSQL struct {
	freeLocks
	queue      *bool // whether the instance has the table of the hosted queue
	busy       bool  // whether an attempt in it is not over
	statements *[]string
}

func (w changedInSQL) Connect(context.Context) (driver.Conn, error) { return w, nil }
func (w changedInSQL) ExecContext(_ context.Context, statement string, _ []driver.NamedValue) (driver.Result, error) {
	*w.statements = append(*w.statements, statement)
	return driver.RowsAffected(1), nil
}

func (w changedInSQL) QueryContext(ctx context.Context, query string, with []driver.NamedValue) (driver.Rows, error) {
	if *w.queue && (strings.Contains(query, "to_regclass") || w.busy && strings.Contains(query, "hosted_pipeline_attempts")) {
		return &oneNumber{1, false}, nil
	}
	return w.freeLocks.QueryContext(ctx, query, with)
}

// What is queued for the hosted worker is closed when the app is gone, and not before. The node
// that runs the schedule needs no setting of the queue for it, and an instance need not have one.
func TestWhatIsQueuedIsClosedWithoutTheApp(t *testing.T) {
	_, s, _, instance := endedSources(t)
	t.Setenv(hostedImage, "")
	var statements []string
	queue := false
	var log bytes.Buffer
	s.logger = slog.New(slog.NewTextHandler(&log, nil))
	db := sql.OpenDB(changedInSQL{queue: &queue, statements: &statements})
	t.Cleanup(func() { db.Close() })
	s.hostedDB, s.gateDB = func() *sql.DB { return db }, func() *sql.DB { return db }
	poll := func() error {
		_, err := s.poll(auth.ContextWithInternalOrigin(instance), nil, 0)
		return err
	}
	license := licensetest.Names(t, "deployables")
	for _, change := range []func(){func() {}, license.Undecided} {
		change()
		if err := poll(); err != nil || len(statements) != 0 {
			t.Errorf("before it is gone: %v, %q", err, statements)
		}
	}
	license.Change()
	if err := poll(); err != nil || len(statements) != 0 || strings.Contains(log.String(), "queued pipelines") {
		t.Errorf("an instance with no queue: %v, %q, %s", err, statements, log.String())
	}
	queue = true
	if err := poll(); err != nil || len(statements) != 1 || !strings.Contains(statements[0], "WHERE state='queued'") {
		t.Errorf("without it: %v, %q", err, statements)
	}
}

// connectedSource is a source that is read with somebody's connection, in an instance where places
// decide and a right is held as the Engine says: not without its app, and not while it is open
// whether that is there. asked is called before each such question.
func connectedSource(t *testing.T, asked func()) (*trackedSource, *Sources) {
	t.Helper()
	t.Cleanup(auth.SetPlacesDecide(true))
	e, s, _ := sourceOf(t)
	e.connected(t)
	s.capable = func(ctx context.Context, _, verb, resource string) bool {
		asked()
		ac, _ := auth.AccessFromContext(ctx)
		if ac == nil || ac.Synthetic {
			return false
		}
		standing, err := e.StandingOf(ctx, ac.UserId)
		return err == nil && standing.Holds(verb, resource)
	}
	return e, s
}

// refusing is GitHub refusing a repository, after then.
func refusing(then func()) roundTripFunc {
	return func(r *http.Request) (*http.Response, error) {
		then()
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Request: r}, nil
	}
}

// Whether a connection may be used goes by what its person was given, for as long as it is open
// which apps are there.
func TestAConnectedSourceIsBuiltWhileNothingIsDecided(t *testing.T) {
	e, s := connectedSource(t, func() {})
	e.before = func(string) error { return nil }
	wrote := 0
	s.SetPublisher(e.publishes(t, s, &wrote))
	licensetest.Names(t).Undecided()
	if err := e.check(t, s); err != nil || wrote != 1 || value(e.source, "connectionEnded") != "" {
		t.Errorf("%v, %d websites written, the source is %v", err, wrote, e.source)
	}
	// Somebody who may not connect repositories isn't helped by that.
	e.source["deployedVersion"], e.person["role"] = versionBefore, "viewer"
	if err := e.check(t, s); err == nil || value(e.source, "connectionEnded") != EndedPerson {
		t.Errorf("their person may not connect: %v, the source is %v", err, e.source)
	}
}

// The Owner has their rights in a client's account as well, and nobody else has any there.
func TestAClientsSourceIsBuiltWhileNothingIsDecided(t *testing.T) {
	const client = accountConcept + ":client-one"
	for name, c := range map[string]struct {
		role, keptFrom string
		built          bool
	}{
		"the Owner's":                     {"owner", "", true},
		"a Manager's":                     {"developer", "", false},
		"the Owner's, but kept from them": {"owner", client, false},
	} {
		e, s := connectedSource(t, func() {})
		e.before = func(string) error { return nil }
		e.person["role"], e.keptFrom = c.role, c.keptFrom
		e.source["accountId"], e.organization["id"] = client, client
		wrote := 0
		s.SetPublisher(e.publishes(t, s, &wrote))
		licensetest.Names(t).Undecided()
		err := e.check(t, s)
		if built := err == nil && wrote == 1 && value(e.source, "connectionEnded") == ""; built != c.built {
			t.Errorf("%s: %v, %d websites written, the source is %v", name, err, wrote, e.source)
		}
	}
}

// When the app ends in the middle of a check, nobody's connection has ended.
func TestNoConnectionEndsWithTheApp(t *testing.T) {
	for _, first := range []bool{true, false} {
		var license *licensetest.License
		e, s := connectedSource(t, func() {
			if first {
				license.Change()
			}
		})
		license = licensetest.Names(t, "deployables")
		e.before = func(string) error { return nil }
		s.client.Transport = refusing(func() {
			license.Change()
		})
		wrote := 0
		s.SetPublisher(e.publishes(t, s, &wrote))
		_ = e.check(t, s)
		if wrote != 0 || value(e.source, "connectionEnded") != "" || len(e.runs) != 1 {
			t.Errorf("before GitHub is asked %v: %d websites written, %d runs, the source is %v", first, wrote, len(e.runs), e.source)
		}
	}
}

// What somebody may do is not known when the app came or went while it was asked.
func TestWhatSomebodyMayDoIsNotReadWhileTheAppChanges(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	e, s, _ := sourceOf(t)
	instance, err := memql.ContextAsInstance(t.Context(), pollActor)
	if err != nil {
		t.Fatal(err)
	}
	license := licensetest.Names(t)
	ask := func(change func()) (bool, error) {
		return s.asPerson(instance, value(e.person, "id"), func(context.Context) (bool, error) {
			change()
			return false, memql.ErrNotLicensed
		})
	}
	for what, c := range map[string]struct{ before, during func() }{
		"it is off":                {func() { license.Change() }, func() {}},
		"it goes":                  {func() { license.Change("deployables") }, func() { license.Change() }},
		"it comes":                 {license.Undecided, func() { license.Change("deployables") }},
		"it is found not to be on": {license.Undecided, func() { license.Change() }},
	} {
		c.before()
		if may, err := ask(c.during); may || err == nil {
			t.Errorf("%s: %v, %v", what, may, err)
		}
	}
}

// Who can connect a source again is not known before it is decided which apps are there.
func TestEndedConnectionsWaitUntilItIsDecided(t *testing.T) {
	_, s, p, instance := endedSources(t)
	license := licensetest.Names(t)
	license.Undecided()
	if err := s.tellOfEnded(instance); err != nil || p.handed != 0 {
		t.Errorf("%v, %d letters", err, p.handed)
	}
	license.Change("deployables")
	if err := s.tellOfEnded(instance); err != nil || p.handed != 2 {
		t.Errorf("with the app: %v, %d letters", err, p.handed)
	}
}

// A notice waits when it can't be read whether it may go out, and is not skipped.
func TestTheRightToANoticeIsReadWhileNothingIsDecided(t *testing.T) {
	e, s := connectedSource(t, func() {})
	instance, err := memql.ContextAsInstance(t.Context(), pollActor)
	if err != nil {
		t.Fatal(err)
	}
	licensetest.Names(t).Undecided()
	may, err := s.asPerson(instance, value(e.person, "id"), func(ctx context.Context) (bool, error) {
		return true, s.trackingAccess(ctx, e.source)
	})
	if err != nil || !may {
		t.Errorf("%v, %v", may, err)
	}
	// Whoever calls for themself has what the Engine says.
	if s.trackingAccess(auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: value(e.person, "id"), Role: auth.RoleManager}), e.source) == nil {
		t.Error("a caller may, while nothing is decided")
	}
}

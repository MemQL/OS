package pipelines

import (
	"errors"
	"testing"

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

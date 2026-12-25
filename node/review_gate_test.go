package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// An operation that nobody has reviewed is offered to nobody, and only the
// catalogue's report to those who build apps says so. So one that comes new to
// an app of this repository is named here, until the app offers it or
// discovery/review.go has its line, with whom it is for and how they reach it.
func TestEveryOperationOfTheAppsIsReviewed(t *testing.T) {
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "")
	report, err := discovery.Read(discoverytest.CallIn(auth.RoleOwner, "self", nil), engine, "appDiscoveryGaps", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range withoutAPlace(report, engine.Functions().Snapshot(), appsFromElsewhere(t, repository)) {
		t.Error(problem)
	}
}

// withoutAPlace says of each operation that the report leaves open, or that it
// is silent about, what is missing. Those of the apps from elsewhere are not
// asked about.
func withoutAPlace(report discovery.Answer, functions map[string]*memql.Function, elsewhere map[string]bool) (problems []string) {
	told := map[string]bool{}
	for _, operation := range report.Reviewed {
		told[operation] = true
	}
	for _, g := range report.Gaps {
		told[g.Operation] = true
		switch {
		case elsewhere[g.Domain]:
		case g.Via == "review required":
			problems = append(problems, fmt.Sprintf("%s of %s has no place in the catalogue: %s", g.Operation, g.Domain, g.Reason))
		case g.Audience == "" || g.Via == "":
			problems = append(problems, fmt.Sprintf("%s of %s is for %q through %q, and one of the two is not said", g.Operation, g.Domain, g.Audience, g.Via))
		case g.Boundary == "" && (g.Reason == "dedicated handler required" || g.Reason == "restricted workflow"):
			problems = append(problems, fmt.Sprintf("%s of %s is %q, and no boundary says where it belongs", g.Operation, g.Domain, g.Reason))
		}
	}
	// The report is silent about an app that is not in the catalogue. The
	// interface is no app, discovery is the catalogue itself, and of the Engine's
	// own domains only Identity and Cluster are apps.
	for _, name := range slices.Sorted(maps.Keys(functions)) {
		f := functions[name]
		domain, _, _ := strings.Cut(strings.TrimPrefix(f.Origin, "unified:"), "/")
		engines := dsl.IsCoreDomain(domain) && domain != "identity" && domain != "cluster"
		if !told[f.Name] && !engines && !elsewhere[domain] && domain != "interface" && domain != "discovery" {
			problems = append(problems, fmt.Sprintf("%s of %s has no place in the catalogue: its app is not in it", f.Name, domain))
		}
	}
	return problems
}

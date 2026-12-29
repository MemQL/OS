package main

// kinds_shown_gate_test.go -- every kind of record of an app says who reads it where places decide:
// which permissions show it, or that it is somebody's own. Which of them each has stands by hand
// in tests/live/kinds_live_test.go. It needs no database: it reads declarations.

import (
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestEveryKindSaysWhoReadsIt(t *testing.T) {
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "")
	if err := memql.CheckShownBy(engine.Concepts()); err != nil {
		t.Errorf("no node would start:\n%v", err)
	}
	// The Engine keeps what was said to itself, and refuses a kind that says it twice.
	says := func(kind string) (said bool) {
		defer func() { said = recover() != nil }()
		memql.RegisterPersonal(kind)
		memql.UnregisterShown(kind)
		return false
	}
	elsewhere := appsFromElsewhere(t, repository)
	var own []string
	for _, c := range engine.Concepts().List() {
		kind := c.Name
		if domain := strings.Split(kind, ":"); len(domain) != 3 || dsl.IsCoreDomain(domain[1]) || elsewhere[domain[1]] {
			continue
		}
		if !says(kind) {
			t.Errorf("%s says nothing: memql.RegisterShownBy or memql.RegisterPersonal beside its app's registration", kind)
		}
		if memql.IsPersonal(kind) {
			own = append(own, kind)
		}
	}
	slices.Sort(own)
	if want := []string{"v1:deployables:sitePreviewGrant", "v1:interface:interfaceOwnChoice", "v1:interface:interfacePreference", "v1:interface:interfaceVote",
		"v1:pipelines:sourceCredential", "v1:work:workGoal", "v1:work:workRun", "v1:work:workStep"}; !slices.Equal(own, want) {
		t.Errorf("somebody's own are %q, want %q", own, want)
	}
}

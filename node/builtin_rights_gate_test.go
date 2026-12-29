package main

// builtin_rights_gate_test.go -- the builtins of these apps that ask for no right, each with
// why it needs none. A new one without a right stops every build until it stands here.
//
// The gates themselves stand in clientCalls. Here is what the Engine doesn't ask of anybody, so
// that the handler has to.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

const (
	bySchedule = "only the schedule runs it, and its handler refuses everybody else"
	byAPass    = "only a pass over the automations runs it, and its handler refuses everybody else"
	byAStep    = "only a step of an automation's run gets through its handler"
	forAForm   = "a visitor who posts the form of a website has no right to ask for, and its handler asks which website it is"
	forABuyer  = "a visitor of a store's website has no right to ask for, and its handler takes nobody else"
	byALink    = "an applicant has no right to ask for, and its handler takes only whoever holds the link they were emailed"
	byItsPart  = "where places decide its handler asks for the permission of the part of the page, or of the change"
)

var withoutARight = map[string]string{
	"campaigns.campaignActiveJourneys":           byAPass,
	"campaigns.campaignJourneyAdvance":           byAStep,
	"campaigns.campaignJourneyAwaitConfirmation": byAStep,
	"campaigns.campaignJourneyComplete":          byAStep,
	"campaigns.campaignJourneyExit":              byAStep,
	"campaigns.campaignJourneySend":              byAStep,
	"campaigns.campaignJourneySweep":             bySchedule,
	"campaigns.campaignJourneyWait":              byAStep,
	"campaigns.campaignJourneysToRetire":         byAPass,
	"campaigns.campaignRetireJourney":            byAPass,
	"campaigns.campaignRunJourney":               byAPass,
	"campaigns.campaignSubscribe":                forAForm,

	"deployables.customDomainReconcile":           bySchedule,
	"deployables.deployableChange":                byItsPart,
	"deployables.deployableInventory":             "where places decide its handler lists the websites of which somebody may see a part",
	"deployables.deployablePlacement":             byItsPart,
	"deployables.deployableSection":               byItsPart,
	"deployables.deployableSource":                "where places decide its handler asks for the permission to connect a repository",
	"deployables.packageReconcileDeployedVersion": "only the server itself gets through its handler",
	"deployables.publishedProductReviews":         forABuyer,
	"deployables.reviewsDraftFromLink":            forABuyer,
	"deployables.reviewsSubmitFromLink":           forABuyer,
	"deployables.siteSandboxAuthorizeBrowser":     "its handler asks who may build and try the website, in a session of their own",

	"email.emailOperationSweep":            bySchedule,
	"pipelines.packagePollUpstream":        bySchedule,
	"wholesale.wholesaleAcceptTerms":       byALink,
	"wholesale.wholesaleMailApplicants":    bySchedule,
	"wholesale.wholesaleNotifyTeam":        bySchedule,
	"wholesale.wholesaleReadPriceSheet":    byALink,
	"wholesale.wholesaleReadTerms":         byALink,
	"wholesale.wholesaleSetEmails":         "either of two rights is enough, and its handler asks for them: to decide on applications, or to set wholesale up",
	"wholesale.wholesaleSubmitApplication": forAForm,
	"wholesale.wholesaleSyncAccess":        bySchedule,
}

func TestEachBuiltinAsksForARight(t *testing.T) {
	ours := builtinsOfHere(t, discoverytest.Instance(t, auth.RoleOwner, false, "").Functions().Snapshot())
	if err := memql.CheckBuiltinRights(ours, withoutARight); err != nil {
		t.Error(err)
	}
	// One that is new and asks for nothing is told.
	for _, f := range ours {
		if f.Name == "campaignSubscribe" {
			made := *f
			made.Name = "noteSweep"
			ours["noteSweep"] = &made
			break
		}
	}
	if err := memql.CheckBuiltinRights(ours, withoutARight); err == nil || !strings.HasPrefix(err.Error(), "campaigns.noteSweep asks for no right") || strings.Contains(err.Error(), "\n") {
		t.Errorf("of a new one it is said that %v", err)
	}
}

// builtinsOfHere are the builtins that a file of this repository declares. The Engine holds its own
// to a list that it keeps.
func builtinsOfHere(t *testing.T, functions map[string]*memql.Function) map[string]*memql.Function {
	t.Helper()
	ours := map[string]*memql.Function{}
	for key, f := range functions {
		file, _, _ := strings.Cut(strings.TrimPrefix(f.Origin, "unified:"), ":")
		if !f.IsBuiltin() || file == "" {
			continue
		}
		switch _, err := os.Stat(filepath.Join(repository, file)); {
		case err == nil:
			ours[key] = f
		case !errors.Is(err, fs.ErrNotExist):
			t.Fatal(err)
		}
	}
	return ours
}

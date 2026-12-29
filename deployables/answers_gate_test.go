package deployables

// answers_gate_test.go -- that everybody has been asked about each thing that a
// website's page does, but for the passes to a closed part of it (access.go), which are
// in no list. One call does them all, so node/answers_gate_test.go, which knows the
// calls, does not see that such a page does something new.

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

// likeAnother are the things that nobody is asked for, each with the one that says as much, or
// with what the instance of the test has not got.
var likeAnother = map[string]string{
	"build":             "packageDeploy, which is asked for as a call",
	"archive":           "siteArchive, which is asked for as a call",
	"bringBack":         "siteRestore, which is asked for as a call",
	"registerTestStore": "shopifySandboxStoreEnsure, which is asked for as a call",

	"grantFailed": "grantVerified", "grantRetry": "grantVerified", "removalVerified": "grantVerified", "removalFailed": "grantVerified", "removalRetry": "grantVerified",

	"requireTerms": "enableFollowUp", "requireSignedTerms": "enableFollowUp", "waiveTerms": "enableFollowUp", "disableFollowUp": "enableFollowUp",

	"prepareRemoval": "prepareGrant", "prepareTermsNotice": "prepareGrant", "prepareApprovalNotice": "prepareGrant", "prepareRejectionNotice": "prepareGrant",
	"prepareRevocationNotice": "prepareGrant", "withdrawTask": "prepareGrant", "suppressNotice": "prepareGrant",
	"recordTerms": "prepareGrant", "recordSignedTerms": "prepareGrant", "recordFollowUp": "prepareGrant", "followUpFailed": "prepareGrant",

	"discardAnalysis": noRepository,
	"runPipeline":     noRepository, "rerunPipeline": noRepository, "rerunFailedPipeline": noRepository, "cancelPipeline": noRepository,
	"notifyRead": noRepository, "notifyAll": noRepository, "notifyIssues": noRepository, "notifyOff": noRepository,
	"notifyEmail": noRepository, "notifyStopEmail": noRepository, "notifyDiscord": noRepository, "notifyStopDiscord": noRepository,
}

const noRepository = "it needs a repository that can be read"

var aThingDone = regexp.MustCompile(`(?m)^deployable(?:Change, [^|:]+|Placement, one): (\w+) \|`)

func TestEachThingAWebsitesPageDoesHasItsAnswers(t *testing.T) {
	answers, err := os.ReadFile(filepath.Join("..", "tests", "live", "answers.txt"))
	if err != nil {
		t.Fatal(err)
	}
	asked := map[string]bool{}
	for _, done := range aThingDone.FindAllStringSubmatch(string(answers), -1) {
		asked[done[1]] = true
	}
	asked["removeDomain"] = asked["remove"] // the domain goes with it
	there := maps.Clone(changeEffects)
	for _, one := range merchantOperations {
		there[one.id] = one.note
	}
	for _, name := range slices.Sorted(maps.Keys(there)) {
		switch {
		case !asked[name] && likeAnother[name] == "":
			t.Errorf("%s: nobody has been asked for it. Add it to partsOfAPage in tests/live/answers_calls_live_test.go and run make answers, or say in likeAnother why not", name)
		case asked[name] && likeAnother[name] != "":
			t.Errorf("%s: it has answers, and is in likeAnother as well", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(likeAnother)) {
		if there[name] == "" {
			t.Errorf("%s: in likeAnother, and no page does it any more", name)
		}
	}
}

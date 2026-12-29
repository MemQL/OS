package deployables

// page_takes.go -- what each part of a website's page takes, and each change made there,
// where places decide. One call shows every part and one makes every change. Each asks here
// before anything is read, and a part or a change that has no line is refused.

import (
	"context"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// Both calls state the right to see websites, which isn't what every part takes. So where
// places decide the Engine lets everybody with a place call them, and pageOpens asks.
func init() {
	for _, call := range []string{"deployableSection", "deployableChange"} {
		memql.RegisterOpenByPlace("deployables."+call, "its handler asks for the permission of the part of the page, or of the change, before it reads anything")
	}
}

type pagePart struct {
	takes   string
	changes map[string][]string
}

// each gives every one of these changes the same permissions. A change that is of one thing
// among several, "remove.<id>", stands here by its name alone.
func each(changes string, permissions ...string) map[string][]string {
	out := map[string][]string{}
	for change := range strings.FieldsSeq(changes) {
		out[change] = permissions
	}
	return out
}

func together(lines ...map[string][]string) map[string][]string {
	out := map[string][]string{}
	for _, some := range lines {
		for change, permissions := range some {
			out[change] = permissions
		}
	}
	return out
}

var (
	aReview = each("publishReview declineReview askToFix escalate removeReview resolveFollowup", "reviews/decide")

	anApplication = each("approve reject revoke grantVerified grantFailed grantRetry removalVerified removalFailed removalRetry "+
		"recordTerms recordSignedTerms recordFollowUp followUpFailed prepareGrant prepareRemoval prepareTermsNotice prepareApprovalNotice "+
		"prepareRejectionNotice prepareRevocationNotice withdrawTask suppressNotice", "wholesale/decide")
)

// pageParts has the permission of each part, and those of each change made in it. Of a thing
// that takes one more, such as a half of the settings, the part asks for that itself.
var pageParts = map[string]pagePart{
	"release": {"deployables/see", together(each("pause resume promote", "deployables/publish"),
		each("archive bringBack", "deployables/archive"), each("recoverSandbox", "deployables/build"))},
	"settings": {"deployables/see", together(each("configure open close", "deployables/publish"), each("configureTest", "deployables/build"))},
	"stores":   {"deployables/store", each("bind bindTest registerTestStore", "deployables/store")},
	"domains":  {"deployables/see", each("addDomain remove", "deployables/domains")},
	"siteAccess": {"deployables/access",
		each("issueAccess issueGuest rotateAccess accessExpiry revokeAccess", "deployables/access")},

	"source": {"deployables/see", together(each("analyze", "deployables/build"), each("automation", "pipelines/connect"))},
	"history": {"deployables/see", together(each("restore", "deployables/publish"),
		each("build recoverBuild cancelAnalysis", "deployables/build"), each("discardAnalysis", "deployables/build", "pipelines/connect"))},
	"buildSettings": {"deployables/build", nil},
	"tracking": {"pipelines/connect", each("checkSource archiveSource restoreSource runPipeline rerunPipeline rerunFailedPipeline cancelPipeline "+
		"notifyRead notifyAll notifyIssues notifyOff notifyEmail notifyStopEmail notifyDiscord notifyStopDiscord", "pipelines/connect")},
	"sourceConnection": {"pipelines/connect", each("checkConnection setConnection", "pipelines/connect")},

	"reviews":          {"reviews/decide", together(aReview, each("eraseReviewer", "reviews/decide"))},
	"reviewWork":       {"reviews/decide", aReview},
	"waitingReviews":   {"reviews/decide", aReview},
	"publishedReviews": {"reviews/decide", aReview},
	"declinedReviews":  {"reviews/decide", aReview},
	"removedReviews":   {"reviews/decide", aReview},
	"reviewFollowup":   {"reviews/decide", aReview},
	"reviewLog":        {"reviews/decide", nil},
	"reviewSettings":   {"reviews/decide", each("hideReviews exportReviews", "reviews/decide")},

	"applications":  {"wholesale/see", anApplication},
	"wholesaleWork": {"wholesale/decide", anApplication},
	"accessPending": {"wholesale/decide", anApplication},
	"accessFailed":  {"wholesale/decide", anApplication},
	"wholesale": {"wholesale/see", together(each("open close", "wholesale/set-up"),
		each("publishTerms publishMapPolicy publishPriceSheet requireTerms requireSignedTerms waiveTerms enableFollowUp disableFollowUp", "wholesale/decide"))},
}

// PageTakes is that table by the calls: "deployableSection, <part>" and
// "deployableChange, <part>: <change>", each with its permissions.
func PageTakes() map[string][]string {
	out := map[string][]string{}
	for name, part := range pageParts {
		out["deployableSection, "+name] = []string{part.takes}
		for change, permissions := range part.changes {
			out["deployableChange, "+name+": "+change] = slices.Clone(permissions)
		}
	}
	return out
}

// opensTheApp says who is offered Deployables where places decide: whoever sees websites, and
// whoever has a part of their pages without that.
func opensTheApp(ctx context.Context, r discovery.Request) bool {
	return slices.ContainsFunc([]string{"deployables/see", "reviews/decide", "wholesale/see"}, func(permission string) bool {
		return discovery.Permitted(ctx, r.Engine, r.Session.Account.AccountID, permission)
	})
}

// pageOpens says whether whoever calls may have this part of a page, or make this change in
// it when one is named. It is asked where places decide.
func (p *publisher) pageOpens(ctx context.Context, account, section, change string) error {
	part, ok := pageParts[section]
	if !ok {
		return inventoryDenied
	}
	permissions := []string{part.takes}
	if change != "" {
		name, _, _ := strings.Cut(change, ".")
		if permissions = part.changes[name]; len(permissions) == 0 {
			return inventoryDenied
		}
	}
	for _, permission := range permissions {
		if !discovery.Permitted(ctx, asks(p.capable), account, permission) {
			app, id, _ := strings.Cut(permission, "/")
			return missing(app, id)
		}
	}
	return nil
}

package deployables

// page_takes.go -- what each part of a website's page takes, and each change made there,
// where places decide. One call shows every part and one makes every change. Each asks here
// before anything is read, and a part or a change that has no line is refused.

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery"
)

// These calls state the right to see websites, which isn't what every part takes. So where
// places decide the Engine lets everybody with a place make them, and the handler asks: pageOpens
// for a part or a change, hasAPart for the list, and inventoryCall for the two about repositories.
func init() {
	for _, call := range []string{"deployableSection", "deployableChange"} {
		memql.RegisterOpenByPlace("deployables."+call, "its handler asks for the permission of the part of the page, or of the change, before it reads anything")
	}
	for _, call := range []string{"deployableSource", "deployablePlacement"} {
		memql.RegisterOpenByPlace("deployables."+call, "its handler asks for the permission to connect a repository before it reads anything")
	}
	memql.RegisterOpenByPlace("deployables.deployableInventory", "its handler asks to see websites or for a permission of a part of their pages, and then lists those with that part")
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
	"tracking": {"pipelines/connect", each("automation checkSource archiveSource restoreSource runPipeline rerunPipeline rerunFailedPipeline cancelPipeline "+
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
	"reviewPolicy": {"reviews/decide", together(each("setApprover showReviews stopInvitations", "reviews/decide"),
		each("startInvitations", "reviews/decide", "campaigns/send"))},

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

// withoutSeeing are the permissions for parts of a page that need no deployables/see. Those that
// need one of these, such as wholesale/decide, are had with it.
var withoutSeeing = []string{"reviews/decide", "wholesale/see", "pipelines/connect"}

// hasAPart says whether some part of a website's page is for whoever asks, also when they see no
// websites besides.
func hasAPart(ctx context.Context, e discovery.Asker, account string) bool {
	return slices.ContainsFunc(withoutSeeing, func(permission string) bool { return discovery.Permitted(ctx, e, account, permission) })
}

// opensTheApp says who is offered Deployables where places decide: whoever sees websites, and
// whoever has one of withoutSeeing. The latter are offered the list of the websites with a part for
// them, and those parts.
func opensTheApp(ctx context.Context, r discovery.Request) bool {
	account := r.Session.Account.AccountID
	return discovery.Permitted(ctx, r.Engine, account, "deployables/see") || hasAPart(ctx, r.Engine, account)
}

// partsOf are the parts of a website's page that are for somebody who sees no websites, as the
// page itself would show them. opens says whether a part is for them.
func (r inventoryReader) partsOf(ctx context.Context, account string, site, repository map[string]any, opens func(section string) bool) []string {
	sections := r.storeSections(ctx, account, site)
	if repository != nil {
		sections = append(sections, r.sourceSections(ctx, site, repository)...)
	}
	return slices.DeleteFunc(sections, func(section string) bool { return !opens(section) })
}

// repositoriesOf are the repositories of these websites of an account, by their id, as far as
// whoever asks has a part about one. They are read together.
func (r inventoryReader) repositoriesOf(ctx context.Context, account string, websites []map[string]any) (map[string]map[string]any, error) {
	var ids []string
	for _, site := range websites {
		if id := siteText(site, "packageId"); id != "" && r.asksOfSources(site) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := r.ofRepository(auth.ContextWithInternalOrigin(ctx), "packagesForParts", map[string]any{"packageIds": ids})
	if err != nil {
		return nil, err
	}
	theirs := map[string]map[string]any{}
	for _, row := range rows {
		if siteText(row, "accountId") == account {
			theirs[siteText(row, "id")] = row
		}
	}
	return theirs, nil
}

// partsRecord is a website for somebody who has only parts of its page. The note is empty: it
// would say what state the website is in.
type partsRecord struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Note     string   `json:"note"`
	Sections []string `json:"sections"`
}

// partsPage says that it is this list and not the one of whoever sees websites, whose page
// nobody else can open.
type partsPage struct {
	Records   []partsRecord `json:"records"`
	Next      string        `json:"next,omitempty"`
	OnlyParts bool          `json:"onlyParts"`
	// CanRegister is for whoever may connect repositories: they add one, and connect those that
	// have no website.
	CanRegister bool `json:"canRegister,omitempty"`
}

// askedOnce keeps the answers of ask for as long as one list is made.
func askedOnce(ask func(string) bool) func(string) bool {
	answers := map[string]bool{}
	return func(what string) bool {
		if _, asked := answers[what]; !asked {
			answers[what] = ask(what)
		}
		return answers[what]
	}
}

// partsLookedAt is at how many websites one call of listParts looks.
const partsLookedAt = 200

// listParts are the websites of an account that have a part for whoever asks. The instance reads
// them, at most partsLookedAt of them at a time. The next page goes on after the last website that was
// looked at, which can be one without a part for them. So the marker is its id, and never its name.
func (p *publisher) listParts(ctx context.Context, r inventoryReader, account, after string) (partsPage, error) {
	out := partsPage{Records: []partsRecord{}, OnlyParts: true, CanRegister: r.canRegister()}
	if !hasAPart(ctx, asks(p.capable), account) {
		return out, discovery.NotPermitted("deployables/see")
	}
	reading, err := asInstanceByPlace(ctx, "list")
	if err != nil {
		return out, err
	}
	host := "!" // before every other
	if after != "" {
		// Where that website is gone the list begins again.
		site, err := r.site(reading, account, after)
		if err == nil {
			host = siteText(site, "hostname")
		} else if !errors.Is(err, inventoryDenied) {
			return out, err
		}
	}
	reading = auth.ContextWithInternalOrigin(reading)
	// What they may do is asked once, and not again for each website.
	r.can = askedOnce(r.can)
	opens := askedOnce(func(section string) bool { return p.pageOpens(ctx, account, section, "") == nil })
	for looked := 0; ; {
		rows, err := r.read(reading, "sitesForParts", map[string]any{"accountId": account, "after": host})
		if err != nil || len(rows) == 0 {
			out.Next = ""
			return out, err
		}
		repositories, err := r.repositoriesOf(ctx, account, rows)
		if err != nil {
			return out, err
		}
		for _, row := range rows {
			id, name := strings.TrimPrefix(siteText(row, "id"), sites.SiteConcept+":"), siteText(row, "hostname")
			if !inventoryID.MatchString(id) || siteText(row, "accountId") != account || name <= host {
				return partsPage{}, inventoryDenied
			}
			if looked == partsLookedAt || len(out.Records) == 50 {
				return out, nil // and there is this one more
			}
			looked, host, out.Next = looked+1, name, id
			if parts := r.partsOf(ctx, account, row, repositories[siteText(row, "packageId")], opens); len(parts) > 0 {
				out.Records = append(out.Records, partsRecord{ID: id, Label: name, Sections: parts})
			}
		}
	}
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
			return discovery.NotPermitted(permission)
		}
	}
	return nil
}

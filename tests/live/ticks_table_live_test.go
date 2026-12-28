//go:build live

package live

// ticks_table_live_test.go -- what ticks_live_test.go asks, by hand: which calls each permission
// is enough for, which of them wait, and what is left out, each with its reason.

import (
	"regexp"
	"slices"
)

const (
	packageKind    = "v1:deployables:package"
	deploymentKind = "v1:deployables:packageDeployment"
	waiting        = "source with an analysis that waits"
	storeless      = "website whose stores are not connected"
	newStore       = "notconnected.myshopify.com"
	newTestStore   = "notconnected-trying.myshopify.com"
	unsent         = "email that no series sends"
	lentTo         = "somemember" // whom the questions about machines lend one to

	archives = "a website is archived" // by a statement: no call does that, and the right is asked where the record is written
)

// enough are the calls that each permission is enough for. Where two stand together, the call
// takes both. What is not here stands in notOurs and notHere.
var enough = map[string][]use{
	"branding/see": about(theOrgs, "brandKitList", "brandKitResolve", "brandAssetRead", "brandOutputList", "brandOutputRead"),
	"branding/change": about(theOrgs, "brandKitCreate", "brandKitUpdate", "brandKitSetPalette", "brandKitSelectDefault", "brandKitDelete", "brandAssetUpload", "brandAssetDelete",
		"interfaceAppearanceSet", "interfaceVersionGenerate", "interfaceDefaultSelect"),

	"campaigns/see": about(aDevelopers, "audiences", "audienceById", "audienceRosterSize", "audienceSubscriberCount", "templates", "templatesForAccount", "templateById", "templateAtRevision",
		"senderIdentities", "senderIdentityById", "senderIdentitiesForAccount", "newsletterForSite", "journeys", "newsletters", "journeyById", "journeyEnrollmentCounts", "deliveryCounts",
		"newsletterEngagementCounts", "campaignSendingReadiness"),
	"campaigns/write": append(about(theOrgs, "campaignSaveTemplate, a new one", "campaignSaveAudience, a new one"),
		about(aDevelopers, "campaignSaveTemplate, published", "campaignSaveAudience, one that is there",
			"campaignSaveJourney, a new one", "campaignSaveJourney, one that is there", "campaignAddPerson")...),
	// A series that is on sends this template.
	"campaigns/send + campaigns/write": about(aDevelopers, "campaignSaveTemplate, one that is there"),
	"campaigns/send": about(aDevelopers, "campaignSetJourneyState, on", "campaignSetJourneyState, paused", "campaignSetJourneyState, put away", "campaignRetryEnrollments",
		"campaignTestEmail", "campaignSendNewsletter", "campaignSendNewsletter, confirmed"),
	"campaigns/set-up": append(about(theOrgs, "campaignSaveSender, a new one"),
		about(aDevelopers, "campaignSaveSender, one that is there", "campaignSetLinkHost", "campaignConfigureNewsletter", "campaignMovePerson")...),

	"commerce/sales":                   about(aDevelopers, "commerceStatistics"),
	"commerce/sales + deployables/see": about(aDevelopers, "deployableDetails"),

	"deployables/see": append(about(theOrgs, "deployableInventory", "sitesInAccount"),
		about(aDevelopers, "deployableDetails", "deployableHealth, requests", "deployableHealth, visitors", "deployableHealth, history-visitors",
			"deployableSection, release", "deployableSection, release when it is off", "deployableSection, source", "deployableSection, history", "deployableSection, history, one",
			"packageById", "packageDeployments", "packageDeploymentById", "packagesTrackingRepos", "siteById", "siteByHostname", "sitesForPackage", "sitesBoundToStore")...),
	"deployables/build": slices.Concat(about(aDevelopers, "deployableSection, buildSettings", "packageDeploy", "sitePreviewOpen", "siteSandboxAuthorizeBrowser", "setSiteCandidate", "updateSiteSandboxSettings", "revokeSitePreviewGrant",
		"deployableChange, release: recoverSandbox", "deployableChange, settings: configureTest", "deployableChange, source: analyze"),
		about(aMembers, "deployableChange, history, one: recoverBuild"), about(theOrgOwners, "deployableChange, history, one: cancelAnalysis")),
	"deployables/publish": append(about(aDevelopers, "packagePublishSiteVersion, promoted", "packagePublishSiteVersion, live", "promoteSiteCandidate", "updateSiteStatus, off", "updateSiteStatus, on",
		"deployableChange, release: pause", "deployableChange, release: promote", "deployableChange, release when it is off: resume",
		"deployableChange, settings: configure", "deployableChange, settings: close", "deployableChange, settings when it is off: open"),
		about(aMembers, "deployableChange, history, one: restore")...),
	"deployables/domains": append(about(aDevelopers, "customDomainAdd", "deployableChange, domains: addDomain"),
		about(theOrgs, "deployableSection, domains", "customDomainDNSGuidance", "removeCustomDomain", "customDomainsForSite", "customDomainById", "deployableChange, domains: remove")...),
	"deployables/access": append(about(aDevelopers, "deployableSection, siteAccess"), about("", "deployableSection, siteAccess, where it has a closed part", "deployableSection, siteAccess, one closed part", "deployableSection, siteAccess, one pass", "deployableChange, siteAccess: issueAccess",
		"deployableChange, siteAccess: issueGuest", "deployableChange, siteAccess: accessExpiry", "deployableChange, siteAccess: rotateAccess", "deployableChange, siteAccess: revokeAccess")...),
	"deployables/store": append(about(theOrgs, "storeById", "storeByDomain", "storeChoices", "shopifyStorefrontTokenSet",
		"bindSiteStoreIfUnbound", "bindSitePreviewStoreIfUnbound", "deployableChange, stores: bind", "deployableChange, stores: bindTest"),
		about(aDevelopers, "deployableSection, stores", "shopifyStorefrontStoreEnsure", "shopifySandboxStoreEnsure", "shopifySandboxTokenSet", "updateSiteStoreBinding", "updateSitePreviewBinding")...),
	"deployables/archive": about(aDevelopers, archives),

	// What is there to place, and placing it.
	"deployables/build + pipelines/connect": slices.Concat(about(theOrgs, "deployableSource", "deployablePlacement, all"),
		about(theirs, "deployablePlacement, one", "deployablePlacement, one: checkConnection", "deployablePlacement, one: checkSource", "deployablePlacement, one: cancelAnalysis"),
		about(aDevelopers, "deployablePlacement, one: analyze", "deployablePlacement, one: setConnection", "deployablePlacement, one whose connection has ended",
			"deployablePlacement, one whose connection has ended: setConnection")),
	// Each of the two has a half of this page.
	"deployables/build + deployables/publish": about(aDevelopers, "deployableSection, settings", "deployableSection, settings when it is off"),

	"reviews/decide": about(aDevelopers, "deployableSection, reviews", "deployableSection, reviewWork", "deployableSection, waitingReviews", "deployableSection, publishedReviews",
		"deployableSection, declinedReviews", "deployableSection, removedReviews", "deployableSection, reviewFollowup", "deployableSection, reviewLog", "deployableSection, reviewSettings",
		"deployableSection, reviews, one", "deployableSection, reviewWork, one", "deployableSection, reviewFollowup, one",
		"deployableChange, reviews, one: removeReview", "deployableChange, reviews, one: escalate", "deployableChange, reviewWork, one: publishReview",
		"deployableChange, reviewWork, one: declineReview", "deployableChange, reviewWork, one: askToFix", "deployableChange, reviewWork, one: escalate",
		"deployableChange, reviewFollowup, one: resolveFollowup", "deployableChange, reviewSettings: hideReviews"),

	"wholesale/see": about(aDevelopers, "applicationById", "applicationsForStore", "wholesaleSettingsById", "wholesaleTeamById", "applicationDecisionById",
		"applicationNoticesForStore", "applicationNoticeById", "deployableSection, applications", "deployableSection, applications, one", "deployableSection, applications, one approved", "deployableSection, wholesale"),
	"wholesale/decide": about(aDevelopers, "deployableSection, wholesaleWork", "deployableSection, accessPending", "deployableSection, accessFailed",
		"wholesaleRecordDecision, yes", "wholesaleRecordDecision, no", "wholesaleUpdateProgram",
		"deployableChange, applications, one: approve", "deployableChange, applications, one: reject", "deployableChange, applications, one approved: revoke",
		"deployableChange, applications, one approved: grantVerified", "deployableChange, applications, one approved: prepareGrant",
		"deployableChange, wholesale: enableFollowUp", "deployableChange, wholesale: publishTerms", "deployableChange, wholesale: publishMapPolicy", "deployableChange, wholesale: publishPriceSheet"),
	"wholesale/reveal": about(aDevelopers, "wholesaleRevealApplicationField"),
	"wholesale/set-up": about(aDevelopers, "wholesaleSetSettings", "wholesaleSetTeam", "deployableChange, wholesale: close"),

	"fleet/see": about("", "fleetMachines", "fleetChanges"),
	// Of machines of their own somebody has only those that fleet/add lets them have.
	"fleet/use": append(about("", "fleetAsk, any machine"), about(theirs, "fleetAnswer", "fleetCancel")...),
	"fleet/add": append(about("", "fleetPairCode", "fleetExpect", "fleetExpected"),
		about(theirs, "fleetPause", "fleetRevoke", "fleetPrivate", "fleetRename", "fleetUnlend", "fleetRemove", "fleetRemoveSays")...),
	"fleet/lend":   append(about("", "fleetRecipients"), about(theirs, "fleetShare", "fleetLend", "fleetLendSays")...),
	"fleet/manage": append(about("", "fleetSettings, reading them", "fleetSettings, changing them", "fleetModels", "fleetModelUse"), about(aDevelopers, "fleetManageRevoke")...),

	"pipelines/see": about("", "listPlatformRepositories"),
	"pipelines/connect": slices.Concat(about("", "sourceCredentialCreate"), about(theirs, "sourceCredentialRevoke", "deployableSection, sourceConnection", "deployableChange, sourceConnection: checkConnection"), about(theOrgs, "createPackage", "packageRegisterSource"),
		about(aDevelopers, "deployableSection, tracking", "setPackageAutoDeploy", "packageSetAutoDeploy", "deployableChange, source: automation", "deployableChange, tracking: checkSource",
			"deployableChange, tracking: archiveSource", "deployableChange, sourceConnection: setConnection"),
		about(theInstOwners, "deployableChange, tracking: restoreSource")),

	"settings/automations": about("", "automationGraph"),
}

// askedHere are the uses that are asked otherwise than in answers_calls_live_test.go: there
// they change nothing even for the Owner, or go about a source that only whoever connected it
// gets at.
var askedHere = map[string]ask{
	"campaignSaveTemplate, published": {args: fm{"templateId": "{" + unsent + "}", "accountId": "{account}", "name": "{" + unsent + ".name}", "content": with(aText, fm{"subject": "{" + unsent + ".subject}"}), "action": "publish",
		"expectedRevision": "{" + unsent + ".at}"}},
	"shopifyStorefrontStoreEnsure":      {args: fm{"siteId": "{" + storeless + "}", "domain": newStore}},
	"shopifySandboxStoreEnsure":         {args: fm{"siteId": "{" + storeless + "}", "candidateRef": "{" + storeless + ".candidateRef}", "domain": newTestStore}},
	"campaignSendNewsletter, confirmed": {args: with(asked["campaignSendNewsletter"][0].args, fm{"confirm": "what it is"})},
	"packagePublishSiteVersion, live": {args: fm{"packageId": "{website that is off.packageId}", "deployable": "{website that is off.packageDeployableName}", "siteId": "{website that is off}", "action": "activate",
		"candidateRef": "{website that is off.bundleRef}"}},
	"fleetSettings, changing them":             {args: fm{"limits": fm{"perPerson": 7}}},
	"deployablePlacement, one: checkSource":    {args: with(placement("checkSource"), fm{"selection": "{" + waiting + "}"}), page: "deployablePlacement"},
	"deployablePlacement, one: cancelAnalysis": {args: with(placement("cancelAnalysis"), fm{"selection": "{" + waiting + "}"}), page: "deployablePlacement"},
}

// readers are the builtins that only read. What is done on a page of theirs changes something.
var readers = []string{"brandKitList", "brandKitResolve", "brandAssetRead", "brandOutputList", "brandOutputRead", "campaignSendingReadiness", "commerceStatistics",
	"deployableInventory", "deployableSource", "deployableDetails", "deployableHealth", "deployableSection", "deployablePlacement",
	"fleetMachines", "fleetChanges", "fleetExpected", "fleetRecipients", "fleetModels", "fleetRemoveSays", "fleetLendSays", "fleetAnswer", "customDomainDNSGuidance", "listPlatformRepositories", "automationGraph"}

// writesNothing are the uses of other calls that write nothing even for the Owner, and why.
var writesNothing = map[string]string{
	"campaignSendNewsletter":          "it says what would be sent, and what confirms it",
	"fleetSettings, reading them":     "it is asked without a change",
	"sitePreviewOpen":                 "it answers with the address of the sandbox",
	"wholesaleRevealApplicationField": "it answers with the number, and only the log says that it did",
}

// moneyIn are the calls of which only a part is money. A person without commerce/sales gets the
// rest.
var moneyIn = map[string]string{"deployableDetails": "reportPlacements"}

// partly are the calls that somebody without this permission gets something of all the same, and
// why. They get less than the Owner.
var partly = map[string]map[string]string{
	"deployableSection, settings":                {"deployables/build": "the settings of the live website stay", "deployables/publish": "the settings of the sandbox stay"},
	"deployableSection, settings when it is off": {"deployables/build": "the settings of the live website stay", "deployables/publish": "the settings of the sandbox stay"},
	"deployableSection, domains":                 {"deployables/domains": "whoever sees a website sees where it is"},
	"deployableDetails":                          {"commerce/sales": "whoever sees a website sees the rest of the page"},
}

// allowance is what the Owner is told or offered by a call, and whoever has the permission is not.
type allowance struct {
	call, why string
	parts     []string
	// memberOnly says that the Manager has to get it, as they have every permission but for money.
	memberOnly bool
}

func aMemberMay(call, why string, parts ...string) allowance {
	return allowance{call: call, why: why, parts: parts, memberOnly: true}
}

// tellsIn begins what is told of a page.
const tellsIn = "tells data[].….payload."

// doing are the parts of a page that say what can be done there, by the names of that. Of a name
// that is not one plain word it says only that there is one.
func doing(names ...string) []string {
	out := []string{"shows site another Developer's: records", tellsIn + "records[].label a text", tellsIn + "records[].note a text"}
	for _, name := range names {
		out = append(out, tellsIn+"records[].id "+name)
	}
	return out
}

const (
	aRelease = "deployableSection, release"
	anOffOne = "deployableSection, release when it is off"
	ofABuild = "deployableSection, history, one"
	aStore   = "shows store the organization's"

	byBuild  = "the sandbox and a build take deployables/build"
	byStore  = "the store of a website takes deployables/store"
	byLive   = "what is live takes deployables/publish"
	byDecide = "a decision takes wholesale/decide"
	byPages  = "each of these pages goes by the permission for what is on it"
	byAction = "each action goes by the permission for it"
)

var allowed = []allowance{
	{call: "deployableDetails", why: "it is about sales, which take commerce/sales", parts: []string{"shows site another Developer's: reportPlacements", tellsIn + "reportPlacements[] production", tellsIn + "reportPlacements[] sandbox"}},
	aMemberMay("deployableDetails", byPages, "offers settings", "offers buildSettings", "offers domains", "offers siteAccess", "offers stores", "offers tracking", "offers sourceConnection",
		"offers reviews", "offers reviewWork", "offers reviewFollowup", "offers waitingReviews", "offers publishedReviews", "offers declinedReviews", "offers removedReviews", "offers reviewLog", "offers reviewSettings",
		"offers applications", "offers wholesale", "offers wholesaleWork", "offers accessPending", "offers accessFailed",
		tellsIn+"sections[] settings", tellsIn+"sections[] domains", tellsIn+"sections[] stores", tellsIn+"sections[] tracking", tellsIn+"sections[] reviews", tellsIn+"sections[] applications", tellsIn+"sections[] wholesale", tellsIn+"sections[] a text"),
	aMemberMay("deployableInventory", "a repository is connected with pipelines/connect", "they canRegister", tellsIn+"canRegister true"),

	aMemberMay(aRelease, byLive, "offers pause", "offers promote"),
	aMemberMay(aRelease, byBuild, "offers recoverSandbox", tellsIn+"links[].id sandbox"),
	aMemberMay(aRelease, byStore, aStore),
	aMemberMay(aRelease, byAction, doing("a text", "pause", "promote")...),
	aMemberMay(anOffOne, byLive, "offers resume", "offers promote"),
	aMemberMay(anOffOne, byBuild+", and a website that is off has no other link", "offers recoverSandbox", "shows site another Developer's: links", tellsIn+"links[].id sandbox", tellsIn+"links[].label a text", tellsIn+"links[].note a text"),
	aMemberMay(anOffOne, byStore, aStore),
	aMemberMay(anOffOne, byAction, doing("a text", "resume", "promote")...),
	aMemberMay("deployableSection, source", byBuild, "offers analyze"),
	aMemberMay("deployableSection, source", "the source takes pipelines/connect", "offers automation"),
	aMemberMay("deployableSection, source", byAction, doing("analyze", "automation")...),
	aMemberMay(ofABuild, byBuild, "offers recoverBuild"),
	aMemberMay(ofABuild, byStore, aStore),
	aMemberMay(ofABuild, byAction, doing("a text")...),

	aMemberMay("deployableSection, reviewSettings", "only the Owner and the Manager do that", "offers exportReviews"),
	aMemberMay("deployableSection, reviews, one", "only the Owner and the Manager do that", "offers eraseReviewer"),
	aMemberMay("deployableSection, applications", byDecide, "shows site another Developer's: stage", tellsIn+"stage all"),
	aMemberMay("deployableSection, applications, one", byDecide, append(doing("approve", "reject"), "offers approve", "offers reject")...),
	aMemberMay("deployableSection, applications, one approved", byDecide, append(doing("a text", "revoke"), "offers revoke", "offers grantVerified", "offers prepareGrant", "offers grantFailed")...),
	aMemberMay("deployableSection, wholesale", byDecide, "offers enableFollowUp", "offers publishMapPolicy", "offers publishPriceSheet", "offers publishTerms", tellsIn+"records[].id a text"),

	aMemberMay("fleetMachines", "somebody else's computer takes fleet/manage, unless it is lent to them", "names machine a Member's", "names machine another Developer's",
		"names machine the Instance Owner's", "names machine the Organization Owner's", tellsIn+"machines[].name studio", tellsIn+"machines[].owner somemember", tellsIn+"machines[].models none"),
}

// theirOwn is what somebody with the permission has to get of their own. The Owner is told of the
// Owner's, so that there is nothing to compare it with.
var theirOwn = map[string]string{"fleetMachines": "names machine theirs"}

// refusesThem are the rules by which somebody is refused for who they are. Any other reason is
// about what was asked, or about the instance, and proves nothing. A list of which the Owner
// gets something is empty for them.
var refusesThem = regexp.MustCompile(`^(capability_not_held( \(.*\))?|organization_forbidden \(.*\)|their role writes no records|it is not theirs to write|the Instance Owner alone writes it|gets nothing|counts none)$`)

// alsoThem are further reasons with which a call waits, and what about the person each means.
var alsoThem = map[string]string{
	"campaigns: mutation setEmailLinks: …: write refused by the concept's guard: invalid argument: siteId is unavailable": "a website of the organization is not shown to them",
	"choose an organization-owned deployable":                                    "a store of the organization is not shown to them",
	"no custom domain … that you can read":                                       "an address of the organization is not shown to them",
	"whom they lend it to is not shown to them":                                  "who is on the team is not shown to them",
	"wholesale: a store's wholesale settings are set by the cluster's operators": "a member is none of these",
}

// waits are calls that a permission is not yet enough for, and the reason with which the member
// or the Manager who has it is refused, or both of them. Whoever is not named gets through, but for
// money, which the Manager never gets. later says more where the reason alone doesn't.
type waits struct {
	both, member, manager string
	calls                 []string
	later                 string
}

// notYet has them by permission. One that works has to go from here.
var notYet = map[string][]waits{
	"branding/change": {
		{both: "capability_not_held (no access to brand kits in this account)",
			calls: []string{"brandKitCreate", "brandKitUpdate", "brandKitSetPalette", "brandKitSelectDefault", "brandKitDelete", "brandAssetUpload", "brandAssetDelete"}},
		{both: "capability_not_held (only an owner or a developer of the account may change its screens)",
			calls: []string{"interfaceAppearanceSet", "interfaceVersionGenerate", "interfaceDefaultSelect"}},
	},
	"branding/see": {
		{both: "capability_not_held (no access to brand kits in this account)",
			calls: []string{"brandKitList", "brandKitResolve", "brandAssetRead", "brandOutputList", "brandOutputRead"}},
	},
	"campaigns/see": {
		{both: "capability_not_held (campaign send requires write permission in this organization)",
			calls: []string{"campaignSendingReadiness"}},
	},
	"campaigns/set-up": {
		{member: "campaigns: mutation setEmailLinks: …: write refused by the concept's guard: invalid argument: siteId is unavailable",
			calls: []string{"campaignSetLinkHost"}},
		{member: "choose an organization-owned deployable",
			calls: []string{"campaignConfigureNewsletter"}},
		{both: "capability_not_held (moving people needs a signed-in instance owner)",
			calls: []string{"campaignMovePerson"}},
	},
	"commerce/sales": {
		{member: "capability_not_held",
			calls: []string{"commerceStatistics"}},
	},
	"commerce/sales + deployables/see": {
		{member: "less than the Owner: shows site another Developer's: reportPlacements; they historyAllowed; tells data[].….payload.historyAllowed true; tells data[].….payload.reportPlacements[] production; tells data[].….payload.reportPlacements[] sandbox", manager: "less than the Owner: offers accessFailed; offers accessPending; offers reviewWork; offers sourceConnection; offers tracking; offers wholesaleWork; they historyAllowed; tells data[].….payload.historyAllowed true; tells data[].….payload.sections[] tracking",
			calls: []string{"deployableDetails"},
			later: "the visits that were imported go by who owns the account, and not by a permission"},
	},
	"deployables/access": {
		{both: "less than the Owner: offers issueAccess; offers issueGuest; tells data[].….payload.records[].id a text; tells data[].….payload.records[].label a text; tells data[].….payload.records[].note a text",
			calls: []string{"deployableSection, siteAccess, one closed part"}},
		{both: "less than the Owner: offers accessExpiry; offers revokeAccess; offers rotateAccess; tells data[].….payload.records[].id a text; tells data[].….payload.records[].label a text; tells data[].….payload.records[].note a text",
			calls: []string{"deployableSection, siteAccess, one pass"}},
		{both: "capability_not_held",
			calls: []string{"deployableChange, siteAccess: issueAccess", "deployableChange, siteAccess: issueGuest", "deployableChange, siteAccess: accessExpiry",
				"deployableChange, siteAccess: rotateAccess", "deployableChange, siteAccess: revokeAccess"}},
	},
	"deployables/archive": {
		{both: "their role writes no records",
			calls: []string{"a website is archived"}},
	},
	"deployables/build": {
		{both: "capability_not_held (sandbox authorization required)",
			calls: []string{"sitePreviewOpen", "siteSandboxAuthorizeBrowser"}},
		{both: "it is not theirs to write",
			calls: []string{"revokeSitePreviewGrant"}},
		{both: "capability_not_held",
			calls: []string{"deployableChange, release: recoverSandbox", "deployableChange, history, one: recoverBuild", "deployableChange, history, one: cancelAnalysis"}},
	},
	"deployables/build + pipelines/connect": {
		{both: "capability_not_held",
			calls: []string{"deployableSource", "deployablePlacement, all", "deployablePlacement, one", "deployablePlacement, one: checkConnection",
				"deployablePlacement, one: checkSource", "deployablePlacement, one: cancelAnalysis", "deployablePlacement, one: analyze",
				"deployablePlacement, one: setConnection", "deployablePlacement, one whose connection has ended",
				"deployablePlacement, one whose connection has ended: setConnection"}},
	},
	"deployables/domains": {
		{both: "less than the Owner: offers remove; shows customDomain the organization's; shows site the organization's: facts; tells data[].….payload.facts[].id a text; tells data[].….payload.facts[].label a text; tells data[].….payload.facts[].note a text; tells data[].….payload.facts[].note live",
			calls: []string{"deployableSection, domains"}},
		{both: "no custom domain … that you can read",
			calls: []string{"customDomainDNSGuidance"}},
		{both: "the Instance Owner alone writes it",
			calls: []string{"removeCustomDomain"}},
		{both: "gets nothing",
			calls: []string{"customDomainsForSite", "customDomainById"},
			later: "a query has no action that could ask the right for them, so it waits until records follow a permission"},
		{both: "capability_not_held",
			calls: []string{"deployableChange, domains: remove"}},
	},
	"deployables/publish": {
		{both: "it is not theirs to write",
			calls: []string{"deployableChange, settings: configure", "deployableChange, settings: close", "deployableChange, settings when it is off: open",
				"deployableChange, history, one: restore"}},
	},
	"deployables/see": {
		{manager: "less than the Owner: they canRegister; tells data[].….payload.canRegister true",
			calls: []string{"deployableInventory"}},
		{member: "less than the Owner: they historyAllowed; tells data[].….payload.historyAllowed true", manager: "less than the Owner: offers accessFailed; offers accessPending; offers reviewWork; offers sourceConnection; offers tracking; offers wholesaleWork; they historyAllowed; tells data[].….payload.historyAllowed true; tells data[].….payload.sections[] tracking",
			calls: []string{"deployableDetails"},
			later: "the visits that were imported go by who owns the account, and not by a permission"},
		{both: "less than the Owner: they historyAllowed; tells data[].….payload.historyAllowed true",
			calls: []string{"deployableHealth, requests", "deployableHealth, visitors"},
			later: "the visits that were imported go by who owns the account, and not by a permission"},
		{both: "capability_not_held",
			calls: []string{"deployableHealth, history-visitors"}},
		{manager: "less than the Owner: offers recoverSandbox; tells data[].….payload.links[].id sandbox; tells data[].….payload.records[].id a text",
			calls: []string{"deployableSection, release"}},
		{manager: "less than the Owner: offers recoverSandbox; shows site another Developer's: links; tells data[].….payload.links[].id sandbox; tells data[].….payload.links[].label a text; tells data[].….payload.links[].note a text; tells data[].….payload.records[].id a text",
			calls: []string{"deployableSection, release when it is off"}},
		{manager: "less than the Owner: offers automation; tells data[].….payload.records[].id automation",
			calls: []string{"deployableSection, source"}},
		{manager: "less than the Owner: offers recoverBuild; shows site another Developer's: records; shows store the organization's; tells data[].….payload.records[].id a text; tells data[].….payload.records[].label a text; tells data[].….payload.records[].note a text",
			calls: []string{"deployableSection, history, one"}},
	},
	"deployables/store": {
		{member: "gets nothing",
			calls: []string{"storeById", "storeByDomain", "storeChoices"},
			later: "a query has no action that could ask the right for them, so it waits until records follow a permission"},
		{both: "capability_not_held (storefront credentials require a signed-in instance owner)",
			calls: []string{"shopifyStorefrontTokenSet", "shopifyStorefrontStoreEnsure", "shopifySandboxStoreEnsure", "shopifySandboxTokenSet"}},
		{member: "capability_not_held (binding must name a readable store in the site's account)",
			calls: []string{"bindSiteStoreIfUnbound"}},
		{member: "capability_not_held (previewBinding must name a readable store in the site's account)",
			calls: []string{"bindSitePreviewStoreIfUnbound", "updateSitePreviewBinding"}},
		{member: "capability_not_held",
			calls: []string{"deployableChange, stores: bind", "deployableChange, stores: bindTest", "deployableSection, stores"}},
	},
	"fleet/lend": {
		{member: "less than the Owner: names a Member; names another Developer; names somebody else's; names the Organization Owner; tells data[].….payload.recipients[].detail a text; tells data[].….payload.recipients[].id a text; tells data[].….payload.recipients[].kind group; tells data[].….payload.recipients[].kind person; tells data[].….payload.recipients[].name a text; tells data[].….payload.recipients[].name somemember",
			calls: []string{"fleetRecipients"},
			later: "the Engine shows who is on the team to the Owner and the Manager alone. Everybody with a place is to see that, by name and place"},
		{member: "whom they lend it to is not shown to them",
			calls: []string{"fleetLend", "fleetLendSays"},
			later: "the Engine shows who is on the team to the Owner and the Manager alone. Everybody with a place is to see that, by name and place"},
	},
	"pipelines/connect": {
		{member: "capability_not_held (read app:deployables)", manager: "less than the Owner: offers setConnection",
			calls: []string{"deployableSection, sourceConnection"}},
		{member: "capability_not_held (read app:deployables)", manager: "organization_forbidden (you cannot change data in the existing organization)",
			calls: []string{"deployableChange, sourceConnection: checkConnection"}},
		{member: "organization_forbidden (this app is not available to you in this organization)", manager: "organization_forbidden (this change belongs to an action of the app, or to the Owner)",
			calls: []string{"createPackage", "packageRegisterSource"}},
		{member: "capability_not_held (read app:deployables)", manager: "capability_not_held",
			calls: []string{"deployableSection, tracking", "deployableChange, source: automation", "deployableChange, tracking: checkSource",
				"deployableChange, tracking: archiveSource", "deployableChange, sourceConnection: setConnection", "deployableChange, tracking: restoreSource"}},
		{member: "it is not theirs to write", manager: "organization_forbidden (this change belongs to an action of the app, or to the Owner)",
			calls: []string{"setPackageAutoDeploy", "packageSetAutoDeploy"}},
	},
	"reviews/decide": {
		{member: "capability_not_held (read app:deployables)",
			calls: []string{"deployableSection, reviews", "deployableSection, waitingReviews", "deployableSection, publishedReviews", "deployableSection, declinedReviews",
				"deployableSection, removedReviews", "deployableSection, reviewFollowup", "deployableSection, reviewLog"}},
		{member: "capability_not_held (read app:deployables)", manager: "capability_not_held",
			calls: []string{"deployableSection, reviewWork", "deployableSection, reviewWork, one", "deployableChange, reviews, one: removeReview",
				"deployableChange, reviews, one: escalate", "deployableChange, reviewWork, one: publishReview", "deployableChange, reviewWork, one: declineReview",
				"deployableChange, reviewWork, one: askToFix", "deployableChange, reviewWork, one: escalate", "deployableChange, reviewFollowup, one: resolveFollowup",
				"deployableChange, reviewSettings: hideReviews"}},
		{member: "capability_not_held (read app:deployables)", manager: "less than the Owner: offers exportReviews; offers hideReviews; shows site another Developer's: records; tells data[].….payload.records[].id a text; tells data[].….payload.records[].label a text; tells data[].….payload.records[].note a text",
			calls: []string{"deployableSection, reviewSettings"}},
		{member: "capability_not_held (read app:deployables)", manager: "less than the Owner: offers eraseReviewer; offers escalate; offers removeReview; shows site another Developer's: records; shows site another Developer's: subject; tells data[].….payload.records[].id a text; tells data[].….payload.records[].id escalate; tells data[].….payload.records[].label a text; tells data[].….payload.records[].note a text; tells data[].….payload.subject a text",
			calls: []string{"deployableSection, reviews, one"}},
		{member: "capability_not_held (read app:deployables)", manager: "less than the Owner: offers escalate; offers publishReview; offers resolveFollowup; shows site another Developer's: records; shows site another Developer's: subject; tells data[].….payload.records[].id a text; tells data[].….payload.records[].id escalate; tells data[].….payload.records[].label a text; tells data[].….payload.records[].note a text; tells data[].….payload.subject a text",
			calls: []string{"deployableSection, reviewFollowup, one"}},
	},
	"wholesale/decide": {
		{member: "capability_not_held (read app:deployables)", manager: "capability_not_held",
			calls: []string{"deployableSection, wholesaleWork", "deployableSection, accessPending", "deployableSection, accessFailed",
				"deployableChange, applications, one: approve", "deployableChange, applications, one: reject", "deployableChange, applications, one approved: revoke",
				"deployableChange, applications, one approved: grantVerified", "deployableChange, applications, one approved: prepareGrant",
				"deployableChange, wholesale: enableFollowUp", "deployableChange, wholesale: publishTerms", "deployableChange, wholesale: publishMapPolicy",
				"deployableChange, wholesale: publishPriceSheet"}},
		{member: "capability_not_held (wholesale rows are written by the wholesale builtins alone)",
			calls: []string{"wholesaleRecordDecision, yes", "wholesaleRecordDecision, no", "wholesaleUpdateProgram"}},
	},
	"wholesale/see": {
		{member: "capability_not_held (read app:deployables)", manager: "less than the Owner: shows site another Developer's: stage; tells data[].….payload.stage all",
			calls: []string{"deployableSection, applications"}},
		{member: "capability_not_held (read app:deployables)", manager: "less than the Owner: offers approve; offers reject; shows site another Developer's: records; tells data[].….payload.records[].id approve; tells data[].….payload.records[].id reject; tells data[].….payload.records[].label a text; tells data[].….payload.records[].note a text",
			calls: []string{"deployableSection, applications, one"}},
		{member: "capability_not_held (read app:deployables)", manager: "less than the Owner: offers grantFailed; offers grantVerified; offers prepareGrant; offers revoke; shows site another Developer's: records; tells data[].….payload.records[].id a text; tells data[].….payload.records[].id revoke; tells data[].….payload.records[].label a text; tells data[].….payload.records[].note a text",
			calls: []string{"deployableSection, applications, one approved"}},
		{member: "capability_not_held (read app:deployables)", manager: "less than the Owner: offers enableFollowUp; offers publishMapPolicy; offers publishPriceSheet; offers publishTerms; tells data[].….payload.records[].id a text",
			calls: []string{"deployableSection, wholesale"}},
	},
	"wholesale/set-up": {
		{member: "wholesale: a store's wholesale settings are set by the cluster's operators",
			calls: []string{"wholesaleSetSettings", "wholesaleSetTeam"}},
		{member: "capability_not_held (read app:deployables)",
			calls: []string{"deployableChange, wholesale: close"}},
	},
}

// notHere are the calls, and the uses of a call, that are not in the table, by the reason.
var notHere = map[string][]string{
	"only a step of an automation, the schedule or the server itself runs it": {
		"campaignActiveJourneys", "campaignJourneyAdvance", "campaignJourneyAwaitConfirmation", "campaignJourneyComplete", "campaignJourneyExit", "campaignJourneySend",
		"campaignJourneySweep", "campaignJourneyWait", "campaignJourneysToRetire", "campaignRetireJourney", "campaignRunJourney", "customDomainReconcile",
		"packageReconcileDeployedVersion", "packagePollUpstream", "emailOperationSweep", "wholesaleNotifyTeam", "accessRequestExpirySweep", "accountDeletionSweep",
		"magicLinkExpirySweep", "closedChunkCompaction", "conceptRetentionSweep"},
	"only a visitor of a website asks it, or whoever owns the website": {
		"campaignSubscribe", "publishedProductReviews", "reviewsDraftFromLink", "reviewsSubmitFromLink", "wholesaleSubmitApplication"},
	"it states no right of its own, and is the Owner's": {
		"createSite", "createStore", "updateSiteBundle", "updateSiteSettings", "updateSiteShopperForms", "updateSiteStoreSettings", "updateStore"},
	"it is for the Owner and the Manager, and nobody else is given it": {
		"campaignLinkKey", "emailClearFeedbackReceiver", "emailSetConnection", "emailSetFeedbackReceiver", "deployableChange, reviewSettings: exportReviews", "deployableChange, reviews, one: eraseReviewer"},
	"it shows people's addresses, or what one person has agreed to, and seeing newsletters is not enough for that": {
		"audienceRosterForSend", "campaignPeople", "consentEventsBySubscriber", "consentStatus", "journeyEnrollmentsByStatus", "newsletterConsentById",
		"newsletterSignupById", "recipientById", "recipientInAudienceByDigest"},
	"it takes fleet/add besides, for a machine of one's own": {
		"fleetAsk, their own machines"},
	"whoever has connected GitHub can end that, and needs no permission for it": {
		"revokeSourceCredential"},
	"everybody has their own look and their own vote, and sees the look of the organization": {
		"interfaceAppearanceRead", "interfaceLookPreview", "interfaceLookRead", "interfaceLookSaveWelcome", "interfaceLookSet", "interfaceLookSnooze",
		"interfaceOwnChoiceClear", "interfaceOwnChoiceSet", "interfaceVersionList", "interfaceVersionVote", "interfaceViewRead"},
	"everybody sees what was done for them, and the Owner what was done for everybody": {
		"workAccount", "workMine", "workOne"},
	"everybody sees who is on the team, and only the Owner and the Manager change that": {
		"peopleCallOff", "peopleGroupAdd", "peopleGroupAddSays", "peopleGroupArchive", "peopleGroupArchiveSays", "peopleGroupCreate", "peopleGroupRemove",
		"peopleGroupRename", "peopleGroupRenameSays", "peopleGroups", "peopleInvitations", "peopleInvite", "peopleInviteSays", "peopleList", "peopleRoles", "peopleSetRole",
		"peopleSetRoleSays"},
	"it is about accounts and who is in them, which goes by the place somebody has there": {
		"accountAccess", "accountAccessUpdate", "accountAssignmentStatus", "accountConflictLeaveOut", "accountInventory", "accountMoves", "accountNoticesSend",
		"accountOwnerChangePreview", "accountRows", "accountRowsMove", "accountSwitch", "accountUnplaced", "accountlessPeople", "accountlessPlace", "archiveClientAccount",
		"clientAccountById", "clientAccountsAll", "clientAccountsBrowse", "configureAccountDomains", "createClientAccount", "invitationsForAccount", "myAccounts",
		"selfAccountAbsent", "updateClientAccount"},
	"it is about people, sign-ins, groups and tokens, where the Engine goes by who somebody is": {
		"accessRequestById", "accountById", "accountTokenById", "accountTokensForAccount", "accounts", "archiveAccount", "auditEventsBrowse", "auditEventsByActor",
		"auditEventsByTarget", "authActivityForSelf", "authSessionsForSelf", "authSessionsForSelfIncludingRevoked", "badgeIdentitiesForUser", "badgesForSelf",
		"cancelMyScheduledDeletion", "cancelUserDeletion", "clearMyAvatar", "clusterSettingsCurrent", "configureSelfAccount", "createAccount", "createPATIdentity",
		"createUser", "currentUser", "expiredAuditEvents", "groupArchive", "groupArchiveForAccount", "groupById", "groupCreate", "groupEnsureForAccount",
		"groupEnsureOperatorMembership", "groupMemberAdd", "groupMemberRemove", "groupPeople", "groupUpdate", "groupsAll", "groupsBrowse", "groupsForAccount",
		"groupsForUser", "invitationById", "membersOfGroup", "nodeTokenIdentitiesAdmin", "passkeysForSelf", "patIdentitiesForSelf", "patIdentitiesForUser",
		"patIdentityById", "pendingAccessRequests", "pendingEnrolmentLinks", "pendingUserInvitations", "personInvitationCallOff", "personInvite", "personInviteCheck",
		"recentAuditEvents", "recentAuthActivity", "registeredOAuthClients", "revokePATIdentity", "revokeUserSession", "scheduleMyAccountDeletion", "searchUsers",
		"sessionsForSubjectAdmin", "setAuthoredAutomationsEnabled", "setMyAvatar", "setUserDisplayName", "signInIdentitiesForSelf", "transferRowOwnership", "updateAccount",
		"updateMyName", "updateMyPreferences", "userById", "userCount", "userDisplayById", "usersDueDeletionReminder"},
	"it is about rights themselves, which no permission of an app gives": {
		"activeCapabilities", "activeRoles", "capabilitiesForResourceType", "capabilitiesForRole", "capabilityGrant", "effectiveAccessForSubject",
		"effectiveCapabilitiesForActor", "governanceCanCreatePrincipal", "governanceCanManagePrincipal", "grantById", "grantRevoke", "grantSet", "grantsForResource",
		"grantsForSubject", "myPermissions", "permissionsOffered", "personPermissions", "personPermissionsSet", "rbacCanCreatePrincipal", "rbacGovernPrincipal",
		"roleBySlug", "roleCreate", "roleDeactivate", "roleUpdate"},
	"it is about the instance and its nodes, and no permission of an app opens it": {
		"bootstrapCluster", "clusterInfraRefresh", "clusterNodeTypes", "clusterNodes", "clusterSpawnEvents", "createDatabase", "createIdentityProvider", "createNode",
		"existingCluster", "globalVariable", "globalVariables", "inboundRequestByDedupeKey", "inboundRequestById", "inboundRequestsByStatus", "inboundRequestsDueForRetry",
		"inboundRequestsGivenUp", "inboundRequestsHeld", "nodesForDeployment", "nodesNotInDeployment", "outboundRequestsByStatus", "pruneStaleClusterNodes",
		"setGlobalSecret", "setGlobalVariable", "setPartitionSecret", "setPartitionVariable", "stageOutboundRequest", "staleClusterNodes", "updateNodeHealth",
		"updateOutboundRequestStatus", "userDefaults"},
	"it is about the language, and which apps there are": {
		"appDiscoveryGaps", "authCheckPermission", "authResolveUser", "conceptRowsSearch", "concepts", "contentId", "dataOrigins", "databaseHealthCheck", "databaseStats",
		"dateKeyInTimezone", "functions", "help", "languageStatus", "memqlGrammar", "memqlVocabulary", "myApps", "previewInsert", "serviceVersion", "shapeHelp",
		"shapeTemplates", "validate"},
}

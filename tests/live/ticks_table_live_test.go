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
	triedInAStore  = "website that is tried in a store"
	notPlaced      = "source with an app that has no website"
	storeless      = "website whose stores are not connected"
	newStore       = "notconnected.myshopify.com"
	newTestStore   = "notconnected-trying.myshopify.com"
	unsent         = "email that no series sends"
	lentTo         = "somemember" // whom the questions about machines lend one to
	putAway        = "website in the archive"
	putAwayLive    = "website in the archive that was live"
)

// enough are the calls that each permission is enough for. Where two stand together, the call
// takes both. What is not here stands in notOurs and notHere.
var enough = map[string][]use{
	"branding/see": about(theOrgs, "brandKitList", "brandKitResolve", "brandAssetRead", "brandOutputList", "brandOutputRead"),
	"branding/change": about(theOrgs, "brandKitCreate", "brandKitUpdate", "brandKitSetPalette", "brandKitSelectDefault", "brandKitDelete", "brandAssetUpload", "brandAssetDelete",
		"interfaceAppearanceSet", "interfaceVersionGenerate", "interfaceDefaultSelect"),

	"campaigns/see": about(aDevelopers, "audiences", "audienceById", "templates", "templatesForAccount", "templateById", "templateAtRevision",
		"senderIdentities", "senderIdentityById", "senderIdentitiesForAccount", "newsletterForSite", "journeys", "newsletters", "journeyById",
		"newsletterEngagementCounts", "campaignSendingReadiness", "campaignPeople, how many",
		"campaignCount, people", "campaignCount, subscribers", "campaignCount, runs", "campaignCount, messages"),
	"campaigns/people": about(aDevelopers, "campaignPeople", "audienceRosterForSend", "audienceRosterSize", "audienceSubscriberCount", "journeyEnrollmentCounts", "deliveryCounts",
		"consentEventsBySubscriber", "consentStatus", "journeyEnrollmentsByStatus", "newsletterConsentById", "newsletterSignupById", "recipientById", "recipientInAudienceByDigest"),
	"campaigns/write": append(about(theOrgs, "campaignSaveTemplate, a new one", "campaignSaveAudience, a new one"),
		about(aDevelopers, "campaignSaveTemplate, published", "campaignSaveAudience, one that is there",
			"campaignSaveJourney, a new one", "campaignSaveJourney, one that is there", "campaignAddPerson")...),
	// A series that is on sends this template.
	"campaigns/send + campaigns/write": about(aDevelopers, "campaignSaveTemplate, one that is there"),
	"campaigns/send": about(aDevelopers, "campaignSetJourneyState, on", "campaignSetJourneyState, paused", "campaignSetJourneyState, put away", "campaignRetryEnrollments",
		"campaignTestEmail", "campaignSendNewsletter", "campaignSendNewsletter, confirmed"),
	// And sends from this sender.
	"campaigns/send + campaigns/set-up": about(aDevelopers, "campaignSaveSender, one that is there"),
	"campaigns/set-up": append(about(theOrgs, "campaignSaveSender, a new one"),
		about(aDevelopers, "campaignSetLinkHost", "campaignConfigureNewsletter", "campaignMovePerson")...),

	"commerce/sales":                   about(aDevelopers, "commerceStatistics"),
	"commerce/sales + deployables/see": about(aDevelopers, "deployableDetails"),

	"deployables/see": append(about(theOrgs, "deployableInventory", "sitesInAccount"),
		about(aDevelopers, "deployableDetails", "deployableHealth, requests", "deployableHealth, visitors", "deployableHealth, history-visitors",
			"deployableSection, release", "deployableSection, release when it is off", "deployableSection, source", "deployableSection, history", "deployableSection, history, one",
			"packageById", "packageDeployments", "packageDeploymentById", "packagesTrackingRepos", "siteById", "siteByHostname", "sitesForPackage", "sitesBoundToStore")...),
	"deployables/build": slices.Concat(about(theOrgs, "createSite"), about(aDevelopers, "deployableSection, buildSettings", "packageDeploy", "sitePreviewOpen", "siteSandboxAuthorizeBrowser", "setSiteCandidate", "updateSiteSandboxSettings", "revokeSitePreviewGrant",
		"deployableChange, release: recoverSandbox", "deployableChange, settings: configureTest", "deployableChange, source: analyze",
		"deployableChange, history, one with a testing store: build"),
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
		"createStore", "updateStore", "bindSiteStoreIfUnbound", "bindSitePreviewStoreIfUnbound", "deployableChange, stores: bind", "deployableChange, stores: bindTest"),
		about(aDevelopers, "deployableSection, stores", "shopifyStorefrontStoreEnsure", "shopifySandboxStoreEnsure", "shopifySandboxTokenSet", "siteStoreSettingsSet", "updateSiteStoreBinding", "updateSitePreviewBinding")...),
	"deployables/archive": about(aDevelopers, "siteArchive", "siteRestore", "siteRestore, one that was live", "deployableChange, release: archive", "deployableChange, release in the archive: bringBack"),

	// It is on a page of Deployables that takes seeing websites.
	"deployables/see + pipelines/connect": about(aDevelopers, "deployableChange, source: automation"),
	// Placing a repository, on its page and by the call for every build.
	"deployables/build + pipelines/connect": append(about(theirs, "deployablePlacement, one: checkSource", "deployablePlacement, one: cancelAnalysis"),
		about(aDevelopers, "deployablePlacement, one: analyze", "packageDeploy, an app without a website")...),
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
	"fleet/lend": append(about("", "fleetRecipients"), about(theirs, "fleetShare", "fleetLend", "fleetLendSays")...),
	// With it somebody sees everybody's computers, as the Owner does.
	"fleet/manage": append(about("", "fleetMachines, everybody's", "fleetSettings, reading them", "fleetSettings, changing them", "fleetModels", "fleetModelUse"), about(aDevelopers, "fleetManageRevoke")...),

	"pipelines/see": about("", "listPlatformRepositories"),
	"pipelines/connect": slices.Concat(about("", "sourceCredentialCreate"), about(theirs, "sourceCredentialRevoke", "deployableSection, sourceConnection", "deployableChange, sourceConnection: checkConnection"), about(theOrgs, "createPackage", "packageRegisterSource", "deployableSource", "deployablePlacement, all"),
		about(theirs, "deployablePlacement, one", "deployablePlacement, one: checkConnection"),
		about(aDevelopers, "deployableSection, tracking", "setPackageAutoDeploy", "packageSetAutoDeploy", "deployableChange, tracking: automation", "deployableChange, tracking: checkSource",
			"deployablePlacement, one: setConnection", "deployablePlacement, one whose connection has ended", "deployablePlacement, one whose connection has ended: setConnection",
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
	"siteRestore":                                                {args: fm{"siteId": "{" + putAway + "}"}},
	"siteRestore, one that was live":                             {args: fm{"siteId": "{" + putAwayLive + "}"}},
	"deployableChange, release: archive":                         {args: fm{"accountId": "{account}", "siteId": "{v1:deployables:site}", "section": "release", "operation": "archive", "revision": "{revision}"}, page: "deployableSection"},
	"deployableChange, release in the archive: bringBack":        {args: fm{"accountId": "{account}", "siteId": "{" + putAway + "}", "section": "release", "operation": "bringBack", "revision": "{revision}"}, page: "deployableSection"},
	"deployableChange, history, one with a testing store: build": {args: fm{"accountId": "{account}", "siteId": "{" + triedInAStore + "}", "section": "history", "selection": "{analysis of the " + triedInAStore + "}", "operation": "build", "revision": "{revision}"}, page: "deployableSection"},
	"deployableChange, tracking: automation":                     {args: fm{"accountId": "{account}", "siteId": "{v1:deployables:site}", "section": "tracking", "operation": "automation", "revision": "{revision}"}, page: "deployableSection"},
	"packageDeploy, an app without a website": {args: fm{"packageId": "{" + notPlaced + "}", "deploymentId": "{analysis of the " + notPlaced + "}", "confirm": true,
		"placements": fm{"fresh": fm{"hostname": "fresh.example.test", "accountId": accountKind + ":self", "target": "candidate", "reviewedSite": "absent"}}}},
	"fleetMachines, everybody's":               {args: fm{}},
	"fleetSettings, changing them":             {args: fm{"limits": fm{"perPerson": 7}}},
	"deployablePlacement, one: checkSource":    {args: with(placement("checkSource"), fm{"selection": "{" + waiting + "}"}), page: "deployablePlacement"},
	"deployablePlacement, one: cancelAnalysis": {args: with(placement("cancelAnalysis"), fm{"selection": "{" + waiting + "}"}), page: "deployablePlacement"},
}

// readers are the builtins that only read. What is done on a page of theirs changes something.
var readers = []string{"brandKitList", "brandKitResolve", "brandAssetRead", "brandOutputList", "brandOutputRead", "campaignCount", "campaignPeople", "campaignSendingReadiness", "commerceStatistics",
	"deployableInventory", "deployableSource", "deployableDetails", "deployableHealth", "deployableSection", "deployablePlacement",
	"fleetMachines", "fleetChanges", "fleetExpected", "fleetRecipients", "fleetModels", "fleetRemoveSays", "fleetLendSays", "fleetAnswer", "customDomainDNSGuidance", "listPlatformRepositories", "automationGraph"}

// goesOn are the calls that go on after their answer, and how the kinds of record and the tables
// of their app begin, which are all that they write. The page of a website has a section for the
// applications of its store and one for how that sells wholesale, and these are Wholesale's.
var goesOn = map[string][]string{
	"deployableChange":               {"v1:deployables:", "deployables_", "instance_hostnames"},
	"deployableChange, applications": {"v1:wholesale:"},
	"deployableChange, wholesale":    {"v1:wholesale:"},
	"wholesaleSetTeam":               {"v1:wholesale:"},
	"fleetPairCode":                  {"fleet_"},
	"fleetExpect":                    {"fleet_"},
	"fleetLend":                      {"fleet_"},
	"fleetLendSays":                  {"fleet_"},
	"fleetShare":                     {"fleet_"},
}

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
	"deployableInventory":                        {"deployables/see": "whoever has a part of a website's page sees which websites have it"},
	"fleetMachines, everybody's":                 {"fleet/manage": "whoever sees computers sees their own and those lent to them"},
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

// taken are the parts of an answer about one person.
func taken(call string, parts ...string) (out []string) {
	for _, part := range parts {
		out = append(out, "tells data[]."+call+".payload."+part)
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
	byShelf  = "archiving takes deployables/archive"
	byDecide = "a decision takes wholesale/decide"
	byPages  = "each of these pages goes by the permission for what is on it"
	byAction = "each action goes by the permission for it"
	byPeople = "who is on a list takes campaigns/people, so the answer is the same for everybody"
	bySetUp  = "opening and closing a store takes wholesale/set-up"

	whoseToken    = "everybody is shown their own GitHub connections and nobody else's"
	anOwnersToken = "shows sourceCredential the Instance Owner's"
)

var allowed = []allowance{
	{call: "deployableDetails", why: "it is about sales, which take commerce/sales", parts: []string{"shows site another Developer's: reportPlacements", tellsIn + "reportPlacements[] production", tellsIn + "reportPlacements[] sandbox"}},
	aMemberMay("deployableDetails", byPages, "offers settings", "offers buildSettings", "offers domains", "offers siteAccess", "offers stores", "offers tracking", "offers sourceConnection",
		"offers reviews", "offers reviewWork", "offers reviewFollowup", "offers waitingReviews", "offers publishedReviews", "offers declinedReviews", "offers removedReviews", "offers reviewLog", "offers reviewSettings",
		"offers applications", "offers wholesale", "offers wholesaleWork", "offers accessPending", "offers accessFailed",
		tellsIn+"sections[] settings", tellsIn+"sections[] domains", tellsIn+"sections[] stores", tellsIn+"sections[] tracking", tellsIn+"sections[] reviews", tellsIn+"sections[] applications", tellsIn+"sections[] wholesale", tellsIn+"sections[] a text"),
	aMemberMay("deployableSource", "placing a repository takes deployables/build besides", "they canPlace", tellsIn+"canPlace true"),
	{call: "deployableSource", why: whoseToken, parts: []string{anOwnersToken, anOwnersToken + ": id", anOwnersToken + ": label"}},
	aMemberMay("deployablePlacement, one", "placing a repository takes deployables/build besides", "offers analyze", tellsIn+"records[].id analyze", tellsIn+"facts[].note succeeded"),
	{call: "deployablePlacement, one whose connection has ended", why: whoseToken, parts: []string{anOwnersToken}},
	aMemberMay("deployableInventory", "a repository is connected with pipelines/connect", "they canRegister", tellsIn+"canRegister true"),

	aMemberMay(aRelease, byLive, "offers pause", "offers promote"),
	aMemberMay(aRelease, byBuild, "offers recoverSandbox", tellsIn+"links[].id sandbox"),
	aMemberMay(aRelease, byStore, aStore),
	aMemberMay(aRelease, byShelf, "offers archive"),
	aMemberMay(aRelease, byAction, doing("a text", "pause", "promote", "archive")...),
	aMemberMay(anOffOne, byLive, "offers resume", "offers promote"),
	aMemberMay(anOffOne, byBuild+", and a website that is off has no other link", "offers recoverSandbox", "shows site another Developer's: links", tellsIn+"links[].id sandbox", tellsIn+"links[].label a text", tellsIn+"links[].note a text"),
	aMemberMay(anOffOne, byStore, aStore),
	aMemberMay(anOffOne, byShelf, "offers archive"),
	aMemberMay(anOffOne, byAction, doing("a text", "resume", "promote", "archive")...),
	aMemberMay("siteRestore, one that was live", byLive+", so without it the website comes back off, and the answer says so", tellsIn+"status live", "it has "+tellsIn+"status disabled", "it has "+tellsIn+"message a text"),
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
	aMemberMay("deployableSection, wholesale", bySetUp, "offers close", "shows site another Developer's: records", tellsIn+"records[].id close", tellsIn+"records[].label a text", tellsIn+"records[].note a text"),
	aMemberMay("deployableSection, wholesale", byDecide, "offers enableFollowUp", "offers publishMapPolicy", "offers publishPriceSheet", "offers publishTerms", tellsIn+"records[].id a text"),

	aMemberMay("campaignTestEmail", byPeople, "it has tells data[].campaignTestEmailSent.payload.note a text"),
	aMemberMay("campaignAddPerson", byPeople, taken("campaignAddPerson", "added true", "recipientId a text", "stands pending")...),
	aMemberMay("campaignAddPerson", byPeople, "it has tells data[].campaignAddPerson.payload.message a text"),
	aMemberMay("campaignMovePerson", byPeople, taken("campaignMovePerson", "consents 0", "differs 0", "inDoubt 0", "open 0", "optOuts 0", "outcome moved",
		"recipients a number", "runs 0", "signups 0", "suppressions 0")...),
	aMemberMay("campaignMovePerson", byPeople, "it has tells data[].campaignMovePerson.payload.outcome taken"),

	aMemberMay("fleetRecipients", "a name that is the beginning of an address is told to whoever manages people", tellsIn+"recipients[].name somemember"),
	aMemberMay("fleetMachines, everybody's", "a name that is the beginning of an address is told to whoever manages people", tellsIn+"machines[].owner somemember"),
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
	"no custom domain … that you can read": "an address of the organization is not shown to them",
}

// waits are calls that a permission is not yet enough for, and the reason with which the member
// or the Manager who has it is refused, or both of them. Whoever is not named gets through, but for
// money, which a Manager has only where the Owner ticks it. later says more where the reason alone doesn't.
type waits struct {
	both, member, manager string
	calls                 []string
	later                 string
}

// notYet has them by permission. One that works has to go from here.
var notYet = map[string][]waits{
	"deployables/build": {
		{both: "their role writes no records",
			calls: []string{"createSite"},
			later: "it states no right of its own, so it waits until records follow a permission. Placing a repository makes one"},
		{both: "it is not theirs to write",
			calls: []string{"revokeSitePreviewGrant"},
			later: "the record is only for whoever has the pass, so ending somebody else's waits until records follow a permission"},
	},
	"deployables/domains": {
		{both: "the Instance Owner alone writes it",
			calls: []string{"removeCustomDomain"},
			later: "it asks for the right, and then the record's own rule refuses, until records follow a permission. Whoever has the permission removes one on the website's page"},
		{both: "gets nothing",
			calls: []string{"customDomainsForSite", "customDomainById"},
			later: "a query has no action that could ask the right for them, so it waits until records follow a permission"},
	},
	"deployables/store": {
		{both: "their role writes no records",
			calls: []string{"createStore", "updateStore"},
			later: "it states no right of its own, so it waits until records follow a permission. The calls for a website's store make one and change it"},
		{member: "gets nothing",
			calls: []string{"storeById", "storeByDomain", "storeChoices"},
			later: "a query has no action that could ask the right for them, so it waits until records follow a permission"},
	},
	"pipelines/connect": {
		{member: "organization_forbidden (this app is not available to you in this organization)", manager: "organization_forbidden (this change belongs to an action of the app, or to the Owner)",
			calls: []string{"createPackage"},
			later: "the record is of Deployables and the action of repositories, so it waits until records follow a permission. packageRegisterSource adds one"},
		{member: "it is not theirs to write", manager: "organization_forbidden (this change belongs to an action of the app, or to the Owner)",
			calls: []string{"setPackageAutoDeploy"},
			later: "the record is of Deployables and the action of repositories, so it waits until records follow a permission. packageSetAutoDeploy does it"},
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
	"it states no right of its own, and is the Owner's. A call or a page that asks for the permission writes it for others": {
		"updateSiteBundle", "updateSiteSettings", "updateSiteShopperForms", "updateSiteStoreSettings"},
	"it is for the Owner and the Manager, and nobody else is given it": {
		"campaignLinkKey", "emailClearFeedbackReceiver", "emailSetConnection", "emailSetFeedbackReceiver", "deployableChange, reviewSettings: exportReviews", "deployableChange, reviews, one: eraseReviewer"},
	"it takes fleet/add besides, for a machine of one's own": {
		"fleetAsk, their own machines"},
	"whoever has connected GitHub can end that, and needs no permission for it": {
		"revokeSourceCredential"},
	"everybody has their own look and their own vote, and sees the look of the organization": {
		"interfaceAppearanceRead", "interfaceLookPreview", "interfaceLookRead", "interfaceLookSaveWelcome", "interfaceLookSet", "interfaceLookSnooze",
		"interfaceOwnChoiceClear", "interfaceOwnChoiceSet", "interfaceVersionList", "interfaceVersionVote", "interfaceViewRead"},
	"everybody sees what was done for them, and the Owner and the Manager what was done for everybody": {
		"workAccount", "workMine", "workOne"},
	"everybody sees who is on the team, and only the Owner and the Manager change that": {
		"peopleCallOff", "peopleGroupAdd", "peopleGroupAddSays", "peopleGroupArchive", "peopleGroupArchiveSays", "peopleGroupCreate", "peopleGroupRemove",
		"peopleGroupRename", "peopleGroupRenameSays", "peopleGroups", "peopleInvitations", "peopleInvite", "peopleInviteSays", "peopleList", "peopleRoles", "peopleSetRole",
		"peopleSetRoleSays", "teamPeople"},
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

//go:build live

package live

// answers_calls_live_test.go -- how each call is asked in answers_live_test.go. A call that
// is not named here is asked with the arguments that it requires, and what a name stands for
// is in stands. No call has to be named for it to be asked.

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/siteaccess"
	"github.com/MemQL/OS/deployables/sites"
)

// ask is one way in which a call is asked.
type ask struct {
	what  string // which of its uses, for a call with several
	args  fm
	about []string              // whose it is asked about, where that is not everybody whose it can be
	page  string                // the call that says the revision which this one names
	reads fm                    // what that call is asked beside the arguments of this one
	by    func(who string) bool // who asks it, where that is not everybody
}

// ofOneRole is whoever has one role, on the instance and in the organization alike or in one of
// the two alone, and everybody beside the pairs. Where places decide each has one place, and all of
// them are asked.
func ofOneRole(who string) bool { return auth.PlacesDecide() || hasOneRole.MatchString(who) }

var hasOneRole = regexp.MustCompile(`^(?:Owner\[O|Developer\[D|Admin\[A|Member\[M|Viewer\[V|[A-Z][a-z]+\[-|Client|Closed client|an? |the )`)

// stands is what an argument of that name is, where a call requires it.
var stands = map[string]string{
	"accountId": "{account}", "toAccountId": "{account}", "userId": "{person}", "person": "{person}", "subject": "{person}",
	"siteId": "{v1:deployables:site}", "packageId": "{v1:deployables:package}", "storeId": "{v1:deployables:store}",
	"domainId": "{v1:deployables:customDomain}", "deploymentId": "{v1:deployables:packageDeployment}", "credentialId": "{v1:pipelines:sourceCredential}",
	"audienceId": "{v1:campaigns:audience}", "templateId": "{v1:campaigns:template}", "journeyId": "{v1:campaigns:journey}",
	"senderIdentityId": "{v1:campaigns:senderIdentity}", "recipientId": "{v1:campaigns:recipient}", "signupId": "{v1:campaigns:newsletterSignup}",
	"eventId": "{v1:campaigns:consentEvent}", "applicationId": "{v1:wholesale:application}", "decisionId": "{v1:wholesale:applicationDecision}",
	"noticeId": "{v1:wholesale:applicationNotice}", "settingsId": "{v1:wholesale:wholesaleSettings}", "teamId": "{v1:wholesale:wholesaleTeam}",
	"groupId": "{v1:identity:group}", "invitationId": "{v1:identity:invitation}", "sessionId": "{v1:identity:authSession}", "identityId": "{v1:identity:identity}",
	"emailDigest": "{v1:campaigns:recipient.emailDigest}", "domain": "{v1:deployables:store.domain}",
	"name": "{word}", "email": "{word}@example.test", "displayName": "{word}",
}

// The things of the organization and of each client that a page is asked about.
var (
	theAccounts = []string{theOrgs, aClients, aClosedClients}
	inEach      = []string{theirs, aDevelopers, aClientPersons, aClosedPersons}
	groupsIn    = []string{theirs, theOrgs, aClients, aClosedClients}
	ofSomebody  = []string{theirs, aDevelopers, aMembers, theOrgOwners, theInstOwners, aClientPersons, aClosedPersons}
)

// anEntry is a payload that the audience's schema takes.
var anEntry = fm{"name": "{word}", "accountId": "v1:accounts:account:self", "ownerUserId": "v1:identity:user:{person}"}

// asked are the ways in which a call is asked that needs more than what it requires, or
// something else.
var asked = map[string][]ask{
	// Accounts.
	"accountAccessUpdate": {
		access("a place: a Viewer's", fm{"operation": "members", "role": "viewer", "userIds": []any{"{member}"}}),
		access("a place: an Admin's", fm{"operation": "members", "role": "admin", "userIds": []any{"{member}"}}),
		access("a place: an Owner's", fm{"operation": "members", "role": "owner", "userIds": []any{"{member}"}}),
		access("a place for somebody new: a Member's", fm{"operation": "members", "role": "member", "userIds": []any{"{stranger}"}}),
		access("a place for somebody new: an Admin's", fm{"operation": "members", "role": "admin", "userIds": []any{"{stranger}"}}),
		access("out of it", fm{"operation": "members", "remove": true, "userIds": []any{"{member}"}}),
		access("its apps", fm{"operation": "apps", "apps": []any{"app:campaigns"}}),
		access("another owner", fm{"operation": "transfer", "userId": "{member}"}),
		access("a new group", fm{"operation": "createGroup", "name": "{word}"}),
		access("into a group", fm{"operation": "groupMembers", "groupId": "{v1:identity:group}", "userIds": []any{"{member}"}}),
		access("a group's apps", fm{"operation": "groupApps", "groupId": "{v1:identity:group}", "apps": []any{}}),
		access("a group's name", fm{"operation": "updateGroup", "groupId": "{v1:identity:group}", "name": "{word}"}),
		access("a group's end", fm{"operation": "archiveGroup", "groupId": "{v1:identity:group}"}),
		{what: "leaving a group", args: fm{"accountId": "{account}", "operation": "leave", "groupId": "{v1:identity:group}", "revision": "{revision}"}, about: groupsIn, page: "accountAccess"},
		access("an invitation", fm{"operation": "revokeInvitation", "invitationId": "{v1:identity:invitation}"}),
	},
	"accountConflictLeaveOut":   {{args: fm{"concept": audienceKind, "rowId": "{v1:campaigns:audience}", "conflict": "undetermined"}, about: []string{aMembers}}},
	"accountMoves":              {{what: "all"}, {what: "of one", args: fm{"accountId": "{account}"}, about: theAccounts}},
	"accountOwnerChangePreview": {{args: fm{"accountId": "{account}", "userId": "{member}"}, about: theAccounts}},
	"accountRows": {{what: "in no account", args: fm{"concept": "v1:campaigns:suppression"}},
		{what: "of one", args: fm{"accountId": "{account}", "concept": audienceKind}, about: theAccounts}},
	"accountRowsMove": {{what: "a store, to a client", args: moves(storeKind, "openclient"), about: []string{theOrgs, nobodys, aClosedClients}},
		{what: "a store, to the organization", args: moves(storeKind, "self"), about: []string{aClients, nobodys, aClosedClients}},
		{what: "a store, to a closed client", args: moves(storeKind, "closedclient"), about: []string{theOrgs, nobodys, aClients}},
		{what: "a file, to a client", args: moves(fileKind, "openclient"), about: []string{theirs, theirsUnplaced}},
		{what: "a file, to the organization", args: moves(fileKind, "self"), about: []string{theirsUnplaced}},
		{what: "an audience, to a client", args: moves(audienceKind, "openclient"), about: []string{theirs}}},
	"accountlessPlace":        {{args: fm{"userId": "stray", "accountId": "{account}", "role": "member"}}},
	"clientAccountsAll":       {{args: fm{"includeArchived": true}}},
	"clientAccountsBrowse":    {{args: fm{"includeArchived": true}}},
	"configureAccountDomains": {{args: fm{"accountId": "{account}", "domains": []any{"example.org"}, "defaultDomain": "example.org"}}},
	"createClientAccount":     {{args: fm{"accountId": "{word}", "name": "{word}"}}},
	"updateClientAccount":     {{args: fm{"accountId": "{account}", "notes": "{word}"}}, {what: "its name", args: fm{"accountId": "{account}", "name": "{word}"}}},

	// Brands.
	"brandKitCreate":        {{args: fm{"accountId": "{account}", "name": "{word}", "light": lightKit, "dark": darkKit, "offered": true}}},
	"brandKitUpdate":        {kit(fm{"name": "{word}", "light": lightKit, "dark": darkKit})},
	"brandKitSetPalette":    {kit(fm{"colors": []any{fm{"name": "Sea", "value": "#004488"}}})},
	"brandKitDelete":        {kit(nil)},
	"brandAssetUpload":      {kit(fm{"kind": "logo", "mode": "dark", "content": aLogo, "description": "Logo"})},
	"brandAssetDelete":      {kit(fm{"assetId": "{v1:branding:brandKit.asset}"})},
	"brandAssetRead":        {{args: fm{"accountId": "{account}", "kitId": "{v1:branding:brandKit}", "assetId": "{v1:branding:brandKit.asset}"}}},
	"brandKitSelectDefault": {{args: fm{"accountId": "{account}", "kitId": "{v1:branding:brandKit}", "expectedDefaultId": "{startingKit}"}}},
	"brandOutputRead":       {{args: fm{"accountId": "{account}", "kitId": "{v1:branding:brandKit}", "name": "android/legacy-144.png"}}},

	// Campaigns.
	"campaignConfigureNewsletter": {{args: fm{"siteId": "{v1:deployables:site}", "audienceId": "{v1:campaigns:audience}", "consentText": "Yes, write to me about {word}.", "enabled": true, "expectedRevision": "{v1:campaigns:newsletterBinding.at}"}}},
	"campaignCount": {{what: "people", args: fm{"of": "people", "audienceId": "{v1:campaigns:audience}"}}, {what: "subscribers", args: fm{"of": "subscribers", "audienceId": "{v1:campaigns:audience}"}},
		{what: "runs", args: fm{"of": "runs", "journeyId": "{v1:campaigns:journey}"}}, {what: "messages", args: fm{"of": "messages", "journeyId": "{v1:campaigns:journey}"}},
		{what: "engagement", args: fm{"of": "engagement", "journeyId": "{v1:campaigns:journey}", "kind": "opened"}}},
	"campaignPeople":     {{args: fm{"audienceId": "{v1:campaigns:audience}"}}, {what: "how many", args: fm{"audienceId": "{v1:campaigns:audience}", "countOnly": true}}},
	"campaignLinkKey":    {{}, {what: "a new one", args: fm{"rotate": true}}},
	"campaignMovePerson": {{args: fm{"siteId": "{v1:deployables:site}", "person": fm{"email": "{word}@example.test", "status": "subscribed", "joinedAt": earlier}}, about: ofSomebody}},
	"campaignSaveAudience": {{what: "a new one", args: fm{"audienceId": "{word}", "accountId": "{account}", "name": "{word}"}, about: theAccounts},
		{what: "one that is there", args: fm{"audienceId": "{v1:campaigns:audience}", "accountId": "{account}", "name": "{word}"}}},
	"campaignSaveJourney": {{what: "a new one", args: fm{"journeyId": "{word}", "accountId": "{account}", "name": "{word}", "trigger": aTrigger, "steps": aJourney}, about: inEach},
		{what: "one that is there", args: fm{"journeyId": "{v1:campaigns:journey}", "accountId": "{account}", "name": "{word}", "trigger": aTrigger, "steps": aJourney, "expectedRevision": "{v1:campaigns:journey.at}"}}},
	"campaignSaveSender": {{what: "a new one", args: fm{"senderIdentityId": "{word}", "accountId": "{account}", "address": "{word}@example.test", "fromName": "{word}"}, about: theAccounts},
		{what: "one that is there", args: fm{"senderIdentityId": "{v1:campaigns:senderIdentity}", "accountId": "{account}", "address": "{word}@example.test", "fromName": "{word}"}},
		{what: "one of no series", args: fm{"senderIdentityId": "{sender of no series}", "accountId": "{account}", "address": "{word}@example.test", "fromName": "{word}"}}},
	"campaignSaveTemplate": {{what: "a new one", args: fm{"templateId": "{word}", "accountId": "{account}", "name": "{word}", "content": aText, "expectedRevision": ""}, about: theAccounts},
		{what: "one that is there", args: fm{"templateId": "{v1:campaigns:template}", "accountId": "{account}", "name": "{word}", "content": aText, "expectedRevision": "{v1:campaigns:template.at}"}},
		{what: "one of no series", args: fm{"templateId": "{letter of no series}", "accountId": "{account}", "name": "{word}", "content": aText, "expectedRevision": "{letter of no series.at}"}},
		{what: "published", args: fm{"templateId": "{v1:campaigns:template}", "accountId": "{account}", "name": "{v1:campaigns:template.name}", "content": with(aText, fm{"subject": "{v1:campaigns:template.subject}"}), "action": "publish",
			"expectedRevision": "{v1:campaigns:template.at}"}}},
	"campaignSendNewsletter":   {{args: fm{"templateId": "{v1:campaigns:template}", "audienceId": "{v1:campaigns:audience}", "senderIdentityId": "{v1:campaigns:senderIdentity}"}}},
	"campaignSendingReadiness": {{args: fm{"accountId": "{account}", "senderIdentityId": "{v1:campaigns:senderIdentity}"}}},
	"campaignSetJourneyState": {{what: "on", args: journeyTo("activate", "v1:campaigns:journey")}, {what: "paused", args: journeyTo("pause", "automation that is on")},
		{what: "put away", args: journeyTo("archive", "v1:campaigns:journey")}},
	"campaignSetLinkHost": {{args: fm{"accountId": "{account}", "siteId": "{v1:deployables:site}", "hostname": "{v1:deployables:site.hostname}"}}},
	"campaignSubscribe": {{args: fm{"siteId": "{v1:deployables:site}", "storeId": "{v1:deployables:store}", "submissionId": "{word}", "email": "{word}@example.test",
		"consent": "yes", "consentRevision": "{v1:campaigns:newsletterBinding.at}"}}},
	"campaignTestEmail":           {{args: fm{"templateId": "{v1:campaigns:template}", "senderIdentityId": "{v1:campaigns:senderIdentity}", "to": "{word}@example.test"}}},
	"consentEventsBySubscriber":   {{args: fm{"emailDigest": "{v1:campaigns:consentEvent.emailDigest}"}}},
	"consentStatus":               {{args: fm{"emailDigest": "{v1:campaigns:consentEvent.emailDigest}"}}},
	"journeyEnrollmentsByStatus":  {{args: fm{"journeyId": "{v1:campaigns:journey}", "status": "failed"}}},
	"recipientInAudienceByDigest": {{args: fm{"audienceId": "{v1:campaigns:audience}", "emailDigest": "{v1:campaigns:recipient.emailDigest}"}}},
	"templateAtRevision":          {{args: fm{"templateId": "{v1:campaigns:template}", "revision": "{v1:campaigns:template.at}"}}},

	// The cluster, and what the language says of itself.
	"auditEventsBrowse":  {{args: fm{"search": "{v1:identity:auditEvent.action}"}}},
	"recentAuditEvents":  {{args: fm{"category": "{v1:identity:auditEvent.category}"}}},
	"nodesForDeployment": {{args: fm{"deploymentId": "{v1:cluster:node.deploymentId}"}}},
	"createNode":         {{args: fm{"id": "{word}", "nodeType": "bff"}}},
	"updateNodeHealth":   {{args: fm{"id": "{v1:cluster:node}", "health": "offline", "lastSeen": aTime}}},
	"contentId":          {{args: fm{"concept": audienceKind, "payload": anEntry}}},
	"previewInsert":      {{args: fm{"concept": audienceKind, "payload": anEntry}}},
	"validate":           {{args: fm{"concept": audienceKind, "payload": anEntry}}},
	"help":               {{args: fm{"name": "audiences"}}},
	"shapeHelp":          {{args: fm{"name": "audienceFull"}}},
	"conceptRowsSearch":  {{args: fm{"conceptId": audienceKind, "search": "held"}}},
	"commerceStatistics": {{args: fm{"accountId": "{account}", "siteId": "{v1:deployables:site}", "placement": "production", "period": "week"}}},

	// Websites.
	"bindSitePreviewStoreIfUnbound": {{args: fm{"siteId": "unbound{account}", "storeId": "{v1:deployables:store}"}, about: theAccounts}},
	"bindSiteStoreIfUnbound":        {{args: fm{"siteId": "unbound{account}", "storeId": "{v1:deployables:store}"}, about: theAccounts}},
	"createPackage":                 {{args: fm{"packageId": "{word}", "name": "{word}", "sourceKind": "repo", "repoUrl": aRepository, "repoRef": "main", "accountId": "{account}", "credentialId": "{own v1:pipelines:sourceCredential}"}}},
	"createSite":                    {{args: fm{"siteId": "{word}", "accountId": "{account}", "hostname": "{word}.example.test", "bundleRef": "blob://sites/{word}/first/"}}},
	"createStore":                   {{args: fm{"storeId": "{word}", "domain": "{word}.myshopify.com"}}},
	"customDomainAdd":               {{args: fm{"siteId": "{v1:deployables:site}", "hostname": "www.{word}.example"}}},
	"deployableHealth":              {visits("requests"), visits("visitors"), visits("history-visitors")},
	"packagePublishSiteVersion":     {{what: "promoted", args: publishes("promote", "third")}, {what: "live", args: publishes("activate", "second")}},
	"packageRegisterSource":         {{args: fm{"packageId": "{word}", "accountId": "{account}", "repoUrl": aRepository, "repoRef": "main", "credentialId": "{own v1:pipelines:sourceCredential}"}}},
	"packageSetAutoDeploy":          {{args: fm{"packageId": "{v1:deployables:package}", "autoDeploy": true}}},
	"promoteSiteCandidate":          {{args: fm{"siteId": "{v1:deployables:site}", "candidateRef": "blob://sites/{v1:deployables:site}/third/"}}},
	"publishedProductReviews":       {{args: fm{"siteId": "{v1:deployables:site}", "storeId": "{v1:deployables:store}", "productHandle": "item"}}},
	"revokeSitePreviewGrant":        {{args: fm{"grantId": "{v1:deployables:sitePreviewGrant}", "revokedAt": aTime}}},
	"setSiteCandidate":              {{args: fm{"siteId": "{v1:deployables:site}", "candidateRef": "blob://sites/{v1:deployables:site}/fourth/"}}},
	"shopifySandboxStoreEnsure":     {{args: fm{"siteId": "{v1:deployables:site}", "candidateRef": "blob://sites/{v1:deployables:site}/third/", "domain": "{store for trying.domain}"}, about: inEach}},
	"shopifySandboxTokenSet":        {{args: fm{"siteId": "{v1:deployables:site}", "candidateRef": "blob://sites/{v1:deployables:site}/third/", "expectedDomain": "{store for trying.domain}", "token": aToken}, about: inEach}},
	"shopifyStorefrontStoreEnsure":  {{args: fm{"siteId": "{v1:deployables:site}", "domain": "{v1:deployables:store.domain}"}}},
	"shopifyStorefrontTokenSet":     {{args: fm{"siteId": "{v1:deployables:site}", "token": aToken, "expectedDomain": "{v1:deployables:store.domain}"}}},
	"siteSettingsSet":               {{args: fm{"siteId": "{v1:deployables:site}", "settings": fm{"greeting": "new"}}}},
	"siteShopperFormsSet":           {{args: fm{"siteId": "{v1:deployables:site}", "shopperForms": false}}},
	"storeDetailsSet":               {{args: fm{"storeId": "{v1:deployables:store}", "isDevelopment": true}}},
	"siteStoreSettingsSet":          {{args: fm{"siteId": "{v1:deployables:site}", "storeSettings": fm{"{v1:deployables:store}": fm{"greeting": "new"}}}}},
	"siteByHostname":                {{args: fm{"hostname": "{v1:deployables:site.hostname}"}}},
	"siteSandboxAuthorizeBrowser":   {{args: fm{"siteId": "{alias}", "hostname": sites.SandboxPrefix + "{v1:deployables:site.hostname}", "challenge": aChallenge}}},
	"sitesBoundToStore":             {{args: fm{"storeIds": []any{"{v1:deployables:store}"}}}},
	"sitesInAccount":                {{args: fm{"accountId": "{account}", "after": ""}}},
	"updateSiteBundle":              {{args: fm{"siteId": "{v1:deployables:site}", "bundleRef": "blob://sites/{v1:deployables:site}/fourth/"}}},
	"updateSitePreviewBinding":      {{args: fm{"siteId": "{v1:deployables:site}", "storeId": "{v1:deployables:store}"}}},
	"updateSiteStoreBinding":        {{args: fm{"siteId": "{v1:deployables:site}", "storeId": "{v1:deployables:store}"}}},
	"updateSiteSandboxSettings":     {{args: fm{"siteId": "{v1:deployables:site}", "settings": fm{"greeting": "new"}}}},
	"updateSiteSettings":            {{args: fm{"siteId": "{v1:deployables:site}", "settings": fm{"greeting": "new"}}}},
	"updateSiteStoreSettings":       {{args: fm{"siteId": "{v1:deployables:site}", "storeSettings": fm{"{v1:deployables:store}": fm{"greeting": "new"}}}}},
	"updateSiteShopperForms":        {{args: fm{"siteId": "{v1:deployables:site}", "shopperForms": false}}},
	"updateSiteStatus": {{what: "off", args: fm{"siteId": "{v1:deployables:site}", "status": "disabled"}},
		{what: "on", args: fm{"siteId": "{website that is off}", "status": "live"}}},
	"updateStore": {{args: fm{"storeId": "{v1:deployables:store}", "isDevelopment": true}}},

	"deployablePlacement": {{what: "all", args: fm{"accountId": "{account}"}, about: theAccounts},
		{what: "one", args: placement(""), about: inEach},
		{what: "one: analyze", args: placement("analyze"), about: inEach, page: "deployablePlacement"},
		{what: "one: checkSource", args: placement("checkSource"), about: []string{theOrgOwners}, page: "deployablePlacement"},
		{what: "one: cancelAnalysis", args: placement("cancelAnalysis"), about: []string{theOrgOwners}, page: "deployablePlacement"},
		{what: "one: checkConnection", args: placement("checkConnection"), about: inEach, page: "deployablePlacement"},
		{what: "one: setConnection", args: placement("setConnection.0"), about: inEach, page: "deployablePlacement"},
		{what: "one whose connection has ended", args: with(placement(""), withoutConnection), about: inEach},
		{what: "one whose connection has ended: setConnection", args: with(placement("setConnection.0"), withoutConnection), about: inEach, page: "deployablePlacement"}},
	"deployableSection": pageOf(),
	"deployableChange":  changesOf(),
	"deployableSource":  {{args: fm{"accountId": "{account}"}, about: theAccounts}},

	// Email.
	"emailSetConnection":       {{args: fm{"endpoint": "https://" + liveACSHost, "accessKey": "{mailKey}"}}},
	"emailSetFeedbackReceiver": {{args: fm{"accountId": "{account}", "secret": strings.Repeat("s", 43), "subscription": "example", "topic": anArm}}},

	// Fleet.
	"fleetAsk":          {{what: "their own machines", args: fm{"request": aRequest("own")}}, {what: "any machine", args: fm{"request": aRequest("any")}}},
	"fleetLend":         {ofMachine(fm{"capability": "inference", "kind": "person", "who": "somemember"})},
	"fleetLendSays":     {ofMachine(fm{"capability": "inference", "kind": "person", "who": "somemember"})},
	"fleetManageRevoke": {ofMachine(nil)},
	"fleetModelUse":     {{args: fm{"size": "medium", "model": aModel, "chosen": true}}},
	"fleetAnswer":       {{args: fm{"ticket": "{request}"}}},
	"fleetCancel":       {{args: fm{"ticket": "{request}"}}},
	"fleetPause":        {ofMachine(fm{"paused": true})},
	"fleetPrivate":      {ofMachine(nil)},
	"fleetRemove":       {ofMachine(nil)},
	"fleetRemoveSays":   {ofMachine(nil)},
	"fleetRename":       {ofMachine(fm{"name": "{word}"})},
	"fleetRevoke":       {ofMachine(nil)},
	"fleetShare":        {ofMachine(fm{"share": fm{"everyone": true}})},
	"fleetUnlend":       {ofMachine(fm{"capability": "inference", "kind": "everyone"})},
	"fleetSettings":     {{what: "reading them"}, {what: "changing them", args: fm{"limits": fm{}}}},

	// Who is who.
	"accountTokenById":              {{args: fm{"identityId": "{token of an account}"}}},
	"accountTokensForAccount":       {{args: fm{"accountId": "{v1:identity:account}"}}},
	"archiveAccount":                {{args: fm{"accountId": "{own v1:identity:account}"}}},
	"updateAccount":                 {{args: fm{"accountId": "{own v1:identity:account}", "description": "{word}"}}},
	"accountById":                   {{args: fm{"accountId": "{v1:identity:account}"}}},
	"createAccount":                 {{args: fm{"accountId": "{word}", "name": "{word}"}}},
	"auditEventsByTarget":           {{args: fm{"targetId": "{person}"}}},
	"accessRequestById":             {{args: fm{"requestId": "{v1:identity:accessRequest}"}}},
	"configureSelfAccount":          {{args: fm{"name": "{word}", "ownerUserId": "{person}"}}},
	"createPATIdentity":             {{args: fm{"identityId": "{word}", "userId": "{person}", "label": "{word}", "keyHash": "{word}"}}},
	"createUser":                    {{args: fm{"userId": "{word}", "displayName": "{word}", "primaryEmail": "{word}@example.test", "roleIds": aRole}}, {what: "a developer", args: fm{"userId": "{word}", "displayName": "{word}", "primaryEmail": "{word}@example.test", "role": "developer", "roleIds": aRole}}},
	"groupCreate":                   {{args: fm{"name": "{word}", "accountId": "{account}"}}},
	"groupMemberAdd":                {{args: fm{"groupId": "{v1:identity:group}", "userId": "{member}"}}},
	"groupMemberRemove":             {{args: fm{"groupId": "{v1:identity:group}", "userId": "{somebodyInIt}"}}},
	"groupUpdate":                   {{args: fm{"groupId": "{v1:identity:group}", "name": "{word}"}}},
	"groupEnsureOperatorMembership": {{args: fm{"userId": "{person}"}}},
	"patIdentityById":               {{args: fm{"identityId": "{v1:identity:identity}"}}},
	"personInvite":                  {{args: fm{"email": "{word}@example.test", "role": "member", "accountId": "{account}", "roleIds": aRole}}},
	"personInviteCheck":             {{args: fm{"email": "{word}@example.test", "role": "member", "accountId": "{account}", "roleIds": aRole}}},
	"transferRowOwnership":          {{args: fm{"fromUserId": "{person}", "toUserId": "{another}", "concept": audienceKind, "rowId": "{v1:campaigns:audience}"}}},
	"setMyAvatar":                   {{args: fm{"avatar": "data:image/png;base64,iVBORw0KGgo="}}},
	"cancelUserDeletion":            {{args: fm{"userId": "leaver"}}},

	// Screens.
	"interfaceAppearanceRead":  {ofAccount(nil)},
	"interfaceAppearanceSet":   {ofAccount(fm{"look": "paper", "draw": "plain"})},
	"interfaceDefaultSelect":   {screen(fm{"versionId": aScreen})},
	"interfaceOwnChoiceClear":  {screen(nil)},
	"interfaceOwnChoiceSet":    {screen(fm{"versionId": aScreen})},
	"interfaceVersionGenerate": {screen(fm{"count": 1})},
	"interfaceVersionList":     {screen(nil)},
	"interfaceVersionVote":     {screen(fm{"versionId": aScreen, "value": "like"})},
	"interfaceViewRead":        {screen(nil)},
	"interfaceLookRead":        {ofAccount(nil)},
	"interfaceLookSet":         {ofAccount(fm{"look": "tidy"})},
	"interfaceLookSnooze":      {ofAccount(nil)},
	"interfaceLookPreview":     {ofAccount(fm{"action": "draw", "revision": "", "look": "tidy", "kit": "", "density": "compact"})},
	"interfaceLookSaveWelcome": {ofAccount(fm{"look": "tidy", "kit": "", "density": "compact", "mode": "light", "taste": `{"v":1}`, "picks": "[]"})},

	// People.
	"peopleCallOff":          {{args: fm{"id": "{v1:identity:invitation}"}}},
	"peopleGroupAdd":         {{args: fm{"id": "{v1:identity:group}", "person": "{colleague}"}}},
	"peopleGroupAddSays":     {{args: fm{"id": "{v1:identity:group}", "person": "{colleague}"}}},
	"peopleGroupArchive":     {{args: fm{"id": "{v1:identity:group}"}}},
	"peopleGroupArchiveSays": {{args: fm{"id": "{v1:identity:group}"}}},
	"peopleGroupRemove":      {{args: fm{"id": "{v1:identity:group}", "person": "{somebodyInIt}"}}},
	"peopleGroupRename":      {{args: fm{"id": "{v1:identity:group}", "name": "{word}"}}},
	"peopleGroupRenameSays":  {{args: fm{"id": "{v1:identity:group}", "name": "{word}"}}},
	"peopleInvite":           {{args: fm{"email": "{word}@example.test", "role": "member"}}, {what: "a developer", args: fm{"email": "{word}@example.test", "role": "developer"}}},
	"peopleInviteSays":       {{args: fm{"email": "{word}@example.test", "role": "member"}}, {what: "a developer", args: fm{"email": "{word}@example.test", "role": "developer"}}},
	"peopleSetRole":          {{args: fm{"id": "{person}", "role": "viewer"}}, {what: "a developer", args: fm{"id": "somemember", "role": "developer"}}},
	"peopleSetRoleSays":      {{args: fm{"id": "{person}", "role": "viewer"}}, {what: "a developer", args: fm{"id": "somemember", "role": "developer"}}},

	// The roles of the team.
	"teamInvite":                   {{args: fm{"email": "{word}@example.test", "roles": "shipped-marketing"}}},
	"teamInviteSays":               {{args: fm{"email": "{word}@example.test", "roles": "shipped-marketing"}}},
	"teamPerson":                   {{args: fm{"id": "{person}"}}},
	"teamPersonPermissionsCheck":   {{args: fm{"id": "{person}", "permissions": []any{"campaigns/see"}}}, {what: "money", args: fm{"id": "{person}", "permissions": []any{"commerce/sales"}}}},
	"teamPersonPermissionsSet":     {{args: fm{"id": "{person}", "permissions": []any{"campaigns/see"}}, page: "teamPersonPermissionsCheck"}, {what: "money", args: fm{"id": "{person}", "permissions": []any{"commerce/sales"}}, page: "teamPersonPermissionsCheck"}},
	"teamPersonRolesCheck":         {{args: fm{"id": "{person}", "roles": aRole}}},
	"teamPersonRolesSet":           {{args: fm{"id": "{person}", "roles": aRole}, page: "teamPersonRolesCheck"}},
	"teamRoleCheck":                {{args: with(aNewRole, fm{"change": "save"})}},
	"teamRoleSave":                 {{what: "a new one", args: aNewRole}, {what: "one that comes with the program", args: with(aNewRole, fm{"id": "shipped-marketing"}), page: "teamRoleCheck", reads: fm{"change": "save"}}},
	"teamRoleReset":                {{args: fm{"id": "shipped-marketing"}, page: "teamRoleCheck", reads: fm{"change": "reset"}}},
	"teamRoleDelete":               {{args: fm{"id": "{v1:rbac:permissionSet}"}, page: "teamRoleCheck", reads: fm{"change": "delete"}}},
	"teamPersonPermissionsSetSays": {{args: fm{"id": "{person}", "permissions": []any{"campaigns/see"}}, page: "teamPersonPermissionsCheck"}, {what: "money", args: fm{"id": "{person}", "permissions": []any{"commerce/sales"}}, page: "teamPersonPermissionsCheck"}},
	"teamPersonRolesSetSays":       {{args: fm{"id": "{person}", "roles": aRole}, page: "teamPersonRolesCheck"}},
	"teamRoleSaveSays":             {{what: "a new one", args: aNewRole}, {what: "one that comes with the program", args: with(aNewRole, fm{"id": "shipped-marketing"}), page: "teamRoleCheck", reads: fm{"change": "save"}}},
	"teamRoleResetSays":            {{args: fm{"id": "shipped-marketing"}, page: "teamRoleCheck", reads: fm{"change": "reset"}}},
	"teamRoleDeleteSays":           {{args: fm{"id": "{v1:rbac:permissionSet}"}, page: "teamRoleCheck", reads: fm{"change": "delete"}}},
	"teamRemoveCheck":              {{args: fm{"id": "{person}"}}},
	"teamRemove":                   {{args: fm{"id": "{person}"}, page: "teamRemoveCheck"}},
	"teamRemoveSays":               {{args: fm{"id": "{person}"}, page: "teamRemoveCheck"}},
	"teamKeep":                     {{args: fm{"people": []any{"{person}"}}}},
	"teamKeepSays":                 {{args: fm{"people": []any{"{person}"}}}},
	"teamBringBack":                {{args: fm{"id": "{person}", "roles": aRole}, page: "teamRemoveCheck"}},
	"teamBringBackSays":            {{args: fm{"id": "{person}", "roles": aRole}, page: "teamRemoveCheck"}},
	"teamErasingGoOn":              {{args: fm{"since": "2026-01-01T00:00:00Z"}}},
	"erasingGoOn":                  {{args: fm{"since": "2026-01-01T00:00:00Z"}}},

	// Sources, the platform and rights.
	"sourceCredentialCreate":       {{args: fm{"label": "{word}", "host": "github.com", "token": "test-only-source-token"}}},
	"closedChunkCompaction":        {{args: fm{"dryRun": true}}},
	"conceptRetentionSweep":        {{args: fm{"dryRun": true}}},
	"globalVariables":              {{args: fm{"names": []any{"{v1:platform:globalVariable.name}"}}}},
	"globalVariable":               {{args: fm{"name": "{v1:platform:globalVariable.name}"}}},
	"inboundRequestByDedupeKey":    {{args: fm{"source": "{v1:platform:inboundRequest.source}", "dedupeKey": "{v1:platform:inboundRequest.dedupeKey}"}}},
	"inboundRequestById":           {{args: fm{"requestId": "{v1:platform:inboundRequest}"}}},
	"inboundRequestsByStatus":      {{args: fm{"status": "failed"}}},
	"inboundRequestsHeld":          {{args: fm{"source": "{request that is held.source}", "reason": "{request that is held.lastError}"}}},
	"outboundRequestsByStatus":     {{args: fm{"status": "sent"}}},
	"setGlobalSecret":              {{args: aSecret}},
	"setPartitionSecret":           {{args: aSecret}},
	"setGlobalVariable":            {{args: fm{"id": "{word}", "name": "{word}", "value": "{word}"}}},
	"setPartitionVariable":         {{args: fm{"id": "{word}", "name": "{word}", "value": "{word}"}}},
	"stageOutboundRequest":         {{args: fm{"requestId": "{word}", "medium": "webhook", "target": "https://example.test/", "body": "{}"}}},
	"updateOutboundRequestStatus":  {{args: fm{"requestId": "{v1:platform:outboundRequest}", "status": "sent"}}},
	"capabilitiesForResourceType":  {{args: fm{"resourceType": "app:campaigns"}}},
	"capabilitiesForRole":          {{args: fm{"roleSlug": "viewer"}}},
	"capabilityGrant":              {{args: fm{"roleSlug": "developer", "verb": "read", "resourceType": "app:campaigns"}}},
	"personPermissionsCheck":       {{args: fm{"userId": "{person}", "permissions": []any{"campaigns/see"}}}, {what: "money", args: fm{"userId": "{person}", "permissions": []any{"commerce/sales"}}}},
	"personPermissionsSet":         {{args: fm{"userId": "{person}", "permissions": []any{"campaigns/see"}}, page: "personPermissionsCheck"}, {what: "money", args: fm{"userId": "{person}", "permissions": []any{"commerce/sales"}}, page: "personPermissionsCheck"}},
	"personRolesCheck":             {{args: fm{"userId": "{person}", "roleIds": aRole}}},
	"personRolesSet":               {{args: fm{"userId": "{person}", "roleIds": aRole}, page: "personRolesCheck"}},
	"personRemoveCheck":            {{args: fm{"userId": "{person}"}}},
	"personRemove":                 {{args: fm{"userId": "{person}"}, page: "personRemoveCheck"}},
	"personBringBack":              {{args: fm{"userId": "{person}", "roleIds": aRole}, page: "personRemoveCheck"}},
	"peopleKeep":                   {{args: fm{"userIds": []any{"{person}"}}}},
	"roleCheck":                    {{args: with(aNewRole, fm{"change": "save"})}},
	"roleSave":                     {{what: "a new one", args: aNewRole}, {what: "one that comes with the program", args: with(aNewRole, fm{"roleId": "shipped-marketing"}), page: "roleCheck", reads: fm{"change": "save"}}},
	"roleReset":                    {{args: fm{"roleId": "shipped-marketing"}, page: "roleCheck", reads: fm{"change": "reset"}}},
	"roleDelete":                   {{args: fm{"roleId": "{v1:rbac:permissionSet}"}, page: "roleCheck", reads: fm{"change": "delete"}}},
	"roleBySlug":                   {{args: fm{"slug": "viewer"}}},
	"effectiveAccessForSubject":    {{args: fm{"subjectKind": "user", "subjectId": "{person}"}, about: themAndThree}},
	"grantById":                    {{args: fm{"grantId": "{v1:rbac:grant}"}}},
	"grantRevoke":                  {{args: fm{"grantId": "{v1:rbac:grant}"}}},
	"grantSet":                     {{what: "a right given", args: grants("allow")}, {what: "a right denied", args: grants("deny")}},
	"personInvitationCallOff":      {{args: fm{"invitationId": "{v1:identity:invitation}"}, about: []string{theOrgs, aClients, aClosedClients}}},
	"revokeUserSession":            {{args: fm{"sessionId": "{v1:identity:authSession}"}, about: themAndThree}},
	"setUserDisplayName":           {{args: fm{"userId": "{person}", "displayName": "{word}"}, about: themAndThree}},
	"grantsForResource":            {{args: fm{"resourceType": "{v1:rbac:grant.resourceType}"}}},
	"grantsForSubject":             {{args: fm{"subjectKind": "user", "subjectId": "{person}"}, about: themAndThree}},
	"governanceCanCreatePrincipal": {{args: fm{"newRoleSlug": "developer"}}},
	"governanceCanManagePrincipal": {{args: fm{"targetUserId": "{person}", "targetRoleSlug": "{role}", "verb": "update"}}},
	"rbacCanCreatePrincipal":       {{args: fm{"actorRank": 300, "newRank": 100}}},
	"rbacGovernPrincipal":          {{args: fm{"targetUserId": "{person}", "actorRank": 300, "targetRank": 100, "verb": "update"}}},
	"authCheckPermission":          {{args: fm{"role": "admin"}}},
	"roleCreate":                   {{args: fm{"slug": "{word}", "name": "{word}", "rank": 15, "grants": []any{fm{"verb": "read", "resource": "data"}}}}},
	"roleDeactivate":               {{what: "one below a Viewer", args: fm{"slug": "helper"}}, {what: "one above an Admin", args: fm{"slug": "foreman"}}},
	"roleUpdate":                   {{what: "one below a Viewer", args: fm{"slug": "helper", "name": "{word}"}}, {what: "one above an Admin", args: fm{"slug": "foreman", "name": "{word}"}}},

	// Wholesale and work.
	"wholesaleRecordDecision": {{what: "yes", args: fm{"applicationId": "{v1:wholesale:application}", "transition": "approve"}},
		{what: "no", args: fm{"applicationId": "{v1:wholesale:application}", "transition": "reject"}}},
	"applicationsForStore":            {{args: fm{"storeId": "{v1:wholesale:application.storeId}"}}},
	"applicationNoticesForStore":      {{args: fm{"storeId": "{v1:wholesale:applicationNotice.storeId}"}}},
	"wholesaleRevealApplicationField": {{args: fm{"applicationId": "{v1:wholesale:application}", "field": "taxId"}}},
	"wholesaleSetSettings":            {{args: fm{"storeId": "{v1:deployables:store}", "siteId": "{v1:deployables:site}", "applicationsOpen": true}, about: ofSomebody}},
	"wholesaleSetTeam":                {{args: fm{"storeId": "{v1:deployables:store}", "email": "{word}@example.test", "senderId": "{v1:campaigns:senderIdentity}"}}},
	"wholesaleSubmitApplication": {{args: fm{"storeId": "{v1:deployables:store}", "siteId": "{v1:deployables:site}", "submissionId": "{word}", "companyName": "{word}", "applicantName": "{word}",
		"applicantEmail": "{word}@example.test", "accountId": accountKind + ":{account}"}, about: ofSomebody}},
	"wholesaleUpdateProgram": {{args: fm{"accountId": accountKind + ":{account}", "siteId": "{v1:deployables:site}", "storeId": "{v1:deployables:store}", "operation": "enableFollowUp", "programRevision": "{programRevision}"}}},
	"workOne":                {{args: fm{"id": "{v1:work:workGoal}"}}},
}

// inAnApp are the records for which an app offers something, by its name and its own word for
// them.
var inAnApp = map[string]string{
	"branding kit": "v1:branding:brandKit", "commerce website": siteKind, "deployables website": siteKind, "fleet machine": aMachine, "work work": "v1:work:workGoal",
	"campaigns audience": audienceKind, "campaigns sender": "v1:campaigns:senderIdentity", "campaigns journey": "v1:campaigns:journey", "campaigns template": "v1:campaigns:template",
	"people person": "person", "people group": groupKind, "people invitation": "v1:identity:invitation",
	"wholesale store": storeKind, "wholesale application": "v1:wholesale:application",
}

// earlier is a time that is over.
const earlier = "2026-01-01T00:00:00Z"

var (
	lightKit = fm{"background": "#ffffff", "text": "#111111", "accent": "#004488", "onAccent": "#ffffff"}
	darkKit  = fm{"background": "#111111", "text": "#ffffff", "accent": "#bbddff", "onAccent": "#111111"}
	aTrigger = fm{"kind": "joined", "audienceId": "{v1:campaigns:audience}"}
	aText    = fm{"subject": "{word}", "textBody": aLetter["textBody"], "htmlBody": aLetter["htmlBody"]}
	aSecret  = fm{"id": "{word}", "name": "{word}", "encryptedValue": "{word}", "fingerprint": "{word}"}
)

const (
	aLogo      = "PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAxMCAxMCI+PHJlY3Qgd2lkdGg9IjEwIiBoZWlnaHQ9IjEwIiBmaWxsPSIjMDA0NDg4Ii8+PC9zdmc+"
	aToken     = "0123456789abcdef0123456789abcdef"
	aChallenge = "00000000000000000000000000000000000000000000000000000000000000aa"
	anArm      = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/example/providers/Microsoft.Communication/CommunicationServices/example"
	aScreen    = "{screen}"
)

// A part of a website's page, one of what it lists, and what can be done there.
type part struct {
	section, one string
	off          bool // whether the website is
	about        []string
	does         []does
}

// does is one thing that a page does, with what it needs beside.
type does struct {
	operation string
	args      fm
}

// partsOfAPage are the parts of a website's page. Some are only of use on a website that is in
// another state than most: of the Instance Owner's the source is put away, the Organization
// Owner's waits for a new version, and a Member's had an older one.
var partsOfAPage = []part{
	{section: "release", does: []does{{"pause", nil}, {"promote", nil}, {"recoverSandbox", nil}}},
	{section: "release", off: true, does: []does{{"resume", nil}}},
	{section: "settings", does: []does{{"configure", aSetting}, {"configureTest", aSetting}, {"close", nil}}},
	{section: "settings", off: true, does: []does{{"open", nil}}},
	{section: "stores"},
	{section: "domains", about: []string{theirs, aDevelopers, theOrgs, aClients, aClosedClients}, does: []does{{"addDomain", fm{"entry": "www.{word}.example"}}, {"remove.{v1:deployables:customDomain}", nil}}},
	{section: "source", does: []does{{"analyze", nil}, {"automation", nil}}},
	{section: "history"},
	{section: "history", one: "{v1:deployables:packageDeployment}"},
	{section: "history", one: "{v1:deployables:packageDeployment}", about: []string{aMembers}, does: []does{{"restore", nil}, {"recoverBuild", nil}}},
	{section: "history", one: "{v1:deployables:packageDeployment}", about: []string{theOrgOwners}, does: []does{{"cancelAnalysis", nil}}},
	{section: "tracking", does: []does{{"checkSource", nil}, {"archiveSource", nil}}},
	{section: "tracking", about: []string{theInstOwners}, does: []does{{"restoreSource", nil}}},
	{section: "sourceConnection", does: []does{{"checkConnection", nil}, {"setConnection.0", nil}}},
	{section: "buildSettings"},
	{section: "siteAccess"},
	{section: "reviews"},
	{section: "reviews", one: "{review published}", does: []does{{"removeReview.unrelated", nil}, {"escalate", nil}, {"eraseReviewer", nil}}},
	{section: "reviewWork"},
	{section: "reviewWork", one: "{review waiting}", does: []does{{"publishReview", nil}, {"declineReview.unrelated", nil}, {"askToFix.unrelated", nil}, {"escalate", nil}}},
	{section: "reviewLog"},
	{section: "waitingReviews"},
	{section: "publishedReviews"},
	{section: "declinedReviews"},
	{section: "removedReviews"},
	{section: "reviewFollowup"},
	{section: "reviewFollowup", one: "{review declined}", does: []does{{"resolveFollowup", nil}}},
	{section: "reviewSettings", does: []does{{"exportReviews", nil}, {"hideReviews", nil}}},
	{section: "reviewPolicy", does: []does{{"setApprover", fm{"entry": "{owner}"}}, {"showReviews", nil}, {"startInvitations", fm{"entry": "21 ask news"}}, {"stopInvitations", nil}}},
	{section: "applications"},
	{section: "applications", one: "{v1:wholesale:application}", does: []does{{"approve", nil}, {"reject", nil}}},
	{section: "applications", one: "{application that is approved}", does: []does{{"revoke", nil}, {"grantVerified", nil}, {"prepareGrant", nil}}},
	{section: "wholesaleWork"},
	{section: "accessPending"},
	{section: "accessFailed"},
	{section: "wholesale", does: []does{{"close", nil}, {"enableFollowUp", nil}, {"publishTerms", aTerm}, {"publishMapPolicy", aTerm}, {"publishPriceSheet", aTerm}}},
}

// aRole is what somebody is to have who is given a role, and aNewRole one that nobody has yet.
var (
	aRole    = []any{"shipped-marketing"}
	aNewRole = fm{"name": "{word}", "permissions": []any{"campaigns/see"}}
)

var (
	aSetting = fm{"field": "greeting", "entry": "hello"}
	aTerm    = fm{"versionKey": "one", "documentKey": strings.Repeat("a", 64)}
)

// pageOf asks for each part of a website's page.
func pageOf() (out []ask) {
	for _, part := range partsOfAPage {
		out = append(out, ask{what: part.name(), args: part.args(), about: part.whose()})
	}
	return append(out, ask{what: "siteAccess, where it has a closed part", args: aClosedPart}, ask{what: "siteAccess, one closed part", args: with(aClosedPart, fm{"selection": "gate-reports"})},
		ask{what: "siteAccess, one pass", args: with(aClosedPart, fm{"selection": "{pass}"})})
}

// aClosedPart is where the page of the desk's website says who gets into the part of it that is
// closed, with the pass that somebody has for it.
var aClosedPart = fm{"accountId": "self", "siteId": "desk", "section": "siteAccess"}

// changesOf asks for each thing that such a page does.
func changesOf() (out []ask) {
	for _, part := range partsOfAPage {
		for _, one := range part.does {
			name, _, _ := strings.Cut(one.operation, ".")
			out = append(out, ask{what: part.name() + ": " + name, args: with(part.args(), one.args, fm{"operation": one.operation, "revision": "{revision}"}), about: slices.DeleteFunc(slices.Clone(part.whose()), func(sort string) bool {
				return sort == theirs && part.section != "sourceConnection" || sort == aClosedPersons
			}), page: "deployableSection"})
		}
	}
	for _, operation := range []string{"bind", "bindTest"} {
		out = append(out, ask{what: "stores: " + operation, page: "deployableSection", about: []string{theOrgs, aClients},
			args: fm{"accountId": "{account}", "siteId": "unbound{account}", "section": "stores", "operation": operation, "entry": "{v1:deployables:store}", "revision": "{revision}"}})
	}
	for _, one := range []struct {
		selection string
		does
	}{
		{"gate-reports", does{"issueAccess", fm{"passDigestKey": siteaccess.Digest("another"), "passSubjectKey": "somebody", "passLabelKey": "somebody", "passMinutesKey": "60"}}},
		{"gate-reports", does{"issueGuest", fm{"lifetimeKey": "60"}}},
		{"{pass}", does{"accessExpiry", fm{"lifetimeKey": "60"}}},
		{"{pass}", does{"rotateAccess", fm{"passDigestKey": siteaccess.Digest("a third")}}},
		{"{pass}", does{"revokeAccess", nil}},
	} {
		out = append(out, ask{what: "siteAccess: " + one.operation, page: "deployableSection", args: with(aClosedPart, one.args, fm{"selection": one.selection, "operation": one.operation, "revision": "{revision}"})})
	}
	return out
}

func (p part) name() string {
	if p.off {
		return p.section + " when it is off"
	}
	if p.one != "" {
		_, state, _ := strings.Cut(strings.Trim(p.one, "{}"), " that is ") // or that of any
		return strings.TrimSpace(p.section + ", one " + state)
	}
	return p.section
}

func (p part) args() fm {
	out := fm{"accountId": "{account}", "siteId": "{v1:deployables:site}", "section": p.section}
	if p.off {
		out["siteId"] = "{website that is off}"
	}
	if p.one != "" {
		out["selection"] = p.one
	}
	return out
}

func (p part) whose() []string {
	if p.about != nil {
		return p.about
	}
	return inEach
}

// with is what all of these say together.
func with(all ...fm) fm {
	out := fm{}
	for _, one := range all {
		maps.Copy(out, one)
	}
	return out
}

func access(what string, args fm) ask {
	args["accountId"], args["revision"] = "{account}", "{revision}"
	return ask{what: what, args: args, about: theAccounts, page: "accountAccess"}
}

func moves(kind, to string) fm {
	return fm{"rows": []any{fm{"concept": kind, "id": "{" + kind + "}"}}, "toAccountId": to}
}

// withoutConnection is a source that can no longer be read with the connection it has.
var withoutConnection = fm{"selection": "{source without a connection}"}

// placement is a source that has no website yet, or something done with it.
func placement(operation string) fm {
	out := fm{"accountId": "{account}", "selection": "{v1:deployables:package}"}
	if operation != "" {
		out["operation"], out["revision"] = operation, "{revision}"
	}
	return out
}

func kit(args fm) ask {
	return ask{args: with(fm{"accountId": "{account}", "kitId": "{v1:branding:brandKit}", "expectedRevision": "{v1:branding:brandKit.revision}"}, args)}
}

func journeyTo(action, journey string) fm {
	return fm{"journeyId": "{" + journey + "}", "action": action, "expectedRevision": "{" + journey + ".at}"}
}

// visits is what a website's page tells of its visitors.
func visits(metric string) ask {
	return ask{what: metric, args: fm{"accountId": "{account}", "siteId": "{v1:deployables:site}", "metric": metric}}
}

func publishes(action, version string) fm {
	return fm{"packageId": "{v1:deployables:package}", "deployable": "{v1:deployables:site.packageDeployableName}", "siteId": "{v1:deployables:site}", "action": action,
		"candidateRef": "blob://sites/{v1:deployables:site}/" + version + "/"}
}

func grants(effect string) fm {
	return fm{"subjectKind": "user", "subjectId": "{person}", "verb": "read", "resourceType": "app:campaigns", "effect": effect}
}

func ofMachine(args fm) ask {
	return ask{args: with(fm{"id": "{machine}"}, args)}
}

func aRequest(machines string) fm {
	return fm{"purpose": "example", "reference": "{word}", "messages": []any{fm{"role": "user", "text": "Hello"}}, "schema": fm{"type": "object", "additionalProperties": false, "required": []any{"edit"}, "properties": fm{"edit": fm{"type": "string"}}}, "size": "small", "machines": machines, "answerWithin": 5}
}

// ofAccount is how the screens of an account look, and screen one of them.
func ofAccount(args fm) ask {
	return ask{args: with(fm{"accountId": "{account}"}, args), about: theAccounts, by: ofOneRole}
}

func screen(args fm) ask { return ofAccount(with(fm{"screen": "os/home"}, args)) }

// asksOf are the ways in which a call is asked.
func (w *answering) asksOf(fn *memql.Function) (of []ask) {
	if of := asked[fn.Name]; of != nil {
		return of
	}
	if fn.Name == "appForMe" {
		for _, app := range inOrder(w.apps) {
			of = append(of, ask{what: app, args: fm{"app": app}})
			for _, record := range w.apps[app] {
				of = append(of, ask{what: app + ", for one " + record, args: fm{"app": app, "recordType": record, "recordId": "{" + inAnApp[app+" "+record] + "}"}})
			}
		}
		return of
	}
	return []ask{{args: required(fn)}}
}

// required are the arguments that a call cannot do without.
func required(fn *memql.Function) fm {
	out := fm{}
	add := func(name, kind string, values []any) {
		switch {
		case len(values) > 0:
			out[name] = values[0]
		case stands[name] != "":
			out[name] = stands[name]
		case strings.HasPrefix(kind, "bool"):
			out[name] = true
		case strings.HasPrefix(kind, "int"), kind == "number":
			out[name] = 1
		case kind == "datetime":
			out[name] = aTime
		case strings.HasPrefix(kind, "[]"), kind == "array":
			out[name] = []any{}
		case kind == "object":
			out[name] = fm{}
		default:
			out[name] = "{word}"
		}
	}
	if fn.BuiltinArgs != nil {
		for _, f := range fn.BuiltinArgs.Fields {
			var values []any
			for _, v := range f.Enum {
				values = append(values, v)
			}
			if !f.Optional {
				add(f.Name, string(f.Type), values)
			}
		}
	} else if fn.ArgsSchema != nil {
		for _, f := range fn.ArgsSchema.Fields {
			if !f.Optional {
				add(f.Name, fmt.Sprint(f.Type), nil)
			}
		}
	}
	return out
}

// aboutWhom says whose a call is asked about: everybody whose the thing can be that its
// arguments name. Nobody is asked about themselves twice.
func (w *answering) aboutWhom(one ask) []string {
	text, _ := json.Marshal(one.args)
	can := w.whoseItCanBe(one, string(text))
	out := slices.DeleteFunc(slices.Clone(can), notHereToday)
	if len(out) == 0 && len(can) > 0 {
		out = []string{theOrgs}
	}
	if strings.Contains(string(text), "{person}") {
		out = slices.DeleteFunc(slices.Clone(out), func(sort string) bool {
			p := w.people[sort]
			return p != nil && sort != theirs && sort != theirsUnplaced && p.id == w.people[theirs].id
		})
	}
	return out
}

func (w *answering) whoseItCanBe(one ask, args string) []string {
	if one.about != nil {
		return one.about
	}
	account, person := false, false
	for _, found := range placeholder.FindAllStringSubmatch(args, -1) {
		switch found[1] {
		case "account", "member":
			account = true
		case "person":
			person = true
		default:
			var out []string
			for _, sort := range sortsHere() {
				if of := w.records[found[1]][sort]; of != nil && of.whose == sort {
					out = append(out, sort)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	switch {
	case person:
		return slices.DeleteFunc(slices.Clone(sortsHere()), func(sort string) bool { return sort == theirsUnplaced || nobodysIn(w.accountOf(sort)) == sort })
	case account:
		return theAccounts
	}
	return []string{""}
}

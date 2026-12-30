package discovery

import "strings"

type route struct{ audience, via, reason, through string }

// Reviewed exclusions document how an operation is reached. The table does
// not grant access. A new declaration cannot inherit a rule from its spelling.
var routes = func() map[string]route {
	result := map[string]route{}
	add := func(domain, audience, via, reason, names string) {
		for _, op := range strings.Fields(names) {
			key := domain + "/" + op
			if _, exists := result[key]; exists {
				panic("duplicate discovery review: " + key)
			}
			result[key] = route{audience: audience, via: via, reason: reason}
		}
	}
	const protected = "dedicated handler required"
	const backing = "backing operation"
	const restricted = "restricted workflow"
	project := func(domain, audience, via, through, names string) {
		add(domain, audience, via, "authorized projection", names)
		for _, op := range strings.Fields(names) {
			key := domain + "/" + op
			r := result[key]
			r.through = through
			result[key] = r
		}
	}
	add("branding", "brand manager", "kit editor", protected, "brandKitCreate brandKitUpdate brandKitSetPalette")
	add("branding", "brand manager", "validated asset upload and deletion", protected, "brandAssetUpload brandAssetDelete")
	add("branding", "kit reader", "revision-bound chunk reader", protected, "brandAssetRead brandOutputRead")

	add("campaigns", "newsletter manager", "site, consent and audience setup", restricted, "campaignConfigureNewsletter campaignSetLinkHost")
	add("campaigns", "instance owner", "individual migration with dry run", protected, "campaignMovePerson")
	add("campaigns", "journey manager", "selected failed enrollments", restricted, "campaignRetryEnrollments")
	add("campaigns", "journey manager", "validated trigger and step editor", protected, "campaignSaveJourney")
	add("campaigns", "delivery worker", "authorized send roster", backing, "audienceRosterForSend")
	add("campaigns", "consent reviewer", "subscriber-specific consent history", protected, "consentEventsBySubscriber consentStatus")
	add("campaigns", "subscription handler", "consent lookup by the ID a sign-up, link page or migration derives", protected, "newsletterConsentById")
	add("campaigns", "newsletter manager", "site-bound newsletter settings", restricted, "newsletterForSite")
	add("campaigns", "subscription handler", "verified signup or recipient lookup", protected, "newsletterSignupById recipientById recipientInAudienceByDigest")
	project("campaigns", "sender reader", "senders in the current organization", "senderIdentitiesForAccount", "senderIdentities")
	project("campaigns", "template reader", "template summaries in the current organization", "templatesForAccount", "templates")
	add("campaigns", "subscription handler", "the template revision a verified view link names; no revision picker exists yet", restricted, "templateAtRevision")
	add("campaigns", "journey manager", "protected enrollment roster", restricted, "journeyEnrollmentsByStatus")
	add("campaigns", "newsletter manager", "one email sent once to a list after a look, set by os-deploy", restricted, "campaignSendNewsletter campaignTestEmail")
	add("campaigns", "campaigns reader", "an organization's newsletters and what became of its emails, shown by os-deploy", restricted, "newsletters")
	add("campaigns", "campaigns reader", "counts that campaignCount asks for whoever reads campaigns", backing, "audienceRosterSize audienceSubscriberCount journeyEnrollmentCounts deliveryCounts newsletterEngagementCounts")
	add("campaigns", "campaigns reader", "a list's people and where each stands, shown by os-deploy", restricted, "campaignPeople")
	add("campaigns", "newsletter manager", "one person added to a list by hand, who still confirms, set by os-deploy", restricted, "campaignAddPerson")

	project("deployables", "site reader", "active account inventory", "deployableInventory", "sitesInAccount")
	project("deployables", "site reader", "selected site and its package", "deployableDetails", "siteById packageById")
	project("deployables", "site reader", "source and history in the selected package", "deployableSection", "packageDeploymentById packageDeployments")
	project("deployables", "site reader", "domain status for the selected site", "deployableSection", "customDomainsForSite")
	project("deployables", "store manager", "bound stores with matching account", "deployableSection", "storeById")
	project("deployables", "domain manager", "domains: add or remove the selected binding", "deployableChange", "customDomainAdd removeCustomDomain customDomainRemove")
	project("deployables", "release manager", "release: promote, pause or resume", "deployableChange", "packagePublishSiteVersion updateSiteStatus")
	project("deployables", "release manager", "release: archive a website and bring it back", "deployableChange", "siteArchive siteRestore")
	project("deployables", "release manager", "source analysis, build confirmation and version restoration", "deployableChange", "packageDeploy updateSiteBundle")
	project("deployables", "source owner", "source automation with repository permission", "deployableChange", "packageSetAutoDeploy")
	project("deployables", "settings manager", "settings with separate production and sandbox checks", "deployableChange", "updateSiteSandboxSettings updateSiteSettings updateSiteShopperForms siteSettingsSet siteShopperFormsSet")
	project("deployables", "store manager", "production and sandbox store selection", "deployableChange", "updateSitePreviewBinding updateSiteStoreBinding")
	project("deployables", "store manager", "filtered store selector", "deployableSection", "storeChoices")
	add("deployables", "domain manager", "protected domain verification instructions", protected, "customDomainDNSGuidance")
	add("deployables", "domain service", "verified host and site lookup", backing, "customDomainById")
	add("deployables", "publication service", "publish or stage a package through the publisher", backing, "promoteSiteCandidate setSiteCandidate sitesForPackage")
	add("deployables", "source service", "package auto-deploy policy write", backing, "setPackageAutoDeploy")
	add("deployables", "store service", "store resolution and existing binding checks", backing, "sitesBoundToStore storeByDomain")
	add("deployables", "store operator", "first binding during production or sandbox setup", protected, "bindSitePreviewStoreIfUnbound bindSiteStoreIfUnbound")
	add("deployables", "store operator", "replace the full set of per-store overrides", protected, "updateSiteStoreSettings siteStoreSettingsSet")
	add("deployables", "store manager", "store provisioning and credential binding", protected, "shopifySandboxStoreEnsure shopifyStorefrontStoreEnsure createStore updateStore storeDetailsSet shopifySandboxTokenSet shopifyStorefrontTokenSet")
	add("deployables", "placement manager", "account-scoped placement and private recovery review", protected, "deployablePlacement")
	add("deployables", "repository manager", "account source review with caller-scoped connections", protected, "deployableSource")
	add("deployables", "operator", "source registration", restricted, "createPackage")
	add("deployables", "signed-in API caller", "direct site creation; placement stages sites with stagePackageSite", restricted, "createSite")
	add("deployables", "deployment service", "hostname resolution and repository polling", backing, "siteByHostname packagesTrackingRepos")
	add("deployables", "preview member", "private sandbox exchange", protected, "sitePreviewOpen siteSandboxAuthorizeBrowser")
	add("deployables", "preview grant holder", "ending a sandbox grant early by direct API call; grants expire and nothing here calls it", restricted, "revokeSitePreviewGrant")
	add("deployables", "buyer with a private link", "storefront draft and reviewed submission", "storefront only", "reviewsDraftFromLink reviewsSubmitFromLink")
	add("deployables", "public visitor", "published reviews for a bound product", "storefront only", "publishedProductReviews")
	add("deployables", "reconciler", "domain or build reconciliation", "automation only", "customDomainReconcile packageReconcileDeployedVersion")

	add("fleet", "application", "SDK ticket lifecycle with private request and result", backing, "fleetAsk fleetAnswer fleetCancel")
	add("fleet", "machine owner", "one-use device pairing", protected, "fleetPairCode")
	add("fleet", "machine owner with lending grant", "all of a machine's sharing at once, by a direct call; fleetLend and fleetUnlend change one share", backing, "fleetShare")
	add("fleet", "machine owner", "the end of all of a machine's sharing, by a direct call; fleetUnlend takes back one share", backing, "fleetPrivate")
	add("fleet", "machine owner or fleet manager", "removal by a direct call, as Fleet's guide has it; fleetRemove is the task", backing, "fleetRevoke fleetManageRevoke")
	add("fleet", "machine owner or fleet manager", "the words a person approves with their passkey; the change is fleetLend or fleetRemove", backing, "fleetLendSays fleetRemoveSays")

	add("identity", "signed-in person", "their own list of customers", restricted, "accounts accountById createAccount archiveAccount updateAccount")
	add("identity", "account token issuer", "scoped token management", protected, "accountTokenById accountTokensForAccount createAccountTokenIdentity revokeAccountTokenIdentity")
	add("identity", "instance owner", "audit search with redaction and subject checks", protected, "auditEventsBrowse auditEventsByActor auditEventsByTarget recentAuditEvents")
	add("identity", "instance owner, and a Manager where places decide", "everybody's sign-ins, with the network address for the owner alone", protected, "recentAuthActivity")
	add("identity", "signed-in person", "activity view with network, token and detail redaction", protected, "authActivityForSelf")
	add("identity", "signed-in person", "verified profile image upload", protected, "setMyAvatar")
	add("identity", "signed-in person of any role", "deletion of their own account with cooldown, refused to the last owner and to the owner of a client account", protected, "scheduleMyAccountDeletion cancelMyScheduledDeletion")
	add("identity", "signed-in person", "credential ceremony", protected, "createPasskeyIdentity createBadgeIdentity revokeBadgeIdentity revokeAuthSession")
	add("identity", "signed-in person", "own access token, its text shown once", protected, "createPATIdentity revokePATIdentity")
	add("identity", "authenticated device owner", "device authorization confirmation", protected, "approveDeviceCode denyDeviceCode")
	add("identity", "security operator", "session, token and badge controls", restricted, "badgeIdentitiesForUser cancelUserDeletion patIdentitiesForUser patIdentityById revokeUserSession sessionsForSubjectAdmin")
	add("identity", "security operator", "machine credentials", protected, "nodeTokenIdentitiesAdmin")
	add("identity", "account administrator", "membership and group policy", restricted, "groupById groupsAll groupsBrowse groupsForAccount groupsForUser membersOfGroup groupArchive groupCreate groupMemberAdd groupMemberRemove groupPeople groupUpdate transferRowOwnership")
	add("identity", "directory administrator", "principal directory and governed edits", restricted, "setUserDisplayName createUser searchUsers userById userCount userDisplayById")
	add("identity", "access administrator", "invitation, enrolment link and request review", restricted, "accessRequestById invitationById pendingAccessRequests pendingEnrolmentLinks pendingUserInvitations")
	add("identity", "manager of an account's people", "one invitation made, asked about or called off as whoever asks, its link in no answer; People has the tasks", restricted, "personInvite personInviteCheck personInvitationCallOff")
	add("identity", "applicant", "public request with abuse controls", protected, "createAccessRequest")
	add("identity", "instance administrator", "cluster configuration", restricted, "clusterSettingsCurrent")
	add("identity", "instance administrator", "registered sign-in clients and the origins each is allowed", restricted, "registeredOAuthClients")
	add("identity", "instance owner, and a Manager where places decide", "switch for authored automations", restricted, "setAuthoredAutomationsEnabled")
	add("identity", "identity service", "authorization and sign-in protocol", backing, "authCodeByCodeHash authSessionByPreviousRefreshTokenHash authSessionByRefreshTokenHash authSessionByTokenHash badgeByKeyHash deviceCodeByDeviceCodeHash deviceCodeByUserCodeHash enrolmentTokenByHash magicLinkRequestByTokenHash oAuthClientByClientId oAuthClientCORSGrants oidcIdentityBySubject passkeyByCredentialId patIdentityByKeyHash userInvitationByTokenHash")
	add("identity", "identity service", "issuance, assertion, consumption and rotation", backing, "createAuthCode createAuthSession createDeviceCode createEnrolmentToken createIdentity createMagicLinkRequest createUserOnFirstLogin consumeAuthCode consumeEnrolmentToken consumeMagicLinkRequest recordPasskeyAssertion redeemDeviceCode revokeEnrolmentToken rotateAuthSession updateIdentity")
	add("identity", "identity service", "bootstrap, accounting and security events", backing, "bumpPATLastUsedAt createAuditEvent createClusterSettings stampNodeTokenBootstrap touchBadgeLastUsed touchDeviceCodePoll configureSelfAccount groupEnsureOperatorMembership")
	add("identity", "account automation", "the groups of an account, which begin and end with it", backing, "groupArchiveForAccount groupEnsureForAccount")
	add("identity", "maintenance worker", "expiry, retention and scheduled removal", backing, "expiredAuditEvents expiredConsumedAuthCodes expiredMagicLinkRequests expiredPendingAccessRequests deleteUserHard expireAccessRequest")

	add("interface", "signed-in person", "welcome, suggestion and cancellation flow", protected, "interfaceLookPreview interfaceLookSaveWelcome")
	add("interface", "screen renderer", "resolved view for an authorized screen", backing, "interfaceViewRead")
	add("pipelines", "repository manager", "checked source and secret references", protected, "packageRegisterSource sourceCredentialRevoke")
	add("pipelines", "credential service", "sourceCredentialRevoke", backing, "revokeSourceCredential")
	add("pipelines", "scheduler", "upstream checks", "automation only", "packagePollUpstream")
	add("people", "manager of a company's people", "the words of a change that its person approves", backing, "peopleSetRoleSays peopleGroupAddSays peopleGroupRenameSays peopleGroupArchiveSays peopleInviteSays")

	add("people", "manager of the team where places decide", "the words of what its person approves: an invitation, a role that is changed, what somebody may do, a removal, and who stays or comes back", backing, "teamInviteSays teamRoleSaveSays teamRoleResetSays teamRoleDeleteSays teamPersonRolesSetSays teamPersonPermissionsSetSays teamRemoveSays teamKeepSays teamBringBackSays")
	add("people", "instance owner", "erasing goes on after a look at who was removed, in the Owner's own session, since it cannot be undone", protected, "teamErasingGoOn")

	add("work", "account owner", "everybody's work in the account, by a direct call; where places decide, for the Owner and the Manager and without the words", "for whoever answers for the account, not for an assistant", "workAccount")
	add("wholesale", "intake operator", "store intake and sealed form editor", protected, "wholesaleSetSettings")
	project("wholesale", "authorized merchant", "application detail and decision history", "deployableSection", "applicationById applicationDecisionById")
	project("wholesale", "authorized merchant", "versioned policy or staff evidence through the reviewed form", "deployableChange", "wholesaleUpdateProgram")
	project("wholesale", "authorized merchant", "one permitted transition on the selected application", "deployableChange", "wholesaleRecordDecision")
	add("wholesale", "authorized reviewer", "audited single-field disclosure", protected, "wholesaleRevealApplicationField")
	add("wholesale", "intake operator", "where a store's team is told of new applications, set by os-deploy", restricted, "wholesaleSetTeam")
	add("wholesale", "intake operator or authorized merchant", "where a store's team is told of new applications, shown by os-deploy", restricted, "wholesaleTeamById")
	add("wholesale", "authorized merchant", "what became of the emails to a store's team, shown by os-deploy", restricted, "applicationNoticeById applicationNoticesForStore")
	add("wholesale", "scheduler", "emails to the stores' teams", "automation only", "wholesaleNotifyTeam")
	add("wholesale", "intake operator or authorized merchant", "what a store's applicants and buyers are written with, chosen and shown by os-deploy", restricted, "wholesaleSetEmails wholesaleEmailsById")
	add("wholesale", "authorized merchant", "the emails to a store's applicants and buyers, sent again and shown by os-deploy", restricted, "wholesaleSendEmail applicantEmailsByIds")
	add("wholesale", "scheduler", "emails to the stores' applicants and buyers", "automation only", "wholesaleMailApplicants")
	add("wholesale", "scheduler", "the checks of buyers' access that a store's worker makes", "automation only", "wholesaleSyncAccess")
	add("campaigns", "instance owner, or whoever has the permission where places decide", "protected link signing key management", protected, "campaignLinkKey")
	add("pipelines", "repository manager", "personal source credentials", protected, "sourceCredentialCreate")
	add("email", "instance owner, or whoever has the permission where places decide", "protected mail connection and delivery report receiver", protected, "emailSetConnection emailSetFeedbackReceiver emailClearFeedbackReceiver")
	return result
}()

func gap(domain, op, reason string) Gap {
	g := Gap{Domain: domain, Operation: op, Reason: reason, Audience: "developer", Via: "review required"}
	switch reason {
	case "internal or disabled", "internal logic":
		g.Audience = "service"
		g.Via = "internal"
	case "discovery infrastructure":
		g.Audience = "verified person or authorized developer"
		g.Via = "discovery"
	case "storefront only":
		g.Audience = "public visitor"
		g.Via = "bound storefront"
	case "automation only":
		g.Audience = "worker"
		g.Via = "automation"

	}
	if r, ok := routes[domain+"/"+op]; ok && (reason == "unreviewed task" || reason == "no declared app capability" || reason == "dedicated handler required") {
		g.Boundary = contextual[domain+"/"+op]
		g.Audience, g.Via, g.Reason, g.Through = r.audience, r.via, r.reason, r.through
	}
	return g
}

// Contextual operations require proof from another flow. Never advertise
// them as free-standing actions, including to the installation owner.
var contextual = map[string]string{
	"campaigns/campaignAddPerson":               "audience.people",
	"campaigns/campaignPeople":                  "audience.people",
	"campaigns/campaignSendNewsletter":          "newsletters.send",
	"campaigns/campaignTestEmail":               "newsletters.send",
	"campaigns/consentEventsBySubscriber":       "subscriber.consentHistory",
	"campaigns/consentStatus":                   "subscriber.consentHistory",
	"campaigns/newsletters":                     "newsletters.results",
	"campaigns/newsletterConsentById":           "subscriber.consentRecord",
	"campaigns/newsletterSignupById":            "subscriber.verifiedSignup",
	"campaigns/recipientById":                   "subscriber.verifiedRecipient",
	"campaigns/recipientInAudienceByDigest":     "subscriber.verifiedRecipient",
	"deployables/bindSitePreviewStoreIfUnbound": "provisioning.sandboxBinding",
	"deployables/bindSiteStoreIfUnbound":        "provisioning.productionBinding",
	"deployables/deployablePlacement":           "provisioning.placementReview",
	"deployables/createPackage":                 "provisioning.registerSource",
	"deployables/createSite":                    "provisioning.createSite",
	"deployables/createStore":                   "provisioning.createStore",
	"deployables/updateStore":                   "provisioning.storeCredentials",
	"deployables/storeDetailsSet":               "provisioning.storeDetails",
	"deployables/revokeSitePreviewGrant":        "preview.grantEnd",
	"deployables/siteSandboxAuthorizeBrowser":   "preview.browserExchange",
	"identity/accountTokenById":                 "ownedAccount.tokens",
	"identity/accountTokensForAccount":          "ownedAccount.tokens",
	"identity/createAccountTokenIdentity":       "ownedAccount.issueToken",
	"identity/revokeAccountTokenIdentity":       "ownedAccount.revokeToken",
	"identity/approveDeviceCode":                "device.confirmation",
	"identity/denyDeviceCode":                   "device.confirmation",
	"identity/createAccessRequest":              "public.requestAccess",
	"identity/groupCreate":                      "groups.create",
	"identity/groupArchive":                     "groups.manage",
	"identity/groupUpdate":                      "groups.manage",
	"identity/groupMemberAdd":                   "groups.members",
	"identity/groupMemberRemove":                "groups.members",
	"identity/groupPeople":                      "groups.members",
	"identity/transferRowOwnership":             "directory.transfer",
	"identity/personInvite":                     "people.invite",
	"identity/personInviteCheck":                "people.invite",
	"identity/personInvitationCallOff":          "people.callOff",
	"wholesale/wholesaleSetTeam":                "intake.team",
	"wholesale/wholesaleTeamById":               "intake.team",
	"wholesale/applicationNoticeById":           "applications.notices",
	"wholesale/applicationNoticesForStore":      "applications.notices",
	"wholesale/wholesaleSetEmails":              "intake.emails",
	"wholesale/wholesaleEmailsById":             "intake.emails",
	"wholesale/wholesaleSendEmail":              "applications.emails",
	"wholesale/applicantEmailsByIds":            "applications.emails",
}

package discovery

import "strings"

type route struct{ audience, via, reason string }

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
			result[key] = route{audience, via, reason}
		}
	}
	const protected = "dedicated handler required"
	const backing = "backing operation"
	const restricted = "restricted workflow"
	const multiple = "action-specific review required"
	const projected = "authorized projection"
	add("branding", "brand manager", "kit editor", protected, "brandKitCreate brandKitUpdate brandKitSetPalette")
	add("branding", "brand manager", "validated asset upload and deletion", protected, "brandAssetUpload brandAssetDelete")
	add("branding", "kit reader", "revision-bound chunk reader", protected, "brandAssetRead brandOutputRead")

	add("campaigns", "newsletter manager", "site, consent and audience setup", restricted, "campaignConfigureNewsletter campaignSetLinkHost")
	add("campaigns", "instance owner", "individual migration with dry run", protected, "campaignMovePerson")
	add("campaigns", "journey manager", "selected failed enrollments", restricted, "campaignRetryEnrollments")
	add("campaigns", "journey manager", "validated trigger and step editor", protected, "campaignSaveJourney")
	add("campaigns", "template manager", "revision-checked draft, publication and archive", multiple, "campaignSaveTemplate")
	add("campaigns", "delivery worker", "authorized send roster", backing, "audienceRosterForSend")
	add("campaigns", "consent reviewer", "subscriber-specific consent history", protected, "consentEventsBySubscriber consentStatus newsletterConsentById")
	add("campaigns", "newsletter manager", "site-bound newsletter settings", restricted, "newsletterForSite")
	add("campaigns", "subscription handler", "verified signup or recipient lookup", protected, "newsletterSignupById recipientById recipientInAudienceByDigest")
	add("campaigns", "sender reader", "senderIdentitiesForAccount", projected, "senderIdentities")
	add("campaigns", "template reader", "account-filtered template summaries and revision picker", restricted, "templates templateAtRevision templateById")
	add("campaigns", "journey manager", "protected enrollment roster", restricted, "journeyEnrollmentsByStatus")

	add("deployables", "domain manager", "domains section", projected, "customDomainAdd customDomainDNSGuidance removeCustomDomain customDomainById customDomainsForSite")
	add("deployables", "release manager", "release, build settings and history sections", projected, "packageDeploy packagePublishSiteVersion packageSetAutoDeploy promoteSiteCandidate setPackageAutoDeploy setSiteCandidate updateSiteBundle updateSiteStatus")
	add("deployables", "settings manager", "settings section with revision and public key checks", projected, "updateSiteSandboxSettings updateSiteSettings updateSiteShopperForms")
	add("deployables", "store manager", "store selection with separate placement grants", projected, "bindSitePreviewStoreIfUnbound bindSiteStoreIfUnbound updateSitePreviewBinding updateSiteStoreBinding updateSiteStoreSettings storeChoices")
	add("deployables", "store manager", "store provisioning and credential binding", protected, "shopifySandboxStoreEnsure shopifyStorefrontStoreEnsure createStore updateStore")
	add("deployables", "site reader", "inventory and selected website sections", projected, "siteById sitesInAccount sitesForPackage sitesBoundToStore packageById packageDeploymentById packageDeployments")
	add("deployables", "store reader", "filtered store selector", projected, "storeByDomain storeById")
	add("deployables", "operator", "site provisioning and source registration", restricted, "createPackage createSite")
	add("deployables", "deployment service", "hostname resolution and repository polling", backing, "siteByHostname packagesTrackingRepos")
	add("deployables", "preview member", "private sandbox exchange", protected, "sitePreviewOpen revokeSitePreviewGrant siteSandboxAuthorizeBrowser")
	add("deployables", "public visitor", "published reviews for a bound product", "storefront only", "publishedProductReviews")
	add("deployables", "reconciler", "domain or build reconciliation", "automation only", "customDomainReconcile packageReconcileDeployedVersion")

	add("fleet", "inference caller", "ticket lifecycle with private request and result", protected, "fleetAsk fleetAnswer fleetCancel")
	add("fleet", "machine owner", "one-use device pairing", protected, "fleetPairCode")
	add("fleet", "machine owner with lending grant", "verified sharing recipients", protected, "fleetShare")
	add("fleet", "fleet manager", "model assignments and limits", multiple, "fleetSettings")

	add("identity", "account operator", "account administration and group lifecycle", restricted, "accounts accountById createAccount archiveAccount updateAccount groupArchiveForAccount groupEnsureForAccount configureSelfAccount")
	add("identity", "account token issuer", "scoped token management", protected, "accountTokenById accountTokensForAccount createAccountTokenIdentity revokeAccountTokenIdentity")
	add("identity", "security operator", "audit search with redaction and subject checks", protected, "auditEventsBrowse auditEventsByActor auditEventsByTarget recentAuditEvents recentAuthActivity sessionsForSubjectAdmin")
	add("identity", "signed-in person", "activity view with network, token and detail redaction", protected, "authActivityForSelf")
	add("identity", "signed-in person", "verified profile image upload", protected, "setMyAvatar")
	add("identity", "signed-in person", "verified data export or deletion with cooldown", protected, "bumpUserDataExport scheduleAccountDeletion cancelScheduledDeletion")
	add("identity", "signed-in person", "credential ceremony and last sign-in method checks", protected, "createPasskeyIdentity revokePasskeyIdentity renamePasskeyIdentity createPATIdentity revokePATIdentity createBadgeIdentity revokeBadgeIdentity revokeAuthSession")
	add("identity", "authenticated device owner", "device authorization confirmation", protected, "approveDeviceCode denyDeviceCode")
	add("identity", "security operator", "session and revocation controls", restricted, "bumpUserRevocationEpoch patIdentitiesForUser patIdentityById")
	add("identity", "security operator", "machine credentials", protected, "nodeTokenIdentitiesAdmin createNodeTokenIdentity revokeNodeTokenIdentity")
	add("identity", "account administrator", "membership and group policy", restricted, "groupById groupsAll groupsBrowse groupsForAccount groupsForUser membersOfGroup groupArchive groupCreate groupMemberAdd groupMemberRemove groupPeople groupUpdate transferRowOwnership")
	add("identity", "directory administrator", "principal directory and governed edits", restricted, "setUserDisplayName createUser searchUsers userById userCount userDisplayById")
	add("identity", "access administrator", "invitation and request review", restricted, "accessRequestById invitationById pendingAccessRequests pendingUserInvitations")
	add("identity", "applicant", "public request with abuse controls", protected, "createAccessRequest")
	add("identity", "instance administrator", "cluster configuration and app registration", restricted, "clusterSettingsCurrent updateClusterSettings setAuthoredAutomationsEnabled createOAuthClient")
	add("identity", "identity service", "authorization and sign-in protocol", backing, "authCodeByCodeHash authSessionByPreviousRefreshTokenHash authSessionByRefreshTokenHash authSessionByTokenHash badgeByKeyHash deviceCodeByDeviceCodeHash deviceCodeByUserCodeHash enrolmentTokenByHash magicLinkRequestByTokenHash oAuthClientByClientId oAuthClientCORSGrants oidcIdentityBySubject passkeyByCredentialId patIdentityByKeyHash userInvitationByTokenHash")
	add("identity", "identity service", "issuance, assertion, consumption and rotation", backing, "createAuthCode createAuthSession createDeviceCode createEnrolmentToken createIdentity createMagicLinkRequest createUserOnFirstLogin consumeAuthCode consumeEnrolmentToken consumeMagicLinkRequest recordPasskeyAssertion redeemDeviceCode revokeEnrolmentToken rotateAuthSession updateIdentity")
	add("identity", "identity service", "bootstrap, accounting and security events", backing, "bumpPATLastUsedAt createAuditEvent createClusterSettings stampNodeTokenBootstrap touchBadgeLastUsed touchDeviceCodePoll groupEnsureOperatorMembership")
	add("identity", "maintenance worker", "expiry, retention and scheduled removal", backing, "expiredAuditEvents expiredConsumedAuthCodes expiredMagicLinkRequests expiredPendingAccessRequests deleteUserHard expireAccessRequest")

	add("interface", "signed-in person", "welcome, suggestion and cancellation flow", protected, "interfaceLookPreview interfaceLookSaveWelcome")
	add("interface", "screen renderer", "resolved view for an authorized screen", backing, "interfaceViewRead")
	add("pipelines", "repository manager", "checked source and secret references", protected, "packageRegisterSource sourceCredentialRevoke")
	add("pipelines", "credential service", "sourceCredentialRevoke", backing, "revokeSourceCredential")
	add("pipelines", "scheduler", "upstream checks", "automation only", "packagePollUpstream")
	add("wholesale", "intake operator", "store intake and sealed form editor", protected, "wholesaleSetSettings")
	add("wholesale", "authorized merchant", "applications section and decision history", projected, "applicationById applicationDecisionById wholesaleRecordDecision")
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
	case "dedicated handler required":
		g.Audience = "authorized operator"
		g.Via = "protected settings"
	}
	if r, ok := routes[domain+"/"+op]; ok && (reason == "unreviewed task" || reason == "no declared app capability" || reason == "dedicated handler required") {
		g.Audience, g.Via, g.Reason = r.audience, r.via, r.reason
	}
	return g
}

//go:build live

package live

// ticks_live_test.go -- what a tick opens, on an instance where places decide. For each
// permission that the team can be given there is a member who has it, with what it needs, and
// nothing else. They get through each call of that permission. A member with every other tick of
// the team does not, nor does one with nothing ticked. A Manager gets through but for money.
//
// The calls stand in enough, by hand. How each is asked, and about which records, is what
// answers_live_test.go has for the same call, and so are the stand-ins for GitHub, the mail
// service and the stores.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/fleet/queue"
	"github.com/uptrace/bun/driver/pgdriver"
)

// use is one use of a call, as answers.txt names it, and whose record it is asked about.
type use struct{ text, whose string }

func about(whose string, texts ...string) (out []use) {
	for _, text := range texts {
		out = append(out, use{text, whose})
	}
	return out
}

// archives is a statement that archives a website. No call does that, and the right is asked
// where the record is written.
const archives = "a website is archived"

// enough are the calls that each permission is enough for. Where two stand together, the call
// takes both. Not here are the mutations of a website and of a store that state no right of their
// own, which are the Owner's, and what everybody does with a record of their own.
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
		"campaignTestEmail", "campaignSendNewsletter"),
	"campaigns/set-up": append(about(theOrgs, "campaignSaveSender, a new one"),
		about(aDevelopers, "campaignSaveSender, one that is there", "campaignSetLinkHost", "campaignConfigureNewsletter", "campaignMovePerson")...),

	"commerce/sales": about(aDevelopers, "commerceStatistics"),

	"deployables/see": append(about(theOrgs, "deployableInventory", "sitesInAccount"),
		about(aDevelopers, "deployableHealth, requests", "deployableHealth, visitors", "deployableHealth, history-visitors",
			"deployableSection, release", "deployableSection, source", "deployableSection, history", "deployableSection, history, one",
			"packageById", "packageDeployments", "packageDeploymentById", "packagesTrackingRepos", "siteById", "siteByHostname", "sitesForPackage", "sitesBoundToStore")...),
	"deployables/build": slices.Concat(about(aDevelopers, "packageDeploy", "sitePreviewOpen", "siteSandboxAuthorizeBrowser", "setSiteCandidate", "updateSiteSandboxSettings", "revokeSitePreviewGrant",
		"deployableChange, release: recoverSandbox", "deployableChange, settings: configureTest", "deployableChange, source: analyze"),
		about(aMembers, "deployableChange, history, one: recoverBuild"), about(theOrgOwners, "deployableChange, history, one: cancelAnalysis")),
	"deployables/publish": append(about(aDevelopers, "packagePublishSiteVersion, promoted", "packagePublishSiteVersion, live", "promoteSiteCandidate", "updateSiteStatus, off", "updateSiteStatus, on",
		"deployableChange, release: pause", "deployableChange, release: promote", "deployableChange, release when it is off: resume",
		"deployableChange, settings: configure", "deployableChange, settings: close", "deployableChange, settings when it is off: open"),
		about(aMembers, "deployableChange, history, one: restore")...),
	"deployables/domains": append(about(aDevelopers, "customDomainAdd", "deployableChange, domains: addDomain"),
		about(theOrgs, "customDomainDNSGuidance", "removeCustomDomain", "customDomainsForSite", "customDomainById", "deployableChange, domains: remove")...),
	"deployables/access": about("", "deployableSection, siteAccess, one closed part", "deployableSection, siteAccess, one pass", "deployableChange, siteAccess: issueAccess",
		"deployableChange, siteAccess: issueGuest", "deployableChange, siteAccess: accessExpiry", "deployableChange, siteAccess: rotateAccess", "deployableChange, siteAccess: revokeAccess"),
	"deployables/store": append(about(theOrgs, "storeById", "storeByDomain", "storeChoices", "shopifyStorefrontStoreEnsure", "shopifyStorefrontTokenSet",
		"bindSiteStoreIfUnbound", "bindSitePreviewStoreIfUnbound", "deployableChange, stores: bind", "deployableChange, stores: bindTest"),
		about(aDevelopers, "shopifySandboxStoreEnsure", "shopifySandboxTokenSet", "updateSiteStoreBinding", "updateSitePreviewBinding")...),
	"deployables/archive": about(aDevelopers, archives),

	// What is there to place, and placing it.
	"deployables/build + pipelines/connect": append(about(theOrgs, "deployableSource"), about(aDevelopers, "deployablePlacement, one: analyze")...),

	"reviews/decide": about(aDevelopers, "deployableSection, reviews", "deployableSection, reviewWork", "deployableSection, waitingReviews", "deployableSection, publishedReviews",
		"deployableSection, declinedReviews", "deployableSection, removedReviews", "deployableSection, reviewFollowup",
		"deployableChange, reviews, one: removeReview", "deployableChange, reviews, one: escalate", "deployableChange, reviewWork, one: publishReview",
		"deployableChange, reviewWork, one: declineReview", "deployableChange, reviewWork, one: askToFix", "deployableChange, reviewWork, one: escalate",
		"deployableChange, reviewFollowup, one: resolveFollowup", "deployableChange, reviewSettings: hideReviews"),

	"wholesale/see": about(aDevelopers, "applicationById", "applicationsForStore", "wholesaleSettingsById", "wholesaleTeamById", "applicationDecisionById",
		"applicationNoticesForStore", "applicationNoticeById"),
	"wholesale/decide": about(aDevelopers, "wholesaleRecordDecision, yes", "wholesaleRecordDecision, no", "wholesaleUpdateProgram",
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
	"pipelines/connect": slices.Concat(about("", "sourceCredentialCreate"), about(theirs, "sourceCredentialRevoke"), about(theOrgs, "createPackage", "packageRegisterSource"),
		about(aDevelopers, "setPackageAutoDeploy", "packageSetAutoDeploy", "deployableChange, source: automation", "deployableChange, tracking: checkSource",
			"deployableChange, tracking: archiveSource", "deployableChange, sourceConnection: setConnection"),
		about(theInstOwners, "deployableChange, tracking: restoreSource")),

	"settings/automations": about("", "automationGraph"),
}

// notYet are the calls that a permission is not yet enough for, by whom of the two who have it
// is refused: the member, the Manager or both. One that works has to go from here.
var notYet = map[string]map[string][]string{
	"branding/change": {
		"both": {"brandKitCreate", "brandKitUpdate", "brandKitSetPalette", "brandKitSelectDefault",
			"brandKitDelete", "brandAssetUpload", "brandAssetDelete", "interfaceAppearanceSet",
			"interfaceVersionGenerate", "interfaceDefaultSelect"},
	},
	"branding/see": {
		"both": {"brandKitList", "brandKitResolve", "brandAssetRead", "brandOutputList",
			"brandOutputRead"},
	},
	"campaigns/see": {
		"both": {"campaignSendingReadiness"},
	},
	"campaigns/set-up": {
		"both":   {"campaignMovePerson"},
		"member": {"campaignSetLinkHost", "campaignConfigureNewsletter"},
	},
	"commerce/sales": {
		"member": {"commerceStatistics"},
	},
	"deployables/access": {
		"both": {"deployableSection, siteAccess, one closed part", "deployableSection, siteAccess, one pass", "deployableChange, siteAccess: issueAccess", "deployableChange, siteAccess: issueGuest",
			"deployableChange, siteAccess: accessExpiry", "deployableChange, siteAccess: rotateAccess", "deployableChange, siteAccess: revokeAccess"},
	},
	"deployables/archive": {
		"both": {"a website is archived"},
	},
	"deployables/build": {
		"both": {"sitePreviewOpen", "siteSandboxAuthorizeBrowser", "revokeSitePreviewGrant", "deployableChange, release: recoverSandbox",
			"deployableChange, history, one: recoverBuild", "deployableChange, history, one: cancelAnalysis"},
	},
	"deployables/build + pipelines/connect": {
		"both": {"deployableSource", "deployablePlacement, one: analyze"},
	},
	"deployables/domains": {
		"both": {"customDomainDNSGuidance", "removeCustomDomain", "customDomainsForSite", "customDomainById",
			"deployableChange, domains: remove"},
	},
	"deployables/publish": {
		"both": {"deployableChange, settings: configure", "deployableChange, settings: close", "deployableChange, settings when it is off: open", "deployableChange, history, one: restore"},
	},
	"deployables/see": {
		"both": {"deployableHealth, history-visitors"},
	},
	"deployables/store": {
		"both": {"shopifyStorefrontStoreEnsure", "shopifyStorefrontTokenSet", "shopifySandboxStoreEnsure", "shopifySandboxTokenSet"},
		"member": {"storeById", "storeByDomain", "storeChoices", "bindSiteStoreIfUnbound",
			"bindSitePreviewStoreIfUnbound", "deployableChange, stores: bind", "deployableChange, stores: bindTest", "updateSitePreviewBinding"},
	},
	"fleet/lend": {
		"member": {"fleetRecipients", "fleetLend", "fleetLendSays"},
	},
	"pipelines/connect": {
		"both": {"createPackage", "packageRegisterSource", "setPackageAutoDeploy", "packageSetAutoDeploy",
			"deployableChange, source: automation", "deployableChange, tracking: checkSource", "deployableChange, tracking: archiveSource", "deployableChange, sourceConnection: setConnection",
			"deployableChange, tracking: restoreSource"},
	},
	"reviews/decide": {
		"both": {"deployableSection, reviewWork", "deployableChange, reviews, one: removeReview", "deployableChange, reviews, one: escalate", "deployableChange, reviewWork, one: publishReview",
			"deployableChange, reviewWork, one: declineReview", "deployableChange, reviewWork, one: askToFix", "deployableChange, reviewWork, one: escalate", "deployableChange, reviewFollowup, one: resolveFollowup",
			"deployableChange, reviewSettings: hideReviews"},
		"member": {"deployableSection, reviews", "deployableSection, waitingReviews", "deployableSection, publishedReviews", "deployableSection, declinedReviews",
			"deployableSection, removedReviews", "deployableSection, reviewFollowup"},
	},
	"wholesale/decide": {
		"both": {"deployableChange, applications, one: approve", "deployableChange, applications, one: reject", "deployableChange, applications, one approved: revoke", "deployableChange, applications, one approved: grantVerified",
			"deployableChange, applications, one approved: prepareGrant", "deployableChange, wholesale: enableFollowUp", "deployableChange, wholesale: publishTerms", "deployableChange, wholesale: publishMapPolicy",
			"deployableChange, wholesale: publishPriceSheet"},
		"member": {"wholesaleRecordDecision, yes", "wholesaleRecordDecision, no", "wholesaleUpdateProgram"},
	},
	"wholesale/set-up": {
		"member": {"wholesaleSetSettings", "wholesaleSetTeam", "deployableChange, wholesale: close"},
	},
}

// refusesThem are the rules by which somebody is refused for who they are. Any other reason is
// about what was asked, or about the instance, and proves nothing. A list of which the Owner
// gets something is empty for them.
var refusesThem = regexp.MustCompile(`^(capability_not_held( \(.*\))?|their role writes no records|it is not theirs to write|the Instance Owner alone writes it|gets nothing|counts none)$`)

func TestATickIsEnoughLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	w := newTicking(t, ctx)
	theTeams := everyTick(t, enough)

	invited := w.invites(t)
	manager := w.signsIn(t, invited)
	// No call names a Manager yet, so the server writes it into their record here.
	inside := auth.ContextWithToken(auth.ContextWithInternalOrigin(auth.ContextWithAccess(ctx, auth.SystemActor("ticks-live-test"))), &auth.TokenInfo{Subject: "ticks-live-test"})
	if _, err := w.nodes[0].Engine().Execute(inside, fmt.Sprintf(`mutation updateUser(userId: %s, payload: {place: "manager"})`, parser.QuoteString(userKind+":"+manager.id))); err != nil {
		t.Fatal(err)
	}
	manager = w.signsIn(t, invited) // a change of what somebody is ends their session
	nothing, everyOther, members := w.comesIn(t), w.comesIn(t), map[string]*livePerson{}
	for _, name := range inOrder(enough) {
		members[name] = w.withTicks(t, strings.Split(name, " + ")...)
	}
	w.furnishesTicks(t, slices.Concat([]*livePerson{w.owner, manager, nothing, everyOther}, slices.Collect(maps.Values(members))))

	some := regexp.MustCompile(os.Getenv("TICKS_WHAT")) // a pattern that has it ask only some of them
	asked, reasons := 0, map[string]bool{}
	for _, name := range inOrder(enough) {
		if !some.MatchString(name) {
			continue
		}
		permissions := strings.Split(name, " + ")
		money := slices.ContainsFunc(permissions, func(p string) bool { return registered(t, p).Money == auth.IsMoney })
		began := time.Now()
		for _, one := range enough[name] {
			is := w.gets(t, w.owner, one, nil)
			if strings.HasSuffix(name, "/see") { // what else can be done there is for other permissions
				is.facts = slices.DeleteFunc(is.facts, func(f fact) bool { return strings.HasPrefix(f.Does, "offers ") })
			}
			if is.no != "" {
				t.Errorf("%s: %s, asked by the Owner: %s", name, one.text, is.no)
				continue
			}
			for who, p := range map[string]*livePerson{"member": members[name], "Manager": manager} {
				got := w.gets(t, p, one, is.facts)
				through := got.no == ""
				if who == "Manager" && money {
					if through || !refusesThem.MatchString(got.no) {
						t.Errorf("%s: %s is money, and the Manager gets %s %v", name, one.text, got.no, got.facts)
					}
					continue
				}
				if waits := slices.Contains(notYet[name][who], one.text) || slices.Contains(notYet[name]["both"], one.text); through == waits {
					t.Errorf("%s: %s, asked by the %s with it, and it is not yet enough: %v. They get %s %v, and the Owner %v", name, one.text, who, waits, got.no, got.facts, is.facts)
				}
			}
			if got := w.gets(t, nothing, one, is.facts); !refusesThem.MatchString(got.no) {
				t.Errorf("%s: %s, asked by a member with nothing: %s %v", name, one.text, got.no, got.facts)
			} else {
				reasons[got.no] = true
			}
			asked++
		}
		for _, without := range permissions {
			w.ticks(t, everyOther, slices.DeleteFunc(slices.Clone(theTeams), func(p string) bool { return p == without || needs(t, p, without) }))
			for _, one := range enough[name] {
				if got := w.gets(t, everyOther, one, nil); !refusesThem.MatchString(got.no) {
					t.Errorf("%s: %s, asked by a member with every other tick than %s: %s %v", name, one.text, without, got.no, got.facts)
				} else {
					reasons[got.no] = true
				}
			}
		}
		t.Logf("%s: %d calls in %v", name, len(enough[name]), time.Since(began).Round(time.Millisecond))
	}
	t.Logf("%d calls. Refused by: %q", asked, inOrder(reasons))
}

// registered is a permission as its app declares it.
func registered(t *testing.T, name string) auth.Permission {
	t.Helper()
	for _, app := range auth.Permissions() {
		for _, p := range app.Permissions {
			if app.App+"/"+p.ID == name {
				return p
			}
		}
	}
	t.Fatalf("no app declares %s", name)
	return auth.Permission{}
}

// needs says whether one permission needs the other, itself or by what it needs.
func needs(t *testing.T, name, other string) bool {
	t.Helper()
	app, _, _ := strings.Cut(name, "/")
	need := registered(t, name).Needs
	return need != "" && (app+"/"+need == other || needs(t, app+"/"+need, other))
}

// everyTick are the permissions for the team, each of which has its calls here.
func everyTick(t *testing.T, calls map[string][]use) (all []string) {
	t.Helper()
	for _, app := range auth.Permissions() {
		for _, p := range app.Permissions {
			if p.For == auth.ForTeam {
				all = append(all, app.App+"/"+p.ID)
			}
		}
	}
	for _, name := range all {
		if len(calls[name]) == 0 {
			t.Errorf("%s has no call here: add those that it is enough for", name)
		}
	}
	for name, later := range notYet {
		for who, texts := range later {
			for _, text := range texts {
				if !slices.ContainsFunc(calls[name], func(one use) bool { return one.text == text }) || !slices.Contains([]string{"member", "Manager", "both"}, who) {
					t.Errorf("notYet has %s, %s for %q, and there is no such question", name, text, who)
				}
			}
		}
	}
	return all
}

// ticking is an instance where places decide. hosted is its sign-in node that sends letters.
type ticking struct {
	*answering
	hosted string
}

// newTicking starts an instance where places decide, with its Owner. Its parts are those of
// newAnswering, but for what only an instance without places has: a second owner, roles, groups
// and client companies.
func newTicking(t *testing.T, ctx context.Context) *ticking {
	t.Helper()
	w := &ticking{answering: &answering{ctx: ctx, filed: time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Microsecond), people: map[string]*livePerson{}, alsoCalled: map[string][]string{}, missing: map[string]bool{}, records: map[string]map[string]*held{}, all: map[string]*held{}, groups: map[string]string{"self": "acct-self"}, screens: map[string]string{}, looks: map[string]string{}, revisions: map[string]any{}, byWord: map[string]*held{}, letters: make(chan string, 1000), home: "self",
		why: &reasons{t: t, by: map[string]string{}, read: map[string]int64{}}}}
	// The setting is read once in a process, and other tests here have nodes without places.
	t.Setenv(auth.PlacesEnv, "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	key, master := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(master)
	outside := http.DefaultTransport
	http.DefaultTransport = onlyTheStores{outside}
	sourceFixture(t).advance(t, aCommit, map[string]string{"dist/index.html": "Hello",
		"memql-package.yaml": "formatVersion: 1\nname: sample\ndeployables: [{name: docs, kind: static, path: .}]"})
	http.DefaultTransport = signInMailbox{&fakeACS{key: key, next: publicSource{http.DefaultTransport}}, w.letters}
	t.Cleanup(func() { http.DefaultTransport = outside })
	w.mailKey, w.files = base64.StdEncoding.EncodeToString(key), t.TempDir()
	for name, value := range map[string]string{"MEMQL_DATABASE_DSN": dbtest.EmptyDatabase(t, "what a tick opens"), "MEMQL_FILE_STORAGE_DIR": w.files, "MEMQL_DOMAIN": "example.test",
		"MEMQL_ASSISTANT_DOOR_URL": "https://" + apiHost + "/mcp", "MEMQL_NODE_RECONCILE_GRACE_SECONDS": "3600", "MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS": shellOrigin,
		"MEMQL_IDENTITY_PASSKEY_REGISTER_PER_HOUR": "1000", "MEMQL_IDENTITY_RATE_LIMIT_PER_IP_PER_HOUR": "1000", "MEMQL_IDENTITY_ACCESS_TOKEN_TTL_SECONDS": "3600", secret.EnvMasterKey: hex.EncodeToString(master)} {
		t.Setenv(name, value)
	}
	for _, part := range []string{"MEMQL_FLEET", "MEMQL_GENERATED_CHANGES", "MEMQL_PRODUCT_REVIEWS", "MEMQL_REVIEW_LINKS", "MEMQL_REVIEW_EXPORT", "MEMQL_REVIEW_ERASE", "MEMQL_PUBLIC_REQUEST_HEALTH", "MEMQL_CONSENTED_AUDIENCE"} {
		t.Setenv(part, "on")
	}
	gatedPackage(t, "self")
	start := func(kind string) (web, api string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		n, web, api := startSourceTestNode(t, ctx, kind)
		w.nodes = append(w.nodes, n)
		return web, api
	}
	w.signIn, _ = start("identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+w.signIn)
	build, _ := start("workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+build)
	w.web, w.api = start("bff")
	w.sites, _ = start("sites")
	t.Setenv("LIVE_SIGNIN_HTTP", w.signIn)
	t.Setenv("LIVE_API_HTTP", w.web)
	w.db = sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	t.Cleanup(func() { w.db.Close() })
	w.owner = claimOwner(t, ctx, w.signIn)
	w.owner.connect(t, ctx, w.api)
	w.kinds = slices.DeleteFunc(slices.Collect(maps.Values(nodes.All())), func(c *nodes.Concept) bool { return strings.HasPrefix(c.Name, "v1:gatefixture:") })
	slices.SortFunc(w.kinds, func(a, b *nodes.Concept) int { return strings.Compare(a.Name, b.Name) })
	w.stopsTheClocks(t)
	w.filesNothing(t)
	w.telling = beingTold()
	for _, fn := range w.nodes[0].Engine().Functions().Snapshot() {
		if fn.Enabled && !fn.ServerOnly {
			w.calls = append(w.calls, fn)
		}
	}
	w.owner.id = memql.BareShortId(fmt.Sprint(w.does(t, w.owner, "query currentUser", nil)[0]["id"]))
	w.hosted = sendsLetters(t, ctx, signInMailbox{&fakeACS{key: key}, w.letters}, w.owner, w.api)
	t.Setenv("MEMQL_DEPLOY_PROVIDER", "") // the sign-in node with letters alone has one
	w.does(t, w.owner, "builtin campaignLinkKey", nil)
	return w
}

// comesIn is somebody new: a member with nothing ticked.
func (w *ticking) comesIn(t *testing.T) *livePerson {
	t.Helper()
	return w.signsIn(t, w.invites(t))
}

// invites has the Owner invite somebody, who takes the link. It returns their address.
func (w *ticking) invites(t *testing.T) string {
	t.Helper()
	w.words++
	address := fmt.Sprintf("member%d@example.test", w.words)
	says := w.tells(w.owner, &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_IssueUserInvitation{IssueUserInvitation: &memqlv1.IssueUserInvitationRequest{
		Email: address, Role: "viewer", TtlSeconds: 3600, AccountId: "self", AccountRole: "member"}}})
	link, err := url.Parse(says.GetInvitationUrl())
	if err != nil || !says.GetOk() || link.Query().Get("code") == "" {
		t.Fatalf("inviting %s: %s %v", address, says.GetErrorMessage(), err)
	}
	connectionSecret("invitation", link.Query().Get("code"))
	var accepted struct{ EnrolmentCode string }
	fromPage(t, w.ctx, "/invitation/accept", map[string]string{"code": link.Query().Get("code")}, &accepted)
	connectionSecret("enrolment", accepted.EnrolmentCode)
	return address
}

// signsIn signs somebody in by a letter. Until the first one nobody knows that the address is
// theirs, and much is closed to them.
func (w *ticking) signsIn(t *testing.T, address string) *livePerson {
	t.Helper()
	p := comesByTheLetter(t, w.ctx, signInMailbox{mail: w.letters}, w.hosted, address)
	p.connect(t, w.ctx, w.api)
	p.id = memql.BareShortId(fmt.Sprint(w.does(t, p, "query currentUser", nil)[0]["id"]))
	return p
}

// withTicks is a member who has these ticks and what they need.
func (w *ticking) withTicks(t *testing.T, permissions ...string) *livePerson {
	t.Helper()
	all := slices.Clone(permissions)
	for i := 0; i < len(all); i++ {
		app, _, _ := strings.Cut(all[i], "/")
		if need := registered(t, all[i]).Needs; need != "" && !slices.Contains(all, app+"/"+need) {
			all = append(all, app+"/"+need)
		}
	}
	p := w.comesIn(t)
	w.ticks(t, p, all)
	return p
}

// ticks has the Owner say what somebody may do: these and nothing else.
func (w *ticking) ticks(t *testing.T, p *livePerson, permissions []string) {
	t.Helper()
	w.does(t, w.owner, "builtin personPermissionsSet", fm{"userId": p.id, "permissions": permissions})
}

// furnishesTicks puts into the instance what everybody is asked about: records of three people
// of the team, of the Owner and of nobody, and a machine, a request and a connection to GitHub
// of each who is asked.
func (w *ticking) furnishesTicks(t *testing.T, askers []*livePerson) {
	t.Helper()
	// A connection to GitHub works while whoever it is of may connect one. The questions about
	// machines lend one to somebody by their id.
	const lentTo = "somemember"
	w.people[theInstOwners], w.people[theOrgOwners], w.people[aDevelopers] = w.owner, w.withTicks(t, "pipelines/connect"), w.withTicks(t, "pipelines/connect")
	w.people[aMembers] = enrolAs(t, w.ctx, w.signIn, w.owner, lentTo, "viewer")
	w.people[aMembers].id = lentTo
	w.ticks(t, w.people[aMembers], []string{"pipelines/see", "pipelines/connect"})
	made := w.does(t, w.owner, "builtin brandKitCreate", fm{"accountId": "self", "name": "Harbor", "light": lightKit, "dark": darkKit, "offered": true})[0]
	w.does(t, w.owner, "builtin brandAssetUpload", fm{"accountId": "self", "kitId": made["kitId"], "expectedRevision": made["revision"], "kind": "logo", "mode": "light", "content": aLogo, "description": "Logo"})
	made = w.does(t, w.owner, "builtin interfaceVersionGenerate", fm{"accountId": "self", "screen": "os/home", "count": 2})[0]
	for _, version := range made["versions"].([]any) {
		id := fmt.Sprint(version.(map[string]any)["id"])
		record := sha256.Sum256([]byte(strings.Join([]string{"interfaceVersion", accountKind + ":self", "os/home", id}, "\x00")))
		w.screens["self"], w.looks[hex.EncodeToString(record[:16])] = id, id
	}
	w.machine = pairMachine(t, w.ctx, w.owner, w.sites, "studio")
	for _, file := range []string{"deployables/reviews.sql", "deployables/health/audience.sql", "deployables/health/schema.sql"} {
		tables, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		w.runs(t, string(tables))
	}
	gatedDesk(t, w.ctx, w.db, w.owner, "self", deskHost)
	w.pass = w.givesAPass(t)
	time.Sleep(time.Until(w.still))
	w.makeRecords(t, []string{aDevelopers, aMembers, theOrgOwners, theInstOwners, theOrgs})
	w.does(t, w.owner, "builtin fleetModelUse", fm{"size": "small", "model": aModel, "chosen": true})
	var connections []*held
	for _, p := range askers {
		w.people[p.id] = p
		connections = append(connections, w.holds(p.id, credentialKind, ""))
		w.addsMachine(t, p.id, queue.Actor{Account: "self", Person: p.id})
	}
	w.stores(t, connections)
	// Each machine is lent to everybody and to one person, so that there is something to change.
	for _, p := range askers {
		one := w.records[aMachine][p.id].id
		var payload []byte
		if err := w.db.QueryRowContext(w.ctx, `SELECT payload FROM fleet_machine WHERE id = $1`, one).Scan(&payload); err != nil {
			t.Fatal(err)
		}
		var machine queue.StoredMachine
		mustJSON(t, payload, &machine)
		machine.Share = queue.Share{Everyone: true, People: []string{w.people[aDevelopers].id}}
		payload, _ = json.Marshal(machine)
		w.runs(t, `UPDATE fleet_machine SET payload = $2 WHERE id = $1`, one, string(payload))
	}
	w.findsItsOwn(t)
	w.writesDown(t)
}

// got is what somebody gets who asks: what the answer comes to, or why it is no.
type got struct {
	no    string
	facts []fact
}

// gets has somebody ask one thing, and has everything stand as before. What counts is what the
// Owner gets of the same: the record in question, each change, and what is offered there.
// Without that it is enough that something is answered, and that it tells something where it
// tells the Owner something.
func (w *ticking) gets(t *testing.T, p *livePerson, one use, owners []fact) got {
	t.Helper()
	w.people[theirs] = p
	for _, kind := range []string{credentialKind, aMachine, aRequested} {
		w.records[kind][theirs] = w.records[kind][p.id]
	}
	at := w.marks(t)
	answer := w.answers(t, p, one)
	for _, missing := range inOrder(w.missing) {
		t.Errorf("%s names %s, and there is none", one.text, missing)
	}
	clear(w.missing)
	changes := w.written(t, at)
	is := got{facts: w.comesTo(t, answer, slices.DeleteFunc(slices.Clone(changes), func(c change) bool { return c.what == "session_account" }))}
	w.putBack(t, at, changes)
	for i, f := range is.facts {
		if f.Whose == p.id {
			is.facts[i].Whose = theirs
		}
	}
	matters := func(f fact) bool {
		does, _, _ := strings.Cut(f.Does, " ")
		return slices.Contains([]string{"changes", "makes", "ends", "offers"}, does) || does == "shows" && f.Whose == one.whose
	}
	var wrote bool
	for _, f := range is.facts {
		does, _, _ := strings.Cut(f.Does, " ")
		wrote = wrote || slices.Contains([]string{"changes", "makes", "ends"}, does) && f.Does != "ends the connection"
		if why, refused := strings.CutPrefix(f.Does, refuses); refused {
			is.no = why
		} else if code, says := strings.CutPrefix(f.Does, "says "); says && code != "yes" {
			is.no = code
		} else if f.Does == "gets nothing" || f.Does == "counts none" || f.Does == "ends the connection" {
			is.no = f.Does
		}
	}
	for _, f := range owners {
		if is.no == "" && matters(f) && !slices.ContainsFunc(is.facts, func(g fact) bool { return g.Does == f.Does && g.Whose == f.Whose }) {
			is.no = "less than the Owner: " + f.Does + " " + f.Whose
		}
	}
	empty := func(facts []fact) bool { return len(facts) == 1 && facts[0].Does == "is answered" }
	if is.no == "" && len(owners) > 0 && !empty(owners) && empty(is.facts) {
		is.no = "less than the Owner: nothing is told"
	}
	if is.no != "" && wrote {
		is.no += ", and it was written"
	}
	return is
}

// answers has somebody ask it.
func (w *ticking) answers(t *testing.T, p *livePerson, one use) answered {
	t.Helper()
	if one.text == archives {
		payload, _ := json.Marshal(fm{"status": "archived"})
		return w.asks(p, "insert", fmt.Sprintf("insert(%s, id=%s, payload=%s)", parser.QuoteString(siteKind), parser.QuoteString(w.of(siteKind, one.whose).id), payload))
	}
	name, what, _ := strings.Cut(one.text, ", ")
	fn := w.callNamed(name)
	ways := w.asksOf(fn)
	at := slices.IndexFunc(ways, func(way ask) bool {
		return way.what == what && (way.about == nil || one.whose == "" || slices.Contains(way.about, one.whose))
	})
	if at < 0 {
		t.Fatalf("answers_calls_live_test.go does not ask %q about %s", one.text, one.whose)
	}
	return w.asks(p, name, w.statement(t, p, fn, ways[at], one.whose))
}

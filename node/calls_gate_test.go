package main

// calls_gate_test.go -- who may call each builtin and logic of the apps, written
// down a second time. It needs no database: it reads declarations.
//
// The Engine asks whoever calls one for the gate that is stated above it, and for
// nothing where none is. So a gate that is another one or gone is a decision, and
// so is a builtin or a logic that is new, and each is made in two places: there
// and here.

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// clientCalls is every builtin and logic of these apps that a client may call,
// behind its app, with the gate it states. One without a gate can be called by
// everybody who is signed in, so its line says what decides then: its handler,
// and whom that lets through. Only the tests of the handler can hold that part.
var clientCalls = map[string]string{
	"branding brandAssetDelete":                   `@requiresCapability("execute", "app:branding/manage")`,
	"branding brandAssetRead":                     `@requiresCapability("read", "app:branding")`,
	"branding brandAssetUpload":                   `@requiresCapability("execute", "app:branding/manage")`,
	"branding brandKitCreate":                     `@requiresCapability("execute", "app:branding/manage")`,
	"branding brandKitDelete":                     `@requiresCapability("execute", "app:branding/manage")`,
	"branding brandKitList":                       `@requiresCapability("read", "app:branding")`,
	"branding brandKitResolve":                    `@requiresCapability("read", "app:branding")`,
	"branding brandKitSelectDefault":              `@requiresCapability("execute", "app:branding/manage")`,
	"branding brandKitSetPalette":                 `@requiresCapability("execute", "app:branding/manage")`,
	"branding brandKitUpdate":                     `@requiresCapability("execute", "app:branding/manage")`,
	"branding brandOutputList":                    `@requiresCapability("read", "app:branding")`,
	"branding brandOutputRead":                    `@requiresCapability("read", "app:branding")`,
	"campaigns campaignActiveJourneys":            `its handler: only a pass over the automations`,
	"campaigns campaignAddPerson":                 `@requiresCapability("execute", "app:campaigns/write")`,
	"campaigns campaignConfigureNewsletter":       `@requiresCapability("execute", "app:campaigns/set-up")`,
	"campaigns campaignCount":                     `@requiresCapability("read", "app:campaigns")`,
	"campaigns campaignJourneyAdvance":            `its handler: only a step of an automation's run`,
	"campaigns campaignJourneyAwaitConfirmation":  `its handler: only a step of an automation's run`,
	"campaigns campaignJourneyComplete":           `its handler: only a step of an automation's run`,
	"campaigns campaignJourneyExit":               `its handler: only a step of an automation's run`,
	"campaigns campaignJourneySend":               `its handler: only a step of an automation's run`,
	"campaigns campaignJourneySweep":              `its handler: only the schedule`,
	"campaigns campaignJourneyWait":               `its handler: only a step of an automation's run`,
	"campaigns campaignJourneysToRetire":          `its handler: only a pass over the automations`,
	"campaigns campaignLinkKey":                   `@requiresCapability("execute", "app:campaigns/link-key")`,
	"campaigns campaignMovePerson":                `@requiresCapability("execute", "app:campaigns/set-up")`,
	"campaigns campaignPeople":                    `@requiresCapability("read", "app:campaigns")`,
	"campaigns campaignRetireJourney":             `its handler: only a pass over the automations`,
	"campaigns campaignRetryEnrollments":          `@requiresCapability("execute", "app:campaigns/send")`,
	"campaigns campaignRunJourney":                `its handler: only a pass over the automations`,
	"campaigns campaignSaveAudience":              `@requiresCapability("execute", "app:campaigns/write")`,
	"campaigns campaignSaveJourney":               `@requiresCapability("execute", "app:campaigns/write")`,
	"campaigns campaignSaveSender":                `@requiresCapability("execute", "app:campaigns/set-up")`,
	"campaigns campaignSaveTemplate":              `@requiresCapability("execute", "app:campaigns/write")`,
	"campaigns campaignSendNewsletter":            `@requiresCapability("execute", "app:campaigns/send")`,
	"campaigns campaignSendingReadiness":          `@requiresCapability("read", "app:campaigns")`,
	"campaigns campaignSetJourneyState":           `@requiresCapability("execute", "app:campaigns/send")`,
	"campaigns campaignSetLinkHost":               `@requiresCapability("execute", "app:campaigns/set-up")`,
	"campaigns campaignSubscribe":                 `its handler: only a visitor who posts the form of a website, or whoever owns the website`,
	"campaigns campaignTestEmail":                 `@requiresCapability("execute", "app:campaigns/send")`,
	"commerceapp commerceStatistics":              `@requiresCapability("execute", "app:deployables/sales")`,
	"deployables customDomainAdd":                 `@requiresCapability("execute", "app:deployables/domains")`,
	"deployables customDomainDNSGuidance":         `@requiresCapability("execute", "app:deployables/domains")`,
	"deployables customDomainRemove":              `@requiresCapability("execute", "app:deployables/domains")`,
	"deployables customDomainReconcile":           `its handler: only the schedule`,
	"deployables deployableChange":                `@requiresCapability("read", "app:deployables")`,
	"deployables deployableDetails":               `@requiresCapability("read", "app:deployables")`,
	"deployables deployableHealth":                `@requiresCapability("read", "app:deployables")`,
	"deployables deployableInventory":             `@requiresCapability("read", "app:deployables")`,
	"deployables deployablePlacement":             `@requiresCapability("read", "app:deployables")`,
	"deployables deployableSection":               `@requiresCapability("read", "app:deployables")`,
	"deployables deployableSource":                `@requiresCapability("read", "app:deployables")`,
	"deployables packageDeploy":                   `@requiresCapability("execute", "app:deployables/deploy")`,
	"deployables packagePublishSiteVersion":       `@requiresCapability("execute", "app:deployables/publish")`,
	"deployables packageReconcileDeployedVersion": `its handler: only the server itself`,
	"deployables packageSetAutoDeploy":            `@requiresCapability("execute", "app:pipelines/repositories")`,
	"deployables publishedProductReviews":         `its handler: only a visitor of the store's website`,
	"deployables reviewsDraftFromLink":            `its handler: only a visitor of the store's website who has a buyer's link`,
	"deployables reviewsSubmitFromLink":           `its handler: only a visitor of the store's website who has a buyer's link`,
	"deployables shopifySandboxStoreEnsure":       `@requiresCapability("execute", "app:deployables/store")`,
	"deployables shopifySandboxTokenSet":          `@requiresCapability("execute", "app:deployables/store")`,
	"deployables shopifyStorefrontStoreEnsure":    `@requiresCapability("execute", "app:deployables/store")`,
	"deployables shopifyStorefrontTokenSet":       `@requiresCapability("execute", "app:deployables/store")`,
	"deployables sitePreviewOpen":                 `@requiresCapability("execute", "app:deployables/preview")`,
	"deployables siteArchive":                     `@requiresCapability("execute", "app:deployables/retire")`,
	"deployables siteRestore":                     `@requiresCapability("execute", "app:deployables/retire")`,
	"deployables siteSettingsSet":                 `@requiresCapability("execute", "app:deployables/publish")`,
	"deployables siteShopperFormsSet":             `@requiresCapability("execute", "app:deployables/publish")`,
	"deployables storeDetailsSet":                 `@requiresCapability("execute", "app:deployables/store")`,
	"deployables siteStoreSettingsSet":            `@requiresCapability("execute", "app:deployables/store")`,
	"deployables siteSandboxAuthorizeBrowser":     `its handler: only an owner or a developer of the site's account, signed in themselves`,
	"discovery appDiscoveryGaps":                  `@requiresCapability("execute", "app:interface")`,
	"discovery appForMe":                          `@requiresCapability("read", "app:interface")`,
	"discovery instanceApps":                      `@requiresCapability("read", "app:interface/instance")`,
	"discovery myApps":                            `@requiresCapability("read", "app:interface")`,
	"email emailClearFeedbackReceiver":            `@requiresCapability("execute", "app:email/connection")`,
	"email emailOperationSweep":                   `its handler: only the schedule`,
	"email emailSetConnection":                    `@requiresCapability("execute", "app:email/connection")`,
	"email emailSetFeedbackReceiver":              `@requiresCapability("execute", "app:email/connection")`,
	"fleet fleetAnswer":                           `@requiresCapability("execute", "app:fleet/inference")`,
	"fleet fleetAsk":                              `@requiresCapability("execute", "app:fleet/inference")`,
	"fleet fleetCancel":                           `@requiresCapability("execute", "app:fleet/inference")`,
	"fleet fleetChanges":                          `@requiresCapability("read", "app:fleet")`,
	"fleet fleetExpect":                           `@requiresCapability("execute", "app:fleet/machines")`,
	"fleet fleetExpected":                         `@requiresCapability("execute", "app:fleet/machines")`,
	"fleet fleetLend":                             `@requiresCapability("execute", "app:fleet/lend")`,
	"fleet fleetLendSays":                         `@requiresCapability("execute", "app:fleet/lend")`,
	"fleet fleetMachines":                         `@requiresCapability("read", "app:fleet")`,
	"fleet fleetManageRevoke":                     `@requiresCapability("execute", "app:fleet/manage")`,
	"fleet fleetModelUse":                         `@requiresCapability("execute", "app:fleet/manage")`,
	"fleet fleetModels":                           `@requiresCapability("execute", "app:fleet/manage")`,
	"fleet fleetPairCode":                         `@requiresCapability("execute", "app:fleet/machines")`,
	"fleet fleetPause":                            `@requiresCapability("execute", "app:fleet/machines")`,
	"fleet fleetPrivate":                          `@requiresCapability("execute", "app:fleet/machines")`,
	"fleet fleetRecipients":                       `@requiresCapability("execute", "app:fleet/lend")`,
	"fleet fleetRemove":                           `@requiresCapability("execute", "app:fleet/machines")`,
	"fleet fleetRemoveSays":                       `@requiresCapability("execute", "app:fleet/machines")`,
	"fleet fleetRename":                           `@requiresCapability("execute", "app:fleet/machines")`,
	"fleet fleetRevoke":                           `@requiresCapability("execute", "app:fleet/machines")`,
	"fleet fleetSettings":                         `@requiresCapability("execute", "app:fleet/manage")`,
	"fleet fleetShare":                            `@requiresCapability("execute", "app:fleet/lend")`,
	"fleet fleetUnlend":                           `@requiresCapability("execute", "app:fleet/machines")`,
	"interface interfaceAppearanceRead":           `@requiresCapability("execute", "app:interface")`,
	"interface interfaceAppearanceSet":            `@requiresCapability("execute", "app:interface")`,
	"interface interfaceDefaultSelect":            `@requiresCapability("execute", "app:interface")`,
	"interface interfaceLookPreview":              `@requiresCapability("execute", "app:interface")`,
	"interface interfaceLookRead":                 `@requiresCapability("execute", "app:interface")`,
	"interface interfaceLookSaveWelcome":          `@requiresCapability("execute", "app:interface")`,
	"interface interfaceLookSet":                  `@requiresCapability("execute", "app:interface")`,
	"interface interfaceLookSnooze":               `@requiresCapability("execute", "app:interface")`,
	"interface interfaceOwnChoiceClear":           `@requiresCapability("execute", "app:interface")`,
	"interface interfaceOwnChoiceSet":             `@requiresCapability("execute", "app:interface")`,
	"interface interfaceVersionGenerate":          `@requiresCapability("execute", "app:interface")`,
	"interface interfaceVersionList":              `@requiresCapability("execute", "app:interface")`,
	"interface interfaceVersionVote":              `@requiresCapability("execute", "app:interface")`,
	"interface interfaceViewRead":                 `@requiresCapability("execute", "app:interface")`,
	"people ownerFirstLook":                       `@requiresCapability("read", "app:people")`,
	"people peopleCallOff":                        `@requiresCapability("execute", "app:people/manage")`,
	"people peopleGroupAdd":                       `@requiresCapability("execute", "app:people/manage")`,
	"people peopleGroupAddSays":                   `@requiresCapability("execute", "app:people/manage")`,
	"people peopleGroupArchive":                   `@requiresCapability("execute", "app:people/manage")`,
	"people peopleGroupArchiveSays":               `@requiresCapability("execute", "app:people/manage")`,
	"people peopleGroupCreate":                    `@requiresCapability("execute", "app:people/manage")`,
	"people peopleGroupRemove":                    `@requiresCapability("execute", "app:people/manage")`,
	"people peopleGroupRename":                    `@requiresCapability("execute", "app:people/manage")`,
	"people peopleGroupRenameSays":                `@requiresCapability("execute", "app:people/manage")`,
	"people peopleGroups":                         `@requiresCapability("read", "app:people")`,
	"people peopleInvitations":                    `@requiresCapability("read", "app:people")`,
	"people peopleInvite":                         `@requiresCapability("execute", "app:people/manage")`,
	"people peopleInviteSays":                     `@requiresCapability("execute", "app:people/manage")`,
	"people peopleList":                           `@requiresCapability("read", "app:people")`,
	"people peopleRoles":                          `@requiresCapability("read", "app:people")`,
	"people peopleSetRole":                        `@requiresCapability("execute", "app:people/manage")`,
	"people peopleSetRoleSays":                    `@requiresCapability("execute", "app:people/manage")`,
	"people teamBringBack":                        `@requiresCapability("execute", "app:people/manage")`,
	"people teamBringBackSays":                    `@requiresCapability("execute", "app:people/manage")`,
	"people teamErasingGoOn":                      `@requiresCapability("execute", "app:people/manage")`,
	"people teamInvite":                           `@requiresCapability("execute", "app:people/manage")`,
	"people teamInviteSays":                       `@requiresCapability("execute", "app:people/manage")`,
	"people teamKeep":                             `@requiresCapability("execute", "app:people/manage")`,
	"people teamKeepSays":                         `@requiresCapability("execute", "app:people/manage")`,
	"people teamLog":                              `@requiresCapability("execute", "app:people/manage")`,
	"people teamMine":                             `@requiresCapability("read", "app:people")`,
	"people teamPermissions":                      `@requiresCapability("execute", "app:people/manage")`,
	"people teamPerson":                           `@requiresCapability("execute", "app:people/manage")`,
	"people teamPersonPermissionsCheck":           `@requiresCapability("execute", "app:people/manage")`,
	"people teamPersonPermissionsSet":             `@requiresCapability("execute", "app:people/manage")`,
	"people teamPersonPermissionsSetSays":         `@requiresCapability("execute", "app:people/manage")`,
	"people teamPersonRolesCheck":                 `@requiresCapability("execute", "app:people/manage")`,
	"people teamPersonRolesSet":                   `@requiresCapability("execute", "app:people/manage")`,
	"people teamPersonRolesSetSays":               `@requiresCapability("execute", "app:people/manage")`,
	"people teamRemove":                           `@requiresCapability("execute", "app:people/manage")`,
	"people teamRemoveCheck":                      `@requiresCapability("execute", "app:people/manage")`,
	"people teamRemoveSays":                       `@requiresCapability("execute", "app:people/manage")`,
	"people teamRemoved":                          `@requiresCapability("execute", "app:people/manage")`,
	"people teamRoleCheck":                        `@requiresCapability("execute", "app:people/manage")`,
	"people teamRoleDelete":                       `@requiresCapability("execute", "app:people/manage")`,
	"people teamRoleDeleteSays":                   `@requiresCapability("execute", "app:people/manage")`,
	"people teamRoleReset":                        `@requiresCapability("execute", "app:people/manage")`,
	"people teamRoleResetSays":                    `@requiresCapability("execute", "app:people/manage")`,
	"people teamRoleSave":                         `@requiresCapability("execute", "app:people/manage")`,
	"people teamRoleSaveSays":                     `@requiresCapability("execute", "app:people/manage")`,
	"people teamRoles":                            `@requiresCapability("execute", "app:people/manage")`,
	"people teamSuspended":                        `@requiresCapability("execute", "app:people/manage")`,
	"pipelines listPlatformRepositories":          `@requiresCapability("read", "app:pipelines")`,
	"pipelines packagePollUpstream":               `its handler: only the schedule`,
	"pipelines packageRegisterSource":             `@requiresCapability("execute", "app:pipelines/repositories")`,
	"pipelines sourceCredentialCreate":            `@requiresCapability("execute", "app:pipelines/repositories")`,
	"pipelines sourceCredentialRevoke":            `@requiresCapability("execute", "app:pipelines/repositories")`,
	"wholesale wholesaleAcceptTerms":              `its handler: only the site's own page, for whoever holds the link they were emailed`,
	"wholesale wholesaleMailApplicants":           `its handler: only the schedule`,
	"wholesale wholesaleNotifyTeam":               `its handler: only the schedule`,
	"wholesale wholesaleReadPriceSheet":           `its handler: only the site's own page, for whoever holds the link they were emailed`,
	"wholesale wholesaleReadTerms":                `its handler: only the site's own page, for whoever holds the link they were emailed`,
	"wholesale wholesaleRecordDecision":           `@requiresCapability("execute", "app:deployables/wholesale")`,
	"wholesale wholesaleRevealApplicationField":   `@requiresCapability("execute", "app:wholesale/reveal")`,
	"wholesale wholesaleSendEmail":                `@requiresCapability("execute", "app:deployables/wholesale")`,
	"wholesale wholesaleSetEmails":                `its handler: only a merchant of the store and the cluster's operators`,
	"wholesale wholesaleSetSettings":              `@requiresCapability("execute", "app:wholesale/manage")`,
	"wholesale wholesaleSetTeam":                  `@requiresCapability("execute", "app:wholesale/manage")`,
	"wholesale wholesaleSubmitApplication":        `its handler: only a visitor who posts the form of a website, or whoever owns the website`,
	"wholesale wholesaleSyncAccess":               `its handler: only the schedule`,
	"wholesale wholesaleUpdateProgram":            `@requiresCapability("execute", "app:deployables/wholesale")`,
	"work workAccount":                            `@requiresCapability("read", "app:work")`,
	"work workMine":                               `@requiresCapability("read", "app:work")`,
	"work workOne":                                `@requiresCapability("read", "app:work")`,
}

func TestEveryBuiltinAndLogicThatAClientMayCallIsListed(t *testing.T) {
	functions := discoverytest.Instance(t, auth.RoleOwner, false, "").Functions().Snapshot()
	for _, problem := range callsOtherwiseThanListed(clientCallsOf(functions, appsFromElsewhere(t, repository)), clientCalls) {
		t.Error(problem)
	}
}

// Whoever posts a form of a website or opens one of its pages has not signed in,
// and what the form or the read runs is run as nobody. Nobody has a role or a
// right, so a gate above it would close the form of every website.
func TestWhatAWebsiteRunsForItsVisitorsStatesNoGate(t *testing.T) {
	run := shopper.Constructs()
	for _, f := range discoverytest.Instance(t, auth.RoleOwner, false, "").Functions().Snapshot() {
		at := slices.Index(run, f.Name)
		if at < 0 {
			continue
		}
		run = slices.Delete(run, at, at+1)
		if says := gates(f); len(says) > 0 || f.ServerOnly || !f.Enabled {
			t.Errorf("%s is run for the visitors of a website, and nobody may call it: %s", f.Name, strings.Join(append(says, map[bool]string{true: "@serverOnly"}[f.ServerOnly]), " "))
		}
	}
	if len(run) > 0 {
		t.Errorf("no app declares %s, which a website runs for its visitors", strings.Join(run, ", "))
	}
}

// The builtins and the logic here are made up, so that a gate broken above is
// told once.
func TestTheListOfCallsNoticesAChange(t *testing.T) {
	const share, sweep = "notes noteShare", "notes noteSweep"
	listed := map[string]string{
		share: `@requiresCapability("execute", "app:notes/share")`,
		sweep: `its handler: only the schedule`,
	}
	may := func(verb, resource string) memql.CapabilityRequirement {
		return memql.CapabilityRequirement{Verb: verb, Resource: resource}
	}
	for what, tc := range map[string]struct {
		change func(functions map[string]*memql.Function)
		want   string // how the one problem begins, "" for none
	}{
		"nothing is changed": {func(map[string]*memql.Function) {}, ""},
		"a gate is gone": {
			func(functions map[string]*memql.Function) { functions["noteShare"].RequiresCapability = may("", "") },
			share + " states no gate, and clientCalls has `@requiresCapability(\"execute\", \"app:notes/share\")`."},
		"another right will do": {
			func(functions map[string]*memql.Function) {
				functions["noteShare"].RequiresCapability = may("read", "app:notes")
			},
			share + ` says @requiresCapability("read", "app:notes"), and clientCalls has @requiresCapability("execute", "app:notes/share").`},
		"a rank will do": {
			func(functions map[string]*memql.Function) {
				functions["noteShare"].RequiresCapability, functions["noteShare"].RequiresRank = may("", ""), "user"
			},
			share + ` says @requiresRank("user"), and clientCalls has @requiresCapability("execute", "app:notes/share").`},
		"a gate stands where a handler decided": {
			func(functions map[string]*memql.Function) { functions["noteSweep"].RequiresRank = "admin" },
			sweep + ` says @requiresRank("admin"), and clientCalls has its handler: only the schedule.`},
		"a logic is new": {
			func(functions map[string]*memql.Function) {
				functions["noteCount"] = &memql.Function{Name: "noteCount", FunctionKind: "logic", Origin: "unified:notes/logic.memql", Enabled: true, RequiresCapability: may("read", "app:notes")}
			},
			`notes noteCount says @requiresCapability("read", "app:notes") and is not in clientCalls.`},
		"one without a gate is new": {
			func(functions map[string]*memql.Function) {
				functions["noteCount"] = &memql.Function{Name: "noteCount", FunctionKind: "logic", Origin: "unified:notes/logic.memql", Enabled: true}
			},
			"notes noteCount states no gate and is not in clientCalls."},
		"one is the server's alone now": {
			func(functions map[string]*memql.Function) { functions["noteShare"].ServerOnly = true },
			share + " is in clientCalls alone."},
		"one is switched off": {
			func(functions map[string]*memql.Function) { functions["noteSweep"].Enabled = false },
			sweep + " is in clientCalls alone."},
	} {
		t.Run(what, func(t *testing.T) {
			functions := map[string]*memql.Function{
				"noteShare": {Name: "noteShare", FunctionKind: "builtin", Origin: "unified:notes/builtins.memql", Enabled: true, RequiresCapability: may("execute", "app:notes/share")},
				"noteSweep": {Name: "noteSweep", FunctionKind: "builtin", Origin: "unified:notes/builtins.memql", Enabled: true},
				// These are none of the list's.
				"noteKeep":  {Name: "noteKeep", FunctionKind: "mutation", Origin: "unified:notes/mutations.memql", Enabled: true},
				"noteById":  {Name: "noteById", FunctionKind: "query", Origin: "unified:notes/queries.memql", Enabled: true},
				"myPresets": {Name: "myPresets", FunctionKind: "builtin", Origin: "unified:identity/builtins.memql", Enabled: true},
				"boardRead": {Name: "boardRead", FunctionKind: "builtin", Origin: "unified:boards/builtins.memql", Enabled: true},
			}
			tc.change(functions)
			problems := callsOtherwiseThanListed(clientCallsOf(functions, map[string]bool{"boards": true}), listed)
			if tc.want == "" && len(problems) == 0 {
				return
			}
			if tc.want == "" || len(problems) != 1 || !strings.HasPrefix(problems[0], tc.want) {
				t.Errorf("want one problem that begins %q, got %q", tc.want, problems)
			}
		})
	}
	// A line that is empty does not say what decides.
	if problems := callsOtherwiseThanListed(map[string]string{sweep: ""}, map[string]string{sweep: ""}); len(problems) != 1 {
		t.Errorf("of an empty line it is said that %q", problems)
	}
}

// clientCallsOf is each builtin and logic that a client may call, with the gate
// it states, those of the apps from elsewhere aside. Queries and mutations are
// about the records of a kind, and kinds have lists of their own.
func clientCallsOf(functions map[string]*memql.Function, elsewhere map[string]bool) map[string]string {
	says := map[string]string{}
	for _, f := range functions {
		if app, may := clientMayCall(f, elsewhere); may && f.FunctionKind != "query" && f.FunctionKind != "mutation" {
			says[app+" "+f.Name] = strings.Join(gates(f), " ")
		}
	}
	return says
}

// callsOtherwiseThanListed compares what is loaded with the list, both ways. What
// decides where no gate is stands in no declaration, so for one without a gate
// the list has to say it.
func callsOtherwiseThanListed(loaded, listed map[string]string) (problems []string) {
	loaded, listed = maps.Clone(loaded), maps.Clone(listed)
	for _, name := range slices.Sorted(maps.Keys(loaded)) {
		if loaded[name] != "" {
			continue
		}
		if line, ok := listed[name]; !ok {
			problems = append(problems, name+" states no gate and is not in clientCalls. Give it one, or add it there with what decides instead")
		} else if line == "" || strings.HasPrefix(line, "@") {
			problems = append(problems, fmt.Sprintf("%s states no gate, and clientCalls has `%s`. Give it one, or say there what decides instead", name, line))
		}
		delete(loaded, name)
		delete(listed, name)
	}
	return append(problems, otherwiseThanListed("clientCalls", loaded, listed)...)
}

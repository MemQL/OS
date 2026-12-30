package live

// campaigns_dsl_test.go -- the access contract of the campaigns rows: only
// server code writes one; the rows of an organization belong to it and ask no
// rank; the private receipt is its owner's and the sending code's; and only
// the instance reads the suppression list.

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestCampaignsRowContract(t *testing.T) {
	for _, name := range []string{"audience", "recipient", "template", "senderIdentity", "consentEvent",
		"delivery", "newsletterBinding", "newsletterSignup", "journey", "journeyEnrollment", "newsletterEngagement", "emailLinks"} {
		annotations, fields := appDecl(t, "campaigns", "concepts", "concept "+name)
		slices.Sort(annotations)
		if want := []string{"@belongsTo(account, stated)", `@rowAuthz(owner="ownerUserId", clusterOwner, account="accountId")`, "@serverWritten"}; !slices.Equal(annotations, want) {
			t.Errorf("%s is annotated %v, want %v", name, annotations, want)
		}
		if !slices.Contains(fields, "accountId string!") {
			t.Errorf("%s has the fields %v, want a required accountId string", name, fields)
		}
	}
	for name, want := range map[string][]string{
		"singleSendReceipt": {"@belongsTo(account, stated)", `@rowAuthz(owner="ownerUserId", gatedQueries)`, "@serverWritten"},
		"suppression":       {"@belongsTo(account, shared, stated)", "@rowAuthz(clusterOwner)", "@serverWritten"},
	} {
		annotations, _ := appDecl(t, "campaigns", "concepts", "concept "+name)
		slices.Sort(annotations)
		if !slices.Equal(annotations, want) {
			t.Errorf("%s is annotated %v, want %v", name, annotations, want)
		}
	}

	raw, err := os.ReadFile("campaigns/mutations.memql")
	if err != nil {
		t.Fatal(err)
	}
	mutations := 0
	for line := range strings.SplitSeq(string(raw), "\n") {
		header, ok := strings.CutSuffix(line, " {")
		if !ok || !strings.HasPrefix(header, "mutation ") {
			continue
		}
		mutations++
		if annotations, _ := appDecl(t, "campaigns", "mutations", header); !slices.Contains(annotations, "@serverOnly") {
			t.Errorf("%s is annotated %v, want @serverOnly among them", header, annotations)
		}
	}
	if mutations == 0 {
		t.Error("campaigns/mutations.memql declares no mutation")
	}

	for _, query := range []string{"query suppression suppressionByDigest", "query suppression suppressionForOrganization"} {
		annotations, body := appDecl(t, "campaigns", "queries", query)
		if !slices.Contains(annotations, "@serverOnly") {
			t.Errorf("%s is annotated %v, want @serverOnly among them", query, annotations)
		}
		filtered := false
		for _, line := range body {
			filtered = filtered || strings.HasPrefix(line, "filter ") && strings.Contains(line, "actor.isClusterOwner == true")
		}
		if !filtered {
			t.Errorf("%s does not filter on actor.isClusterOwner == true: %v", query, body)
		}
	}

	raw, err = os.ReadFile("campaigns/seeds.memql")
	if err != nil {
		t.Fatal(err)
	}
	var seeds []string
	for line := range strings.SplitSeq(string(raw), "\n") {
		seeds = append(seeds, strings.Join(strings.Fields(line), " "))
	}
	const linkKeyRow = `seed capability cap-owner-execute-app-campaigns-link-key { roleSlug: "owner" verb: "execute" resourceType: "app:campaigns/link-key" predefined: true }`
	for _, want := range []string{
		`seed capability cap-owner-read-app-campaigns { roleSlug: "owner" verb: "read" resourceType: "app:campaigns" predefined: true }`,
		`seed capability cap-developer-read-app-campaigns { roleSlug: "developer" verb: "read" resourceType: "app:campaigns" predefined: true }`,
		`seed capability cap-owner-read-app-campaigns-people { roleSlug: "owner" verb: "read" resourceType: "app:campaigns/people" predefined: true }`,
		`seed capability cap-developer-read-app-campaigns-people { roleSlug: "developer" verb: "read" resourceType: "app:campaigns/people" predefined: true }`,
		`seed capability cap-owner-execute-app-campaigns-write { roleSlug: "owner" verb: "execute" resourceType: "app:campaigns/write" predefined: true }`,
		`seed capability cap-owner-execute-app-campaigns-send { roleSlug: "owner" verb: "execute" resourceType: "app:campaigns/send" predefined: true }`,
		`seed capability cap-owner-execute-app-campaigns-set-up { roleSlug: "owner" verb: "execute" resourceType: "app:campaigns/set-up" predefined: true }`,
		linkKeyRow,
	} {
		if !slices.Contains(seeds, want) {
			t.Errorf("campaigns/seeds.memql lacks %s", want)
		}
	}
	// The link key is the instance's, made by its owner alone: no other role
	// holds the part.
	for _, line := range seeds {
		if strings.Contains(line, `"app:campaigns/link-key"`) && line != linkKeyRow {
			t.Errorf("another role holds the link key's part: %s", line)
		}
	}

	// The link host is written and read by the app's own code alone.
	for file, header := range map[string]string{
		"mutations": "mutation emailLinks setEmailLinks",
		"queries":   "query emailLinks emailLinksForAccount",
	} {
		if annotations, _ := appDecl(t, "campaigns", file, header); !slices.Contains(annotations, "@serverOnly") {
			t.Errorf("%s is annotated %v, want @serverOnly among them", header, annotations)
		}
	}
}

// The owner's builtins run for who holds their part of campaigns, write, send or
// set-up, the link key's for who holds its own part, and readiness for who may read the app;
// each takes the arguments its handler reads, and says what it does.
func TestCampaignsBuiltinContracts(t *testing.T) {
	const (
		write   = `@requiresCapability("execute", "app:campaigns/write")`
		send    = `@requiresCapability("execute", "app:campaigns/send")`
		setUp   = `@requiresCapability("execute", "app:campaigns/set-up")`
		linkKey = `@requiresCapability("execute", "app:campaigns/link-key")`
	)
	for _, tc := range []struct{ name, capability, requires, body string }{
		{"campaignSaveTemplate", "saveTemplate", write,
			"templateId string! accountId string! name string! content object! expectedRevision string action string purpose string"},
		{"campaignSaveSender", "saveSender", setUp,
			`senderIdentityId string! accountId string! address string! fromName string! replyTo string status enum("active", "disabled") notes string`},
		{"campaignSaveAudience", "saveAudience", write,
			`audienceId string! accountId string! name string! description string confirmation enum("none", "required") status enum("active", "archived") expectedVersion string`},
		{"campaignSaveJourney", "saveJourney", write,
			"journeyId string! accountId string! name string! description string trigger object! steps []object! expectedRevision string"},
		{"campaignSetJourneyState", "setJourneyState", send,
			`journeyId string! action enum("activate", "pause", "archive")! expectedRevision string! goesTo string`},
		{"campaignRetryEnrollments", "retryEnrollments", send,
			"journeyId string! enrollmentIds []string"},
		{"campaignLinkKey", "linkKey", linkKey,
			"rotate bool"},
		{"campaignSetLinkHost", "setLinkHost", setUp,
			"accountId string! siteId string! hostname string!"},
		{"campaignConfigureNewsletter", "configureNewsletter", setUp,
			"siteId string! audienceId string! consentText string! enabled bool! expectedRevision string testingAudienceId string"},
		{"campaignMovePerson", "movePerson", setUp, "siteId string! person object! dryRun bool"},
		{"campaignTestEmail", "testEmail", send, "templateId string! senderIdentityId string! to string!"},
		{"campaignSendNewsletter", "sendNewsletter", send, "templateId string! audienceId string! senderIdentityId string! confirm string track bool"},
		{"campaignAddPerson", "addPerson", write, "audienceId string! email string! displayName string"},
		{"campaignPeople", "people", `@requiresCapability("read", "app:campaigns")`, "audienceId string! stands string after string countOnly bool"},
		{"campaignCount", "count", `@requiresCapability("read", "app:campaigns")`,
			`of enum("people", "subscribers", "runs", "messages", "engagement")! audienceId string templateId string journeyId string status string stepId string exitReason string providerStatus string kind enum("opened", "clicked")`},
	} {
		annotations, body := appDecl(t, "campaigns", "builtins", "builtin "+tc.name)
		want := []string{"@sdk", `@executor("integration.campaigns.` + tc.capability + `")`, tc.requires}
		if !slices.Equal(annotations, want) {
			t.Errorf("%s is annotated %v, want %v", tc.name, annotations, want)
		}
		if got := strings.Join(body, " "); got != tc.body {
			t.Errorf("%s takes %q, want %q", tc.name, got, tc.body)
		}
	}
	// Whoever may read an organization's email may ask whether it can send;
	// the handler then asks for the right to send there.
	annotations, body := appDecl(t, "campaigns", "builtins", "builtin campaignSendingReadiness")
	if want := []string{"@sdk", `@executor("integration.campaigns.sendingReadiness")`, `@requiresCapability("read", "app:campaigns")`}; !slices.Equal(annotations, want) {
		t.Errorf("campaignSendingReadiness is annotated %v, want %v", annotations, want)
	}
	if got, want := strings.Join(body, " "), "accountId string! senderIdentityId string"; got != want {
		t.Errorf("campaignSendingReadiness takes %q, want %q", got, want)
	}

	raw, err := os.ReadFile("campaigns/builtins.memql")
	if err != nil {
		t.Fatal(err)
	}
	described := false
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "@description(") && strings.HasSuffix(line, `")`) && len(line) > len(`@description("")`):
			described = true
		case strings.HasPrefix(line, "builtin "):
			if !described {
				t.Errorf("%s has no @description", strings.TrimSuffix(line, " {"))
			}
			described = false
		case strings.Contains(line, "@description(") || strings.Contains(line, "@default("):
			t.Errorf("an argument is described or defaulted: %s", line)
		}
	}
}

// A person's sign-up is the site's form's: the sites node runs its builtin as
// nobody, so it names no SDK and no capability, and its handler takes the form's
// post, and otherwise the site's owner's call alone. The two reads it adds are
// the caller's.
func TestCampaignsSignupContracts(t *testing.T) {
	annotations, body := appDecl(t, "campaigns", "builtins", "builtin campaignSubscribe")
	if want := []string{`@executor("integration.campaigns.subscribe")`}; !slices.Equal(annotations, want) {
		t.Errorf("campaignSubscribe is annotated %v, want %v", annotations, want)
	}
	if got, want := strings.Join(body, " "), "siteId string! storeId string! submissionId string! email string! displayName string consent string! consentRevision string! sandbox bool"; got != want {
		t.Errorf("campaignSubscribe takes %q, want %q", got, want)
	}
	for _, tc := range []struct{ header, body string }{
		{"query consentEvent newsletterConsentById", "args { eventId string! } filter row => row.id == args.eventId shape consentEventFull"},
		{"query recipient audienceRosterForSend",
			`args { audienceId string! } filter row => true && row.audienceId == args.audienceId sort "row.createdAt", "asc" paginate 500 shape recipientFull`},
	} {
		annotations, body := appDecl(t, "campaigns", "queries", tc.header)
		if want := []string{"@actor"}; !slices.Equal(annotations, want) {
			t.Errorf("%s is annotated %v, want %v", tc.header, annotations, want)
		}
		if got := strings.Join(body, " "); got != tc.body {
			t.Errorf("%s is %q, want %q", tc.header, got, tc.body)
		}
	}
}

// A sign-up after an expired confirmation reads the person's runs as the
// instance: across owners, so the query asks for the cluster owner, and is
// the server's alone, so it needs internal origin as well.
func TestCampaignsMembershipScanContract(t *testing.T) {
	const header = "query journeyEnrollment recipientJourneyEnrollments"
	annotations, body := appDecl(t, "campaigns", "queries", header)
	if want := []string{"@actor", "@serverOnly"}; !slices.Equal(annotations, want) {
		t.Errorf("%s is annotated %v, want %v", header, annotations, want)
	}
	want := `args { recipientId string! } filter row => actor.isClusterOwner == true && row.recipientId == args.recipientId sort "row.createdAt", "asc" paginate 100 shape journeyEnrollmentFull`
	if got := strings.Join(body, " "); got != want {
		t.Errorf("%s is %q, want %q", header, got, want)
	}
}

// A receipt is found by its id alone, by server code: the sending code holds what
// it finds to the send's owner and organization, so one that names another is an
// error, and never a receipt that is not there.
func TestCampaignsReceiptContract(t *testing.T) {
	annotations, body := appDecl(t, "campaigns", "queries", "query singleSendReceipt campaignSingleSendById")
	if want := []string{"@actor", "@serverOnly"}; !slices.Equal(annotations, want) {
		t.Errorf("campaignSingleSendById is annotated %v, want %v", annotations, want)
	}
	if got, want := strings.Join(body, " "), "args { receiptId string! } filter row => row.id == args.receiptId shape campaignSingleSendFull"; got != want {
		t.Errorf("campaignSingleSendById is %q, want %q", got, want)
	}
	if _, fields := appDecl(t, "campaigns", "shapes", "shape singleSendReceipt campaignSingleSendFull"); !slices.Contains(fields, "ownerUserId") || !slices.Contains(fields, "accountId") {
		t.Errorf("campaignSingleSendFull shows %v, want the owner and the organization among them", fields)
	}
}

// A step's send settles its own ledger row: the instance reads the row by its
// id, across owners and with internal origin, and writes the provider's verdict
// on it, nothing else.
func TestCampaignsSettleContract(t *testing.T) {
	for _, tc := range []struct {
		file, header string
		annotations  []string
		body         string
	}{
		{"queries", "query delivery providerDeliveryById", []string{"@actor", "@serverOnly", "@cache(0)"},
			"args { deliveryId string! } filter row => actor.isClusterOwner == true && row.id == args.deliveryId shape rowMessageStatusRef"},
		{"mutations", "mutation delivery settleDeferredSingleSend", []string{"@actor", "@serverOnly"},
			`args { deliveryId string! status enum("sent", "failed", "skipped")! lastError string! skipReason string! attempts int! sentAt datetime versionTime datetime! } ` +
				"update { accept { status, lastError, skipReason, attempts, sentAt } stamp { id: args.deliveryId, createdAt: args.versionTime } }"},
	} {
		annotations, body := appDecl(t, "campaigns", tc.file, tc.header)
		if !slices.Equal(annotations, tc.annotations) {
			t.Errorf("%s is annotated %v, want %v", tc.header, annotations, tc.annotations)
		}
		if got := strings.Join(body, " "); got != tc.body {
			t.Errorf("%s is %q, want %q", tc.header, got, tc.body)
		}
	}
}

// A provider's delivery report records its outcome on the row of the message
// it reports: the instance reads the row by its id, across owners and with
// internal origin, its organization, address and last recorded outcome alone,
// and writes the provider's status and the attempt's time on it, nothing
// else. The settle's read of the row is not changed by it.
func TestCampaignsDeliveryReportContract(t *testing.T) {
	for _, tc := range []struct {
		file, header string
		annotations  []string
		body         string
	}{
		{"queries", "query delivery reportedDeliveryById", []string{"@actor", "@serverOnly", "@cache(0)"},
			"args { deliveryId string! } filter row => actor.isClusterOwner == true && row.id == args.deliveryId shape rowReportedDelivery"},
		{"shapes", "shape delivery rowReportedDelivery", []string{"@row"},
			"accountId email providerStatus providerAt journeyId row.createdAt"},
		{"mutations", "mutation delivery recordProviderDelivery", []string{"@actor", "@serverOnly"},
			`args { deliveryId string! providerStatus enum("expanded", "failed", "quarantined", "filtered-spam", "delivered", "bounced", "suppressed")! providerAt datetime! versionTime datetime! } ` +
				"update { accept { providerStatus, providerAt } stamp { id: args.deliveryId, createdAt: args.versionTime } }"},
	} {
		annotations, body := appDecl(t, "campaigns", tc.file, tc.header)
		if !slices.Equal(annotations, tc.annotations) {
			t.Errorf("%s is annotated %v, want %v", tc.header, annotations, tc.annotations)
		}
		if got := strings.Join(body, " "); got != tc.body {
			t.Errorf("%s is %q, want %q", tc.header, got, tc.body)
		}
	}
}

// A journey's step chooses what to do through the template
// campaignJourneyStepWorkflow, and does it through six operations only a
// step's run binds: each is described and names its executor, with no SDK and
// no capability, and the worker refuses a direct call of one. The template
// takes the step's facts and nothing else.
func TestCampaignsStepContract(t *testing.T) {
	raw, err := os.ReadFile("campaigns/builtins.memql")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	for _, tc := range []struct{ name, body string }{
		{"campaignJourneyExit", "reason string!"},
		{"campaignJourneyComplete", ""},
		{"campaignJourneyAdvance", ""},
		{"campaignJourneyWait", ""},
		{"campaignJourneyAwaitConfirmation", ""},
		{"campaignJourneySend", ""},
	} {
		_, body := appDecl(t, "campaigns", "builtins", "builtin "+tc.name)
		if got := strings.Join(body, " "); got != tc.body {
			t.Errorf("%s takes %q, want %q", tc.name, got, tc.body)
		}
		// Every annotation line, its description among them, sorted.
		var annotations []string
		at := slices.Index(lines, "builtin "+tc.name+" {")
		for i := at - 1; i >= 0 && strings.HasPrefix(lines[i], "@"); i-- {
			annotations = append(annotations, lines[i])
		}
		slices.Sort(annotations)
		executor := `@executor("integration.campaigns.` + tc.name + `")`
		if len(annotations) != 2 || !strings.HasPrefix(annotations[0], `@description("`) || len(annotations[0]) <= len(`@description("")`) ||
			annotations[1] != executor {
			t.Errorf("%s is annotated %v, want [@description(...), %s]", tc.name, annotations, executor)
		}
	}
	annotations, body := appDecl(t, "campaigns", "automations", "automation campaignJourneyStepWorkflow")
	if want := []string{"@template"}; !slices.Equal(annotations, want) {
		t.Errorf("campaignJourneyStepWorkflow is annotated %v, want %v", annotations, want)
	}
	const args = "args { kind string! finished bool! exitReason string! subscription string! waiting bool! }"
	if got := strings.Join(body, " "); !strings.HasPrefix(got, args+" ") {
		t.Errorf("campaignJourneyStepWorkflow is %q, want it to take %q", got, args)
	}
}

// A pass of the drain runs through the template campaignJourneyDrainWorkflow
// and four operations only a pass binds, each described and naming its
// executor, with no SDK and no capability. The schedule runs a pass through
// campaignJourneySweep, every 30 seconds on the workbench, from the node that
// holds the lease email-journeys, one pass at a time on that node. The sweep
// names no SDK and no capability either: its handler is the gate, and refuses
// every caller but the schedule before anything is read.
func TestCampaignsDrainContract(t *testing.T) {
	raw, err := os.ReadFile("campaigns/builtins.memql")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	for _, tc := range []struct{ name, capability, body string }{
		{"campaignJourneysToRetire", "campaignJourneysToRetire", ""},
		{"campaignActiveJourneys", "campaignActiveJourneys", ""},
		{"campaignRetireJourney", "campaignRetireJourney", "id string!"},
		{"campaignRunJourney", "campaignRunJourney", "id string!"},
		{"campaignJourneySweep", "journeySweep", ""},
	} {
		_, body := appDecl(t, "campaigns", "builtins", "builtin "+tc.name)
		if got := strings.Join(body, " "); got != tc.body {
			t.Errorf("%s takes %q, want %q", tc.name, got, tc.body)
		}
		// Every annotation line, its description among them, sorted.
		var annotations []string
		at := slices.Index(lines, "builtin "+tc.name+" {")
		for i := at - 1; i >= 0 && strings.HasPrefix(lines[i], "@"); i-- {
			annotations = append(annotations, lines[i])
		}
		slices.Sort(annotations)
		executor := `@executor("integration.campaigns.` + tc.capability + `")`
		if len(annotations) != 2 || !strings.HasPrefix(annotations[0], `@description("`) || len(annotations[0]) <= len(`@description("")`) ||
			annotations[1] != executor {
			t.Errorf("%s is annotated %v, want [@description(...), %s]", tc.name, annotations, executor)
		}
	}
	annotations, body := appDecl(t, "campaigns", "automations", "automation campaignJourneyDrainWorkflow")
	if want := []string{"@template"}; !slices.Equal(annotations, want) {
		t.Errorf("campaignJourneyDrainWorkflow is annotated %v, want %v", annotations, want)
	}
	if want := []string{
		"retiring := builtin campaignJourneysToRetire()",
		"for id in retiring { builtin campaignRetireJourney(id: id) on error continue }",
		"active := builtin campaignActiveJourneys()",
		"for id in active { builtin campaignRunJourney(id: id) on error continue }",
	}; !slices.Equal(body, want) {
		t.Errorf("campaignJourneyDrainWorkflow runs %v, want %v", body, want)
	}
	annotations, body = appDecl(t, "campaigns", "automations", "automation sweepEmailJourneys")
	if want := []string{`@trigger(schedule="*/30 * * * * *", node="workbench", lease="email-journeys")`, "@mode(single)"}; !slices.Equal(annotations, want) {
		t.Errorf("sweepEmailJourneys is annotated %v, want %v", annotations, want)
	}
	if want := []string{"sweep := builtin campaignJourneySweep()"}; !slices.Equal(body, want) {
		t.Errorf("sweepEmailJourneys runs %v, want %v", body, want)
	}
}

// The preferences page lifts an organization's own opt-out through one
// server-only mutation of the suppression row: it changes the organization and
// when the opt-out was lifted, and nothing else, in a version after the row
// it changes.
func TestCampaignsLiftContract(t *testing.T) {
	const header = "mutation suppression liftOrganizationSuppression"
	annotations, body := appDecl(t, "campaigns", "mutations", header)
	if want := []string{"@actor", "@serverOnly"}; !slices.Equal(annotations, want) {
		t.Errorf("%s is annotated %v, want %v", header, annotations, want)
	}
	want := "args { suppressionId string! accountId string! liftedAt datetime! versionTime datetime! } " +
		"update { accept { accountId, liftedAt } stamp { id: args.suppressionId, createdAt: args.versionTime } }"
	if got := strings.Join(body, " "); got != want {
		t.Errorf("%s is %q, want %q", header, got, want)
	}
}

// A person moved from another instance is written once, as that instance held
// them: every field moveRecipient and moveJourneyEnrollment write is
// @createOnly, so a second write over a row that is there changes nothing. The
// moved person is marked as imported, and their address's digest is the one
// addRecipient stamps, which EmailDigest is held to, so a step finds the
// address unchanged. A moved run with no exit reason, error or completion has
// each stamped empty, as an enrollment stamps them, so a read that filters on
// them (waitingEnrollmentsForRecipient) reads it as it reads an enrolled run.
func TestMoveMutationsWriteOnce(t *testing.T) {
	field := regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*):`)
	for header, stamped := range map[string][]string{
		"mutation recipient moveRecipient":                 {`source: "import"`, "emailDigest: hash(lower(trim(args.email)))"},
		"mutation journeyEnrollment moveJourneyEnrollment": {`exitReason: args.exitReason ?? ""`, `lastError: args.lastError ?? ""`, `completedAt: args.completedAt ?? ""`},
	} {
		annotations, body := appDecl(t, "campaigns", "mutations", header)
		var createOnly []string
		for _, annotation := range annotations {
			if list, ok := strings.CutPrefix(annotation, "@createOnly("); ok {
				for name := range strings.SplitSeq(strings.TrimSuffix(list, ")"), ",") {
					createOnly = append(createOnly, strings.Trim(strings.TrimSpace(name), `"`))
				}
			}
		}
		code := strings.Join(body, " ")
		block := func(open string) string {
			_, rest, found := strings.Cut(code, open+" {")
			inner, _, closed := strings.Cut(rest, "}")
			if !found || !closed {
				t.Fatalf("%s has no %s block: %s", header, open, code)
			}
			return inner
		}
		var written []string
		for name := range strings.SplitSeq(block("accept"), ",") {
			written = append(written, strings.TrimSpace(name))
		}
		stamp := block("stamp")
		for _, match := range field.FindAllStringSubmatch(stamp, -1) {
			if match[1] != "id" {
				written = append(written, match[1])
			}
		}
		slices.Sort(createOnly)
		slices.Sort(written)
		if len(createOnly) == 0 || !slices.Equal(createOnly, written) {
			t.Errorf("%s is @createOnly %v, want every field it writes: %v", header, createOnly, written)
		}
		for _, want := range stamped {
			if !strings.Contains(stamp, want) {
				t.Errorf("%s stamps %q, want %s among them", header, stamp, want)
			}
		}
	}
}

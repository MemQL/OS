package live

// wholesale_dsl_test.go -- the access contract of the wholesale app: only its
// own builtins write its rows, the form's construct is an ordinary actor
// builtin any caller reaches, and setting a store up requires the manage part.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWholesaleContracts(t *testing.T) {
	for _, concept := range []string{"concept application", "concept wholesaleSettings", "concept wholesaleTeam", "concept applicationDecision", "concept applicationNotice"} {
		annotations, fields := appDecl(t, "wholesale", "concepts", concept)
		slices.Sort(annotations)
		if want := []string{"@belongsTo(account, stated)", `@rowAuthz(owner="ownerUserId", clusterOwner, account="accountId")`, "@serverWritten"}; !slices.Equal(annotations, want) {
			t.Errorf("%s is annotated %v, want %v", concept, annotations, want)
		}
		for _, field := range fields {
			if strings.HasPrefix(field, "addedBy ") {
				t.Errorf("%s declares %q", concept, field)
			}
		}
	}

	for _, mutation := range []string{"mutation application createApplicationRow", "mutation wholesaleSettings setWholesaleSettingsRow", "mutation applicationDecision appendApplicationDecision",
		"mutation wholesaleTeam setWholesaleTeamRow", "mutation applicationNotice recordApplicationNotice"} {
		annotations, _ := appDecl(t, "wholesale", "mutations", mutation)
		slices.Sort(annotations)
		if want := []string{"@actor", "@serverOnly"}; !slices.Equal(annotations, want) {
			t.Errorf("%s is annotated %v, want %v", mutation, annotations, want)
		}
	}

	// A post reads its own address's applications alone, whole and in any
	// spelling, and no client asks who has applied.
	annotations, body := appDecl(t, "wholesale", "queries", "query application applicationsOfAddress")
	slices.Sort(annotations)
	if want := []string{"@actor", "@cache(0)", "@serverOnly"}; !slices.Equal(annotations, want) ||
		!slices.Contains(body, `filter row => row.storeId == args.storeId && (" " + row.applicantEmail + " ").includes(args.spaced, true)`) {
		t.Errorf("applicationsOfAddress is annotated %v and says %v", annotations, body)
	}

	annotations, args := appDecl(t, "wholesale", "builtins", "builtin wholesaleSubmitApplication")
	slices.Sort(annotations)
	if want := []string{`@args(profile="object")`, `@executor("integration.wholesale.submitApplication")`}; !slices.Equal(annotations, want) {
		t.Errorf("wholesaleSubmitApplication is annotated %v, want %v: no @serverOnly, no capability and no @sdk", annotations, want)
	}
	if want := []string{"storeId string!", "siteId string", "submissionId string", "accountId string",
		"companyName string!", "applicantName string!", "applicantEmail string!", "details object"}; !slices.Equal(args, want) {
		t.Errorf("wholesaleSubmitApplication takes %v, want %v", args, want)
	}

	annotations, args = appDecl(t, "wholesale", "builtins", "builtin wholesaleSetSettings")
	slices.Sort(annotations)
	if want := []string{`@args(profile="object")`, `@executor("integration.wholesale.setWholesaleSettings")`,
		`@requiresCapability("execute", "app:wholesale/manage")`}; !slices.Equal(annotations, want) {
		t.Errorf("wholesaleSetSettings is annotated %v, want %v", annotations, want)
	}
	if want := []string{"storeId string!", "siteId string!", "applicationsOpen bool!", "fields array"}; !slices.Equal(args, want) {
		t.Errorf("wholesaleSetSettings takes %v, want %v", args, want)
	}
	// Where the team is told is set by the same part, in a row of its own: a
	// version of the app that knows no team refuses to write a settings row that
	// holds one.
	annotations, args = appDecl(t, "wholesale", "builtins", "builtin wholesaleSetTeam")
	slices.Sort(annotations)
	if want := []string{`@args(profile="object")`, `@executor("integration.wholesale.setWholesaleTeam")`,
		`@requiresCapability("execute", "app:wholesale/manage")`}; !slices.Equal(annotations, want) {
		t.Errorf("wholesaleSetTeam is annotated %v, want %v", annotations, want)
	}
	if want := []string{"storeId string!", "email string", "senderId string"}; !slices.Equal(args, want) {
		t.Errorf("wholesaleSetTeam takes %v, want %v", args, want)
	}

	// A sealed field is revealed by the store's owners alone, one field at a
	// time, and its values are read by the reveal alone.
	annotations, args = appDecl(t, "wholesale", "builtins", "builtin wholesaleRevealApplicationField")
	slices.Sort(annotations)
	if want := []string{`@args(profile="object")`, `@executor("integration.wholesale.revealApplicationField")`,
		`@requiresCapability("execute", "app:wholesale/reveal")`}; !slices.Equal(annotations, want) {
		t.Errorf("wholesaleRevealApplicationField is annotated %v, want %v", annotations, want)
	}
	if want := []string{"applicationId string!", "field string!"}; !slices.Equal(args, want) {
		t.Errorf("wholesaleRevealApplicationField takes %v, want %v", args, want)
	}
	_, held := appDecl(t, "wholesale", "concepts", "concept application")
	for _, field := range []string{"details object", "sealedDetails object @secret", "sealedFingerprints object"} {
		if !slices.Contains(held, field) {
			t.Errorf("concept application does not hold %q", field)
		}
	}
	_, held = appDecl(t, "wholesale", "concepts", "concept wholesaleSettings")
	if want := []string{"ownerUserId string!", "storeId string!", "siteId string", "accountId string", "applicationsOpen bool!", "applicationFields []object"}; !slices.Equal(held, want) {
		t.Errorf("concept wholesaleSettings holds %v, want %v", held, want)
	}
	for header, want := range map[string][]string{"shape application applicationFull": {"details"},
		"shape wholesaleSettings wholesaleSettingsFull": {"applicationFields"}, "shape wholesaleTeam wholesaleTeamFull": {"email", "senderId", "row.createdAt"}} {
		_, projected := appDecl(t, "wholesale", "shapes", header)
		for _, field := range want {
			if !slices.Contains(projected, field) {
				t.Errorf("%s does not project %s", header, field)
			}
		}
	}
	for _, header := range declared(t, "wholesale/shapes.memql", "shape ") {
		_, projected := appDecl(t, "wholesale", "shapes", header)
		if slices.Contains(projected, "sealedDetails") != (header == "shape application applicationSealed") {
			t.Errorf("%s projects %v: sealedDetails is applicationSealed's alone", header, projected)
		}
	}
	for _, header := range declared(t, "wholesale/queries.memql", "query ") {
		annotations, body := appDecl(t, "wholesale", "queries", header)
		if slices.Contains(body, "shape applicationSealed") && !slices.Contains(annotations, "@serverOnly") {
			t.Errorf("%s reads the sealed values without @serverOnly", header)
		}
	}
	if annotations, _ := appDecl(t, "wholesale", "queries", "query application applicationSealedById"); !slices.Contains(annotations, "@serverOnly") {
		t.Error("applicationSealedById is not @serverOnly")
	}
	if annotations, _ := appDecl(t, "wholesale", "queries", "query applicationDecision applicationDecisionsByIds"); !slices.Contains(annotations, "@serverOnly") || !slices.Contains(annotations, "@actor") {
		t.Fatal("decision list must be a server-only actor read")
	}
	if annotations, _ := appDecl(t, "wholesale", "builtins", "builtin wholesaleRecordDecision"); !slices.Contains(annotations, `@requiresCapability("execute", "app:deployables/wholesale")`) {
		t.Fatal("merchant decision grant missing")
	}
	seeds, err := os.ReadFile("wholesale/seeds.memql")
	if err != nil {
		t.Fatal(err)
	}
	var revealers []string
	for line := range strings.SplitSeq(string(seeds), "\n") {
		if strings.Contains(line, `resourceType: "app:wholesale/reveal"`) {
			role, _, _ := strings.Cut(strings.SplitN(line, `roleSlug: "`, 2)[1], `"`)
			revealers = append(revealers, role)
		}
	}
	if !slices.Equal(revealers, []string{"owner"}) {
		t.Errorf("app:wholesale/reveal is held by %v, want the owner alone", revealers)
	}

	files, err := filepath.Glob("wholesale/*.memql")
	if err != nil || len(files) == 0 {
		t.Fatalf("the wholesale app's DSL: %v %v", files, err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "@version") {
			t.Errorf("%s carries @version", file)
		}
	}
}

// A store's team is told of its applications by the schedule alone: one pass
// at a time, every two minutes, on the workbench. The notice's row and the list
// the pass walks name no applicant; who applied is read by id, by server code
// only, and every read of the pass asks for the instance.
func TestWholesaleNoticeContracts(t *testing.T) {
	annotations, body := appDecl(t, "wholesale", "automations", "automation notifyWholesaleTeam")
	if want := []string{`@trigger(schedule="0 */2 * * * *", node="workbench", lease="wholesale-notices")`, "@mode(single)"}; !slices.Equal(annotations, want) {
		t.Errorf("notifyWholesaleTeam is annotated %v, want %v", annotations, want)
	}
	if want := []string{"told := builtin wholesaleNotifyTeam()"}; !slices.Equal(body, want) {
		t.Errorf("notifyWholesaleTeam runs %v, want %v", body, want)
	}
	annotations, body = appDecl(t, "wholesale", "builtins", "builtin wholesaleNotifyTeam")
	if want := []string{`@executor("integration.wholesale.notifyTeam")`}; !slices.Equal(annotations, want) || len(body) != 0 {
		t.Errorf("wholesaleNotifyTeam is annotated %v with the arguments %v, want %v and none", annotations, body, want)
	}
	fields := func(kind, header string) []string {
		_, body := appDecl(t, "wholesale", kind, header)
		var names []string
		for _, line := range body {
			names = append(names, strings.Fields(line)[0])
		}
		return names
	}
	if got, want := fields("concepts", "concept applicationNotice"), []string{"ownerUserId", "accountId", "siteId", "storeId", "applicationId",
		"appliedAt", "status", "reason", "statusAt", "sentAt", "nextLookAt"}; !slices.Equal(got, want) {
		t.Errorf("a notice holds %v, want %v", got, want)
	}
	if got, want := fields("shapes", "shape application applicationAnnouncement"), []string{"row.id", "companyName", "applicantName", "applicantEmail",
		"submittedAt"}; !slices.Equal(got, want) {
		t.Errorf("a notice is written from %v, want %v", got, want)
	}
	// Whoever reads a store's applications reads their notices, and whoever reads
	// its settings where its team is told.
	for header, shape := range map[string]string{"query applicationNotice applicationNoticesForStore": "shape applicationNoticeFull",
		"query applicationNotice applicationNoticeById": "shape applicationNoticeFull", "query wholesaleTeam wholesaleTeamById": "shape wholesaleTeamFull"} {
		annotations, body := appDecl(t, "wholesale", "queries", header)
		if slices.Contains(annotations, "@serverOnly") || !slices.Contains(annotations, "@actor") || !slices.Contains(annotations, "@cache(0)") ||
			!slices.Contains(body, shape) {
			t.Errorf("%s is annotated %v and says %v", header, annotations, body)
		}
	}
	for _, q := range []struct {
		header string
		lines  []string
	}{
		{"query wholesaleTeam wholesaleTeams", []string{"filter row => actor.isClusterOwner == true", `sort "storeId", "asc"`, "paginate 50", "shape wholesaleTeamFull"}},
		{"query application applicationsToAnnounce", []string{"filter row => actor.isClusterOwner == true && row.storeId == args.storeId && row.submittedAt >= args.since",
			`sort "submittedAt", "asc", "row.createdAt", "asc"`, "paginate 50", "shape applicationWorkRow"}},
		{"query application applicationAnnouncementById", []string{"filter row => actor.isClusterOwner == true && row.id == args.applicationId", "shape applicationAnnouncement"}},
		{"query applicationNotice applicationNoticesDue", []string{`filter row => actor.isClusterOwner == true && row.status in ["unknown", "sent"] && row.nextLookAt <= args.dueBefore`,
			`sort "nextLookAt", "asc"`, "paginate 50", "shape applicationNoticeFull"}},
		{"query applicationNotice applicationNoticesHeld", []string{`filter row => actor.isClusterOwner == true && row.status == "held"`,
			`sort "appliedAt", "asc", "row.createdAt", "asc"`, "paginate 50", "shape applicationNoticeFull"}},
		{"query applicationNotice applicationNoticesByIds", []string{"filter row => actor.isClusterOwner == true && row.id in args.noticeIds", "shape applicationNoticeFull"}},
	} {
		annotations, body := appDecl(t, "wholesale", "queries", q.header)
		for _, flag := range []string{"@actor", "@serverOnly", "@cache(0)"} {
			if !slices.Contains(annotations, flag) {
				t.Errorf("%s is not %s", q.header, flag)
			}
		}
		for _, line := range q.lines {
			if !slices.Contains(body, line) {
				t.Errorf("%s says %v, want %q", q.header, body, line)
			}
		}
	}
}

// declared are the headers of the declarations in file that begin with
// keyword, as appDecl finds them.
func declared(t *testing.T, file, keyword string) []string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var headers []string
	for line := range strings.SplitSeq(string(data), "\n") {
		if header, ok := strings.CutSuffix(line, " {"); ok && strings.HasPrefix(line, keyword) {
			headers = append(headers, header)
		}
	}
	if len(headers) == 0 {
		t.Fatalf("%s declares no %s", file, keyword)
	}
	return headers
}

func TestApplicationStagesProjection(t *testing.T) {
	flags, body := appDecl(t, "wholesale", "queries", "query application applicationsForStages")
	if !slices.Contains(flags, "@actor") || !slices.Contains(flags, "@serverOnly") || !slices.Contains(body, "paginate 1001") || !slices.Contains(body, "shape applicationStageRow") {
		t.Fatal("stage query must be a bounded, server-only actor read")
	}
	_, fields := appDecl(t, "wholesale", "shapes", "shape application applicationStageRow")
	if !slices.Equal(fields, []string{"row.id", "accountId", "siteId", "storeId", "companyName", "submittedAt"}) {
		t.Fatal("queue should project only scope and list fields")
	}
}

func TestMerchantWorkProjections(t *testing.T) {
	for _, q := range []struct{ query, size, shape string }{
		{"query application applicationsForWork", "paginate 1001", "shape applicationWorkRow"},
		{"query wholesaleProgramEvent wholesaleProgramEvidence", "paginate 401", "shape wholesaleProgramRecord"},
	} {
		flags, body := appDecl(t, "wholesale", "queries", q.query)
		if !slices.Contains(flags, "@actor") || !slices.Contains(flags, "@serverOnly") || !slices.Contains(flags, "@cache(0)") || !slices.Contains(body, q.size) || !slices.Contains(body, q.shape) {
			t.Fatal("unbounded or exposed merchant work read", q.query)
		}
	}
	_, fields := appDecl(t, "wholesale", "shapes", "shape application applicationWorkRow")
	if !slices.Equal(fields, []string{"row.id", "ownerUserId", "accountId", "siteId", "storeId", "companyName", "submittedAt"}) {
		t.Fatal("work projection needs owner binding without contact fields")
	}
}

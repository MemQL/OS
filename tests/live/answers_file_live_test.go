//go:build live

package live

// answers_file_live_test.go -- the file of answers of answers_live_test.go: how everybody's
// answers become its lines, and what of them is another than it was.

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// answersFile is what everybody gets today, and answersByRole what they get where roles decide,
// which MEMQL_PLACES=off has the instance do.
func answersFile() string {
	if auth.PlacesDecide() {
		return "tests/live/answers.txt"
	}
	return "tests/live/answers_by_role.txt"
}

// told is what somebody was answered to one question.
type told struct {
	Question, About string
	Facts           []fact
	App             string   // whose the question is, where it is of one app
	Off             []string // of the facts, those of an app that the instance does not have (answers_without_apps_live_test.go)
	Sales           bool     // it tells a sum of the stores (sales_test.go), in the answer or in a letter that came of it
}

// this is whose a record is that the question itself was about.
const this = "this one"

// linesOf are the lines of the file. Each says what somebody gets who asks about something:
//
//	the question | about whose record | what they get | who gets it
//
// What the same people get is one line, and so is what they get of several whose records are
// the same to them.
func linesOf(answers map[string][]told) (out []string) {
	in, outside := map[string][]told{}, map[string][]told{}
	for _, a := range askers() {
		if all, asked := answers[a.name]; asked && a.outside {
			outside[a.name] = withoutNoPlace(all)
		} else if asked {
			in[a.name] = all
		}
	}
	lines, more := linesByQuestion(in, false), linesByQuestion(outside, true)
	seen := map[string]bool{}
	for _, name := range inOrderOfAskers(answers) {
		for _, one := range answers[name] {
			if !seen[one.Question] {
				seen[one.Question] = true
				out = append(append(out, lines[one.Question]...), more[one.Question]...)
			}
		}
	}
	return out
}

// noPlace is how somebody without a place is refused: by the code, and where an answer has none, by
// its sentence.
var noPlace = []string{refuses + "no_place", refuses + "you have no place in this organization"}

// withoutNoPlace has these answers without that refusal, which the head of the file says of whoever
// has no place.
func withoutNoPlace(all []told) []told {
	all = slices.Clone(all)
	for i := range all {
		all[i].Facts = slices.DeleteFunc(slices.Clone(all[i].Facts), func(is fact) bool { return slices.Contains(noPlace, is.Does) })
	}
	return all
}

// linesByQuestion are the lines of each question about what these people get. With byName each
// of them is named, also where all get the same.
func linesByQuestion(answers map[string][]told, byName bool) map[string][]string {
	type about struct{ question, whose string }
	type line struct{ gets, who string }
	var questions []string
	abouts, gets := map[string][]string{}, map[about]map[fact]map[string]bool{}
	fields := map[about]map[fact]map[string]string{} // of a record that they are shown
	for _, name := range inOrderOfAskers(answers) {
		for _, one := range answers[name] {
			at := about{one.Question, one.About}
			if gets[at] == nil {
				gets[at], fields[at] = map[fact]map[string]bool{}, map[fact]map[string]string{}
				if abouts[one.Question] == nil {
					questions = append(questions, one.Question)
				}
				abouts[one.Question] = append(abouts[one.Question], one.About)
			}
			for _, is := range one.Facts {
				with := is.With
				if is.With = ""; is.Whose == one.About && is.Whose != "" {
					is.Whose = this
				}
				if gets[at][is] == nil {
					gets[at][is], fields[at][is] = map[string]bool{}, map[string]string{}
				}
				gets[at][is][name] = true
				fields[at][is][name] += ", " + with
			}
		}
	}
	out := map[string][]string{}
	for _, question := range questions {
		var order []line
		of := map[line][]string{} // whose records they are of which this is said
		for _, whose := range inOrderOfSorts(abouts[question]) {
			facts := gets[about{question, whose}]
			asked := map[string]bool{}
			for _, people := range facts {
				maps.Copy(asked, people)
			}
			for is, told := range fields[about{question, whose}] {
				maps.Copy(facts, someAreTold(is, told))
			}
			by := map[string][]fact{}
			for is, people := range facts {
				who := peopleAre(people, asked)
				if byName {
					who = strings.Join(inOrderOfAskers(people), ", ")
				}
				by[who] = append(by[who], is)
			}
			var lines []line
			for who, facts := range by {
				lines = append(lines, line{factsAre(facts), who})
			}
			slices.SortFunc(lines, func(a, b line) int { return cmp.Or(strings.Compare(a.gets, b.gets), strings.Compare(a.who, b.who)) })
			for _, one := range lines {
				if of[one] == nil {
					order = append(order, one)
				}
				of[one] = append(of[one], whose)
			}
		}
		for _, one := range order {
			whose := strings.Join(of[one], ", ")
			if every := len(abouts[question]); every > 1 && every == len(of[one]) {
				whose = "any"
			}
			out[question] = append(out[question], strings.Join([]string{question, whose, one.gets, one.who}, " | "))
		}
	}
	return out
}

// someAreTold are the fields of a record that not everybody is told who is shown it: a fact of
// its own for each, by who is. Of their own record everybody is told what they have done.
func someAreTold(is fact, told map[string]string) map[fact]map[string]bool {
	out := map[fact]map[string]bool{}
	if is.Whose == theirs || is.Whose == this && strings.HasPrefix(is.Does, "shows user") {
		return out
	}
	for name, fields := range told {
		for _, field := range strings.Split(fields, ", ") {
			if at := (fact{Does: is.Does + "." + field, Whose: is.Whose}); field != "" {
				if out[at] == nil {
					out[at] = map[string]bool{}
				}
				out[at][name] = true
			}
		}
	}
	maps.DeleteFunc(out, func(_ fact, who map[string]bool) bool { return len(who) == len(told) })
	return out
}

// factsAre says several facts in one text: "shows audience: theirs, a Member's; names a Member".
func factsAre(facts []fact) string {
	whose := map[string][]string{}
	for _, is := range facts {
		whose[is.Does] = append(whose[is.Does], is.Whose)
	}
	several := map[string][]string{} // what several facts begin with
	var out []string
	for _, does := range inOrder(whose) {
		if of := inOrderOfSorts(whose[does]); of[0] != "" {
			out = append(out, does+": "+strings.Join(of, ", "))
			continue
		}
		verb, what, _ := strings.Cut(does, " ")
		if slices.Contains([]string{"offers", "holds", "lacks", "names"}, verb) {
			several[verb] = append(several[verb], what)
			continue
		}
		out = append(out, does)
	}
	for _, verb := range inOrder(several) {
		out = append(out, verb+" "+strings.Join(several[verb], ", "))
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}

// peopleAre says who these are in a few words. Everybody is whoever was asked the same.
// Somebody who is like another is named only where the two do not get the same.
func peopleAre(people, asked map[string]bool) string {
	say := func(here bool) (are, not []string) {
		for _, a := range askers() {
			is, other := asked[a.name] && people[a.name] == here, asked[a.like] && people[a.like] == here
			if is && !other {
				are = append(are, a.name)
			} else if asked[a.name] && !is && other {
				not = append(not, a.name)
			}
		}
		return are, not
	}
	if len(people) == len(asked) {
		return "everybody"
	}
	are, not := say(true)
	text := inShort(are)
	if not != nil {
		text += ", but not " + inShort(not)
	}
	if others, but := say(false); but == nil {
		if all := "everybody but " + inShort(others); len(all) < len(text) {
			return all
		}
	}
	return text
}

// inShort names those of one role together: Owner[O] and Owner[M] are Owner[OM], and all of
// them are Owner.
func inShort(names []string) string {
	places := func(names []string) (roles []string, of map[string]string) {
		of = map[string]string{}
		for _, name := range names {
			role, place, _ := strings.Cut(strings.TrimSuffix(name, "]"), "[")
			if _, there := of[role]; !there {
				roles = append(roles, role)
			}
			of[role] += place
		}
		return roles, of
	}
	var everybody []string
	for _, a := range askers() {
		everybody = append(everybody, a.name)
	}
	if auth.PlacesDecide() {
		return ofTheApps(names, everybody)
	}
	_, all := places(everybody)
	roles, these := places(names)
	for i, role := range roles {
		if these[role] != all[role] || len(all[role]) == 1 {
			roles[i] += "[" + these[role] + "]"
		}
	}
	return strings.Join(roles, ", ")
}

// ofTheApps names those with a permission of one app together: campaigns/see and campaigns/write are
// campaigns/see+write, and all of that app are campaigns.
func ofTheApps(names, everybody []string) string {
	permission := regexp.MustCompile(`^([a-z]+)/([a-z-]+)$`)
	of := func(names []string) map[string][]string {
		out := map[string][]string{}
		for _, name := range names {
			if is := permission.FindStringSubmatch(name); is != nil {
				out[is[1]] = append(out[is[1]], is[2])
			}
		}
		return out
	}
	var out []string
	these, all := of(names), of(everybody)
	for _, name := range names {
		is := permission.FindStringSubmatch(name)
		switch {
		case is == nil:
			out = append(out, name)
		case these[is[1]] == nil: // said with the first of its app
		case len(these[is[1]]) == len(all[is[1]]) && len(all[is[1]]) > 1:
			out = append(out, is[1])
			delete(these, is[1])
		default:
			out = append(out, is[1]+"/"+strings.Join(these[is[1]], "+"))
			delete(these, is[1])
		}
	}
	return strings.Join(out, ", ")
}

// inOrderOfAskers are the names of these askers, in the order of askers.
func inOrderOfAskers[V any](of map[string]V) (out []string) {
	for _, a := range askers() {
		if _, here := of[a.name]; here {
			out = append(out, a.name)
		}
	}
	return out
}

// inOrderOfSorts has these in the order in which the sorts of records are named, and any
// others behind them.
func inOrderOfSorts(whose []string) []string {
	rank := func(one string) int {
		if one == this {
			return -1
		}
		for i, sort := range sortsHere() {
			if one == whoseIsIt(sort) {
				return i
			}
		}
		return len(sortsHere())
	}
	return slices.SortedFunc(slices.Values(whose), func(a, b string) int { return cmp.Or(rank(a)-rank(b), strings.Compare(a, b)) })
}

// theHead says in the file how its lines are read.
func theHead() string {
	var likes []string
	for _, a := range askers() {
		if a.like != "" && permission(a.name).ID == "" {
			likes = append(likes, a.name+" is like "+a.like)
		}
	}
	if auth.PlacesDecide() {
		return asComments(theHeadByPlace(likes))
	}
	return asComments(`What everybody gets who asks an instance where roles decide and that has two owners for something, as
tests/live/answers_live_test.go finds it out on a running one. A change by which somebody gets
something else changes a line here, and whoever reviews it sees who that is and what they get now.

A line is a question, whose record it is about, what they get, and who gets that:

    updateSiteStatus, off | theirs, a Member's | changes site: this one | Owner, Developer[ODAM]

` + theQuestions("a Developer") + `Whose record: theirs names whoever asks, in the account that they are in. Those that name somebody
else are in the organization, where nothing else is said. The organization's, a client's and
nobody's name no person, and nobody's are in no account. One client company is open, and one is
closed. "any" is all that this was asked about.

` + whatTheyGet + `Who gets it: one person was asked for each pair of a role on the instance and a place in the
organization. Developer[OM] are two of them, a Developer of the instance who owns the organization
and one who is a Member of it. The places are O for Owner, D for Developer, A for Admin, M for
Member, V for Viewer and - for none, and without brackets it is all of them. Client[M] is a Member
of the open client company and Closed client[M] one of the closed, each a Viewer of the instance
without a place in the organization. "everybody" is whoever was asked this, for not every question
is put to all of them, and nobody is asked about themselves under another name: what the Instance
Owner gets for themselves is said of theirs, and not of the Instance Owner's. Somebody who is like
another is named only where the two do not get the same:

    ` + strings.Join(likes, "\n    ") + "\n")
}

func asComments(text string) string {
	var out strings.Builder
	for line := range strings.Lines(text) {
		out.WriteString(strings.TrimRight("# "+line, " \n") + "\n")
	}
	return out.String() + "\n"
}

// isAnother tells every line that went and every line that came.
func isAnother(t *testing.T, was, is []string) {
	t.Helper()
	had, has := map[string]bool{}, map[string]bool{}
	for _, line := range was {
		had[line] = true
	}
	for _, line := range is {
		has[line] = true
	}
	var out []string
	went, came := 0, 0
	for _, line := range was {
		if !has[line] {
			went++
			out = append(out, "- "+line)
		}
	}
	for _, line := range is {
		if !had[line] {
			came++
			out = append(out, "+ "+line)
		}
	}
	if went+came == 0 {
		return
	}
	// The same question's lines beside each other.
	slices.SortStableFunc(out, func(a, b string) int {
		question := func(line string) string { return strings.SplitN(line[2:], " | ", 2)[0] }
		return strings.Compare(question(a), question(b))
	})
	if len(out) > 400 {
		out = append(out[:400], fmt.Sprint("... and ", went+came-400, " more"))
	}
	t.Errorf("%d answers of %s went and %d came. If they are meant to, write it anew with make answers, and read what git diff says of it.\n%s",
		went, answersFile(), came, strings.Join(out, "\n"))
}

// Why nobody is answered.
const (
	theServerAsks       = "the server alone asks this, at its own times"
	permissionsNotGiven = "permissions are given to people by themselves only where places decide (MEMQL_PLACES)"
	nobodysRoles        = "the Owner and a Manager have no roles"
	placesNotDeciding   = "who is on the team is told only where places decide (MEMQL_PLACES)"
	notByALink          = "whoever looks after the instance does not come in by a link"
	buyersAlone         = "a website's visitor is answered this, and nobody by a call"
	nothingIsShown      = "nothing is shown of a website that is off"
	noWayIn             = "whoever has a website open has not signed in to anything there"
	nothingIsPaused     = "no machine is paused"
	itsOwnCallsDo       = "the kind's guard keeps this for the apps' own calls"
	onItsPage           = "the organization is handed on at the owners' page"
	onItsWebsite        = "a website's visitors do this, and by a call whoever owns the website"
	needsAPass          = "it is for whoever has a pass"
	itsOwnAlone         = "each does this for their own"
	theirOwnRight       = "nobody gives themselves a right, or takes one from themselves"
	theOwnersRight      = "nobody gives a right to whoever owns the instance, or takes one from them"
	aViewerThere        = "whoever comes into a client is a Viewer of the instance"
	titlesAreGone       = "titles and groups are given to people only where roles decide (MEMQL_PLACES)"
	oneRole             = "whoever comes into the organization has the same role on the instance"
)

// byWhoAsks are the refusals that go by who asks, so that somebody else could be answered. Whoever
// gets one has put the question rightly.
var byWhoAsks = regexp.MustCompile(`^(?:refused:|says) (?:` + strings.Join([]string{
	"the server alone", "the Instance Owner alone", "the role \\w+ and those above", "their role writes no records", "it is not theirs", "capability_not_held", "group_capability_missing",
	"organization_forbidden", "organization_owner", "account_access_refused", "account_membership_required", "access_caller_not_permitted", "access_subject_outranks_caller", "person_session_required",
	"badge_grant_restricted", "not_allowed", "role_not_admin", "role_cannot_admit", "target_outranks_caller", "you do not outrank that person", "that account is not one your role", "that person belongs to",
	"no_place", "you have no place in this organization", "row-authz: a row of … is its owner's alone and stays theirs", "managing somebody else's badge", "you cannot issue an enrolment link", ".* is a cluster-owner action", "a personal access token is made and ended by its person", "there is no such work of yours",
}, "|") + ")")

// theAnswer are the words that a call answers a question with. Any other says why it did nothing.
var theAnswer = []string{"says yes", "says no"}

// nobodyIsAnswered are the questions that nobody gets an answer to, each with the reason: a call, one
// of its uses, or one about the records of that sort alone ("the question | whose").
var nobodyEverIsAnswered = map[string]string{
	"fleetWorkstationReserve":                                 "the test instance has no signed workstation release, so it cannot issue or change media",
	"fleetWorkstationProfile":                                 "the test instance has no signed workstation release, so it cannot issue or change media",
	"fleetWorkstationCancel":                                  "the test instance has no signed workstation release, so it cannot issue or change media",
	"fleetWorkstationDownload":                                "the test instance has no signed workstation release, so it cannot issue or change media",
	"fleetWorkstationRebuild":                                 "the test instance has no signed workstation release, so it cannot issue or change media",
	"accessRequestExpirySweep":                                theServerAsks,
	"accountDeletionSweep":                                    theServerAsks,
	"accountAccessUpdate, a place: an Owner's":                "an account has one owner, who hands it on",
	"accountAccessUpdate, another owner | the organization's": onItsPage,
	"accountAccessUpdate, its apps | the organization's":      "the organization has every app",
	"accountNoticesSend":                                      theServerAsks,
	"accountOwnerChangePreview | the organization's":          onItsPage,
	"accountRowsMove, a store, to a closed client":            "nothing goes into an account that has ended",
	"accountRowsMove, an audience, to a client":               "it says itself which account it is in, and is moved in its app",
	"archiveClientAccount | the organization's":               "it is not a client",
	"campaignActiveJourneys":                                  theServerAsks,
	"campaignLinkKey":                                         "the instance has one, and only a new one is made",
	"campaignJourneyAdvance":                                  theServerAsks,
	"campaignJourneyAwaitConfirmation":                        theServerAsks,
	"campaignJourneyComplete":                                 theServerAsks,
	"campaignJourneyExit":                                     theServerAsks,
	"campaignJourneySend":                                     theServerAsks,
	"campaignJourneySweep":                                    theServerAsks,
	"campaignJourneyWait":                                     theServerAsks,
	"campaignJourneysToRetire":                                theServerAsks,
	"campaignRetireJourney":                                   theServerAsks,
	"campaignRunJourney":                                      theServerAsks,
	"campaignSubscribe | a client's person's":                 onItsWebsite,
	"closedChunkCompaction":                                   "nothing here is old enough for it",
	"configureSelfAccount":                                    theServerAsks,
	"customDomainReconcile":                                   theServerAsks,
	"delete a record":                                         "no statement deletes a record",
	"emailOperationSweep":                                     theServerAsks,
	"groupArchiveForAccount":                                  theServerAsks,
	"groupEnsureForAccount":                                   theServerAsks,
	"grantRevoke | the organization's":                        theOwnersRight,
	"grantSet, a right denied | theirs":                       theirOwnRight,
	"grantSet, a right given | theirs":                        theirOwnRight,
	"groupEnsureOperatorMembership":                           theServerAsks,
	"magicLinkExpirySweep":                                    theServerAsks,
	"make v1:deployables:customDomain":                        itsOwnCallsDo,
	"change v1:deployables:customDomain":                      itsOwnCallsDo,
	"make v1:deployables:sitePreviewGrant":                    itsOwnCallsDo,
	"change v1:deployables:sitePreviewGrant":                  itsOwnCallsDo,
	"put away v1:deployables:sitePreviewGrant":                itsOwnCallsDo,
	"make v1:pipelines:sourceCredential":                      itsOwnCallsDo,
	"change v1:pipelines:sourceCredential":                    itsOwnCallsDo,
	"packagePollUpstream":                                     theServerAsks,
	"packageReconcileDeployedVersion":                         theServerAsks,
	"peopleInvite, a developer":                               notByALink,
	"peopleInviteSays, a developer":                           notByALink,
	"publishedProductReviews":                                 buyersAlone,
	"reviewsDraftFromLink":                                    buyersAlone,
	"reviewsSubmitFromLink":                                   buyersAlone,
	"selfAccountAbsent":                                       theServerAsks,
	"usersDueDeletionReminder":                                theServerAsks,
	"wholesaleNotifyTeam":                                     theServerAsks,
	"wholesaleSubmitApplication | a client's person's":        onItsWebsite,
	"asks for a person's role: a Developer | theirs":          "nobody changes their own role",
	"asks for a person's role: an Owner":                      onItsPage,
	"asks for an invitation: a Developer | a client's":        aViewerThere,
	"asks for an invitation: an Admin | a client's":           aViewerThere,
	"asks for an invitation: a Member | a client's":           aViewerThere,
	"asks for an invitation: a Viewer who is an Admin of the account | the organization's": oneRole,
	"asks for an invitation: a Viewer who is to own the account | the organization's":      onItsPage,
	"a call without a sign-in":                                "every call needs one",
	"a connection of a person":                                "an assistant has its door, and nothing else",
	"a website's visitor: its first page when it is off":      nothingIsShown,
	"a website's visitor: its sandbox":                        needsAPass,
	"a website's visitor: its closed part, without a pass":    needsAPass,
	"a website's visitor: its closed part, with a wrong pass": needsAPass,
	"the apps' own page: a call with the browser's cookies":   "a call needs a token, and the sign-in sets no cookie that is taken for one",
	"at the assistants' door: fleet runs fleetPause.resume":   nothingIsPaused,
}

func nobodyIsAnswered() map[string]string {
	out := maps.Clone(nobodyEverIsAnswered)
	if auth.PlacesDecide() {
		maps.Copy(out, nobodyIsAnsweredByPlace)
	} else {
		maps.Copy(out, nobodyIsAnsweredByRole)
	}
	return out
}

// nobodyIsAnsweredByRole are those that there are only where roles decide.
var nobodyIsAnsweredByRole = map[string]string{
	"personPermissionsCheck":                    permissionsNotGiven,
	"personPermissionsCheck, money":             permissionsNotGiven,
	"personPermissionsSet":                      permissionsNotGiven,
	"personPermissionsSet, money":               permissionsNotGiven,
	"personRemoveCheck":                         permissionsNotGiven,
	"personRemove":                              permissionsNotGiven,
	"personBringBack":                           permissionsNotGiven,
	"peopleKeep":                                permissionsNotGiven,
	"peopleRemoved":                             permissionsNotGiven,
	"personRolesCheck":                          permissionsNotGiven,
	"personRolesSet":                            permissionsNotGiven,
	"roleCheck":                                 permissionsNotGiven,
	"roleSave, a new one":                       permissionsNotGiven,
	"roleSave, one that comes with the program": permissionsNotGiven,
	"roleReset":                                 permissionsNotGiven,
	"roleDelete":                                permissionsNotGiven,
	"rolesList":                                 permissionsNotGiven,
	"teamInvite":                                permissionsNotGiven,
	"teamInviteSays":                            permissionsNotGiven,
	"teamPermissions":                           permissionsNotGiven,
	"teamPerson":                                permissionsNotGiven,
	"teamPersonPermissionsCheck":                permissionsNotGiven,
	"teamPersonPermissionsCheck, money":         permissionsNotGiven,
	"teamPersonPermissionsSet":                  permissionsNotGiven,
	"teamPersonPermissionsSet, money":           permissionsNotGiven,
	"teamPersonRolesCheck":                      permissionsNotGiven,
	"teamPersonRolesSet":                        permissionsNotGiven,
	"teamRoleCheck":                             permissionsNotGiven,
	"teamRoleSave, a new one":                   permissionsNotGiven,
	"teamRoleSave, one that comes with the program": permissionsNotGiven,
	"teamRoleReset":                       permissionsNotGiven,
	"teamRoleDelete":                      permissionsNotGiven,
	"teamRoles":                           permissionsNotGiven,
	"teamSuspended":                       permissionsNotGiven,
	"teamLog":                             permissionsNotGiven,
	"teamMine":                            permissionsNotGiven,
	"teamPersonRolesSetSays":              permissionsNotGiven,
	"teamRoleResetSays":                   permissionsNotGiven,
	"teamRoleDeleteSays":                  permissionsNotGiven,
	"teamRemoveCheck":                     permissionsNotGiven,
	"teamRemove":                          permissionsNotGiven,
	"teamRemoveSays":                      permissionsNotGiven,
	"teamKeep":                            permissionsNotGiven,
	"teamKeepSays":                        permissionsNotGiven,
	"teamBringBack":                       permissionsNotGiven,
	"teamBringBackSays":                   permissionsNotGiven,
	"teamErasingGoOn":                     permissionsNotGiven,
	"teamRemoved":                         permissionsNotGiven,
	"erasingGoOn":                         permissionsNotGiven,
	"teamPersonPermissionsSetSays":        permissionsNotGiven,
	"teamPersonPermissionsSetSays, money": permissionsNotGiven,
	"teamRoleSaveSays, a new one":         permissionsNotGiven,
	"teamRoleSaveSays, one that comes with the program": permissionsNotGiven,
	"campaignSubscribe | another Developer's":           onItsWebsite,
	"campaignSubscribe | a Member's":                    onItsWebsite,
	"grantSet, a right denied | the Instance Owner's":   theOwnersRight,
	"grantSet, a right given | the Instance Owner's":    theOwnersRight,
	"myPermissions":                        permissionsNotGiven,
	"permissionsOffered":                   permissionsNotGiven,
	"personPermissions":                    permissionsNotGiven,
	"packageDeploy | the Instance Owner's": "the source is put away",
	"teamPeople":                           placesNotDeciding,
	"ownerFirstLook":                       placesNotDeciding,
	"wholesaleSubmitApplication | another Developer's":                                     onItsWebsite,
	"wholesaleSubmitApplication | a Member's":                                              onItsWebsite,
	"asks for a person kept out | the Organization Owner's":                                "nobody switches an owner off",
	"asks for a token for an account | another Developer's":                                itsOwnAlone,
	"asks for a token for an account | a Member's":                                         itsOwnAlone,
	"asks for an invitation: a Viewer who is a Member of the account | the organization's": oneRole,
	"asks for the end of a session | another Developer's":                                  itsOwnAlone,
	"asks for the end of a session | a Member's":                                           itsOwnAlone,
	"asks for the end of a token for an account | another Developer's":                     itsOwnAlone,
	"asks for the end of a token for an account | a Member's":                              itsOwnAlone,
	"asks for the end of an invitation":                                                    "nobody changes anything of an account that has ended",
	"a Developer's website: a call with the browser's cookies":                             noWayIn,
	"a Developer's website: a passkey touched there":                                       noWayIn,
}

// nobodyIsAnsweredByPlace are those that there are only where places decide. Beside them stands
// whatever is refused as under_permissions: an older way to say who may do what.
var nobodyIsAnsweredByPlace = map[string]string{
	"personPermissionsCheck | a Manager's":                          "a Manager has all but money by their place",
	"personPermissionsCheck | the Owner's":                          "the Owner has all of them",
	"personPermissionsCheck, money | the Owner's":                   "the Owner has all of them",
	"personPermissionsCheck | theirs":                               "nobody changes their own",
	"personPermissionsCheck, money | theirs":                        "nobody changes their own",
	"personPermissionsSet | a Manager's":                            "a Manager has all but money by their place",
	"personPermissionsSet | the Owner's":                            "the Owner has all of them",
	"personPermissionsSet, money | the Owner's":                     "the Owner has all of them",
	"personPermissionsSet | theirs":                                 "nobody changes their own",
	"personPermissionsSet, money | theirs":                          "nobody changes their own",
	"peopleKeep":                                                    "nobody's Manager is gone",
	"personBringBack":                                               "nobody was removed",
	"personRemoveCheck | the Owner's":                               "nobody removes the Owner",
	"personRemove | the Owner's":                                    "nobody removes the Owner",
	"personRemoveCheck | theirs":                                    "nobody removes themselves",
	"personRemove | theirs":                                         "nobody removes themselves",
	"personRolesCheck | the Owner's":                                nobodysRoles,
	"personRolesCheck | a Manager's":                                nobodysRoles,
	"personRolesSet | the Owner's":                                  nobodysRoles,
	"personRolesSet | a Manager's":                                  nobodysRoles,
	"personRolesCheck | theirs":                                     "nobody changes their own",
	"personRolesSet | theirs":                                       "nobody changes their own",
	"teamPersonPermissionsCheck | a Manager's":                      "a Manager has all but money by their place",
	"teamPersonPermissionsCheck | the Owner's":                      "the Owner has all of them",
	"teamPersonPermissionsCheck, money | the Owner's":               "the Owner has all of them",
	"teamPersonPermissionsCheck | theirs":                           "nobody changes their own",
	"teamPersonPermissionsCheck, money | theirs":                    "nobody changes their own",
	"teamPersonPermissionsSet | a Manager's":                        "a Manager has all but money by their place",
	"teamPersonPermissionsSet | the Owner's":                        "the Owner has all of them",
	"teamPersonPermissionsSet, money | the Owner's":                 "the Owner has all of them",
	"teamPersonPermissionsSet | theirs":                             "nobody changes their own",
	"teamPersonPermissionsSet, money | theirs":                      "nobody changes their own",
	"teamPersonRolesCheck | the Owner's":                            nobodysRoles,
	"teamPersonRolesCheck | a Manager's":                            nobodysRoles,
	"teamPersonRolesCheck | theirs":                                 "nobody changes their own",
	"teamPersonRolesSet | the Owner's":                              nobodysRoles,
	"teamPersonRolesSet | a Manager's":                              nobodysRoles,
	"teamPersonRolesSet | theirs":                                   "nobody changes their own",
	"teamRemoveCheck | the Owner's":                                 "nobody removes the Owner",
	"teamRemoveCheck | theirs":                                      "nobody removes themselves",
	"teamRemove | the Owner's":                                      "nobody removes the Owner",
	"teamRemove | theirs":                                           "nobody removes themselves",
	"teamRemoveSays | the Owner's":                                  "nobody removes the Owner",
	"teamRemoveSays | theirs":                                       "nobody removes themselves",
	"teamKeep":                                                      "nobody's Manager is gone",
	"teamKeepSays":                                                  "nobody's Manager is gone",
	"teamBringBack":                                                 "nobody was removed",
	"teamBringBackSays":                                             "nobody was removed",
	"teamErasingGoOn":                                               "nobody waits to be erased",
	"erasingGoOn":                                                   "nobody waits to be erased",
	"teamPersonPermissionsSetSays | a Manager's":                    "a Manager has all but money by their place",
	"teamPersonPermissionsSetSays | the Owner's":                    "the Owner has all of them",
	"teamPersonPermissionsSetSays, money | the Owner's":             "the Owner has all of them",
	"teamPersonPermissionsSetSays | theirs":                         "nobody changes their own",
	"teamPersonPermissionsSetSays, money | theirs":                  "nobody changes their own",
	"teamPersonRolesSetSays | the Owner's":                          nobodysRoles,
	"teamPersonRolesSetSays | a Manager's":                          nobodysRoles,
	"at the assistants' door: people runs teamBringBack.bringBack":  "nobody was removed",
	"at the assistants' door: people runs teamKeep.keep":            "nobody's Manager is gone",
	"personRemove | a Manager's":                                    "the Owner removes a Manager by a passkey, on the page for it",
	"personRemoveCheck | a Manager's":                               "the Owner removes a Manager by a passkey, on the page for it",
	"teamRemove | a Manager's":                                      "the Owner removes a Manager by a passkey, on the page for it",
	"teamRemoveCheck | a Manager's":                                 "the Owner removes a Manager by a passkey, on the page for it",
	"teamRemoveSays | a Manager's":                                  "the Owner removes a Manager by a passkey, on the page for it",
	"teamPersonRolesSetSays | theirs":                               "nobody changes their own",
	"at the owners' page: the organization, to somebody else":       "whoever owns the instance hands on both at once",
	"a member's website: a call with the browser's cookies":         noWayIn,
	"a member's website: a passkey touched there":                   noWayIn,
	"asks for a person's role: a Developer":                         titlesAreGone,
	"asks for a person's role: a Viewer":                            titlesAreGone,
	"at the assistants' door: email":                                "no assistant changes the connection for mail",
	"campaignSubscribe | another member's":                          onItsWebsite,
	"campaignSubscribe | a member's":                                onItsWebsite,
	"campaignSubscribe | a Manager's":                               onItsWebsite,
	"createUser, a developer":                                       titlesAreGone,
	"packageDeploy | the Owner's":                                   "the source is put away",
	"wholesaleSubmitApplication | another member's":                 onItsWebsite,
	"wholesaleSubmitApplication | a member's":                       onItsWebsite,
	"wholesaleSubmitApplication | a Manager's":                      onItsWebsite,
	"peopleGroupAdd":                                                titlesAreGone,
	"peopleGroupAddSays":                                            titlesAreGone,
	"peopleGroupArchive":                                            titlesAreGone,
	"peopleGroupArchiveSays":                                        titlesAreGone,
	"peopleGroupCreate":                                             titlesAreGone,
	"peopleGroupRemove":                                             titlesAreGone,
	"peopleGroupRename":                                             titlesAreGone,
	"peopleGroupRenameSays":                                         titlesAreGone,
	"peopleInvite":                                                  titlesAreGone,
	"peopleInviteSays":                                              titlesAreGone,
	"peopleSetRole":                                                 titlesAreGone,
	"peopleSetRoleSays":                                             titlesAreGone,
	"asks for a token for an account | another member's":            itsOwnAlone,
	"asks for a token for an account | a member's":                  itsOwnAlone,
	"asks for a token for an account | a Manager's":                 itsOwnAlone,
	"asks for the end of a session | another member's":              itsOwnAlone,
	"asks for the end of a session | a member's":                    itsOwnAlone,
	"asks for the end of a session | a Manager's":                   itsOwnAlone,
	"asks for the end of a token for an account | another member's": itsOwnAlone,
	"asks for the end of a token for an account | a member's":       itsOwnAlone,
	"asks for the end of a token for an account | a Manager's":      itsOwnAlone,
	"put away v1:pipelines:sourceCredential | another member's":     itsOwnAlone,
	"put away v1:pipelines:sourceCredential | a member's":           itsOwnAlone,
	"put away v1:pipelines:sourceCredential | a Manager's":          itsOwnAlone,
	"revokeSitePreviewGrant | another member's":                     itsOwnAlone,
	"revokeSitePreviewGrant | a member's":                           itsOwnAlone,
	"revokeSitePreviewGrant | a Manager's":                          itsOwnAlone,
	"revokeSourceCredential | another member's":                     itsOwnAlone,
	"revokeSourceCredential | a member's":                           itsOwnAlone,
	"revokeSourceCredential | a Manager's":                          itsOwnAlone,
	"sourceCredentialRevoke | another member's":                     itsOwnAlone,
	"sourceCredentialRevoke | a member's":                           itsOwnAlone,
	"sourceCredentialRevoke | a Manager's":                          itsOwnAlone,
}

// everyCallIsAnswered holds that somebody gets an answer to each question, or that it is known why
// nobody does. One that everybody is refused may have been put wrongly, and then the file says
// nothing by it. A refusal that goes by who asks is no sign of that. Nor is one about an account that
// has ended, or a record that is in none, where the question is answered about another.
func everyCallIsAnswered(t *testing.T, answers map[string][]told) {
	t.Helper()
	reasons := nobodyIsAnswered()
	answered, refused := map[string]bool{}, map[string]map[string]bool{} // the reasons that say nothing of who asks, by question and by whose
	for _, all := range answers {
		for _, one := range all {
			call, _, _ := strings.Cut(one.Question, ",")
			about := one.Question + " | " + one.About
			if refused[about] == nil {
				refused[about] = map[string]bool{}
			}
			for _, is := range one.Facts {
				yes := !strings.HasPrefix(is.Does, refuses) && !strings.HasPrefix(is.Does, "says ") || is.Does == refuses+theServers || slices.Contains(theAnswer, is.Does)
				for _, name := range []string{call, one.Question, about} {
					answered[name] = answered[name] || yes
				}
				if !yes && !byWhoAsks.MatchString(is.Does) {
					refused[about][is.Does] = true
				}
			}
		}
	}
	for _, about := range slices.Sorted(maps.Keys(refused)) {
		question, whose, _ := strings.Cut(about, " | ")
		call, _, _ := strings.Cut(question, ",")
		known := cmp.Or(reasons[about], reasons[question], reasons[call])
		elsewhere := slices.Contains([]string{theirsUnplaced, nobodys, aClosedPersons, aClosedClients}, whose)
		if auth.PlacesDecide() { // nobody works any more with a client from before, and nothing is done in an older way
			elsewhere = elsewhere || slices.Contains([]string{aClientPersons, aClients}, whose)
			if _, kind, _ := strings.Cut(question, " v1:"); memql.IsPersonal("v1:" + kind) { // nobody writes one of somebody else
				elsewhere = elsewhere || whose != theirs
			}
			if maps.Equal(refused[about], map[string]bool{refuses + "under_permissions": true}) {
				known = "an older way"
			}
		}
		switch {
		case answered[about] && reasons[about]+reasons[question] != "":
			t.Errorf("%s: answered to somebody, and nobodyIsAnswered says that nobody is.", about)
		case answered[about] || known != "" || answered[question] && (len(refused[about]) == 0 || elsewhere):
		default:
			t.Errorf("%s: refused to everybody (%s). Ask it as somebody could be answered (asked), or say in nobodyIsAnswered why nobody is.", about, strings.Join(inOrder(refused[about]), "; "))
		}
	}
	if auth.PlacesDecide() {
		for direct, call := range insteadOf {
			if call, _, _ = strings.Cut(call, ","); !answered[direct] || !answered[call] {
				t.Errorf("%s, and %s instead of it: one of them does nothing for anybody", direct, call)
			}
		}
	}
	for name := range reasons {
		if _, asked := answered[name]; !asked {
			t.Errorf("%s: in nobodyIsAnswered alone.", name)
		}
	}
}

// theQuestions says in the head of the file how its questions are written.
func theQuestions(whose string) string {
	return `Most questions are a call that a client can make, with the use of it where it has several. The
others are said in words:

    read, make, change, put away  a record of this kind, with a statement of their own. Where the
                                  server alone writes a kind, "make or change" is asked once.
    asks for ...                  a request that is not a call: about people, badges, tokens, the
                                  sign-in and the node
    at the owners' page: ...      what the sign-in node does there for somebody who is signed in, up to
                                  where they touch their passkey
    at the passkeys' page: ...    what it shows, after a touch, of their own passkeys and of those of
                                  whoever has this address
    at the assistants' door: ...  what an assistant gets that somebody has connected
    ` + whose + `'s website: ...    what a script there gets while somebody signed in to the apps has
                                  the website open, and beside it the same on the apps' own page
    a website's visitor: ...      what a website gives somebody who has not signed in

`
}

const whatTheyGet = `What they get is that they are refused, and by which rule; whose records they are shown, change or
make, with "this one" for the one it was asked about; which others are named to them, and who;
whether there are any ("counts some"), and a yes or a no; what a page says that they may do
("they mayX") or offers them; and which rights they hold and lack, by their role or "by name".
"is answered" is none of these.

`

// insteadOf are the calls that write a record straight away, which are the Owner's alone, each with
// the call that does it for whoever has the permission. The app of a website asks for the same.
var insteadOf = map[string]string{
	"createPackage": "packageRegisterSource", "createSite": "packageDeploy, which places the websites of a repository", "createStore": "shopifyStorefrontStoreEnsure",
	"removeCustomDomain": "customDomainRemove", "setPackageAutoDeploy": "packageSetAutoDeploy", "updateSiteBundle": "packagePublishSiteVersion", "updateSiteSettings": "siteSettingsSet",
	"updateSiteShopperForms": "siteShopperFormsSet", "updateSiteStoreSettings": "siteStoreSettingsSet", "updateStore": "storeDetailsSet",
}

// theHeadByPlace is what the head says where places decide.
func theHeadByPlace(likes []string) string {
	var writes []string
	for _, call := range slices.Sorted(maps.Keys(insteadOf)) {
		writes = append(writes, call+": "+insteadOf[call])
	}
	var ticks []string
	for _, name := range ofTheTeam() {
		says := name + ": " + permission(name).Says
		if app, _, _ := strings.Cut(name, "/"); permission(name).Needs != "" {
			says += " (and " + app + "/" + permission(name).Needs + ", which it needs)"
		}
		ticks = append(ticks, says)
	}
	return `What everybody gets who asks an instance for something, as tests/live/answers_live_test.go finds it
out on a running one. A change by which somebody gets something else changes a line here, and
whoever reviews it sees who that is and what they get now.

A line is a question, whose record it is about, what they get, and who gets that:

    updateSiteStatus, off | another member's | changes site: this one | Owner, Manager, deployables/publish

` + theQuestions("a member") + `Whose record: theirs names whoever asks. Another member's and a member's are those of two who may
see sources and connect repositories, and there are a Manager's and the Owner's. The organization's
name no person, and nobody's are in no account besides. A client's and a client's person's are those
of a company that is kept from the time in which roles decided. "any" is all that this was asked
about.

` + whatTheyGet + `Who gets it: the Owner has everything. A Manager has every permission of the team but for money, and
Manager with the money has that too. A member has a role that opens nothing, and
nothing ticked. Who is named by a permission is such a member for whom that one is ticked, with what
it needs, and nothing else; a member with the roles of the program has these by their roles alone.
campaigns/see+write are two of them, and campaigns alone is one for each permission of that app:

    ` + strings.Join(ticks, "\n    ") + `

Two people can sign in and have no place in the organization: a removed member, and somebody of a
client's alone. Where no line names them they are refused with no_place, and "everybody" is said
without them.

A record that is written straight away is the Owner's to write: with "make", "change" and "put
away", and with these calls. Everybody else is refused there, also where they have the permission.
For them another call asks for the permission and then does the work:

    ` + strings.Join(writes, "\n    ") + `

Three calls answer the same to everybody here and tell nothing: rbacGovernPrincipal and
rbacCanCreatePrincipal, which say yes, and authCheckPermission, which says no. They go by roles, and
nothing goes by their answer. What somebody may do is what personPermissions and myPermissions say.

An agent provider asks for the person who has connected it. "everybody" is whoever was asked this,
for not every question is put to all of them, and nobody is asked about themselves under another name:
what the Owner gets for themselves is said of theirs, and not of the Owner's. Somebody who is like
another is named only where the two do not get the same:

    ` + strings.Join(likes, "\n    ") + "\n"
}

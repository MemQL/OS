package live

// answers_owner_test.go -- that the Owner gets where places decide (answers.txt) what whoever owned
// both the instance and the organization gets where roles do (answers_by_role.txt). What is
// missing stands here by hand, each with its reason.

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// nowCalled is what the one file calls what the other calls something else. What there is only
// where roles decide has "".
var nowCalled = map[string]string{
	"another Developer's": "another member's", "a Member's": "a member's", "the Organization Owner's": "a Manager's", "the Instance Owner's": "the Owner's",
	"another Developer": "another member", "a Member": "a member", "the Organization Owner": "a Manager", "the Instance Owner": "the Owner",
	"a closed client's owner's": "", "a closed client's person's": "", "a closed client's": "", "a closed client's owner": "", "a closed client's person": "",
}

// getsNothing is an answer by which somebody has nothing that they could miss.
var getsNothing = regexp.MustCompile(` \| (refused: |gets nothing|lacks )[^|]*$`)

// theOwnerGetsAnother are the answers that the Owner does not get, by what a line says of one: the
// question, whose record, and what whoever owned both got.
var theOwnerGetsAnother = []struct{ line, why string }{
	{`read v1:work:work(Goal|Run|Step) \|.*(a|another) member's`, "somebody's work holds the words that they asked with, and is theirs alone"},
	{`(make|change|put away) v1:(common:attachment|identity:account) \|.*`, "what somebody uploads, and what they note of a customer, is written by them alone"},
	{`((read|put away) v1:pipelines:sourceCredential|sourceCredentialRevoke|revokeSourceCredential) \|.*`, "somebody's connection is theirs alone"},
	{`read v1:deployables:package \|  \| shows sourceCredential: .*`, "a repository names the connection of somebody else, and shows nothing of it"},
	{`(read v1:deployables:sitePreviewGrant|revokeSitePreviewGrant) \|.*(a|another) member's`, "a look at a sandbox is of whoever opened it"},
	{`read v1:interface:interface(OwnChoice|Preference|Vote) \|.*(a|another) member's`, "how the apps look to somebody, and what they voted for, is theirs alone"},

	{`accountAccessUpdate, .*`, "there is one organization, and nobody joins or leaves it: they are ticked"},
	{`accountAccess \| .* \| they .*`, "nothing of it is changed that way"},
	{`accountAccess \| the organization's \| (names: somebody's who has no place|shows user: a client's (owner|person)'s)`, "they are not in the organization, and nobody is let in that way"},
	{`(accountlessPlace|accountlessPeople) \|.*`, "whoever is there is in the organization"},
	{`(groupCreate|groupUpdate|groupArchive|groupMemberAdd|groupMemberRemove|peopleGroup(Create|Add|AddSays|Remove|Rename|RenameSays|Archive|ArchiveSays)) \|.*`, "nobody has anything by a group"},
	{`(grantSet(, a right (given|denied))?|grantRevoke|roleCreate|(roleUpdate|roleDeactivate), one (above an Admin|below a Viewer)) \|.*`, "nobody has anything by a grant or by a role that somebody made"},
	{`createClientAccount \|.*`, "there is one organization"},
	{`people(Invite|SetRole)(Says)?(, a developer)? \|.*`, "it gives a role in an account. What somebody may do is ticked"},
	{`(appForMe, people|at the assistants' door: people)(, for one \w+)? \|.* \| offers people(Group(Create|Add|Remove|Rename|Archive)|Invite|SetRole)\.\w+( after a touch)?`, "what is refused is not offered"},
	{`at the assistants' door: people runs people(Group(Create|Add|Remove|Rename|Archive)|Invite|SetRole)\.\w+ \|.*`, "what is refused is not offered"},
	{`(createUser, a developer|asks for a person's role: .*|asks for an invitation: (a Developer|an Admin|a Viewer who is to own the account)) \|.*`, "there is no such title"},
	{`appForMe, identity \|  \| offers identity\.(accounts|groups)`, "nothing is done with them"},
	{`appForMe, identity \|  \| offers ownership\.ownership\.(disable|snooze)`, "one person owns all of it, so there is no reminder to give one half away"},
	{`appForMe, identity \|  \| offers ownership\.organization\.transfer|at the owners' page: the organization, to somebody else \|.*`, "whoever owns the instance hands on all of it at once"},

	{`(read v1:(deployables:(store|customDomain)|email:sendOperation|campaigns:suppression) \|  |(storeBy(Id|Domain)|storeChoices|customDomain(ById|sForSite|Remove)|storeDetailsSet) \| a client's|removeCustomDomain \| a client's \| names site: a client's).*`, "a read shows these of the one organization alone. What the Owner still does with a client's is done to the record itself, as removeCustomDomain and accountRowsMove do"},
	{`appForMe, branding, for one kit \| a client's \|.*`, "a kit of a client is not shown, so nothing is offered for it"},
	{`(shopifyStorefront(StoreEnsure|TokenSet)|storeDetailsSet) \| nobody's \|.*`, "a store is set up once it is in the organization"},

	{`appForMe, deployables, for one website \| .* \| offers deployables\.storeOverrides`, "it is offered as deployables.storeSettings, by the permission for stores"},
	{`at the assistants' door: the apps \|  \| names the app email`, "no program changes a connection"},
	{`deployableDetails \| the organization's \| shows site\.domains: .*|deployableSection, domains \| the organization's \| shows site\.facts: .*`, "every one who sees the website gets it, so the line names the site itself"},

	{`(asks for their own access|(at the assistants' door: fleet reads )?fleetRecipients(\.list)?) \|  \| shows group: .*`, "nobody has anything by a group"},
	{`(invitationById|invitationsForAccount|pendingUserInvitations|peopleInvitations|at the assistants' door: people reads peopleInvitations\.list) \|.* \| names group: .*`, "this invitation is to no group"},
	{`(groupPeople|groupsForUser|peopleGroups|read v1:identity:groupMembership|at the assistants' door: people reads peopleGroups\.list) \| [^|]*\| .*another member('s)?`, "the other member is in no group there"},
	{`groupsForUser \| a member's \| names group: the organization's`, "the member is in the group of all alone"},
	{`at the assistants' door: people reads peopleGroups\.list \|  \| names: a Manager`, "the Manager is in no group there"},
	{`at the assistants' door: people reads peopleGroups\.list \|  \| names group: the organization's`, "it is listed by a name there that says nothing of whose it is"},
	{`accountRowsMove, a store, to the organization \| a client's \| says not_found`, "the Owner moves it there"},
	{`read v1:identity:groupMembership \|  \| shows groupMembership(\.removed(At|By))?: somebody's`, "nobody has been taken out of a group there"},
	{`(auditEventsBy(Actor|Target)|expiredAuditEvents|read v1:identity:auditEvent) \|.* \| (names group(Membership)?: .*|they stand as viewer|says ownership_accept)`, "nothing of the kind has been done there"},
	{`(fleetShare|fleetUnlend|fleetPrivate|at the assistants' door: fleet runs fleetUnlend\.unshare) \|.*`, "the machines are lent to everybody there from the start, so another call changes something"},
	{`change v1:deployables:package \| the organization's \|.*`, "it is read with a Manager's connection there, and whoever owned both had connected it"},
	{`at the assistants' door: email \|  \| is answered`, "no program changes a connection"},
	{`(effectiveAccessForSubject|effectiveCapabilitiesForActor) \|.*(shows grant: the organization's|holds read app:example)`, "the Owner there was given one by a grant"},
	{`peopleList \|  \| shows user\.may: .*`, "a title is what one could give them there"},
}

func TestTheOwnerGetsWhatTheOwnerOfBothGot(t *testing.T) {
	read := func(name string) string {
		text, err := os.ReadFile("tests/live/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	before, now := linesIn(t, read("answers_by_role.txt"), nowCalled), linesIn(t, read("answers.txt"), nil)
	// Of a question, what "any" stands for, which is said in no other line where all get the same.
	every := map[string][]string{}
	for _, line := range slices.Concat(before, now) {
		for _, whose := range line.whose {
			if whose != "any" && !slices.Contains(every[line.asked], whose) {
				every[line.asked] = append(every[line.asked], whose)
			}
		}
	}
	was, is := getsOf(before, "Owner[O]", "an assistant of the Owner", every), getsOf(now, "Owner", "an agent provider of the Owner", every)
	if len(was) < 1000 || len(is) < 1000 {
		t.Fatalf("the files are read as %d and %d answers", len(was), len(is))
	}
	var lines []string
	for _, one := range slices.Sorted(maps.Keys(was)) {
		// Whoever owned both is the Organization Owner, whose things are the Owner's own now.
		if !is[one] && !is[strings.ReplaceAll(one, "a Manager's", "theirs")] && !getsNothing.MatchString(one) {
			lines = append(lines, one)
		}
	}
	used := map[string]bool{}
	for _, line := range lines {
		known := false
		for _, one := range theOwnerGetsAnother {
			if regexp.MustCompile("^(?:" + one.line + ")$").MatchString(line) {
				known, used[one.line] = true, true
			}
		}
		if !known {
			t.Error(line)
		}
	}
	for _, one := range theOwnerGetsAnother {
		if !used[one.line] {
			t.Errorf("%s: nothing differs that way (%s)", one.line, one.why)
		}
	}
}

// aLine is a line of a file of answers.
type aLine struct {
	asked       string
	whose, gets []string
	who         string
}

// linesIn are the lines of a file, with its names of whose something is as the other file has them.
func linesIn(t *testing.T, text string, called map[string]string) (out []aLine) {
	t.Helper()
	name := func(whose string) string {
		if now, other := called[whose]; other {
			return now
		}
		return whose
	}
	for line := range strings.Lines(text) {
		if line = strings.TrimSuffix(line, "\n"); line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, " | ")
		if len(parts) != 4 {
			t.Fatalf("a line of %d parts: %s", len(parts), line)
		}
		one := aLine{asked: strings.Replace(parts[0], "a Developer's website", "a member's website", 1), who: parts[3]}
		for _, whose := range strings.Split(parts[1], ", ") {
			if whose = name(whose); whose != "" || parts[1] == "" {
				one.whose = append(one.whose, whose)
			}
		}
		for _, gets := range oneByOne(parts[2]) {
			does, of, some := strings.Cut(gets, ": ")
			if some && !strings.HasPrefix(gets, "refused") {
				if of = name(of); of == "" {
					continue
				}
				gets = does + ": " + of
			}
			one.gets = append(one.gets, gets)
		}
		out = append(out, one)
	}
	return out
}

// getsOf is what somebody gets by these lines, and at the assistants' door what theirs gets there,
// each "question | whose | one thing".
func getsOf(lines []aLine, who, theirs string, every map[string][]string) map[string]bool {
	out := map[string]bool{}
	for _, line := range lines {
		asks := who
		if strings.HasPrefix(line.asked, "at the assistants' door") {
			asks = theirs
		}
		if !isAmong(asks, line.who) {
			continue
		}
		about := line.whose
		if slices.Equal(about, []string{"any"}) && every[line.asked] != nil {
			about = every[line.asked]
		}
		for _, whose := range about {
			for _, gets := range line.gets {
				if does, of, _ := strings.Cut(gets, ": "); of == "this one" {
					gets = does + ": " + whose
				}
				// "by name" is how a right is held, by a role or as itself.
				out[line.asked+" | "+whose+" | "+strings.TrimSuffix(gets, " by name")] = true
			}
		}
	}
	return out
}

// oneByOne is each thing of what somebody gets: "shows note: theirs, a member's" is two.
func oneByOne(gets string) (out []string) {
	for _, part := range strings.Split(gets, "; ") {
		verb, what, _ := strings.Cut(part, " ")
		does, whose, several := strings.Cut(part, ": ")
		switch {
		case verb == "refused:" || verb == "says":
			out = append(out, part)
		case several:
			for _, one := range strings.Split(whose, ", ") {
				out = append(out, does+": "+one)
			}
		case verb == "offers" || verb == "holds" || verb == "lacks" || verb == "names":
			for _, one := range strings.Split(what, ", ") {
				out = append(out, verb+" "+one)
			}
		default:
			out = append(out, part)
		}
	}
	return out
}

// isAmong reports whether the last part of a line names this one.
func isAmong(who, people string) bool {
	role, place, _ := strings.Cut(strings.TrimSuffix(who, "]"), "[")
	named := func(list string) bool {
		return slices.ContainsFunc(strings.Split(list, ", "), func(one string) bool {
			is, places, some := strings.Cut(strings.TrimSuffix(one, "]"), "[")
			return is == role && (!some || strings.Contains(places, place))
		})
	}
	if people == "everybody" {
		return true
	}
	if but, all := strings.CutPrefix(people, "everybody but "); all {
		return !named(but)
	}
	are, not, _ := strings.Cut(people, ", but not ")
	return named(are) && !named(not)
}

func TestWhoALineNames(t *testing.T) {
	for _, tc := range []struct {
		who, people string
		want        bool
	}{
		{"Owner[O]", "everybody", true},
		{"Owner[O]", "Owner", true},
		{"Owner[O]", "Developer, Owner[DO]", true},
		{"Owner[O]", "Owner[DAMV-]", false},
		{"Owner[O]", "the Owner in Client[M]", false},
		{"Owner[O]", "everybody but Owner", false},
		{"Owner[O]", "everybody but Owner[D], Developer", true},
		{"Owner[O]", "Owner, but not the Owner at Client[M]", true},
		{"Owner", "Manager, a member", false},
		{"Owner", "everybody but a badge of the Owner", true},
	} {
		if got := isAmong(tc.who, tc.people); got != tc.want {
			t.Errorf("%s among %q: %v", tc.who, tc.people, got)
		}
	}
}

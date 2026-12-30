//go:build live

package live

// answers_without_apps_live_test.go -- the questions of answers_live_test.go on an instance whose
// license names no app, or one bundle. Everything is there from before, and nobody gets anything of an
// app that is off, the Owner's reads of the records themselves included.

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/internal/exporting"
	"github.com/MemQL/OS/internal/licensetest"
)

// theCore stands for a license without any app.
const theCore = "the core apps alone"

// staysThere is what somebody gets of the records of an app that is off, or of the app itself, and why:
// "the question | what".
var staysThere = map[string]string{
	"accountAssignmentStatus | shows audience": itsIDAlone,
	"accountConflictLeaveOut | shows audience": itsIDAlone,
	"accountUnplaced | shows audience":         itsIDAlone,
	"accountMoves, all | names store":          itsIDAlone,
	"accountMoves, of one | names store":       itsIDAlone,

	"commerceStatistics | shows site":           ofItsOwn,
	"commerceStatistics | shows store":          ofItsOwn,
	"campaignSendingReadiness | shows site":     ofItsOwn,
	"read v1:campaigns:emailLinks | shows site": ofItsOwn,
	"wholesaleSettingsById | shows store":       ofItsOwn,
	"wholesaleTeamById | shows store":           ofItsOwn,

	"a website's visitor: its closed part, with a pass | changes deployables_access_sessions": websitesGoOn,
	"a website's visitor: its closed part, with a pass | changes deployables_site_access":     websitesGoOn,
}

// theListOfApps says of each app whether it is here.
var theListOfApps = regexp.MustCompile(`^(?:at the assistants' door: settings reads instanceApps\.list|instanceApps) \| offers \w+$`)

// onItsPages is what else somebody gets of Deployables where reviews and wholesale are there and it is
// not: they stand on the pages of the websites. So it is told which websites there are, and of their
// pages these parts alone.
var onItsPages = regexp.MustCompile(`^(?:` + strings.Join([]string{
	`(?:myApps|at the assistants' door: the apps) \| offers deployables`,
	`(?:appForMe, |at the assistants' door: )deployables(?:, for one website)? \| (?:is answered|offers deployable(?:Inventory\.list|Section\.read|Change\.\w+))`,
	`at the assistants' door: deployables reads deployableInventory\.list \| shows (?:site|store)`,
	`deployableInventory(?:, [^|]*)? \| (?:shows (?:site|store)|offers ` + partsOfTheirs + `)`,
	`deployable(?:Section|Change), ` + partsOfTheirs + `(?:[,:] [^|]*)? \| shows (?:site|store)`,
}, "|") + `)$`)

const partsOfTheirs = `(?:review\w*|(?:waiting|published|declined|removed)Reviews|applications|wholesale\w*|access(?:Pending|Failed))`

// ofTwoApps are calls that need another app too, with what of it.
var ofTwoApps = map[string]string{
	"campaignSubscribe": "a website that whoever calls can open",
	"deployableChange, reviewPolicy: startInvitations": "the permission of Campaigns to send",
}

const (
	ofItsOwn     = "its own record or figure says of which website or store it is"
	websitesGoOn = "a website that is live stays online for its visitors"
	itsIDAlone   = "it says in which account a record is or was, by its kind and its id, and nothing that is in it"
)

// ANSWERS_WHO and ANSWERS_WHAT say of whom and of what, as for TestAnswersLive, and ANSWERS_HAS names
// one of these licenses.
func TestAnswersWithoutAppsLive(t *testing.T) {
	bundles := slices.Compact(slices.Sorted(maps.Values(auth.Bundles())))
	if len(bundles) == 0 {
		t.Fatal("no app is in a bundle")
	}
	people := regexp.MustCompile(os.Getenv("ANSWERS_WHO"))
	for _, has := range append([]string{theCore}, bundles...) {
		if only := os.Getenv("ANSWERS_HAS"); only != "" && only != has {
			continue
		}
		who := people.MatchString
		if has != theCore { // whoever can have something of these apps
			who = func(name string) bool {
				app, _, tick := strings.Cut(name, "/")
				return people.MatchString(name) && (name == "Owner" || name == "Manager" || name == aMemberIs || name == "an agent provider of the Owner" ||
					tick && !strings.Contains(app, " ") && auth.Bundles()[app] == has)
			}
		}
		stays := func(what string) bool {
			return staysThere[what] != "" || theListOfApps.MatchString(what) || (auth.Bundles()["reviews"] == has || auth.Bundles()["wholesale"] == has) && onItsPages.MatchString(what)
		}
		t.Run(has, func(t *testing.T) {
			answers := asksEverybody(t, who, "ANSWERS_HAS="+has)
			got := map[string][]string{}
			opened := map[string]bool{}
			for _, name := range inOrderOfAskers(answers) {
				for _, one := range answers[name] {
					if slices.ContainsFunc(one.Facts, func(is fact) bool { return is.Does == refuses+"session_check_unavailable" }) {
						t.Errorf("%s | %s: what it needs could not be read for %s", one.Question, one.About, name)
					}
					for _, is := range one.Off {
						what, _, _ := strings.Cut(is, ":")
						if !stays(one.Question + " | " + what) {
							what := one.Question + " | " + is
							got[what] = append(got[what], name)
						}
					}
					if one.App == "" || auth.Bundles()[one.App] != has {
						continue
					}
					if ofTwoApps[one.Question] == "" && slices.ContainsFunc(one.Facts, func(is fact) bool { return is.Does == refuses+"not_licensed" }) {
						t.Errorf("%s | %s: %s is told that it is not here", one.Question, one.About, name)
					}
					opened[name+" "+one.App] = opened[name+" "+one.App] || slices.ContainsFunc(one.Facts, isGiven)
				}
			}
			for _, what := range inOrder(got) {
				t.Errorf("%s | %s", what, strings.Join(got[what], ", "))
			}
			for app, bundle := range auth.Bundles() {
				if bundle == has && !opened["Owner "+app] {
					t.Errorf("the Owner gets nothing of %s", app)
				}
			}
		})
	}
}

// hasOnly gives the instance a license with this bundle alone, or none, where one is said.
func (w *answering) hasOnly(t *testing.T, bundle string) {
	t.Helper()
	switch bundle {
	case "":
	case theCore:
		licensetest.Names(t)
	default:
		licensetest.Names(t, bundle)
	}
}

// isGiven says whether somebody got something: not a refusal, nor an empty list.
func isGiven(is fact) bool {
	return !strings.HasPrefix(is.Does, refuses) && is.Does != "gets nothing"
}

var aboutARecord = regexp.MustCompile(`^(?:read|make or change|make|change|put away) (v1:\S+)$`)

// onAWebsite are the parts of a website's pages that are of two apps of their own.
var onAWebsite = []struct {
	app  string
	part *regexp.Regexp
}{
	{"reviews", regexp.MustCompile(`^deployable(?:Section|Change), (?:review|(?:waiting|published|declined|removed)Reviews)`)},
	{"wholesale", regexp.MustCompile(`^deployable(?:Section|Change), (?:applications|wholesale|access(?:Pending|Failed))`)},
}

// appOf is the app that somebody is asked about: that of the call or the kind, or the one named.
func (w *answering) appOf(question string) string {
	if is := aboutARecord.FindStringSubmatch(question); is != nil {
		return appOfKind(is[1])
	}
	if named, ok := strings.CutPrefix(question, "appForMe, "); ok {
		app, _, _ := strings.Cut(named, ",")
		return app
	}
	if named, ok := strings.CutPrefix(question, "at the assistants' door: "); ok && !strings.HasPrefix(named, "the ") {
		app, _, _ := strings.Cut(named, ",")
		app, _, _ = strings.Cut(app, " ")
		return app
	}
	for _, one := range onAWebsite {
		if one.part.MatchString(question) {
			return one.app
		}
	}
	name, _, _ := strings.Cut(question, ",")
	for _, fn := range w.calls {
		if fn.Name == name {
			folder, _, _ := strings.Cut(strings.TrimPrefix(fn.Origin, "unified:"), "/")
			return auth.AppOfFolder(folder)
		}
	}
	return ""
}

// appOfKind is the app by license that a kind or a table is of, as it says for the Owner's file.
func appOfKind(kind string) string {
	for app, says := range exporting.Answers() {
		_, is := says.Kinds[kind]
		_, table := says.Tables[kind]
		if is || table {
			return app
		}
	}
	return ""
}

// ofAppsThatAreOff are the facts that somebody should not have been given without the app: all of an
// answer of that app, and in any other what is said of its records, its rights and itself.
func (w *answering) ofAppsThatAreOff(question string, facts []fact) (out []string) {
	if !auth.LicensorNamed() {
		return nil
	}
	off := func(app string) bool { return app != "" && auth.Bundles()[app] != "" && !auth.InstanceHas(app) }
	kindOff := func(name string) bool { // which can be short
		all, here := 0, 0
		for _, c := range w.kinds {
			if shortKind(c.Name) == name {
				all++
				if !off(appOfKind(c.Name)) {
					here++
				}
			}
		}
		return all > 0 && here == 0 || off(appOfKind(name))
	}
	app := w.appOf(question)
	its, others := off(app), app != "" && auth.Bundles()[app] != ""
	for _, is := range facts {
		verb, what, _ := strings.Cut(is.Does, " ")
		switch {
		case !isGiven(is):
			continue
		case its:
		case verb == "names" && others: // a record of an app that is here says by its id what it belongs to
			continue
		case slices.Contains([]string{"shows", "names", "changes", "makes", "ends"}, verb):
			if !kindOff(what) {
				continue
			}
		case verb == "offers":
			if !off(what) {
				continue
			}
		case verb == "holds":
			_, resource, _ := strings.Cut(what, " ")
			if resource, _, _ = strings.Cut(resource, " "); !strings.HasPrefix(resource, "app:") || !off(auth.AppOfResource(resource)) {
				continue
			}
		default:
			continue
		}
		out = append(out, strings.TrimSuffix(fmt.Sprint(is.Does, ": ", cmp.Or(is.Whose, "")), ": "))
	}
	return out
}

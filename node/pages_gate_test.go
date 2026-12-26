package main

// pages_gate_test.go -- the pages in artifacts/ against what the apps offer to
// assistants. It stands here because every app is here, so a page for any of them is
// held to it. It needs no database and no browser: it reads declarations and files.

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/artifacts"
	"github.com/MemQL/OS/discovery"
)

// A page asks for tasks by name, and is published apart from the apps. So a task
// that has another name, or is not offered to assistants, is found here and not by
// whoever has the page open.
func TestPagesAskOnlyForWhatIsOffered(t *testing.T) {
	offered := offeredTasks()
	pages, err := artifacts.Pages("../artifacts")
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range pages {
		into := t.TempDir()
		files, err := page.PutTogether(page.Sample, into)
		if err != nil {
			t.Fatal(err)
		}
		asked := map[string]bool{}
		for _, file := range files {
			if !slices.Contains([]string{".js", ".mjs", ".html"}, filepath.Ext(file)) {
				continue
			}
			text, err := os.ReadFile(filepath.Join(into, file))
			if err != nil {
				t.Fatal(err)
			}
			tasks, unread := tasksIn(string(text), offered)
			for _, name := range tasks {
				if slices.Contains(files, name) {
					continue // a file of the page, such as fleet.js
				}
				asked[name] = true
				if !offered[name] {
					t.Errorf("%s: %s asks for %s, which no app offers to assistants", page, file, name)
				}
			}
			for _, part := range unread {
				t.Errorf("%s: the name of a task stands whole in one string, so that it can be read here, and %s has only a part of one: %s", page, file, part)
			}
		}
		if len(asked) == 0 {
			t.Errorf("%s asks for no task", page)
		}
		t.Logf("%s asks for %q", page, slices.Sorted(maps.Keys(asked)))
	}
}

// Whoever does not have the app of a page is told by the page which one it is, in the words
// of the kit. The instance tells them nothing of it, so the page brings its name, and that
// is the one that everybody else reads.
func TestPagesNameTheirAppToWhoeverLacksIt(t *testing.T) {
	pages, err := artifacts.Pages("../artifacts")
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range pages {
		into := t.TempDir()
		files, err := page.PutTogether(page.Sample, into)
		if err != nil {
			t.Fatal(err)
		}
		want, _, _ := discovery.Registered(page.App)
		named := false
		for _, file := range files {
			if filepath.Ext(file) != ".js" {
				continue
			}
			text, err := os.ReadFile(filepath.Join(into, file))
			if err != nil {
				t.Fatal(err)
			}
			for _, call := range lacksApp.FindAllStringSubmatch(string(text), -1) {
				named = named || call[1] == want
			}
		}
		if want == "" || !named {
			t.Errorf("%s nowhere says withoutApp(…, '%s'), so whoever does not have the app is not told which one it is", page, want)
		}
	}
}

// The ways in which a page may write the name of a task are read or refused. The rule is
// there for an oversight, and does not see a name whose beginning is put together inside a
// template (`${app}Pause.goOn`), one that is escaped from its first letter on, one that is
// fetched from elsewhere, or a key that is set later (ways.fleetPause = 'goOn'). Whoever has
// the page open finds those: the instance refuses a task that is not offered.
func TestHowAPageMayWriteATask(t *testing.T) {
	offered := map[string]bool{"fleetPause.resume": true, "workMine.list": true}
	for _, tc := range []struct {
		text   string
		tasks  []string
		unread bool
	}{
		{`run('fleetPause.resume')`, []string{"fleetPause.resume"}, false},
		{`run("fleetPause.goOn")`, []string{"fleetPause.goOn"}, false},
		{"run(`fleetPause.goOn`)", []string{"fleetPause.goOn"}, false},
		{`['fleetPause.resume','workMine.list',"fleetGone.list"]`, []string{"fleetPause.resume", "workMine.list", "fleetGone.list"}, false},
		{`<button data-task="workMine.list">`, []string{"workMine.list"}, false},
		{`run('fleetPause.' + 'goOn')`, nil, true},
		{`run("fleetPause" + '.goOn')`, nil, true},
		{"run('fleetPause.' +\n  way)", nil, true},
		{"run(`fleetPause.${'goOn'}`)", nil, true},
		{"run(`fleetPause.${way}`)", nil, true},
		{"run(`workMine${way}`)", nil, true},
		{`run('fleetPause\u002egoOn')`, nil, true},
		{`run('fleetPause.resume' + 'd')`, nil, true},
		{`run('a' + 'fleetPause.resume')`, nil, true},
		{`run(['fleetPause', 'goOn'].join('.'))`, nil, true},
		{`run('fleet' + way)`, nil, true},
		{"run(`fleet${way}`)", nil, true},
		{`run('fleetPause.resume'.replace('resume', way))`, nil, true},
		{`const ways = { fleetPause: 'goOn' };`, nil, true},
		{"const ways = {\n  a: 1,\n  workMine :way };", nil, true},
		{`const ways = { "fleetPause": 'goOn' };`, nil, true},
		{`const ways = { ['fleetPause']: 'goOn' };`, nil, true},
		{`const app = 'fleet', words = "fleet machines", at = 'work';`, nil, false},
		{`const kinds = { fleet: 'machines', fleetingly: 1, noFleetPause: 2, 'work': 3 };`, nil, false},
		{`// a page may say fleetPause: it goes on later`, nil, false},
		{`// fleetPause.goOn is what the app calls it`, nil, false},
	} {
		tasks, unread := tasksIn(tc.text, offered)
		if !slices.Equal(tasks, tc.tasks) || len(unread) > 0 != tc.unread {
			t.Errorf("%s\nis read as %q, and not read is %q", tc.text, tasks, unread)
		}
	}
}

// offeredTasks is every task that an app of the node offers to assistants.
func offeredTasks() map[string]bool {
	offered := map[string]bool{}
	for _, m := range discovery.Marks() {
		offered[m.Operation+"."+m.Intent] = true
		if m.Offered.Action != nil {
			for _, form := range m.Offered.Action.Intents {
				offered[m.Operation+"."+form.Intent] = true
			}
		}
	}
	return offered
}

var (
	// whole is the name of a task in a string of its own.
	whole = regexp.MustCompile("'[a-z][A-Za-z]*\\.[a-z][A-Za-z]*'|\"[a-z][A-Za-z]*\\.[a-z][A-Za-z]*\"|`[a-z][A-Za-z]*\\.[a-z][A-Za-z]*`")
	// lacksApp is where a page says that somebody does not have its app, by the app's name.
	lacksApp = regexp.MustCompile(`\bwithoutApp\([^()']*'([^'\\]+)'`)
	// before and after are what makes such a string a part of something longer.
	before = regexp.MustCompile(`(\+|\$\{)\s*$`)
	after  = regexp.MustCompile(`^\s*[+.]`)
	// appID is what the name of every operation begins with, and a capital follows.
	appID = regexp.MustCompile(`^[a-z]+`)
)

// tasksIn is each task that a text asks for by its whole name, and every string that is
// or could be a part of such a name: one that begins as a task of these apps does, or an
// app's id that something is added to. An object's key that begins so is one as well.
func tasksIn(text string, offered map[string]bool) (tasks, unread []string) {
	rest := []byte(text)
	for _, at := range whole.FindAllStringIndex(text, -1) {
		if before.MatchString(text[:at[0]]) || after.MatchString(text[at[1]:]) {
			unread = append(unread, text[at[0]:at[1]]+" with something added")
		} else {
			tasks = append(tasks, text[at[0]+1:at[1]-1])
		}
		for i := at[0]; i < at[1]; i++ {
			rest[i] = ' '
		}
	}
	ids := map[string]bool{}
	for task := range offered {
		ids[appID.FindString(task)] = true
	}
	apps := strings.Join(slices.Sorted(maps.Keys(ids)), "|")
	begun := regexp.MustCompile("['\"`](" + apps + ")([A-Z][^'\"`\\n]*|\\$\\{|['\"`]\\s*(\\+|\\.concat))")
	key := regexp.MustCompile("(?m)(?:^|[{,])\\s*(?:" + apps + ")[A-Z][\\w$]*\\s*:")
	unread = append(unread, begun.FindAllString(string(rest), -1)...)
	return tasks, append(unread, key.FindAllString(string(rest), -1)...)
}

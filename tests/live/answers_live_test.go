//go:build live

package live

// answers_live_test.go -- what everybody gets who asks for something, on an instance with two
// owners. One person for every pair of the roles, and those beside them for whom a rule of its
// own holds, are each asked everything that a client can call, and for every kind of record
// whether they can read, make, change and put away one that is theirs, somebody else's or
// nobody's. What they get is in answers.txt, and answers_file_live_test.go says how.
//
// Each of them has an instance of their own, in a process of its own, for the roles and rights
// that the Engine has loaded are the same for a whole process.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// What the environment can say to this test: ANSWERS_WRITE=1 has it write the file anew.
// ANSWERS_WHO and ANSWERS_WHAT are patterns that have it ask only some people or some
// questions; it then prints their answers, and holds them against nothing. ANSWERS_RAW is a
// folder into which it writes what each of them sent and got, word for word.
func TestAnswersLive(t *testing.T) {
	who, into := os.Getenv("ANSWERS_ASKER"), os.Getenv("ANSWERS_INTO")
	some := os.Getenv("ANSWERS_WHO")+os.Getenv("ANSWERS_WHAT") != ""
	what, people := regexp.MustCompile(os.Getenv("ANSWERS_WHAT")), regexp.MustCompile(os.Getenv("ANSWERS_WHO"))
	if who != "" {
		text, err := json.Marshal(answersOf(t, who, what))
		if err == nil {
			err = os.WriteFile(into, text, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	answers := asksEverybody(t, people.MatchString)
	if t.Failed() {
		return
	}
	is := linesOf(answers)
	if auth.PlacesDecide() {
		nobodyIsToldTheSales(t, answers, some)
	}
	if some {
		t.Log("\n" + strings.Join(is, "\n"))
		return
	}
	everyCallIsAnswered(t, answers)
	if os.Getenv("ANSWERS_WRITE") != "" {
		if err := os.WriteFile(answersFile(), []byte(theHead()+strings.Join(is, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	text, err := os.ReadFile(answersFile())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(text), theHead()) {
		t.Errorf("the head of %s is not what theHead says: write it anew with make answers", answersFile())
	}
	was := slices.DeleteFunc(strings.Split(string(text), "\n"), func(line string) bool { return line == "" || strings.HasPrefix(line, "#") })
	isAnother(t, was, is)
}

// asksEverybody asks everybody of whom who says yes, each in a process of its own, which gets more in
// its environment.
func asksEverybody(t *testing.T, who func(name string) bool, more ...string) map[string][]told {
	t.Helper()
	answers := map[string][]told{}
	var mu sync.Mutex
	var all sync.WaitGroup
	at := make(chan bool, 8)                                               // as many at once
	ports, _ := strconv.Atoi(cmp.Or(os.Getenv("LIVE_PORT_BASE"), "18460")) // as scripts/live.sh has them
	folder := t.TempDir()
	for i, a := range askers() {
		if !who(a.name) {
			continue
		}
		all.Go(func() {
			at <- true
			defer func() { <-at }()
			file := filepath.Join(folder, fmt.Sprint(i))
			asks := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAnswersLive$", "-test.count=1", "-test.timeout=20m")
			asks.Env = append(os.Environ(), "ANSWERS_ASKER="+a.name, "ANSWERS_INTO="+file, fmt.Sprint("LIVE_PORTS=", ports+1540+100*i))
			asks.Env = append(asks.Env, more...)
			says, err := asks.CombinedOutput()
			var got []told
			if text, readErr := os.ReadFile(file); err != nil || readErr != nil || json.Unmarshal(text, &got) != nil {
				t.Errorf("%s was not asked everything: %v\n%s", a.name, err, lastOf(says))
				return
			}
			mu.Lock()
			defer mu.Unlock()
			answers[a.name] = got
		})
	}
	all.Wait()
	return answers
}

// lastOf is the end of what a process said, without what its nodes have logged.
func lastOf(says []byte) string {
	var out []string
	for line := range bytes.Lines(says) {
		if !bytes.HasPrefix(line, []byte("{")) && !bytes.Contains(line, []byte(": node error ")) {
			out = append(out, strings.TrimRight(string(line), "\n"))
		}
	}
	return strings.Join(out[max(0, len(out)-400):], "\n")
}

// question is one thing that everybody is asked, about each of these whose it can be.
type question struct {
	text  string
	about []string
	asks  func(whose string) answered
	ends  bool // it can end the session or the connection in which it is asked, which is told a little later
}

// nobodyIsToldTheSales holds that no answer tells a sum of the stores to anybody who does not have
// the money, and that whoever has it is told.
func nobodyIsToldTheSales(t *testing.T, answers map[string][]told, some bool) {
	t.Helper()
	for _, a := range askers() {
		is := slices.ContainsFunc(answers[a.name], func(one told) bool { return one.Sales })
		if is && !a.money {
			for _, one := range answers[a.name] {
				if one.Sales {
					t.Errorf("%s | %s: it tells %s a sum of the sales", one.Question, one.About, a.name)
				}
			}
		}
		if a.money && !a.assistant && !is && !some { // no assistant is offered the report
			t.Errorf("%s has the money, and is told no sum: then this test finds nothing", a.name)
		}
	}
}

// answersOf has this one come to an instance of their own, and asks them everything.
func answersOf(t *testing.T, who string, what *regexp.Regexp) (out []told) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	w := func() *answering {
		if auth.PlacesDecide() {
			return inThePlaces(t, ctx)
		}
		return newAnswering(t, ctx)
	}()
	all := askers()
	is := all[slices.IndexFunc(all, func(a asker) bool { return a.name == who })]
	p := is.comes(t, w)
	w.chosen = is.at
	var questions []question
	switch {
	case p == nil:
		w.furnishes(t, w.owner, is)
		questions = w.ofVisitors(t)
	case is.assistant:
		w.furnishes(t, p, is)
		questions = w.ofAssistants(t, p)
	case is.shut:
		w.furnishes(t, p, is)
		suspend(t, ctx, w.owner, p.id, true)
		w.settles(t)
		questions = w.ofOneKeptOut(t, p)
	default:
		w.furnishes(t, p, is)
		w.loses = is.loses
		w.comesBack(t, p)
		questions = slices.Concat(w.ofKinds(t, p), w.ofCalls(t, p, who), w.ofRequests(t, p))
	}
	var raw strings.Builder
	defer func() {
		if folder := os.Getenv("ANSWERS_RAW"); folder != "" {
			if err := os.WriteFile(filepath.Join(folder, strings.ReplaceAll(who, "/", " ")+".txt"), []byte(raw.String()), 0o600); err != nil {
				t.Error(err)
			}
		}
	}()
	w.hasOnly(t, os.Getenv("ANSWERS_HAS"))
	w.posted.opens()
	at := w.marks(t)
	for i, one := range questions {
		if !what.MatchString(one.text) {
			continue
		}
		for _, whose := range one.about {
			start := time.Now()
			got := one.asks(whose)
			took := time.Since(start)
			for _, missing := range inOrder(w.missing) {
				t.Errorf("%s | %s: it names %s, and there is none. Make it (makeRecords), or do not ask about it.", one.text, whose, missing)
			}
			clear(w.missing)
			said := got.body
			if got.refused != "" {
				said = w.why.last
			}
			changes := w.written(t, at)
			facts := w.comesTo(t, got, changes)
			for i := range facts {
				facts[i].Whose = whoseIsIt(facts[i].Whose)
			}
			out = append(out, told{Question: one.text, About: whoseIsIt(whose), Facts: facts, App: w.appOf(one.text), Off: w.ofAppsThatAreOff(one.text, facts), Sales: w.sums.tellsASum(got.body + "\n" + got.raw + "\n" + w.posted.opens())})
			fmt.Fprintf(&raw, "%s | %s | %v | answered in %v, looked at in %v\n    %s\n    %s\n", one.text, whose, out[len(out)-1].Facts, took, time.Since(start)-took, got.asked, said)
			w.putBack(t, at, changes)
			if (got.ended || one.ends) && i < len(questions)-1 {
				w.comesBack(t, p)
				at = w.marks(t)
			}
		}
	}
	return out
}

// ofCalls are the questions that are a call: each that a client can make, in each of its uses.
func (w *answering) ofCalls(t *testing.T, p *livePerson, who string) (out []question) {
	t.Helper()
	for _, fn := range w.calls {
		for _, one := range w.asksOf(fn) {
			if one.by != nil && !one.by(who) {
				continue
			}
			text := fn.Name
			if one.what != "" {
				text += ", " + one.what
			}
			out = append(out, question{text: text, about: w.aboutWhom(one), ends: fn.Name == "accountSwitch", asks: func(whose string) answered {
				return w.asks(p, fn.Name, w.statement(t, p, fn, one, whose))
			}})
		}
	}
	return out
}

// comesBack connects somebody anew: a person with their passkey, and whoever has none with
// what they were given. Who has chosen an account does so again.
func (w *answering) comesBack(t *testing.T, p *livePerson) {
	t.Helper()
	if w.loses != nil {
		w.ticks(t, p, withNeeds(t, w.loses))
	}
	if p.passkey != nil {
		w.again(t, p)
	} else {
		p.connect(t, w.ctx, w.api)
	}
	if w.chosen != "" {
		w.does(t, p, "builtin accountSwitch", fm{"accountId": w.chosen})
		p.connect(t, w.ctx, w.api)
	}
	w.does(t, p, "query currentUser", nil) // the first call of a session writes down which account it is in
	if w.loses != nil {
		if auth.InstanceHas("campaigns") && len(p.mustRows(t, w.ctx, "audiences", "query audiences()")) == 0 {
			t.Fatal("they have nothing yet that they could lose")
		}
		w.ticks(t, p, []string{})
	}
	w.findsItsOwn(t)
}

// furnishes puts into the instance what this person is asked about, and ends the closed client.
func (w *answering) furnishes(t *testing.T, p *livePerson, is asker) {
	t.Helper()
	w.home = cmp.Or(is.home, w.home)
	w.people[theirs], w.people[theirsUnplaced] = p, p
	w.furnishesAccount(t, "self")
	if auth.PlacesDecide() {
		w.furnishesFromBefore(t)
	} else {
		w.groups["self"] = w.makesAGroup(t, "self")
		w.changesPlaces(t, w.owner, "self", fm{"operation": "groupMembers", "groupId": w.groups["self"], "userIds": []any{"somemember"}})
	}
	if !is.stray { // who is in none of its groups
		w.isInAGroup(t, p)
	}
	w.machine = pairMachine(t, w.ctx, w.owner, w.sites, "studio")
	if auth.PlacesDecide() { // it works for everybody who may use Fleet
		w.does(t, w.owner, "builtin fleetShare", fm{"id": w.machine, "share": fm{"everyone": true}})
	}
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
	// Once a minute every node adds to its entry how it reaches the others. Here each has before anybody asks.
	w.runs(t, `UPDATE "`+theRecords+`" SET payload = payload || '{"mesh": {"receives": true}}' WHERE concept = 'v1:cluster:node' AND payload->'mesh' IS NULL`)
	w.makeRecords(t, sortsHere())
	w.does(t, w.owner, "builtin fleetModelUse", fm{"size": "small", "model": aModel, "chosen": true})
	for _, account := range slices.DeleteFunc(slices.Clone(theAccounts), notHereToday) { // whose store was placed there
		w.runs(t, `INSERT INTO account_row_moves (concept, row_id, to_account, moved_by) VALUES ($1, $2, $3, $4)`, storeKind, w.records[storeKind][account].id, w.accountOf(account), w.owner.id)
	}
	// A record of which nobody can tell yet in which account it belongs.
	w.runs(t, `INSERT INTO account_assignment_conflict (concept, row_id, kind) VALUES ($1, $2, 'undetermined')`, audienceKind, w.records[audienceKind][aMembers].id)
	if auth.PlacesDecide() {
		w.sells(t)
	} else {
		w.closes(t)
	}
	w.findsItsOwn(t)
	w.writesDown(t)
}

// furnishesAccount makes what only the apps make well: a brand kit with its pictures, the
// looks of a screen.
func (w *answering) furnishesAccount(t *testing.T, account string) {
	t.Helper()
	made := w.does(t, w.owner, "builtin brandKitCreate", fm{"accountId": account, "name": "Harbor", "light": lightKit, "dark": darkKit, "offered": true})[0]
	w.does(t, w.owner, "builtin brandAssetUpload", fm{"accountId": account, "kitId": made["kitId"], "expectedRevision": made["revision"], "kind": "logo", "mode": "light", "content": aLogo, "description": "Logo"})
	made = w.does(t, w.owner, "builtin interfaceVersionGenerate", fm{"accountId": account, "screen": "os/home", "count": 2})[0]
	for _, version := range made["versions"].([]any) {
		id := fmt.Sprint(version.(map[string]any)["id"])
		record := sha256.Sum256([]byte(strings.Join([]string{"interfaceVersion", accountKind + ":" + account, "os/home", id}, "\x00")))
		w.screens[account], w.looks[hex.EncodeToString(record[:16])] = id, id
	}
}

func (w *answering) makesAGroup(t *testing.T, account string) string {
	t.Helper()
	return fmt.Sprint(w.does(t, w.owner, "builtin groupCreate", fm{"accountId": account, "name": "A group"})[0]["groupId"])
}

// isInAGroup makes a group of the account that this person is in, with them in it.
func (w *answering) isInAGroup(t *testing.T, p *livePerson) {
	t.Helper()
	account := accountKind + ":" + w.home
	group := w.holds(theirs, groupKind, "")
	group.fields = fm{"accountId": account, "name": group.word, "description": "", "kind": "custom", "status": "active", "ownerUserId": ""}
	place := w.holds(theirs, membershipKind, "")
	delete(w.all, membershipKind+":"+place.id)
	place.id = group.id + "-" + p.id
	w.all[membershipKind+":"+place.id] = place
	place.fields = fm{"accountId": account, "groupId": groupKind + ":" + group.id, "userId": userKind + ":" + p.id, "status": "active", "origin": "added", "addedBy": w.owner.id, "ownerUserId": ""}
	w.stores(t, []*held{group, place})
}

// closes ends the client company that is to be closed, and waits until the groups of its people
// have ended with it.
func (w *answering) closes(t *testing.T) {
	t.Helper()
	w.does(t, w.owner, "mutation archiveClientAccount", fm{"accountId": closedClient})
	for until := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var status string
		if err := w.db.QueryRowContext(w.ctx, `SELECT payload->>'status' FROM "`+theRecords+`" WHERE id = $1 ORDER BY "createdAt" DESC LIMIT 1`, groupKind+":acct-"+closedClient).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status == "archived" {
			return
		}
		if time.Now().After(until) {
			t.Fatalf("the group of the closed client's people is %s", status)
		}
	}
}

// statement is how somebody asks a call about whose something is.
func (w *answering) statement(t *testing.T, p *livePerson, fn *memql.Function, one ask, whose string) string {
	t.Helper()
	of := &held{whose: whose, word: w.newWord()}
	args := w.fills(maps.Clone(one.args), of).(map[string]any)
	if one.page != "" {
		args["revision"] = w.revision(t, p, one.page, with(args, one.reads))
	}
	kind := fn.FunctionKind
	if kind == "" {
		kind = "query"
	}
	return call(t, kind+" "+fn.Name, args)
}

func (w *answering) callNamed(name string) *memql.Function {
	return w.calls[slices.IndexFunc(w.calls, func(fn *memql.Function) bool { return fn.Name == name })]
}

// revision is what the page says that goes with these arguments, as this person reads it. To
// whom the page is closed, it is told as the Instance Owner reads it: they are refused because
// of who they are, and not because they ask about an old one.
func (w *answering) revision(t *testing.T, p *livePerson, page string, args fm) any {
	t.Helper()
	read := maps.Clone(args)
	fields := w.callNamed(page).BuiltinArgs.Fields
	maps.DeleteFunc(read, func(name string, _ any) bool {
		return name == "operation" || name == "revision" || !slices.ContainsFunc(fields, func(f *memql.FunctionArgsField) bool { return f.Name == name })
	})
	statement := call(t, "builtin "+page, read)
	reads := func(p *livePerson) any {
		result, err := p.queries.ExecuteNamed(w.ctx, page, statement)
		if err != nil || len(result.Rows()) != 1 {
			return nil
		}
		row := result.Rows()[0]
		if row["rolesRevision"] != nil {
			return row["rolesRevision"]
		}
		return row["revision"]
	}
	if is := reads(p); is != nil {
		return is
	}
	if _, known := w.revisions[statement]; !known {
		if w.revisions[statement] = reads(w.owner); w.revisions[statement] == nil {
			w.revisions[statement] = "none"
		}
	}
	return w.revisions[statement]
}

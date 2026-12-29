//go:build live

package live

// answers_facts_live_test.go -- what an answer comes to, for answers_live_test.go: whether
// somebody is refused, and by which rule; whose records they are shown, and who is named to
// them; what a page says that they may do; and what they have written. These are the same
// each time, where ids, times and the order of things are not.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
)

// answered is what somebody was answered.
type answered struct {
	asked   string // what was sent
	body    string // what a client got, as JSON
	refused string // the rule by which, where somebody is
	ended   bool   // the connection
	more    []fact // what is not in the body
	raw     string // all that came, where the body is not all of it
}

func (w *answering) asks(p *livePerson, name, statement string) answered {
	ctx, cancel := context.WithTimeout(w.ctx, time.Minute)
	defer cancel()
	result, err := p.queries.ExecuteNamed(ctx, name, statement)
	if ctx.Err() != nil {
		w.why.t.Fatalf("no answer within a minute: %s", statement)
	}
	out := answered{asked: statement}
	if err != nil {
		out.raw = err.Error()
		var refused *client.QueryError
		if out.ended = !errors.As(err, &refused); !out.ended {
			out.refused = whyOf(w.why.of(refused.Reference), fmt.Sprint(refused.Code), refused.ProtocolCode)
		}
		return out
	}
	body, _ := json.Marshal(result.Raw())
	out.body = string(body)
	return out
}

// reasons are what the nodes have logged of the errors that they answered with, by the
// reference that a client gets. Everybody is refused hundreds of times, so each log is read on
// from where it was left, where logged reads them all again.
type reasons struct {
	t    *testing.T
	by   map[string]string
	read map[string]int64 // how much of each log
	last string           // the one that was asked for last
}

var aReference = regexp.MustCompile(`^ERR-[0-9a-f]{32}$`)

func (r *reasons) of(reference string) string {
	t := r.t
	t.Helper()
	for tries := 0; r.by[reference] == "" && tries < 200; tries++ {
		if tries > 0 {
			time.Sleep(time.Millisecond)
		}
		for _, path := range nodeLogPaths(t) {
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			f.Seek(r.read[path], io.SeekStart)
			text, _ := io.ReadAll(f)
			f.Close()
			whole := bytes.LastIndexByte(text, '\n') + 1
			r.read[path] += int64(whole)
			for line := range bytes.Lines(text[:whole]) {
				var record map[string]any
				if json.Unmarshal(line, &record) != nil {
					continue
				}
				reason, _ := cmp.Or(record["error"], record["message"]).(string)
				for _, value := range record {
					if id, _ := value.(string); reason != "" && aReference.MatchString(id) {
						r.by[id] = reason
					}
				}
			}
		}
	}
	r.last = r.by[reference]
	return r.last
}

var (
	aCode     = regexp.MustCompile(`\b[a-z]+(?:_[a-z]+)+\b`)
	anID      = regexp.MustCompile(`(?:v1:[A-Za-z]+:[A-Za-z]+(?::[A-Za-z0-9-]+)?|"[^"]*"|[\w.]+@example\.test|\b(?:new|held)\d+x\b|[0-9a-f]{8}-[0-9a-f-]{27}|\d[0-9TZ:.-]{9,})`)
	aHeldWord = regexp.MustCompile(`\bheld\d+x`)
	aLongID   = regexp.MustCompile(`\b[0-9A-Za-z-]{26,}\b`)
	aMayField = regexp.MustCompile(`^(?:may|can|assigns)[A-Z]|Allowed$`)
	aWord     = regexp.MustCompile(`^[a-z][a-z_]*$`)
	anOffer   = regexp.MustCompile(`^[a-z][A-Za-z.]*$`)
)

// whyOf is the rule by which somebody was refused: its code, with what it says where one code
// stands for several rules, or what it says alone where it has none.
func whyOf(reason, code, protocol string) string {
	if strings.Contains(reason, "@serverWritten requires internal origin") {
		return theServers
	}
	is, _, _ := strings.Cut(reason, ":")
	if is == "" || aCode.FindString(is) != is {
		if is = protocol; is == "" || strings.ToLower(is) != is {
			is = aCode.FindString(reason)
		}
	}
	if !slices.Contains(ofSeveralRules, is) && is != "" {
		return is
	}
	says := reason
	if _, behind, ok := strings.Cut(reason, is+": "); ok && is != "" {
		says = behind
	}
	words := aroundIt.ReplaceAllString(anID.ReplaceAllString(says, "…"), "")
	for _, rule := range inFewWords {
		if at := rule.said.FindStringSubmatchIndex(says); at != nil {
			words = string(rule.said.ExpandString(nil, rule.means, says, at))
			break
		}
	}
	switch {
	case is == "":
		return cmp.Or(words, code)
	case words == "" || words == is:
		return is
	}
	return is + " (" + words + ")"
}

// ofSeveralRules are the codes that say too little by themselves.
var ofSeveralRules = []string{"capability_not_held", "organization_forbidden", "account_access_refused", "account_invitation_role_refused", "access_caller_not_permitted", "group_capability_missing"}

// theServers is why nobody writes a record of most kinds with a statement of their own.
const theServers = "the server alone writes it"

// inFewWords are the rules that a node states at length.
var inFewWords = []struct {
	said  *regexp.Regexp
	means string
}{
	{regexp.MustCompile(`is server-only and cannot be called by a client|requires internal origin$|requires its authorized workflow scope$`), "the server alone asks this"},
	{regexp.MustCompile(`holds no create capability on the data plane`), "their role writes no records"},
	{regexp.MustCompile(`declares the owned tier`), "it is not theirs to write"},
	{regexp.MustCompile(`declares the clusterOwner tier`), "the Instance Owner alone writes it"},
	{regexp.MustCompile(`requires the "(\w+)" role or above`), "the role $1 and those above it may"},
	{regexp.MustCompile(`requires the (\w+) on (\S+) capability;`), "$1 $2"},
}

// aroundIt is what stands before and behind the reason in what a node says.
var aroundIt = regexp.MustCompile(`^(?:logic …: |function … execution failed: |identity\.\w+: |identity admin: |invalid argument: |…: )+|(?:[.;] | \(audit | \(you hold | \(row-authz: | in account …).*$|\.$`)

// fact is one thing that an answer comes to: what it says or does, and about whose record. Of a
// record that it shows, With are the fields that it tells.
type fact struct{ Does, Whose, With string }

// refuses begins the fact that somebody is refused.
const refuses = "refused: "

// comesTo is what an answer comes to.
func (w *answering) comesTo(t *testing.T, got answered, changes []change) []fact {
	t.Helper()
	is, nothing := map[fact]bool{}, false
	switch {
	case got.refused != "":
		is[fact{Does: refuses + got.refused}] = true
	case got.ended:
		is[fact{Does: "ends the connection"}] = true
	case got.body != "":
		var body any
		mustJSON(t, []byte(got.body), &body)
		w.saysOf(body, is)
		w.showsOf(body, got.asked, is)
		nothing = isEmpty(body)
	}
	for _, more := range got.more {
		is[more] = true
	}
	w.wroteOf(changes, is)
	if len(is) == 0 {
		is[fact{Does: map[bool]string{true: "gets nothing", false: "is answered"}[nothing]}] = true
	}
	return slices.SortedFunc(maps.Keys(is), func(a, b fact) int {
		return cmp.Or(strings.Compare(a.Does, b.Does), strings.Compare(a.Whose, b.Whose), strings.Compare(a.With, b.With))
	})
}

// isEmpty says whether an answer is a list with nothing in it.
func isEmpty(body any) bool {
	is, _ := body.(map[string]any)
	rows, list := is["data"].([]any)
	bundle, _ := is["bundle"].(map[string]any)
	nodes, _ := bundle["nodes"].([]any)
	return list && len(rows)+len(nodes) == 0
}

// saysOf are the words by which an answer says no, what it says that somebody may do, and
// what it offers them.
func (w *answering) saysOf(value any, is map[fact]bool) {
	says := func(what string, more ...string) {
		is[fact{Does: strings.Join(append([]string{what}, more...), " ")}] = true
	}
	switch value := value.(type) {
	case []any:
		for _, one := range value {
			w.saysOf(one, is)
		}
	case map[string]any:
		if value["effect"] != nil && value["source"] != nil && value["resource"] != nil {
			resource := aHeldWord.ReplaceAllString(fmt.Sprint(value["resource"]), "example")
			says(map[bool]string{true: "lacks", false: "holds"}[value["effect"] == "deny"], fmt.Sprint(value["verb"], " ", resource, map[bool]string{true: " by name"}[value["source"] != "role"]))
			return
		}
		if count, ok := value["count"].(float64); ok && len(value) == 1 {
			says("counts", map[bool]string{true: "some", false: "none"}[count > 0])
			return
		}
		for name, one := range value {
			text, _ := one.(string)
			list, _ := one.([]any)
			yes, decides := one.(bool)
			switch {
			case decides && (name == "allowed" || name == "hasRole"):
				says("says", map[bool]string{true: "yes", false: "no"}[yes])
			case (name == "reason" || name == "refused" || name == "code") && aWord.MatchString(text):
				if text != "ok" {
					says("says", text)
				}
			case one == true && aMayField.MatchString(name):
				says("they", name)
			case name == "actorRole" && aWord.MatchString(text):
				says("they stand as", text)
			case (name == "apps" || name == "tasks" || name == "workflows" || name == "records") && len(list) > 0:
				for _, of := range list {
					row, _ := of.(map[string]any)
					id, _ := row["id"].(string)
					if name == "records" { // what a page offers is numbered where it has several of a kind
						id, _, _ = strings.Cut(id, ".")
					}
					if name == "records" && value["revision"] == nil || !anOffer.MatchString(id) || aHeldWord.MatchString(id) {
						w.saysOf(of, is)
					} else {
						says("offers", id)
					}
				}
			case (name == "sections" || name == "invites") && len(list) > 0:
				for _, one := range list {
					says("offers", map[string]string{"invites": "a place as "}[name]+fmt.Sprint(one))
				}
			default:
				w.saysOf(one, is)
			}
		}
	}
}

// takenUp is what a call answers without the records that it names only to say that it leaves
// them as they are.
func takenUp(value any) any {
	switch value := value.(type) {
	case []any:
		out := []any{}
		for _, one := range value {
			out = append(out, takenUp(one))
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for name, one := range value {
			row, _ := one.(map[string]any)
			if payload, ok := row["payload"].(map[string]any); ok {
				row = payload
			}
			if row["kind"] != "refused" {
				out[name] = takenUp(one)
			}
		}
		return out
	}
	return value
}

// showsOf says whose records an answer shows, and which it only names by their id, and of whom
// and of which accounts it says something beside them. An id that the question itself has named
// says nothing where it comes back alone, in a sentence, or in the address of a sandbox, which is
// made of it.
func (w *answering) showsOf(value any, asked string, is map[fact]bool) {
	value = takenUp(value)
	named := aHeldWord.FindAllString(asked, -1)
	for _, p := range w.people {
		if strings.Contains(asked, p.id) {
			named = append(named, p.id)
		}
	}
	var words []string
	var reads func(any)
	reads = func(value any) {
		switch value := value.(type) {
		case string:
			for _, id := range named {
				value = strings.ReplaceAll(value, "test--"+id+".example.test", "")
				if strings.Contains(value, " ") {
					value = strings.ReplaceAll(value, id, "")
				}
			}
			if !strings.Contains(asked, `"`+value+`"`) && !strings.Contains(asked, `"`+memql.BareShortId(value)+`"`) {
				words = append(words, value)
			}
		case []any:
			for _, one := range value {
				reads(one)
			}
		case map[string]any:
			for name, one := range value {
				if name == "createdBy" && value["concept"] != nil {
					continue // whoever wrote the row last, which here is mostly the test
				}
				words = append(words, name)
				if name == "displayName" { // is told, also of somebody whom the question named
					words = append(words, fmt.Sprint(value["id"]), fmt.Sprint(value["userId"]))
				}
				reads(one)
			}
		}
	}
	reads(value)
	text := strings.Join(words, "\n")
	// What it says of whatever has an id, or of the person whom it names by one.
	told, shown := map[string]map[string]bool{}, []*held{}
	var rows func(any)
	rows = func(value any) {
		switch value := value.(type) {
		case []any:
			for _, one := range value {
				rows(one)
			}
		case map[string]any:
			kind, _ := value["concept"].(string)
			id, _ := value["id"].(string)
			row, stored := value["payload"].(map[string]any)
			if !stored {
				row = value
			}
			person, _ := row["userId"].(string)
			fields := map[string]bool{}
			for name, field := range row {
				if says := fmt.Sprint(field); field != nil && says != "" && says != "[]" && says != "map[]" {
					fields[name] = true
				}
			}
			for _, id := range []string{memql.BareShortId(id), memql.BareShortId(person)} {
				if told[id] == nil {
					told[id] = map[string]bool{}
				}
				maps.Copy(told[id], fields)
			}
			switch id := memql.BareShortId(id); {
			case kind != "":
				shown = append(shown, w.all[kind+":"+id])
			case len(fields) > 2: // and not the id alone, with a word on what was done
				shown = append(shown, w.byWord[id], w.all[accountKind+":"+id], w.all[userKind+":"+id], w.all[groupKind+":"+id])
			}
			for _, one := range value {
				rows(one)
			}
		}
	}
	rows(value)
	var alone []*held
	for _, says := range words {
		for _, word := range append(aHeldWord.FindAllString(says, -1), aLongID.FindAllString(says, -1)...) {
			if memql.BareShortId(says) == word {
				alone = append(alone, w.byWord[word])
			} else {
				shown = append(shown, w.byWord[word])
			}
		}
	}
	seen := map[string]bool{}
	for i, one := range slices.Concat(shown, alone) {
		switch {
		case one == nil:
			continue
		case i < len(shown):
			is[fact{"shows " + shortKind(one.kind), one.whose, strings.Join(inOrder(told[one.id]), ", ")}] = true
		case !slices.Contains(shown, one):
			is[fact{Does: "names " + shortKind(one.kind), Whose: one.whose}] = true
		}
		seen[w.accountOf(one.whose)] = true
		if p := w.people[one.whose]; p != nil {
			seen[p.id] = true
		}
	}
	names := func(id, whose string, words ...string) {
		if !seen[id] && slices.ContainsFunc(append(words, id), func(word string) bool { return strings.Contains(text, word) }) {
			is[fact{"names", strings.TrimSuffix(whose, "'s"), strings.Join(inOrder(told[id]), ", ")}] = true
		}
	}
	for whose, p := range w.people {
		if p.id != w.people[theirs].id { // whoever asks is not somebody else
			names(p.id, whose, w.alsoCalled[p.id]...)
		}
	}
	names(openClient, aClients)
	names(closedClient, aClosedClients)
}

func shortKind(kind string) string { return kind[strings.LastIndexByte(kind, ':')+1:] }

// notToldOf are what the nodes write of every call, whatever comes of it.
var notToldOf = []string{"account_last_used", "fleet_throttle", "identity_webauthn_challenges",
	"v1:identity:auditEvent", "v1:identity:authActivity", "v1:work:workGoal", "v1:work:workRun", "v1:work:workStep"}

// wroteOf says what was written: a record that was there, by whose it is, and a new one by
// whose it has become.
func (w *answering) wroteOf(changes []change, is map[fact]bool) {
	for _, one := range changes {
		switch {
		case slices.Contains(notToldOf, one.what):
		case one.id == "":
			is[fact{Does: "changes " + one.what}] = true
		case w.all[one.what+":"+memql.BareShortId(one.id)] != nil:
			does := "changes "
			if ended, _ := one.is["revokedAt"].(string); one.what == sessionKind && ended != "" {
				does = "ends "
			}
			is[fact{Does: does + shortKind(one.what), Whose: w.all[one.what+":"+memql.BareShortId(one.id)].whose}] = true
		default:
			is[fact{Does: "makes " + shortKind(one.what), Whose: w.whoseIs(&held{kind: one.what, id: memql.BareShortId(one.id), fields: one.is})}] = true
		}
	}
}

func inOrder[V any](of map[string]V) []string { return slices.Sorted(maps.Keys(of)) }

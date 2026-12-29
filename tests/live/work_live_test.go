//go:build live

package live

// work_live_test.go -- the record of what was done, written by the recorders of
// two API nodes on one database: its rows as the engine keeps them, who
// reads them, that nobody's own call writes one, that steps written at once on
// both nodes are numbered apart and leave the last one's time on their run, and
// that a step ended on both at once ends once. People of every role read their
// own through the app, and an account's owner everybody's.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/MemQL/OS/work"
)

// workNodes, while TestWorkLive runs, takes each API node's recorder.
var workNodes func(*work.Recorder)

func init() {
	app.RegisterWiring("workLive", func(w *app.Wiring) error {
		if workNodes == nil || w.NodeType() != "bff" {
			return nil
		}
		recorder, ok := work.From(w)
		if !ok {
			return fmt.Errorf("the node has no recorder")
		}
		workNodes(recorder)
		return nil
	})
}

func TestWorkLive(t *testing.T) { eachWay(t, testWorkLive) }

func testWorkLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "the work record on two nodes"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	key := make([]byte, 32)
	rand.Read(key)
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(key))
	var nodes []*work.Recorder
	workNodes = func(r *work.Recorder) { nodes = append(nodes, r) }
	t.Cleanup(func() { workNodes = nil })
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	startSourceTestNode(t, ctx, "bff")
	if len(nodes) != 2 {
		t.Fatalf("%d recorders on two API nodes", len(nodes))
	}
	first, second := nodes[0], nodes[1]

	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	user := enrol(t, ctx, identity, owner, "user")
	user.connect(t, ctx, api)
	giveRole(t, ctx, owner, "user-one", "member")
	for _, p := range []*livePerson{owner, user} {
		p.id, _ = p.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"].(string)
	}

	// Every row asked about is the user's, who reads it by a plain query. A
	// node may answer a query it has answered before from its cache, which a
	// write on the other node does not clear, so no two queries here are the
	// same text.
	asked := 0
	fresh := func(concept string) string {
		asked++
		return fmt.Sprintf(`concept==v1:work:%s && row.id!="read-%d"`, concept, asked)
	}
	row := func(concept, id string) map[string]any {
		t.Helper()
		rows := user.mustRows(t, ctx, "work", fresh(concept)+` && row.id=="`+id+`"`)
		if len(rows) != 1 {
			t.Fatalf("%s %s: %v", concept, id, rows)
		}
		return rows[0]
	}
	holds := func(concept, id string, want map[string]string) {
		t.Helper()
		got := row(concept, id)
		for k, v := range want {
			// The engine may answer an id in either of its spellings.
			if have := fmt.Sprint(got[k]); have != v && !strings.HasSuffix(have, ":"+v) {
				t.Errorf("the %s's %s is %v, want %v", concept, k, got[k], v)
			}
		}
	}
	short := func(id string) string { return id[strings.LastIndex(id, ":")+1:] }
	bare := short(user.id)
	chat := work.Origin{Person: user.id, Account: "self", Client: "helper", Surface: "chat", Statement: `pause "the studio machine" <now>`}
	pause := work.Step{App: "fleet", Task: "fleetPause.pause", Record: "m1"}
	// begun are the goals that were opened, newest first.
	type goal struct{ account, person, id string }
	var begun []goal
	begin := func(node *work.Recorder, o work.Origin) work.Ticket {
		t.Helper()
		ticket, err := node.Begin(ctx, o, pause)
		if err != nil {
			t.Fatal(err)
		}
		if g := (goal{o.Account, short(o.Person), ticket.Goal}); !slices.Contains(begun, g) {
			begun = slices.Insert(begun, 0, g)
		}
		return ticket
	}
	end := func(node *work.Recorder, ticket work.Ticket, status, refusal, errorRef string) {
		t.Helper()
		if err := node.End(ctx, ticket, status, refusal, errorRef); err != nil {
			t.Fatal(err)
		}
	}

	opened := begin(first, chat)
	holds("workGoal", opened.Goal, map[string]string{"statement": chat.Statement, "origin": "user", "requestedVia": "assistant",
		"client": "helper", "surface": "chat", "status": "active", "ownerUserId": bare, "accountId": "self"})
	holds("workRun", opened.Run, map[string]string{"goalId": opened.Goal, "driver": "assistant", "place": "cluster", "status": "running", "ownerUserId": bare})
	holds("workStep", opened.Step, map[string]string{"runId": opened.Run, "seq": "1", "app": "fleet", "task": "fleetPause.pause",
		"recordId": "m1", "status": "running", "ownerUserId": bare})
	beat := fmt.Sprint(row("workRun", opened.Run)["heartbeatAt"])
	end(second, opened, "refused", "not_allowed", "")
	holds("workStep", opened.Step, map[string]string{"status": "refused", "refusal": "not_allowed", "seq": "1", "recordId": "m1"})
	if got := row("workStep", opened.Step); got["finishedAt"] == nil || fmt.Sprint(row("workRun", opened.Run)["heartbeatAt"]) == beat {
		t.Errorf("an ended step left %v and its run's heartbeat at %s", got, beat)
	}

	// Steps written at once on both nodes, past nine of them, so that the
	// highest number is read as a number.
	on := chat
	on.Goal, on.Run = opened.Goal, opened.Run
	var wait sync.WaitGroup
	tickets := make([]work.Ticket, 12)
	for i := range tickets {
		wait.Go(func() {
			ticket, err := nodes[i%2].Begin(ctx, on, pause)
			if err != nil {
				t.Error(err)
				return
			}
			tickets[i] = ticket
			if err := nodes[i%2].End(ctx, ticket, "done", "", ""); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	if t.Failed() {
		return
	}
	var seqs []string
	running := begin(first, on)
	for _, ticket := range append(tickets, running) {
		if ticket.Goal != opened.Goal || ticket.Run != opened.Run {
			t.Fatalf("%+v did not carry on with %+v", ticket, opened)
		}
		seqs = append(seqs, fmt.Sprintf("%02v", row("workStep", ticket.Step)["seq"]))
	}
	slices.Sort(seqs)
	if want := "02 03 04 05 06 07 08 09 10 11 12 13 14"; strings.Join(seqs, " ") != want {
		t.Errorf("the steps are numbered %v, want %s", seqs, want)
	}
	holds("workGoal", opened.Goal, map[string]string{"statement": chat.Statement})

	// Steps of one run that end at once on both nodes leave the time of the last
	// of them as its heartbeat.
	together := begin(first, chat)
	with := chat
	with.Goal, with.Run = together.Goal, together.Run
	ending := []work.Ticket{together}
	for len(ending) < 12 {
		ending = append(ending, begin(nodes[len(ending)%2], with))
	}
	for i, ticket := range ending {
		wait.Go(func() {
			if err := nodes[i%2].End(ctx, ticket, "done", "", ""); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	when := func(row map[string]any, key string) time.Time {
		t.Helper()
		at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(row[key]))
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	var last time.Time
	for _, ticket := range ending {
		if at := when(row("workStep", ticket.Step), "finishedAt"); at.After(last) {
			last = at
		}
	}
	if got := when(row("workRun", together.Run), "heartbeatAt"); !got.Equal(last) {
		t.Errorf("the last of the steps ended at %s, and the run's heartbeat is %s", last, got)
	}

	// Somebody else, and an assistant that did not open it, get their own.
	apart := func(change func(*work.Origin)) work.Ticket {
		t.Helper()
		o := on
		change(&o)
		got := begin(second, o)
		if got.Goal == opened.Goal || got.Run == opened.Run {
			t.Errorf("%+v joined %+v", o, opened)
		}
		return got
	}
	apart(func(o *work.Origin) { o.Person = owner.id })
	apart(func(o *work.Origin) { o.Client = "other" })
	apart(func(o *work.Origin) { o.Goal, o.Run = "NOSUCHGOAL", "NOSUCHRUN" })
	// So does another request, and its own words are on record.
	again := apart(func(o *work.Origin) { o.Statement = "and again" })
	holds("workGoal", again.Goal, map[string]string{"statement": "and again"})

	press := on
	press.Surface = "page"
	pressed := begin(first, press)
	end(second, pressed, "failed", "", "ERR-0123")
	// The same outcome again, on the other node, is taken and changes nothing.
	finished := fmt.Sprint(row("workStep", pressed.Step)["finishedAt"])
	end(first, pressed, "failed", "", "ERR-0123")
	holds("workStep", pressed.Step, map[string]string{"status": "failed", "errorRef": "ERR-0123", "finishedAt": finished})
	holds("workRun", pressed.Run, map[string]string{"status": "failed", "goalId": pressed.Goal})
	holds("workGoal", pressed.Goal, map[string]string{"status": "closed", "statement": on.Statement, "surface": "page"})

	// A step ended on both nodes at the same moment ends once. Both calls are
	// taken when they say the same, and otherwise the first of them alone.
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dbtest.DSN())))
	t.Cleanup(func() { _ = db.Close() })
	for _, said := range [][2]string{{"done", "done"}, {"done", "failed"}, {"failed", "failed"}, {"failed", "done"}} {
		ticket := begin(first, press)
		var answers [2]error
		for i, node := range nodes {
			wait.Go(func() { answers[i] = node.End(ctx, ticket, said[i], "", "") })
		}
		wait.Wait()
		stood := 0
		if answers[0] != nil {
			stood = 1
		}
		if answers[stood] != nil || (answers[1-stood] == nil) != (said[0] == said[1]) {
			t.Errorf("a step ended %v at once is answered %v", said, answers)
		}
		holds("workStep", ticket.Step, map[string]string{"status": said[stood]})
		holds("workRun", ticket.Run, map[string]string{"status": map[string]string{"done": "succeeded", "failed": "failed"}[said[stood]]})
		holds("workGoal", ticket.Goal, map[string]string{"status": "closed"})
		var written int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM "MemoryNodes" WHERE id = $1`, "v1:work:workStep:"+ticket.Step).Scan(&written); err != nil || written != 2 {
			t.Errorf("a step ended %v at once was written %d times, want 2, its beginning and its end: %v", said, written, err)
		}
	}

	// A client account with an owner of its own, whose members are the person,
	// a peer of theirs, an admin and the instance's owner. Somebody else is in no
	// account. Where places decide there is one organization, and they are all in it.
	places := auth.PlacesDecide()
	others := map[string]*livePerson{
		"the instance's owner": owner,
		"a peer":               enrolAs(t, ctx, identity, owner, "peer-one", "user"),
		"an admin":             enrol(t, ctx, identity, owner, "admin"),
	}
	if !places {
		others["the account's owner"] = enrolAs(t, ctx, identity, owner, "client-owner", "user")
		others["somebody in no account"] = enrolAs(t, ctx, identity, owner, "nobody-one", "user")
		dbtest.SeedClientAccount(t, nil, "workclient", "Work Client", "client-owner", "app:work")
	}
	// The engine adds a client account's people by invitation; the rows are
	// seeded here as the fixture seeds its owner's. A person of the primary
	// account counts only with another person's approval.
	seeded := 0
	membership := func(id, role, status string) {
		t.Helper()
		if places {
			return
		}
		payload, err := json.Marshal(map[string]any{"ownerUserId": "", "accountId": "v1:accounts:account:workclient",
			"groupId": "v1:identity:group:acct-workclient", "userId": "v1:identity:user:" + id, "status": status, "origin": "added",
			"organizationRole": role, "clientApprovedBy": "v1:identity:user:client-owner"})
		if err != nil {
			t.Fatal(err)
		}
		// A later version of the row speaks for the person from then on.
		seeded++
		if _, err := db.ExecContext(ctx, `INSERT INTO "MemoryNodes" (id,"createdAt","createdBy",concept,type,schema,payload,provenance) VALUES ($1,now()+make_interval(secs => $3*0.001),'test-fixture','v1:identity:groupMembership','object','{}',$2,'{"kind":"system","name":"test-fixture"}')`,
			"v1:identity:groupMembership:acct-workclient-"+id, string(payload), seeded); err != nil {
			t.Fatal(err)
		}
	}
	membership(bare, "member", "active")
	membership("peer-one", "member", "active")
	membership("admin-one", "member", "active")
	membership(short(owner.id), "viewer", "active")
	// They connect as members. A session that is in no account takes one as soon
	// as its person has one, and that ends its streams.
	for _, p := range others {
		if p != owner {
			p.connect(t, ctx, api)
		}
		p.id, _ = p.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"].(string)
	}
	// What each may read is decided in the account their session is in.
	for name, account := range map[string]string{"the instance's owner": "self", "the account's owner": "workclient",
		"a peer": "workclient", "an admin": "self", "somebody in no account": ""} {
		if places {
			if account = "self"; others[name] == nil {
				continue
			}
		}
		if at := others[name].mustRows(t, ctx, "myAccounts", call(t, "builtin myAccounts", nil))[0]["sessionAccountId"]; at != account {
			t.Errorf("%s works in the account %q, want %q", name, at, account)
		}
	}
	inEach := map[string]work.Ticket{"self": opened}
	var client work.Ticket
	if !places {
		inClient := chat
		inClient.Account = "workclient"
		client = begin(first, inClient)
		inEach["workclient"] = client
		end(second, client, "done", "", "")
		// The recorder still carries on with a run of a client account.
		inClient.Goal, inClient.Run = client.Goal, client.Run
		if got := begin(second, inClient); got.Goal != client.Goal || got.Run != client.Run {
			t.Errorf("%+v did not carry on with %+v", got, client)
		}
	}

	// Nor are another account's ids joined, or a page's.
	for name, o := range map[string]work.Origin{
		"another account's ids": {Person: user.id, Account: "workclient", Client: "helper", Surface: "chat", Statement: chat.Statement, Goal: opened.Goal, Run: opened.Run},
		"a page's ids":          {Person: user.id, Account: "self", Client: "helper", Surface: "chat", Statement: chat.Statement, Goal: pressed.Goal, Run: pressed.Run},
	} {
		if places && o.Account != "self" {
			continue
		}
		if got := begin(second, o); got.Goal == o.Goal || got.Run == o.Run {
			t.Errorf("%s were joined: %+v", name, got)
		}
	}

	// A row is its person's. The instance's owner also reads it in the primary
	// account, where they are the account's owner, and in no client account. Where
	// places decide they read it on the page for everybody's work and not here.
	// To anybody else, a row they may not see answers as one that does not
	// exist.
	reference := regexp.MustCompile(`ERR-[0-9a-f]{32}`)
	read := func(p *livePerson, concept, id string) string {
		t.Helper()
		query := fresh(concept)
		if id != "" {
			query += ` && row.id=="` + id + `"`
		}
		result, err := p.queries.ExecuteNamed(ctx, "work", query)
		if err != nil {
			return "refused: " + reference.ReplaceAllString(err.Error(), "")
		}
		return fmt.Sprint(result.Rows())
	}
	for account, ticket := range inEach {
		for concept, id := range map[string]string{"workGoal": ticket.Goal, "workRun": ticket.Run, "workStep": ticket.Step} {
			if got := read(user, concept, id); !strings.Contains(got, id) {
				t.Errorf("the person does not read their own %s of %s: %s", concept, account, got)
			}
			if got := read(user, concept, ""); !strings.Contains(got, id) {
				t.Errorf("the person's list of %s lacks their own of %s: %s", concept, account, got)
			}
			for name, p := range others {
				got, list := read(p, concept, id), read(p, concept, "")
				if p == owner && account == "self" && !places {
					if !strings.Contains(got, id) || !strings.Contains(list, id) {
						t.Errorf("%s does not read the person's %s of %s: %s", name, concept, account, got)
					}
					continue
				}
				if missing := read(p, concept, "NOSUCHROW"); got != missing {
					t.Errorf("%s reads the person's %s of %s by its id: %s (a row that does not exist: %s)", name, concept, account, got, missing)
				}
				if strings.Contains(list, id) {
					t.Errorf("%s reads the person's %s of %s in a list", name, concept, account)
				}
				// A stream that has ended refuses everything, which would pass
				// for seeing nothing.
				if strings.HasPrefix(list, "refused: ") {
					t.Errorf("%s has no list of %s: %s", name, concept, list)
				}
			}
		}
	}

	// Through the app, each of the five roles reads their own in the account of
	// their session, newest first, and the catalogue lists it for them. A page
	// that is full and the last one says that nothing follows.
	developer, viewer := enrol(t, ctx, identity, owner, "developer"), enrol(t, ctx, identity, owner, "viewer")
	for _, p := range []*livePerson{developer, viewer} {
		p.connect(t, ctx, api)
		p.id, _ = p.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"].(string)
		joins(t, ctx, owner, short(p.id))
	}
	// A session takes its account from the places its person has by then.
	for _, p := range []*livePerson{developer, viewer, user, others["a peer"]} {
		p.signIn(t, ctx, identity, "member")
		p.connect(t, ctx, api)
	}
	for p, count := range map[*livePerson]int{developer: 21, viewer: 20} {
		for range count {
			begin(second, work.Origin{Person: p.id, Account: "self", Client: "helper", Surface: "chat", Statement: "pause it"})
		}
	}
	list := func(p *livePerson, name string) (sizes []int, records []map[string]any) {
		t.Helper()
		for args := (map[string]any{}); ; {
			page := p.mustRows(t, ctx, name, call(t, "builtin "+name, args))[0]
			rows, _ := page["records"].([]any)
			sizes = append(sizes, len(rows))
			for _, r := range rows {
				records = append(records, r.(map[string]any))
			}
			next, more := page["next"]
			if !more {
				return sizes, records
			}
			args["after"] = next
		}
	}
	all := func(records []map[string]any, field string) []string {
		out := []string{}
		for _, r := range records {
			out = append(out, fmt.Sprint(r[field]))
		}
		return out
	}
	goals := func(account string, p *livePerson) []string {
		out := []string{}
		for _, g := range begun {
			if g.account == account && (p == nil || g.person == short(p.id)) {
				out = append(out, g.id)
			}
		}
		return out
	}
	for role, p := range map[string]*livePerson{"owner": owner, "developer": developer, "admin": others["an admin"], "user": user, "viewer": viewer} {
		called := role
		if places && p != owner {
			called = "viewer" // whatever their place is
		}
		if self := p.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil)); self[0]["role"] != called {
			t.Errorf("the %s has the role %v", role, self[0]["role"])
		}
		sizes, records := list(p, "workMine")
		if got, want := all(records, "id"), goals("self", p); !slices.Equal(got, want) {
			t.Errorf("the %s reads %v, want %v", role, got, want)
		}
		if want := map[string][]int{"developer": {20, 1}, "viewer": {20}, "admin": {0}}[role]; want != nil && !slices.Equal(sizes, want) {
			t.Errorf("the %s reads pages of %v, want %v", role, sizes, want)
		}
		if !strings.Contains(discoveryRead(t, ctx, p, "myApps", nil), `"id":"work"`) {
			t.Errorf("the catalogue does not list the app for the %s", role)
		}
		// A goal's own task is offered to its person alone.
		want := []string{"workMine.list"}
		if p == user {
			want = append(want, "workOne.read")
		}
		if got := slices.Sorted(maps.Keys(discovered(t, ctx, p, map[string]any{"app": "work", "recordId": opened.Goal}))); !slices.Equal(got, want) {
			t.Errorf("the %s is offered %v, want %v", role, got, want)
		}
	}

	// One goal, with every step of its run in order. A step that ended on the
	// other node a moment ago reads as ended.
	whole := func(id, want string) map[string]any {
		t.Helper()
		got := user.mustRows(t, ctx, "workOne", call(t, "builtin workOne", map[string]any{"id": id}))[0]
		var said []string
		for _, run := range got["runs"].([]any) {
			for i, s := range run.(map[string]any)["steps"].([]any) {
				step := s.(map[string]any)
				if fmt.Sprint(step["seq"]) != fmt.Sprint(i+1) {
					t.Errorf("step %d of %s is %v", i+1, id, step)
				}
				said = append(said, strings.TrimSpace(fmt.Sprint(step["status"], " ", step["refusal"], step["errorRef"])))
			}
		}
		if strings.Join(said, ", ") != want || got["id"] != id || len(got["runs"].([]any)) != 1 {
			t.Errorf("%s reads %v, want its steps %s", id, got, want)
		}
		return got
	}
	refusedThenDone := "refused not_allowed" + strings.Repeat(", done", 12)
	if got := whole(opened.Goal, refusedThenDone+", running"); got["statement"] != chat.Statement || got["state"] != "active" {
		t.Errorf("the conversation reads %v", got)
	}
	end(second, running, "done", "", "")
	whole(opened.Goal, refusedThenDone+", done")
	if got := whole(pressed.Goal, "failed ERR-0123"); got["state"] != "ended" || got["surface"] != "page" {
		t.Errorf("the press reads %v", got)
	}

	// A goal that is not the person's own, or of the account they are in,
	// answers as one that does not exist.
	refused := func(p *livePerson, name string, args map[string]any) string {
		t.Helper()
		_, err := p.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args))
		if err == nil {
			return "answered"
		}
		return reference.ReplaceAllString(err.Error(), "")
	}
	missing := refused(user, "workOne", map[string]any{"id": "NOSUCHGOAL"})
	if !strings.Contains(missing, "InvalidArgument") {
		t.Errorf("a goal that does not exist: %s", missing)
	}
	for name, c := range map[string]struct {
		p  *livePerson
		id string
	}{
		"the instance's owner":                 {owner, opened.Goal},
		"a peer in the client account":         {others["a peer"], client.Goal},
		"the client account's owner":           {others["the account's owner"], client.Goal},
		"the person, while in another account": {user, client.Goal},
	} {
		if places && c.p != owner {
			continue
		}
		if got := refused(c.p, "workOne", map[string]any{"id": c.id}); got != missing {
			t.Errorf("%s reads the person's goal: %s, want %s", name, got, missing)
		}
	}

	// An account's owner reads what was done for everybody there, with their
	// names. Its members do not, the person among them, and read their own.
	if places {
		if got := refused(others["a peer"], "workOne", map[string]any{"id": opened.Goal}); got != missing {
			t.Errorf("a peer reads the person's goal: %s, want %s", got, missing)
		}
		begin(first, work.Origin{Person: others["a peer"].id, Account: "self", Client: "helper", Surface: "chat", Statement: "a peer's"})
		if _, records := list(others["an admin"], "workAccount"); !slices.Equal(all(records, "id"), goals("self", nil)) || !slices.Contains(all(records, "person"), "peer-one") {
			t.Errorf("a Manager reads %v, want %v", records, goals("self", nil))
		}
	} else {
		begin(first, work.Origin{Person: others["a peer"].id, Account: "workclient", Client: "helper", Surface: "chat", Statement: "a peer's"})
		_, records := list(others["the account's owner"], "workAccount")
		if !slices.Equal(all(records, "id"), goals("workclient", nil)) ||
			!slices.Equal(all(records, "person"), []string{"peer-one", "user", "user"}) || records[2]["statement"] != chat.Statement {
			t.Errorf("the account's owner reads %v, want %v", records, goals("workclient", nil))
		}
	}
	if sizes, records := list(owner, "workAccount"); !slices.Equal(all(records, "id"), goals("self", nil)) || sizes[0] != 20 {
		t.Errorf("the primary account's owner reads pages of %v: %v, want %v", sizes, all(records, "id"), goals("self", nil))
	}
	in := func(account string) {
		t.Helper()
		if places {
			return
		}
		user.mustRows(t, ctx, "accountSwitch", call(t, "builtin accountSwitch", map[string]any{"accountId": account}))
		user.connect(t, ctx, api)
		if _, records := list(user, "workMine"); !slices.Equal(all(records, "id"), goals(account, user)) {
			t.Errorf("in %s the person reads %v, want %v", account, records, goals(account, user))
		}
	}
	in("workclient")
	for name, p := range map[string]*livePerson{"the person there": user, "a peer": others["a peer"], "an admin": others["an admin"], "a developer": developer, "a viewer": viewer} {
		if places && (p == developer || p == others["an admin"]) {
			continue // they are Managers
		}
		if got := refused(p, "workAccount", nil); !strings.Contains(got, "PermissionDenied") {
			t.Errorf("everybody's work for %s: %s", name, got)
		}
	}
	in("self")

	// Somebody who has been switched off since is still shown by their name.
	named := func() []string {
		_, records := list(owner, "workAccount")
		return all(records, "person")
	}
	names := named()
	reply, err := owner.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{
		Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
			RequestId: "work-switch-off",
			Request:   &memqlv1.IdentityAdminMsg_SetUserSuspended{SetUserSuspended: &memqlv1.SetUserSuspendedRequest{UserId: viewer.id, Suspended: true, Reason: "left"}},
		}},
	})
	if err != nil || !reply.GetIdentityAdminResult().GetOk() {
		t.Fatalf("switching the viewer off: %v %v", reply.GetIdentityAdminResult(), err)
	}
	if got := named(); !slices.Contains(names, "viewer") || !slices.Equal(got, names) {
		t.Errorf("with the viewer switched off the names are %v, and were %v", got, names)
	}

	// An assistant reads what its person does, on either node, and never what
	// was done for everybody, whoever it acts for.
	through := func(p *livePerson, account, method string, args map[string]any) (map[string]any, error) {
		t.Helper()
		assisted := auth.ContextWithAccess(auth.ContextWithClaims(ctx, map[string]any{"sub": p.id, "class": "assistant"}), &auth.AccessContext{UserId: p.id, Role: "user"})
		assisted = auth.ContextWithSessionAccount(assisted, p.id, auth.SessionAccount{Account: account, SetBy: auth.SessionAccountChosen})
		assisted = auth.ContextWithAssistantSession(assisted, auth.AssistantCaller{UserID: p.id, SessionID: "assisted", Label: "helper", Account: account})
		capabilities := second.Capabilities()
		at := slices.IndexFunc(capabilities, func(c memql.IntegrationCapability) bool { return c.Name == method })
		rows, err := capabilities[at].Handler(assisted, args, 0)
		if err != nil {
			return nil, err
		}
		var out map[string]any
		return out, json.Unmarshal(rows[0].Payload, &out)
	}
	if got, err := through(user, "self", "mine", nil); err != nil || len(got["records"].([]any)) != len(goals("self", user)) {
		t.Errorf("the person's assistant lists %v %v", got, err)
	}
	if got, err := through(user, "self", "one", map[string]any{"id": opened.Goal}); err != nil || got["id"] != opened.Goal {
		t.Errorf("the person's assistant reads %v %v", got, err)
	}
	reader, account := others["the account's owner"], "workclient"
	if places {
		reader, account = owner, "self"
	}
	if got, err := through(reader, account, "account", nil); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("the account owner's assistant reads %v %v", got, err)
	}

	// A client account's Viewer changes none of its data, and the record is not
	// their data to change: what the instance's owner did there is recorded.
	// And a step closes whatever happened to its person while the action ran.
	record := func(person *livePerson, then func()) {
		t.Helper()
		o := work.Origin{Person: person.id, Account: account, Client: "helper", Surface: "page", Statement: "pause it"}
		ticket, err := first.Begin(ctx, o, pause)
		if err != nil {
			t.Errorf("%s: begin: %v", person.id, err)
			return
		}
		then()
		if err := second.End(ctx, ticket, "done", "", ""); err != nil {
			t.Errorf("%s: end: %v", person.id, err)
			return
		}
		for concept, want := range map[string][2]string{"workGoal": {ticket.Goal, "closed"}, "workRun": {ticket.Run, "succeeded"}, "workStep": {ticket.Step, "done"}} {
			rows := person.mustRows(t, ctx, "work", fresh(concept)+` && row.id=="`+want[0]+`"`)
			if len(rows) != 1 || rows[0]["status"] != want[1] || short(fmt.Sprint(rows[0]["ownerUserId"])) != short(person.id) {
				t.Errorf("the %s of %s is %v, want it %s", concept, person.id, rows, want[1])
			}
		}
	}
	admin := others["an admin"]
	record(owner, func() {})
	record(admin, func() { membership(short(admin.id), "viewer", "active") })
	record(admin, func() {})
	record(user, func() { membership(bare, "member", "removed") })

	// Nobody's own call writes a row, because the mutation is the server's. A
	// viewer writes no data by a call of their own at all, and is refused for
	// that first.
	serverOnly := func(construct string) string { return construct + `\" is server-only and cannot be called by a client` }
	looksOn := func(string) string { return "holds no create capability on the data plane" }
	if places { // where nobody is a Viewer
		looksOn = serverOnly
	}
	looker := enrolAs(t, ctx, identity, owner, "viewer-two", "viewer")
	looker.connect(t, ctx, api)
	for name, caller := range map[string]struct {
		p   *livePerson
		why func(string) string
	}{
		"the person":           {user, serverOnly},
		"the instance's owner": {owner, serverOnly},
		"an admin":             {admin, serverOnly},
		"a viewer":             {looker, looksOn},
	} {
		for construct, args := range map[string]map[string]any{
			"workGoalClose": {"goalId": opened.Goal},
			"workRunClose":  {"runId": opened.Run, "status": "succeeded"},
			"workStepEnd":   {"stepId": opened.Step, "status": "failed", "finishedAt": "2026-01-01T00:00:00Z"},
		} {
			_, err := caller.p.queries.ExecuteNamed(ctx, construct, call(t, "mutation "+construct, args))
			if err == nil {
				t.Errorf("%s was taken from %s", construct, name)
				continue
			}
			// The caller is told a reference; the node's log holds the reason.
			if why := logged(t, reference.FindString(err.Error())); !strings.Contains(why, caller.why(construct)) {
				t.Errorf("%s of %s was refused for another reason: %s", construct, name, why)
			}
		}
	}
	holds("workGoal", opened.Goal, map[string]string{"status": "active"})
	holds("workRun", opened.Run, map[string]string{"status": "running"})
	holds("workStep", opened.Step, map[string]string{"status": "refused"})
}

// logged is what the nodes logged under an error's reference.
func logged(t *testing.T, reference string) string {
	t.Helper()
	var found []string
	for _, path := range nodeLogPaths(t) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(data)) {
			if reference != "" && strings.Contains(line, reference) {
				found = append(found, strings.TrimSpace(line))
			}
		}
	}
	return strings.Join(found, "\n")
}

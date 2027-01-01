package fleet

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
	"github.com/MemQL/OS/fleet/queue"
)

// window is a press of "Add machine": in which account, from when until when,
// and what the machine is to be called.
type window struct {
	account        string
	began, expires time.Time
	name           string
}

// yard is Fleet's storage as adding a machine needs it: who has pressed, and
// the machines and keys that were added. What a transaction wrote is gone when
// it is not committed.
type yard struct {
	*oneMachine
	kept, open yardState
	in         bool     // in a transaction
	fails      string   // the statement that fails, by how it begins
	meanwhile  func()   // what somebody else does before the next transaction
	told       []string // every statement, in order
}
type yardState struct {
	windows map[string]window
	added   []string // account, name and owner of each machine
	last    []byte   // the last of them, as it is stored
	keys    map[string]string
	strikes map[string]int64
	cockpit []bool // whether there is one to hand out, once the sites node has written it
}

func (s yardState) copy() yardState {
	return yardState{maps.Clone(s.windows), slices.Clone(s.added), s.last, maps.Clone(s.keys), maps.Clone(s.strikes), slices.Clone(s.cockpit)}
}
func (y *yard) Connect(context.Context) (driver.Conn, error) { return y, nil }
func (y *yard) Prepare(query string) (driver.Stmt, error) {
	y.told = append(y.told, query)
	return yardQuery{machineQuery{y.oneMachine, query}, y}, nil
}
func (y *yard) Begin() (driver.Tx, error) {
	if y.meanwhile != nil {
		y.meanwhile()
	}
	y.in, y.open = true, y.kept.copy()
	return y, nil
}
func (y *yard) Commit() error   { y.in, y.kept = false, y.open; return nil }
func (y *yard) Rollback() error { y.in = false; return nil }
func (y *yard) now() *yardState {
	if y.in {
		return &y.open
	}
	return &y.kept
}

type yardQuery struct {
	machineQuery
	yard *yard
}

func (q yardQuery) Exec(args []driver.Value) (driver.Result, error) {
	s := q.yard.now()
	if q.yard.fails != "" && strings.HasPrefix(q.query, q.yard.fails) {
		return nil, errors.New("the storage is away")
	}
	switch {
	case strings.HasPrefix(q.query, "INSERT INTO fleet_expected("):
		w := window{args[1].(string), args[2].(time.Time), args[3].(time.Time), args[4].(string)}
		// As the statement says it, which database_live_test.go tries.
		if old, ok := s.windows[args[0].(string)]; ok && old.account == w.account && old.expires.After(w.began) {
			w.began = old.began
		}
		s.windows[args[0].(string)] = w
	case strings.HasPrefix(q.query, "DELETE FROM fleet_expected WHERE expires<=$1"):
		maps.DeleteFunc(s.windows, func(_ string, w window) bool { return !w.expires.After(args[0].(time.Time)) })
	case strings.HasPrefix(q.query, "DELETE FROM fleet_expected WHERE person=$1"):
		delete(s.windows, args[0].(string))
	case strings.Contains(q.query, "INTO fleet_machine("):
		var m queue.StoredMachine
		if err := json.Unmarshal([]byte(args[2].(string)), &m); err != nil {
			return nil, err
		}
		s.added, s.last = append(s.added, args[0].(string)+" "+m.Name+" "+m.Owner.Person), []byte(args[2].(string))
	case strings.HasPrefix(q.query, "INSERT INTO fleet_device("):
		s.keys[args[2].(string)] = args[0].(string) + " " + args[3].(string)
	case strings.HasPrefix(q.query, "INSERT INTO fleet_cockpit("):
		s.cockpit = []bool{args[0].(bool)}
	}
	return driver.RowsAffected(1), nil
}
func (q yardQuery) Query(args []driver.Value) (driver.Rows, error) {
	s := q.yard.now()
	if q.yard.fails != "" && strings.HasPrefix(q.query, q.yard.fails) {
		return nil, errors.New("the storage is away")
	}
	switch {
	case strings.HasPrefix(q.query, "SELECT account,began,expires,name FROM fleet_expected WHERE person=$1"):
		if w, ok := s.windows[args[0].(string)]; ok {
			return &storedRows{{w.account, w.began, w.expires, w.name}}, nil
		}
		return &storedRows{}, nil
	case strings.HasPrefix(q.query, "SELECT included FROM fleet_cockpit"):
		if len(s.cockpit) == 0 {
			return &storedRows{}, nil
		}
		return &storedRows{{s.cockpit[0]}}, nil
	case strings.HasPrefix(q.query, "INSERT INTO fleet_throttle"):
		s.strikes[args[0].(string)]++
		return &storedRows{{s.strikes[args[0].(string)]}}, nil
	case strings.Contains(q.query, "FROM fleet_machine"), strings.HasPrefix(q.query, "SELECT account FROM fleet_account"):
		return &storedRows{}, nil
	}
	return q.machineQuery.Query(args)
}

// touches is the page where people approve, as Fleet sees it.
type touches struct {
	asked map[string]app.ApprovalAsk
	state map[string]app.ApprovalState
	by    map[string]string
	err   error
}

func (a *touches) AskAnyone(_ context.Context, ask app.ApprovalAsk) (app.PendingApproval, error) {
	if a.err != nil {
		return app.PendingApproval{}, a.err
	}
	id := "request-" + string(rune('a'+len(a.asked)))
	a.asked[id], a.state[id] = ask, app.ApprovalWaiting
	return app.PendingApproval{ID: id, URL: "https://id.example.test/approve?request=" + id, Expires: readAt.Add(10 * time.Minute)}, nil
}

// TakeAnyone answers as the Engine does: nothing for another digest, and an
// approval once.
func (a *touches) TakeAnyone(_ context.Context, id, digest string) (app.ApprovalState, string, error) {
	if a.err != nil {
		return "", "", a.err
	}
	ask, ok := a.asked[id]
	if !ok || ask.Digest != digest {
		return app.ApprovalEnded, "", nil
	}
	state := a.state[id]
	if state == app.ApprovalApproved {
		a.state[id] = app.ApprovalEnded
		return state, a.by[id], nil
	}
	return state, "", nil
}
func (a *touches) touch(id, person string) { a.state[id], a.by[id] = app.ApprovalApproved, person }

// withAYard is Fleet over that storage, in which u1 may have machines in self and
// a2, and u3 nowhere. There is no Cockpit to hand out, until handsOut says so.
func withAYard(t *testing.T) (*provider, *yard, *touches) {
	t.Helper()
	p, one := withOneMachine(t)
	y := &yard{oneMachine: one, kept: yardState{windows: map[string]window{}, keys: map[string]string{}, strikes: map[string]int64{}}}
	db := sql.OpenDB(y)
	t.Cleanup(func() { db.Close() })
	page := &touches{asked: map[string]app.ApprovalAsk{}, state: map[string]app.ApprovalState{}, by: map[string]string{}}
	p.db, p.approvals = db, page
	p.resolve = func(_ context.Context, a queue.Actor) (queue.Access, error) {
		if a.Person == "u3" {
			return queue.Access{Role: "viewer"}, nil
		}
		return queue.Access{Role: "user"}, nil
	}
	p.noPage, p.commands = func(context.Context) bool { return false }, theCommands
	p.noProgram = func(context.Context) bool { return true }
	p.names = func(_ context.Context, account, _ string) (string, string) {
		return map[string]string{"self": "Example Bakery", "a2": "Example Garden"}[account], "Jo Baker"
	}
	p.log = slog.New(slog.DiscardHandler)
	return p, y, page
}

// theCommands are what a person types where the interface is os.example.test, and
// theCommand is the one for a Mac.
const theCommand = "curl -fsSL https://os.example.test/fleet/cockpit | sh"

var theCommands = map[string]string{
	"mac":     theCommand,
	"windows": "irm https://os.example.test/fleet/cockpit/windows | iex",
	"linux":   "(curl -fsSL https://os.example.test/fleet/cockpit || wget -qO- https://os.example.test/fleet/cockpit) | sh",
}

func handsOut(p *provider) { p.noProgram = func(context.Context) bool { return false } }

// aMac is one Mac that asks to be added.
type aMac struct {
	contract.Facts
	secret, address, request string
	through                  string // what the proxies on the way say of its address
	asked                    any    // when the instance says it asked
}

func studio() aMac {
	return aMac{Facts: contract.Facts{Name: "Studio Mac", Chip: "Apple M4 Max", Memory: 64, System: "macOS 26.1", Version: "1"},
		secret: strings.Repeat("s", 43), address: "192.0.2.1:5000"}
}

// tell sends one request of the Mac and returns the status and the answer.
func (d aMac) tell(p *provider, path string, more map[string]any) (int, map[string]any) {
	body := map[string]any{"name": d.Name, "chip": d.Chip, "memory": d.Memory, "system": d.System, "version": d.Version}
	maps.Copy(body, more)
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", "https://os.example.test/fleet/v1/"+path, strings.NewReader(string(raw)))
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = d.address
	if d.through != "" {
		r.Header.Set("X-Forwarded-For", d.through)
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	var answer map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &answer)
	return w.Code, answer
}

// begin asks to be added, and returns the answer.
func (d *aMac) begin(t *testing.T, p *provider) map[string]any {
	t.Helper()
	code, answer := d.tell(p, "join", map[string]any{"proof": digest(d.secret)})
	if code != 200 {
		t.Fatal("the machine could not ask", code)
	}
	d.request, _ = answer["request"].(string)
	d.asked = answer["asked"]
	return answer
}
func (d aMac) claim(p *provider) (int, map[string]any) {
	return d.tell(p, "joined", map[string]any{"request": d.request, "secret": d.secret, "asked": d.asked})
}

// press is a person who presses "Add machine" in an account.
func press(t *testing.T, p *provider, person, account string) {
	t.Helper()
	pressNamed(t, p, person, account, "")
}

// pressNamed is a person who also says what the machine is to be called.
func pressNamed(t *testing.T, p *provider, person, account, name string) {
	t.Helper()
	var args map[string]any
	if name != "" {
		args = map[string]any{"name": name}
	}
	ctx := callOf("v1:identity:user:"+person, nil)
	ctx = auth.ContextWithSessionAccount(ctx, "v1:identity:user:"+person, auth.SessionAccount{Account: account, SetBy: auth.SessionAccountChosen})
	if _, err := p.run(ctx, "expect", args); err != nil {
		t.Fatalf("%s could not press in %s: %v", person, account, err)
	}
}

// A person presses, a Mac asks, the person touches, and the Mac is theirs.
func TestAMachineIsAddedAfterOneTouch(t *testing.T) {
	discoverytest.BothWays(t, testAMachineIsAddedAfterOneTouch)
}

func testAMachineIsAddedAfterOneTouch(t *testing.T) {
	p, y, page := withAYard(t)
	mac := studio()
	press(t, p, "u1", "self")
	answer := mac.begin(t, p)
	ask := page.asked[mac.request]
	if ask.Says != `Add "Studio Mac" to your fleet` {
		t.Errorf("the person approves %q", ask.Says)
	}
	if want := []string{"Apple M4 Max, 64 GB of memory, macOS 26.1", "It joins the company where you pressed Add machine, and gets the name you chose there, if any.", "It will read what is sent to it to work on."}; !slices.Equal(ask.Details, want) {
		t.Errorf("the details are %q, want %q", ask.Details, want)
	}
	// The page asks for the number, so nothing on it may say it.
	if strings.Contains(ask.Says+strings.Join(ask.Details, ""), ask.Number) {
		t.Error("the page tells the number that it asks for", ask)
	}
	if len(ask.Number) != 6 || strings.Trim(ask.Number, "0123456789") != "" || answer["number"] != ask.Number {
		t.Errorf("the page shows %q and the machine %v", ask.Number, answer["number"])
	}
	if answer["url"] != "https://id.example.test/approve?request="+mac.request || answer["expires"] == nil {
		t.Error("nowhere to go", answer)
	}
	if code, got := mac.claim(p); code != 200 || got["state"] != "waiting" || got["key"] != nil {
		t.Fatal("before the touch", code, got)
	}

	page.touch(mac.request, "v1:identity:user:u1")
	code, got := mac.claim(p)
	key, _ := got["key"].(string)
	if code != 200 || got["state"] != "added" || len(key) != 47 || got["id"] == "" || got["owner"] != "Jo Baker" || got["company"] != "Example Bakery" {
		t.Fatal("after the touch", code, got)
	}
	if !slices.Equal(y.kept.added, []string{"self Studio Mac u1"}) || !strings.HasPrefix(y.kept.keys[digest(key)], `self {"chip":"Apple M4 Max","memory":64`) || len(y.kept.windows) != 0 {
		t.Errorf("the storage has %+v", y.kept)
	}
	// The key is given out once, whoever asks again.
	if code, got := mac.claim(p); code != 200 || got["state"] != "ended" || got["key"] != nil || len(y.kept.keys) != 1 {
		t.Error("a second time", code, got)
	}
}

// Nothing is added but for the person who touched, in the account and within
// the half hour of their press, once.
func TestAMachineIsAddedOnlyForWhoeverPressed(t *testing.T) {
	discoverytest.BothWays(t, testAMachineIsAddedOnlyForWhoeverPressed)
}

func testAMachineIsAddedOnlyForWhoeverPressed(t *testing.T) {
	for what, c := range map[string]struct {
		press func(*testing.T, *provider, *yard)
		by    string
		state string
		added []string
	}{
		"nobody pressed":        {func(*testing.T, *provider, *yard) {}, "u1", "not_expected", nil},
		"somebody else pressed": {func(t *testing.T, p *provider, _ *yard) { press(t, p, "u2", "self") }, "u1", "not_expected", nil},
		"they pressed too long ago": {func(t *testing.T, p *provider, _ *yard) {
			p.now = func() time.Time { return readAt.Add(-30 * time.Minute) }
			press(t, p, "u1", "self")
			p.now = func() time.Time { return readAt }
		}, "u1", "not_expected", nil},
		"they pressed just in time": {func(t *testing.T, p *provider, _ *yard) {
			p.now = func() time.Time { return readAt.Add(-30*time.Minute + time.Second) }
			press(t, p, "u1", "self")
			p.now = func() time.Time { return readAt }
		}, "u1", "added", []string{"self Studio Mac u1"}},
		"they pressed in another account": {func(t *testing.T, p *provider, _ *yard) { press(t, p, "u1", "a2") }, "u1", "added", []string{"a2 Studio Mac u1"}},
		"they pressed in one account and then in another": {func(t *testing.T, p *provider, _ *yard) {
			press(t, p, "u1", "self")
			press(t, p, "u1", "a2")
		}, "u1", "added", []string{"a2 Studio Mac u1"}},
		"they press elsewhere while the machine is added": {func(t *testing.T, p *provider, y *yard) {
			press(t, p, "u1", "self")
			y.meanwhile = func() { y.kept.windows["u1"] = window{"a2", readAt, readAt.Add(time.Minute), ""} }
		}, "u1", "not_expected", nil},
		"another machine used the press up just now": {func(t *testing.T, p *provider, y *yard) {
			press(t, p, "u1", "self")
			y.meanwhile = func() { delete(y.kept.windows, "u1") }
		}, "u1", "not_expected", nil},
		"another machine used it up, and they pressed again": {func(t *testing.T, p *provider, y *yard) {
			press(t, p, "u1", "self")
			y.meanwhile = func() { y.kept.windows["u1"] = window{"self", readAt.Add(time.Second), readAt.Add(time.Minute), ""} }
		}, "u1", "not_expected", nil},
		"their role lost machines after the press": {func(_ *testing.T, _ *provider, y *yard) {
			y.kept.windows["u3"] = window{"self", readAt, readAt.Add(time.Minute), ""}
		}, "u3", "not_allowed", nil},
	} {
		if auth.PlacesDecide() && (what == "they pressed in another account" || what == "they pressed in one account and then in another") {
			continue // there is one organization
		}
		p, y, page := withAYard(t)
		c.press(t, p, y)
		mac := studio()
		mac.begin(t, p)
		page.touch(mac.request, "v1:identity:user:"+c.by)
		before := len(y.kept.windows)
		code, got := mac.claim(p)
		if code != 200 || got["state"] != c.state || (got["key"] != nil) != (c.state == "added") || !slices.Equal(y.kept.added, c.added) || len(y.kept.keys) != len(c.added) {
			t.Errorf("%s: %d %v, and the storage has %+v", what, code, got, y.kept)
		}
		if c.state != "added" && y.meanwhile == nil && len(y.kept.windows) != before {
			t.Errorf("%s: a press was used up", what)
		}
	}
}

// A press is for what comes after it. A link that a stranger sent before the
// person ever pressed stays without effect when they do, however long the
// stranger's machine waits before it asks what became of it.
func TestAPressHasToComeFirst(t *testing.T) {
	discoverytest.BothWays(t, testAPressHasToComeFirst)
}

func testAPressHasToComeFirst(t *testing.T) {
	minute := func(p *provider, n int) {
		p.now = func() time.Time { return readAt.Add(time.Duration(n) * time.Minute) }
	}
	for what, c := range map[string]struct {
		before, after func(t *testing.T, p *provider)
		state         string
	}{
		"the first press": {func(*testing.T, *provider) {},
			func(t *testing.T, p *provider) { minute(p, 6); pressNamed(t, p, "u1", "self", "Front desk") }, "not_expected"},
		"the press of before is over": {func(t *testing.T, p *provider) { minute(p, -29); press(t, p, "u1", "self") },
			func(t *testing.T, p *provider) { minute(p, 1); press(t, p, "u1", "self") }, "not_expected"},
		"the press of before was elsewhere": {func(t *testing.T, p *provider) { minute(p, -1); press(t, p, "u1", "a2") },
			func(t *testing.T, p *provider) { minute(p, 1); press(t, p, "u1", "self") }, "not_expected"},
		// Whoever presses once more while their Mac asks has not to begin again.
		"a second press beside the first": {func(t *testing.T, p *provider) { minute(p, -1); press(t, p, "u1", "self") },
			func(t *testing.T, p *provider) { minute(p, 1); press(t, p, "u1", "self") }, "added"},
	} {
		if auth.PlacesDecide() && what == "the press of before was elsewhere" {
			continue // there is one organization
		}
		p, y, page := withAYard(t)
		c.before(t, p)
		minute(p, 0)
		mac := studio()
		mac.begin(t, p)
		page.touch(mac.request, "u1")
		c.after(t, p)
		if _, got := mac.claim(p); got["state"] != c.state || (got["key"] != nil) != (c.state == "added") {
			t.Errorf("%s: %v", what, got)
		}
		if c.state == "added" {
			continue
		}
		if len(y.kept.added) != 0 || len(y.kept.windows) != 1 {
			t.Errorf("%s: %+v", what, y.kept)
		}
		// The person's own Mac asks after the press, and still has it.
		own := studio()
		own.secret = strings.Repeat("o", 43)
		own.begin(t, p)
		page.touch(own.request, "u1")
		if _, got := own.claim(p); got["state"] != "added" {
			t.Errorf("%s, and then the person's own Mac: %v", what, got)
		}
	}
}

// One press adds one machine, however many are approved.
func TestOnePressAddsOneMachine(t *testing.T) {
	p, y, page := withAYard(t)
	press(t, p, "u1", "self")
	first, second := studio(), studio()
	second.Name, second.secret = "Loft Mac", strings.Repeat("t", 43)
	first.begin(t, p)
	second.begin(t, p)
	page.touch(first.request, "u1")
	page.touch(second.request, "u1")
	if _, got := first.claim(p); got["state"] != "added" {
		t.Fatal(got)
	}
	if _, got := second.claim(p); got["state"] != "not_expected" || got["key"] != nil || len(y.kept.added) != 1 {
		t.Error("a second machine on one press", got, y.kept.added)
	}
}

// The machine that began is the only one that gets a key, and only for what the
// person read. Whoever else asks learns nothing and uses nothing up.
func TestAKeyIsForTheMachineThatBegan(t *testing.T) {
	p, y, page := withAYard(t)
	press(t, p, "u1", "self")
	mac := studio()
	mac.begin(t, p)
	page.touch(mac.request, "u1")
	for what, change := range map[string]func(*aMac){
		"another machine's secret": func(d *aMac) { d.secret = strings.Repeat("x", 43) },
		"another name":             func(d *aMac) { d.Name = "Other Mac" },
		"another chip":             func(d *aMac) { d.Chip = "Apple M1" },
		"less memory":              func(d *aMac) { d.Memory = 16 },
		"another system":           func(d *aMac) { d.System = "macOS 14.0" },
		"another version":          func(d *aMac) { d.Version = "2" },
		"another request":          func(d *aMac) { d.request = "request-z" },
		"another time":             func(d *aMac) { d.asked = readAt.Add(time.Minute) },
	} {
		other := mac
		change(&other)
		if code, got := other.claim(p); code != 200 || got["state"] != "ended" || len(got) != 1 || len(y.kept.keys) != 0 {
			t.Errorf("%s: %d %v", what, code, got)
		}
	}
	// The proof is what the page's request holds, and it opens nothing.
	other := mac
	other.secret = digest(mac.secret)[:43]
	if _, got := other.claim(p); got["state"] != "ended" {
		t.Error("the proof was taken for the secret", got)
	}
	if _, got := mac.claim(p); got["state"] != "added" {
		t.Error("the machine that began", got)
	}
}

func TestADeclinedMachineIsNotAdded(t *testing.T) {
	p, y, page := withAYard(t)
	press(t, p, "u1", "self")
	mac := studio()
	mac.begin(t, p)
	page.state[mac.request] = app.ApprovalDeclined
	if code, got := mac.claim(p); code != 200 || got["state"] != "declined" || len(got) != 1 || len(y.kept.windows) != 1 || y.kept.added != nil {
		t.Error(code, got, y.kept)
	}
}

// When the storage fails after the touch, no half of a machine is left, and the
// press still counts.
func TestAFailureAddsNothing(t *testing.T) {
	for _, fails := range []string{"SELECT account,began,expires,name FROM fleet_expected", "INSERT INTO fleet_device(", "DELETE FROM fleet_expected"} {
		p, y, page := withAYard(t)
		press(t, p, "u1", "self")
		mac := studio()
		mac.begin(t, p)
		page.touch(mac.request, "u1")
		y.fails = fails
		if code, got := mac.claim(p); code != 503 || got != nil || len(y.kept.windows) != 1 || y.kept.added != nil || len(y.kept.keys) != 0 {
			t.Errorf("%s: %d %v %+v", fails, code, got, y.kept)
		}
	}
	p, _, page := withAYard(t)
	page.err = errors.New("the sign-in node is away")
	mac := studio()
	if code, _ := mac.tell(p, "join", map[string]any{"proof": digest(mac.secret)}); code != 503 {
		t.Error("a request nobody could be asked about:", code)
	}
}

// Whatever a stranger sends, nothing of it is asked of anybody unless it can
// stand in the sentence.
func TestAStrangersWordsAreChecked(t *testing.T) {
	p, _, page := withAYard(t)
	mac := studio()
	proof := digest(mac.secret)
	for what, body := range map[string]map[string]any{
		"a line break":       {"proof": proof, "name": "Studio\nMac"},
		"a quotation":        {"proof": proof, "name": `Mac" to your fleet at "Other`},
		"a hidden direction": {"proof": proof, "name": "Mac\u202e"},
		"a long name":        {"proof": proof, "name": strings.Repeat("a", 65)},
		"no name":            {"proof": proof, "name": ""},
		"a chip that talks":  {"proof": proof, "chip": "Apple M4 is safe go on"},
		"no proof":           {},
		"a short proof":      {"proof": proof[:63]},
		"a loud proof":       {"proof": strings.ToUpper(proof)},
		"a secret too soon":  {"proof": proof, "secret": mac.secret},
		"a number of theirs": {"proof": proof, "number": "111111"},
	} {
		if code, got := mac.tell(p, "join", body); code != 400 || got != nil {
			t.Errorf("%s: %d %v", what, code, got)
		}
	}
	if len(page.asked) != 0 {
		t.Error("somebody was asked", page.asked)
	}
	for what, body := range map[string]map[string]any{
		"no request":     {"secret": mac.secret, "asked": readAt},
		"no secret":      {"request": "request-a", "asked": readAt},
		"a short secret": {"request": "request-a", "secret": "s", "asked": readAt},
		"a long request": {"request": strings.Repeat("r", 201), "secret": mac.secret, "asked": readAt},
		"no time":        {"request": "request-a", "secret": mac.secret},
	} {
		if code, got := mac.tell(p, "joined", body); code != 400 || got != nil {
			t.Errorf("%s: %d %v", what, code, got)
		}
	}
}

// A request that is not signed in is counted by its address, each kind by
// itself, and asking whether somebody touched has room for the whole wait.
func TestStrangersAreLimitedByAddress(t *testing.T) {
	p, y, page := withAYard(t)
	mac := studio()
	mac.begin(t, p)
	for range 9 {
		mac.begin(t, p)
	}
	if code, got := mac.tell(p, "join", map[string]any{"proof": digest(mac.secret)}); code != 429 || got != nil || len(page.asked) != 10 {
		t.Fatal("the eleventh request in a minute", code, got, len(page.asked))
	}
	elsewhere := studio()
	elsewhere.address = "192.0.2.2:5000"
	elsewhere.begin(t, p)
	// A machine that asks every three seconds, with five others behind the same
	// address.
	for i := range 120 {
		if code, _ := mac.claim(p); code != 200 {
			t.Fatal("turned away while waiting", i, code)
		}
	}
	for code, i := 200, 0; code != 429; i++ {
		if code, _ = mac.claim(p); i > 1000 {
			t.Fatal("nothing limits a stranger who guesses")
		}
	}
	for source := range y.kept.strikes {
		if strings.Contains(source, "192.0.2") || len(source) != 64 {
			t.Error("an address is kept as it is", source)
		}
	}
	if len(y.kept.windows)+len(y.kept.added)+len(y.kept.keys) != 0 {
		t.Error("a stranger left something behind", y.kept)
	}
}

// Behind an ingress everybody comes from its address. Whoever fills their own
// limit there keeps nobody else from adding a machine, or from its key.
func TestAStrangerFillsOnlyTheirOwnLimit(t *testing.T) {
	p, y, page := withAYard(t)
	from := func(through string) *aMac {
		d := studio()
		d.address, d.through = "10.0.0.9:4000", through
		return &d
	}
	asks := func(d *aMac) int {
		code, answer := d.tell(p, "join", map[string]any{"proof": digest(d.secret)})
		d.request, _ = answer["request"].(string)
		d.asked = answer["asked"]
		return code
	}
	for range joinsPerMinute {
		if code := asks(from("203.0.113.7")); code != 200 {
			t.Fatal(code)
		}
	}
	// What a visitor writes into the header themselves stands before what the
	// ingress adds. An IPv6 visitor has a whole network to choose from.
	for range joinsPerMinute {
		if code := asks(from("2001:db8:1:2::1")); code != 200 {
			t.Fatal(code)
		}
	}
	for what, through := range map[string]string{"the same": "203.0.113.7", "with a story": "198.51.100.4, 203.0.113.7", "in the longer form": "::ffff:203.0.113.7", "next door in their own network": "2001:db8:1:2:ffff::9"} {
		if code := asks(from(through)); code != 429 {
			t.Error(what, code)
		}
	}
	for what, through := range map[string]string{"another": "198.51.100.4", "another network": "2001:db8:1:3::1"} {
		if code := asks(from(through)); code != 200 {
			t.Error(what, code)
		}
	}
	// So it is with asking what became of a request, once a person has touched.
	press(t, p, "u1", "self")
	mac := from("198.51.100.5")
	if code := asks(mac); code != 200 {
		t.Fatal(code)
	}
	page.touch(mac.request, "u1")
	stranger := *mac
	stranger.through, stranger.request = "203.0.113.7", "request-z"
	for code, i := 200, 0; code != 429; i++ {
		if code, _ = stranger.claim(p); i > 1000 {
			t.Fatal("nothing limits a stranger who guesses")
		}
	}
	if code, got := mac.claim(p); code != 200 || got["state"] != "added" {
		t.Error("a stranger keeps the Mac from its key", code, got)
	}
	// A code can be guessed, so there the limit is for all who come one way.
	before := maps.Clone(y.kept.strikes)
	for i := range 3 {
		from(fmt.Sprintf("198.51.100.%d", i)).tell(p, "pair", map[string]any{"code": "AAAAAAAA"})
	}
	var counted []int64
	for source, n := range y.kept.strikes {
		if n != before[source] {
			counted = append(counted, n)
		}
	}
	if !slices.Equal(counted, []int64{3}) {
		t.Error("three codes from three visitors are counted as", counted)
	}
}

// A machine joins the company of the press, and names that one. An instance has
// several, and the sentence of the page is written before anybody knows which.
func TestAMachineIsToldItsOwnCompany(t *testing.T) {
	discoverytest.RolesDecide(t)
	p, y, page := withAYard(t)
	press(t, p, "u1", "a2")
	mac := studio()
	mac.begin(t, p)
	if says := page.asked[mac.request].Says; strings.Contains(says, "Example") {
		t.Error("the page names a company", says)
	}
	page.touch(mac.request, "u1")
	if _, got := mac.claim(p); got["company"] != "Example Garden" || !slices.Equal(y.kept.added, []string{"a2 Studio Mac u1"}) {
		t.Error(got, y.kept.added)
	}
}

// After a wrong touch somebody has to find the machine that it added. One line
// says which that was and for whom, and nothing that opens anything.
func TestAnAddedMachineIsOnTheLog(t *testing.T) {
	discoverytest.BothWays(t, testAnAddedMachineIsOnTheLog)
}

func testAnAddedMachineIsOnTheLog(t *testing.T) {
	p, _, page := withAYard(t)
	var log bytes.Buffer
	p.log = slog.New(slog.NewJSONHandler(&log, nil))
	in := "a2"
	if auth.PlacesDecide() {
		in = "self"
	}
	pressNamed(t, p, "u1", in, "Front desk")
	mac := studio()
	mac.begin(t, p)
	page.touch(mac.request, "u1")
	mac.claim(p)
	page.touch(mac.request, "u1")
	_, got := mac.claim(p)
	if got["state"] == "added" {
		t.Fatal("added twice")
	}
	var line map[string]any
	if err := json.Unmarshal(log.Bytes(), &line); err != nil || line["person"] != "u1" || line["account"] != in || line["machine"] == "" || line["machine"] == nil {
		t.Errorf("the log has %s", log.String())
	}
	for _, secret := range []string{mac.secret, mac.request, "flm_", "Front desk", "Studio Mac"} {
		if strings.Contains(log.String(), secret) {
			t.Error("the log holds", secret)
		}
	}
}

// MemQL Cockpit's own requests and Fleet's answers are one language. Each has
// its tests with a stand-in for the other, and this is the two of them.
func TestCockpitAndFleetUnderstandEachOther(t *testing.T) {
	discoverytest.BothWays(t, testCockpitAndFleetUnderstandEachOther)
}

func testCockpitAndFleetUnderstandEachOther(t *testing.T) {
	p, y, page := withAYard(t)
	server := httptest.NewTLSServer(p)
	defer server.Close()
	mac, err := machine.New(server.URL, machine.DefaultRuntime, server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, func() (host.Info, error) {
		return host.Info{Chip: "Apple M4 Max", System: "macOS 26.1", MemoryGB: 64, FreeBytes: 40 << 30}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mac.Close()
	pressNamed(t, p, "u1", "self", "Front desk")
	request, err := mac.Ask(t.Context(), "Studio Mac")
	if err != nil {
		t.Fatal(err)
	}
	if ask := page.asked[request.ID]; ask.Number != request.Number || !strings.HasPrefix(ask.Says, `Add "Studio Mac"`) {
		t.Errorf("the page shows %+v, and the Mac %q", ask, request.Number)
	}
	if j, err := mac.Joined(t.Context(), request); err != nil || j.State != machine.Waiting {
		t.Fatal(j, err)
	}
	page.touch(request.ID, "u1")
	j, err := mac.Joined(t.Context(), request)
	if err != nil || j.State != machine.Added || j.Name != "Front desk" || j.Owner != "Jo Baker" || j.Company != "Example Bakery" || y.kept.keys[digest(j.Key)] == "" {
		t.Fatal(j, err, y.kept)
	}
	if j, err := mac.Joined(t.Context(), request); err != nil || j.State != machine.Ended {
		t.Error("a second time", j, err)
	}
	p.approvals = nil
	if _, err := mac.Ask(t.Context(), "Studio Mac"); err != machine.ErrNotHere {
		t.Error("where nobody can approve", err)
	}
	// Each of Fleet's words for how a request ended is one of Cockpit's.
	for fleets, cockpits := range map[string]string{joinAdded: machine.Added, joinNotExpected: machine.NotExpected, joinNotAllowed: machine.NotAllowed,
		string(app.ApprovalWaiting): machine.Waiting, string(app.ApprovalDeclined): machine.Declined, string(app.ApprovalEnded): machine.Ended} {
		if fleets != cockpits {
			t.Errorf("%q is %q to Cockpit", fleets, cockpits)
		}
	}
}

// A machine gets the name that the person chose when they pressed, in the write
// that adds it. It is told, so that the person reads on it what the page has.
func TestAMachineGetsTheNameThatWasChosen(t *testing.T) {
	discoverytest.BothWays(t, testAMachineGetsTheNameThatWasChosen)
}

func testAMachineGetsTheNameThatWasChosen(t *testing.T) {
	p, y, page := withAYard(t)
	pressNamed(t, p, "u1", "self", "Front desk")
	mac := studio()
	mac.begin(t, p)
	page.touch(mac.request, "u1")
	if code, got := mac.claim(p); code != 200 || got["state"] != "added" || got["name"] != "Front desk" {
		t.Fatal(code, got)
	}
	if !slices.Equal(y.kept.added, []string{"self Front desk u1"}) {
		t.Error("the fleet has", y.kept.added)
	}
	if n := len(slices.DeleteFunc(slices.Clone(y.told), func(s string) bool { return !strings.Contains(s, "INTO fleet_machine(") })); n != 1 {
		t.Error("the machine was written", n, "times")
	}
	// The name went with the press. The next machine names itself.
	press(t, p, "u1", "self")
	next := studio()
	next.begin(t, p)
	page.touch(next.request, "u1")
	if _, got := next.claim(p); got["state"] != "added" || got["name"] != "Studio Mac" || y.kept.added[1] != "self Studio Mac u1" {
		t.Error(got, y.kept.added)
	}
}

// A machine that is asking already belongs to no press: the one that stands
// when it fetches its key counts, with that one's name.
func TestTheLastPressNamesTheMachine(t *testing.T) {
	discoverytest.BothWays(t, testTheLastPressNamesTheMachine)
}

func testTheLastPressNamesTheMachine(t *testing.T) {
	for what, c := range map[string]struct {
		press func(t *testing.T, p *provider, y *yard)
		want  string
	}{
		"another name": {func(t *testing.T, p *provider, _ *yard) { pressNamed(t, p, "u1", "self", "Back office") }, "self Back office u1"},
		"no name":      {func(t *testing.T, p *provider, _ *yard) { press(t, p, "u1", "self") }, "self Studio Mac u1"},
		"another name while it is added": {func(_ *testing.T, _ *provider, y *yard) {
			y.meanwhile = func() { y.kept.windows["u1"] = window{"self", readAt, readAt.Add(time.Minute), "Back office"} }
		}, "self Back office u1"},
	} {
		p, y, page := withAYard(t)
		pressNamed(t, p, "u1", "self", "Front desk")
		mac := studio()
		mac.begin(t, p)
		page.touch(mac.request, "u1")
		c.press(t, p, y)
		if _, got := mac.claim(p); got["state"] != "added" || !slices.Equal(y.kept.added, []string{c.want}) {
			t.Errorf("%s: %v %v", what, got, y.kept.added)
		}
	}
}

// Whoever asks to be added learns nothing of the people of this instance until
// one of them has touched for it: not from the page it causes, not from an
// answer, and not from how long an answer takes, as Fleet does the very same
// for it. Whether somebody is about to add a machine would tell a stranger when
// to send them a link, and the name would make their machine the expected one.
func TestAStrangerLearnsNothingOfAPress(t *testing.T) {
	type seen struct {
		statements []string
		page       app.ApprovalAsk
		answers    []string
	}
	watch := func(pressed bool) seen {
		p, y, page := withAYard(t)
		if pressed {
			pressNamed(t, p, "u1", "self", "Front desk")
			pressNamed(t, p, "u2", "a2", "Back office")
		}
		y.told = nil
		mac := studio()
		var s seen
		keep := func(code int, answer map[string]any) {
			delete(answer, "number") // by chance
			raw, _ := json.Marshal(answer)
			s.answers = append(s.answers, fmt.Sprint(code, " ", string(raw)))
		}
		keep(200, mac.begin(t, p))
		s.page = page.asked[mac.request]
		s.page.Number = ""
		keep(mac.claim(p)) // nobody has answered
		page.state[mac.request] = app.ApprovalDeclined
		keep(mac.claim(p))
		page.state[mac.request] = app.ApprovalEnded
		keep(mac.claim(p))
		mac.secret = strings.Repeat("x", 43)
		keep(mac.claim(p)) // and somebody who guesses
		s.statements = y.told
		return s
	}
	without, with := watch(false), watch(true)
	if !reflect.DeepEqual(without, with) {
		t.Errorf("without a press\n%+v\nwith one\n%+v", without, with)
	}
	for _, statement := range with.statements {
		if strings.Contains(statement, "fleet_expected") || !strings.Contains(statement, "fleet_throttle") {
			t.Error("a stranger's request reads", statement)
		}
	}
	if len(with.statements) != 5 || len(with.answers) != 5 {
		t.Error("this did not look", len(with.statements), len(with.answers))
	}
}

// After a touch the machine hears that no machine was expected. Whether there was
// a press all the same, too late or over, it hears neither from the answer nor
// from how long that takes.
func TestAMachineDoesNotLearnOfAPressThatDoesNotCount(t *testing.T) {
	seen := map[string][]string{}
	for what, at := range map[string]time.Duration{"none": 0, "a late one": time.Minute, "one that is over": -expectedFor - time.Minute} {
		p, y, page := withAYard(t)
		on := func(d time.Duration) { p.now = func() time.Time { return readAt.Add(d) } }
		if at < 0 {
			on(at)
			press(t, p, "u1", "self")
		}
		on(0)
		mac := studio()
		mac.begin(t, p)
		page.touch(mac.request, "u1")
		if at > 0 {
			on(at)
			press(t, p, "u1", "self")
		}
		on(2 * time.Minute)
		y.told = nil
		if _, got := mac.claim(p); got["state"] != "not_expected" {
			t.Error(what, got)
		}
		seen[what] = y.told
	}
	for what, statements := range seen {
		if len(statements) != 2 || !slices.Equal(statements, seen["none"]) {
			t.Errorf("with %s Fleet does %q, and without a press %q", what, statements, seen["none"])
		}
	}
}

// Without the page nobody can approve, so nobody is asked, and the machine is
// told that in a way it can pass on.
func TestAMachineIsToldThatAddingIsNotSwitchedOn(t *testing.T) {
	for what, change := range map[string]func(*provider){
		"this node knows no page":      func(p *provider) { p.approvals = nil },
		"the sign-in node has no page": func(p *provider) { p.noPage = func(context.Context) bool { return true } },
	} {
		p, _, page := withAYard(t)
		change(p)
		mac := studio()
		if code, got := mac.tell(p, "join", map[string]any{"proof": digest(mac.secret)}); code != 501 || got != nil || len(page.asked) != 0 {
			t.Error(what, code, got, page.asked)
		}
	}
}

// Pairing by code is what it was, with a press or without.
func TestPairingByCodeStillWorks(t *testing.T) {
	p, store := withACall(t)
	store.reads["INSERT INTO fleet_throttle"] = []driver.Value{int64(10)}
	if code := send(p, "pair"); code != 200 {
		t.Error("the tenth try in a minute:", code)
	}
	store.reads["INSERT INTO fleet_throttle"] = []driver.Value{int64(11)}
	if code := send(p, "pair"); code != 401 {
		t.Error("the eleventh try in a minute:", code)
	}
}

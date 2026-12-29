package fleet

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/queue"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

const (
	machinesKey = "flm_0123456789012345678901234567890123456789012"
	pairingCode = "ABCDEFGH"
	readDevice  = "SELECT account,id,generation FROM fleet_device"
	readInvite  = "SELECT account FROM fleet_invite"
)

// sent is what a machine sends, by route.
var sent = map[string]string{
	"pair":           `{"name":"attic","code":"` + pairingCode + `","version":"1"}`,
	"work":           `{"version":"1","state":"ready","models":[{"name":"small-model","context":4096,"tested":true}],"wait":0}`,
	"calls/1/alive":  `{"attempt":1,"progress":0}`,
	"calls/1/answer": `{"attempt":1,"json":{"edit":"keep"},"model":"small-model"}`,
	"bye":            `{}`,
}

// send makes a machine's request and returns the status of the answer.
func send(p *provider, path string) int {
	r := httptest.NewRequest("POST", "https://os.test/fleet/v1/"+path, strings.NewReader(sent[path]))
	r.Header.Set("Content-Type", "application/json")
	if path != "pair" {
		r.Header.Set("Authorization", "Bearer "+machinesKey)
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w.Code
}

// withACall is Fleet over a storage whose machine works on a call of u2, to
// whom u1 lends it. The storage knows the machine's key, and a code of u1's.
func withACall(t *testing.T) (*provider, *oneMachine) {
	t.Helper()
	q := queue.New("self", func() time.Time { return readAt }, func(queue.Actor) queue.Access { return queue.Access{Role: "owner"} })
	owner, machine := queue.Actor{Account: "self", Person: "u1"}, queue.Agent{Account: "self", ID: "m1"}
	settings := queue.DefaultSettings()
	settings.Models[queue.Small] = []string{"small-model"}
	if !q.PairNamed(owner, machine, "studio") || !q.Share(owner, machine, queue.Share{People: []string{"u2"}}) || !q.Configure(owner, settings) ||
		!q.Offer(machine, "", []queue.Offer{{Name: "small-model", Context: 4096, Tested: true}}) {
		t.Fatal("no machine")
	}
	asker := New(q, func(context.Context) queue.Actor { return queue.Actor{Account: "self", Person: "u2"} })
	if r := asker.ask(t.Context(), []byte(strings.Replace(example, `"own"`, `"any"`, 1))); r.Ticket != "1" {
		t.Fatalf("no call: %+v", r)
	}
	if _, ok := q.Take(machine); !ok {
		t.Fatal("the machine did not take the call")
	}
	var state queue.State
	kept, err := q.Snapshot()
	if err == nil {
		err = json.Unmarshal(kept, &state)
	}
	if err != nil {
		t.Fatal(err)
	}
	row := func(v any) []byte {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	p, store := withOneMachine(t)
	store.stored = row(state.Machines[0])
	store.reads = map[string]any{
		"SELECT next_ticket,settings FROM fleet_account": []driver.Value{int64(state.Next), row(state.Settings)},
		"SELECT payload FROM fleet_call":                 []driver.Value{row(state.Calls[0])},
		"SELECT EXISTS(":                                 []driver.Value{true},
		"INSERT INTO fleet_throttle":                     []driver.Value{int64(1)},
		"SELECT digest,person FROM fleet_invite":         []driver.Value{digest(pairingCode), "u1"},
		readDevice:                                       []driver.Value{"self", "m1", int64(1)},
		readInvite:                                       []driver.Value{"self"},
	}
	return p, store
}

// A right that could not be read is not one that is missing. A person's method
// and another app's call each say that Fleet is unavailable, which invites
// another try, and nothing is changed. So a person is told to try again.
func TestARightThatCouldNotBeReadIsNoRefusal(t *testing.T) {
	discoverytest.BothWays(t, testARightThatCouldNotBeReadIsNoRefusal)
}

func testARightThatCouldNotBeReadIsNoRefusal(t *testing.T) {
	p, store := withACall(t)
	asker := callOf("v1:identity:user:u2", nil)
	p.resolve = func(context.Context, queue.Actor) (queue.Access, error) {
		return queue.Access{}, errors.New("the database answered too late")
	}
	calls := map[string]func() error{
		"another app's Ask":     func() error { _, err := p.Ask(asker, []byte(example)); return err },
		"another app's Collect": func() error { _, err := p.Collect(asker, "1"); return err },
		"another app's Cancel":  func() error { return p.Cancel(asker, "1") },
		"another app's Resolve": func() error {
			_, err := p.Resolve(asker, "1", "interface.arrange", "example:collections", false)
			return err
		},
	}
	for method := range operations {
		calls[method] = func() error { _, err := p.run(ownersCall(nil), method, asked[method]); return err }
	}
	for name, call := range calls {
		err := call()
		if !errors.Is(err, unavailable) || store.changed != nil {
			t.Errorf("%s: %v, and the machine is %s", name, err, store.changed)
		}
		if _, ofAPerson := operations[name]; ofAPerson && !discoverytest.TriesAgain(err) {
			t.Errorf("%s: whoever asked is not told to try again: %v", name, err)
		}
	}
	p.resolve = func(context.Context, queue.Actor) (queue.Access, error) { return queue.Access{}, nil }
	for method := range operations {
		if err := calls[method](); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s without the right: %v", method, err)
		}
	}
}

// A machine that is refused stays away for minutes, and one whose call is gone
// drops its work. Neither may come of a right that could not be read, its
// owner's or that of whoever asked for the work.
func TestAMachineTriesAgainWhenARightCouldNotBeRead(t *testing.T) {
	for path := range sent {
		for whose, missing := range map[string]int{"": http.StatusOK, "u1": http.StatusUnauthorized, "u2": http.StatusConflict} {
			// Only a machine at work needs the rights of whoever asked for it.
			if whose == "u2" && !strings.HasPrefix(path, "calls/") {
				missing = http.StatusOK
			}
			for _, c := range []struct {
				how    string
				unread error
				want   int
			}{{"missing", nil, missing}, {"unread", errors.New("the database answered too late"), http.StatusServiceUnavailable}} {
				if whose == "" && c.unread != nil {
					continue
				}
				p, _ := withACall(t)
				p.resolve = func(_ context.Context, a queue.Actor) (queue.Access, error) {
					if a.Person == whose {
						return queue.Access{}, c.unread
					}
					return queue.Access{Role: "owner"}, nil
				}
				if got := send(p, path); got != c.want {
					t.Errorf("%s with the rights of %q %s: %d, want %d", path, whose, c.how, got, c.want)
				}
			}
		}
	}
}

// A machine that the storage does not know, and a code that nobody has, are
// refused. A storage that did not answer has said neither.
func TestAMachineIsRefusedOnlyByAnAnswer(t *testing.T) {
	for _, c := range []struct{ what, path, read string }{{"the machine", "work", readDevice}, {"the code", "pair", readInvite}} {
		for says, want := range map[error]int{sql.ErrNoRows: http.StatusUnauthorized, context.DeadlineExceeded: http.StatusServiceUnavailable} {
			p, store := withACall(t)
			store.reads[c.read] = says
			if got := send(p, c.path); got != want {
				t.Errorf("%s when the storage says %q: %d, want %d", c.what, says, got, want)
			}
		}
	}
}

// When the storage does not say that it kept a change, nobody knows whether it did.
// Whoever asked is not told then that nothing was changed, which "try again" says.
func TestAChangeThatIsPerhapsKeptIsNotToTryAgain(t *testing.T) {
	discoverytest.BothWays(t, testAChangeThatIsPerhapsKeptIsNotToTryAgain)
}

func testAChangeThatIsPerhapsKeptIsNotToTryAgain(t *testing.T) {
	p, store := withOneMachine(t)
	store.silent = true
	if _, err := p.run(ownersCall(nil), "pause", map[string]any{"id": "m1", "paused": true}); !errors.Is(err, unavailable) || discoverytest.TriesAgain(err) {
		t.Errorf("a change that the storage did not confirm: %v", err)
	}
}

// A person who signed in to no account acts in the one they belong to. When that
// could not be read, it is no refusal either.
func TestAnAccountThatCouldNotBeReadIsNoRefusal(t *testing.T) {
	discoverytest.RolesDecide(t)
	p, store := withOneMachine(t)
	db := bun.NewDB(sql.OpenDB(machineTable{errors.New("the database is unreachable")}), pgdialect.New())
	t.Cleanup(func() { db.Close() })
	silent, err := memql.New(db)
	if err != nil {
		t.Fatal(err)
	}
	silent.Logger = p.engine.Logger
	if err := silent.Init(nodes.DefaultRegistry()); err != nil {
		t.Fatal(err)
	}
	ctx := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), map[string]any{"sub": theOwner}), &auth.AccessContext{UserId: theOwner, Role: auth.RoleWriter})
	if _, err := p.run(ctx, "machines", nil); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a person in no account: %v", err)
	}
	p.engine = silent
	if _, err := p.run(ctx, "machines", nil); !errors.Is(err, unavailable) || !discoverytest.TriesAgain(err) {
		t.Errorf("a person whose account could not be read: %v", err)
	}
	if _, err := p.Collect(ctx, "1"); !errors.Is(err, unavailable) {
		t.Errorf("another app's call for them: %v", err)
	}
	if store.opened != 0 {
		t.Errorf("the storage was opened %d times", store.opened)
	}
	// The catalogue asks who calls before it shows a machine, and has to hear it.
	if err := silent.RegisterIntegration(p); err != nil {
		t.Fatal(err)
	}
	question, failures := auth.ContextWithReadFailures(ctx)
	if fleetArea(queue.Read)(discovery.Asking(question), discovery.Request{Engine: silent}) || failures.Err() == nil {
		t.Errorf("the catalogue heard %v", failures.Err())
	}
}

// A read can fail while the queue asks what somebody may do, or the time that its
// transaction has can run out there. Whichever read that meets, the queue hears
// it. It never takes them for somebody who may do less.
func TestARightIsReadWholeOrNotAtAll(t *testing.T) {
	discoverytest.BothWays(t, testARightIsReadWholeOrNotAtAll)
}

func testARightIsReadWholeOrNotAtAll(t *testing.T) {
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper, auth.RoleAdmin} {
		p := &provider{engine: discoverytest.Instance(t, role, false, "")}
		for _, account := range discoverytest.Accounts() {
			who := queue.Actor{Account: account, Person: discoverytest.Person}
			whole, err := p.authority(t.Context(), who)
			if err != nil || !whole.Allows(queue.Read) {
				t.Fatalf("%s in %s: %+v %v", role, account, whole, err)
			}
			discoverytest.NeverRefused(t, fmt.Sprintf("the rights of %s in %s", role, account), t.Context(), func(ctx context.Context) error {
				access, err := p.authority(ctx, who)
				if err == nil && !reflect.DeepEqual(access, whole) {
					return memql.ErrCapabilityNotHeld
				}
				return err
			})
		}
	}
}

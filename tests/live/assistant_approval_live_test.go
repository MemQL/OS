//go:build live

package live

// assistant_approval_live_test.go -- a person approves with their passkey what
// their assistant asked for, on running nodes. The assistant asks at the door,
// the person reads on the sign-in node's page what it is and touches, and the
// same call, sent again, does it. Without the touch nothing happens, and an
// approval does nothing but what the person read.
//
// The app is the test's own: rooms, and who may enter them. The checks on the
// real apps' declarations run in this program too, and would find it. So it is
// there only in a program that the test starts for itself.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"

	"github.com/MemQL/OS/discovery"
)

// withRooms is set in the program that has the app.
const withRooms = "LIVE_TEST_ROOMS"

const (
	roomsTask  = "roomLetIn.letIn"
	roomsRight = "app:interface"
)

const roomsBuiltins = `@executor("integration.rooms.letIn")
@args(profile="object")
@requiresCapability("execute", "app:interface")
@description("Let somebody into a room of yours.")
builtin roomLetIn {
  id     string!
  guest  string!
}

@executor("integration.rooms.letInSays")
@args(profile="object")
@requiresCapability("execute", "app:interface")
@description("Say what letting somebody into a room of yours would do.")
builtin roomLetInSays {
  id     string!
  guest  string!
}
`

// rooms are the app's records: whose each is, what is in it, and who was let in, in
// the order they were. The nodes of the test are all in this program.
var rooms = struct {
	sync.Mutex
	owner  map[string]string
	holds  map[string]string
	guests map[string][]string
}{owner: map[string]string{}, holds: map[string]string{}, guests: map[string][]string{}}

// roomOf gives a room to a person, or takes it from everybody with "".
func roomOf(room, person string) {
	rooms.Lock()
	defer rooms.Unlock()
	rooms.owner[room] = person
}

// roomHolds puts something into a room, or empties it with "".
func roomHolds(room, what string) {
	rooms.Lock()
	defer rooms.Unlock()
	rooms.holds[room] = what
}

func ownsRoom(room, person string) bool {
	rooms.Lock()
	defer rooms.Unlock()
	return person != "" && rooms.owner[room] == memql.BareShortId(person)
}

func init() {
	if os.Getenv(withRooms) == "" {
		return
	}
	dsl.RegisterTree("rooms", fstest.MapFS{
		"memql.toml":     {Data: []byte("memql = \"1.0\"\nedition = \"2026\"\n")},
		"builtins.memql": {Data: []byte(roomsBuiltins)},
	})
	memql.RegisterPlugin("rooms", func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		engine, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("rooms need the instance's engine")
		}
		return doorman{engine}, nil
	})
	discovery.Register(discovery.App{
		ID: "rooms", Domain: "rooms", Provider: "rooms", Name: "Rooms", Purpose: "Say who may enter your rooms.",
		Resource: roomsRight, Verb: "execute", RecordType: "room",
		Excluded: map[string]string{"roomLetInSays": "dedicated handler required"},
		Tasks: []discovery.Binding{{Channel: "builtin", Operation: "roomLetIn", Subject: "room", Intent: "letIn", Shape: "one",
			Endpoint: &discovery.Endpoint{Method: "letIn", Verb: "execute", Resource: roomsRight},
			Effect:   "Let somebody into this room.", RequiresRecord: true, Confirm: true,
			Check:   func(_ context.Context, r discovery.Request) bool { return ownsRoom(r.Target.ID, r.Session.Person) },
			Inputs:  map[string]string{"id": discovery.Record, "guest": discovery.Person},
			Outputs: []string{"id"},
			Offered: &discovery.Offered{Action: &discovery.OfferedAction{Touch: "roomLetInSays"}}}},
	})
}

// doorman is the app's provider.
type doorman struct{ engine *memql.MemQLEngine }

func (doorman) IntegrationName() string { return "rooms" }

func (d doorman) Capabilities() []memql.IntegrationCapability {
	answers := func(method string, answer func(room, guest string) map[string]any) memql.IntegrationCapability {
		return memql.IntegrationCapability{Name: method, Handler: func(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
			person, err := discovery.Admit(ctx, d.engine, "rooms", method)
			if err != nil {
				return nil, err
			}
			// The change has the approval that it was given, and the words have none.
			if assistant, ok := auth.AssistantSession(ctx); ok && (assistant.Approval != "") != (method == "letIn") {
				return nil, fmt.Errorf("%s runs with the approval %q", method, assistant.Approval)
			}
			room, _ := args["id"].(string)
			guest, _ := args["guest"].(string)
			if !ownsRoom(room, person) {
				return nil, memql.ErrCapabilityNotHeld
			}
			payload, err := json.Marshal(answer(room, guest))
			if err != nil {
				return nil, err
			}
			now := time.Now()
			return []memorynodes.MemoryNode{{ID: fmt.Sprintf("rooms@%d", now.UnixNano()), Concept: "rooms", Type: memorynodes.NodeTypeObject, Payload: payload, CreatedAt: now}}, nil
		}}
	}
	return []memql.IntegrationCapability{
		answers("letIn", func(room, guest string) map[string]any {
			rooms.Lock()
			defer rooms.Unlock()
			rooms.guests[room] = append(rooms.guests[room], guest)
			return map[string]any{"id": room}
		}),
		answers("letInSays", func(room, guest string) map[string]any {
			rooms.Lock()
			defer rooms.Unlock()
			details := []string{guest + " can enter at any time."}
			if what := rooms.holds[room]; what != "" {
				details = append(details, "They can take the "+what+".")
			}
			return map[string]any{"says": letsIn(room, guest), "details": details}
		}),
	}
}

func letsIn(room, guest string) string { return "Let " + guest + " into the " + room }

func TestAssistantApprovalLive(t *testing.T) {
	if os.Getenv(withRooms) == "" {
		program := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+regexp.QuoteMeta(t.Name())+"$", "-test.count=1", "-test.v")
		program.Env = append(os.Environ(), withRooms+"=1")
		out, err := program.CombinedOutput()
		t.Logf("%s", out)
		// A program that ran no test at all ends well too.
		if err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()+" ") {
			t.Fatalf("the program with the rooms: %v", err)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	for setting, value := range map[string]string{"MEMQL_DATABASE_DSN": dbtest.EmptyDatabase(t, "approvals"), "MEMQL_FILE_STORAGE_DIR": t.TempDir(),
		"MEMQL_DOMAIN": "example.test", "MEMQL_ASSISTANT_DOOR_URL": "https://" + apiHost + "/mcp"} {
		t.Setenv(setting, value)
	}
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, apiHTTP, api := startSourceTestNode(t, ctx, "bff")
	t.Setenv("LIVE_SIGNIN_HTTP", identity)
	t.Setenv("LIVE_API_HTTP", apiHTTP)
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	person := memql.BareShortId(owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"].(string))
	for _, room := range []string{"attic", "cellar"} {
		roomOf(room, person)
	}
	access, _ := connectAssistant(t, ctx, owner)
	door := openDoor(t, ctx, access)
	// The same person has the same assistant connected a second time.
	access, _ = connectAssistant(t, ctx, owner)
	elsewhere := openDoor(t, ctx, access)

	type approval struct {
		ID, Says, URL, Expires string
		Details                []string
	}
	inputs := func(room, guest, id string) fm {
		in := fm{"app": "rooms", "task": roomsTask, "record": room, "inputs": fm{"guest": guest}, "request": "let " + guest + " in", "surface": "chat"}
		if id != "" {
			in["approval"] = id
		}
		return in
	}
	type toldEither struct {
		Done              *bool
		Approval          approval
		Work              *toldWork
		RetryAfterSeconds int
	}
	// sends makes the call, and again when the assistant has made too many and is
	// told for how long to wait.
	sends := func(t *testing.T, door *doorClient, room, guest, id string) (refused string, told toldEither) {
		t.Helper()
		for {
			refused = door.ask(t, ctx, "run_action", inputs(room, guest, id), &told)
			if refused != "try_again" {
				return refused, told
			}
			time.Sleep(time.Duration(max(told.RetryAfterSeconds, 1)) * time.Second)
		}
	}
	refused := func(t *testing.T, door *doorClient, code, room, guest, id string) {
		t.Helper()
		if got, _ := sends(t, door, room, guest, id); got != code {
			t.Errorf("letting %s into the %s is answered %q, want %q", guest, room, got, code)
		}
	}
	// ask has the assistant ask for it, and holds what it is told.
	ask := func(t *testing.T, room, guest string) approval {
		t.Helper()
		refused, told := sends(t, door, room, guest, "")
		got := told.Approval
		connectionSecret("approval", got.ID)
		want := approval{ID: got.ID, Says: letsIn(room, guest), Details: []string{guest + " can enter at any time."},
			URL: liveOrigin + "/approve?request=" + got.ID, Expires: got.Expires}
		if refused != "" || told.Done == nil || *told.Done || told.Work != nil || got.ID == "" || !reflect.DeepEqual(got, want) {
			t.Fatalf("asked to let %s into the %s, the door answers %+v, want %+v, and nothing done", guest, room, told, want)
		}
		if ends, err := time.Parse(time.RFC3339, got.Expires); err != nil || time.Until(ends) < 8*time.Minute || time.Until(ends) > 10*time.Minute {
			t.Errorf("it can be approved until %s, want about ten minutes from now", got.Expires)
		}
		return got
	}
	// reads has the person open the page, which shows them what they were asked.
	reads := func(t *testing.T, asked approval) {
		t.Helper()
		page := fromSignIn(t, ctx, http.MethodGet, strings.TrimPrefix(asked.URL, liveOrigin), nil)
		if page.status != http.StatusOK {
			t.Fatalf("the page to approve on: %d", page.status)
		}
		for _, line := range append([]string{asked.Says}, asked.Details...) {
			// As text: a name that holds markup makes none.
			if !strings.Contains(html.UnescapeString(string(page.body)), line) || line != html.EscapeString(line) && strings.Contains(string(page.body), line) {
				t.Errorf("the page does not show %q as text", line)
			}
		}
	}
	approves := func(t *testing.T, asked approval) {
		t.Helper()
		if answer := touch(t, ctx, owner, map[string]string{"purpose": "approve", "request": asked.ID}); !answer.Approved || answer.RedirectTo != "" || answer.Ticket != "" {
			t.Fatal("the touch does not count as the approval, and as nothing else")
		}
	}
	// inside holds who was let into the rooms, by anybody.
	letIn := map[string][]string{}
	inside := func(t *testing.T) {
		t.Helper()
		rooms.Lock()
		defer rooms.Unlock()
		if !maps.EqualFunc(rooms.guests, letIn, slices.Equal) {
			t.Errorf("let in were %v, want %v", rooms.guests, letIn)
		}
	}
	// steps are all that Work has, from the last request on.
	steps := func(t *testing.T) (all []string) {
		t.Helper()
		var goals toldGoals
		door.tell(t, ctx, "read_data", fm{"app": "work", "task": "workMine.list"}, &goals)
		for _, goal := range goals.Rows {
			var one toldGoals
			door.tell(t, ctx, "read_data", fm{"app": "work", "task": "workOne.read", "record": goal.ID}, &one)
			for _, run := range one.Rows[0].Fields.Runs {
				for _, step := range run.Steps {
					all = append(all, strings.TrimSpace(goal.Fields.Statement+": "+step.RecordID+" "+step.Status+" "+step.Refusal))
				}
			}
		}
		return all
	}

	const guest = "Sam <b>Example</b>"
	if !t.Run("the person approves what they read, and then it is done", func(t *testing.T) {
		var described struct {
			Actions []struct {
				Task  string
				Touch bool
			}
		}
		door.tell(t, ctx, "describe_app", fm{"app": "rooms", "record": "attic"}, &described)
		if len(described.Actions) != 1 || described.Actions[0].Task != roomsTask || !described.Actions[0].Touch {
			t.Fatalf("what can be done is %+v, want %s alone, with a touch", described.Actions, roomsTask)
		}
		asked := ask(t, "attic", guest)
		reads(t, asked)
		// Nobody has answered yet: the call waits, and is told so.
		start := time.Now()
		refused(t, door, "waiting", "attic", guest, asked.ID)
		if took := time.Since(start); took < 19*time.Second || took > 30*time.Second {
			t.Errorf("the call waited %s, want about 20 s", took)
		}
		inside(t)
		if got := steps(t); len(got) != 0 {
			t.Errorf("before anybody approved, Work has %q", got)
		}
		// The next one is waiting when the person touches.
		approved := make(chan struct{})
		go func() {
			defer close(approved)
			time.Sleep(3 * time.Second)
			approves(t, asked)
		}()
		start = time.Now()
		code, told := sends(t, door, "attic", guest, asked.ID)
		<-approved
		if code != "" || told.Done == nil || !*told.Done || told.Work == nil || told.Work.Step == "" || time.Since(start) < 3*time.Second {
			t.Fatalf("after the touch the call is answered %+v, refused %q, after %s", told, code, time.Since(start))
		}
		letIn["attic"] = []string{guest}
		inside(t)
		// It was for once.
		refused(t, door, "approval_ended", "attic", guest, asked.ID)
		inside(t)
		if got, want := steps(t), []string{"let " + guest + " in: attic done", "let " + guest + " in: attic refused approval_ended"}; !sameSteps(got, want) {
			t.Errorf("Work has %q, want %q", got, want)
		}
	}) {
		return // the rest is about what is not done, which would say nothing
	}

	t.Run("an approval does nothing else", func(t *testing.T) {
		asked := ask(t, "cellar", "Kim")
		approves(t, asked)
		refused(t, door, "approval_ended", "cellar", "Alex", asked.ID)
		refused(t, door, "approval_ended", "attic", "Kim", asked.ID)
		refused(t, elsewhere, "approval_ended", "cellar", "Kim", asked.ID)
		inside(t)
		// None of them used it up.
		refused(t, door, "", "cellar", "Kim", asked.ID)
		letIn["cellar"] = []string{"Kim"}
		inside(t)
	})

	t.Run("an approval is for what the person read, and not for what it has come to since", func(t *testing.T) {
		asked := ask(t, "attic", "Robin")
		reads(t, asked)
		approves(t, asked)
		roomHolds("attic", "safe")
		refused(t, door, "approval_ended", "attic", "Robin", asked.ID)
		inside(t)
		roomHolds("attic", "")
		refused(t, door, "", "attic", "Robin", asked.ID)
		letIn["attic"] = append(letIn["attic"], "Robin")
		inside(t)
	})

	t.Run("what the person declines is not done", func(t *testing.T) {
		asked := ask(t, "attic", "Kim")
		if answer := fromSignIn(t, ctx, http.MethodPost, "/approve/decline", fm{"request": asked.ID}); answer.status != http.StatusOK {
			t.Fatalf("declining it: %s", said(answer))
		}
		refused(t, door, "declined", "attic", "Kim", asked.ID)
		inside(t)
	})

	t.Run("an approval gives nobody a right they have lost", func(t *testing.T) {
		asked := ask(t, "cellar", "Alex")
		approves(t, asked)
		roomOf("cellar", "")
		refused(t, door, "not_allowed", "cellar", "Alex", asked.ID)
		inside(t)
	})

	t.Run("what the assistant may not do, nobody is asked for", func(t *testing.T) {
		roomOf("vault", "somebody-else")
		refused(t, door, "not_allowed", "vault", "Kim", "")
		inside(t)
	})

	// The nodes are this test's, and so are their logs.
	nothingLogged(t, nodeLogPaths(t)...)
}

// sameSteps compares the steps of Work whatever their order: two that ended in
// the same second are listed either way.
func sameSteps(got, want []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want)))
}

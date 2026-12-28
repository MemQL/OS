//go:build live

package live

// assistant_action_live_test.go -- what an assistant changes through its door
// on running nodes, and what Work says of it afterwards. A person has their
// machine paused and resumed, in a conversation and by a press on a page.
// Somebody else, who has Fleet as well, cannot have that machine paused. Each
// finds in Work what was asked for in their name, whether it was done or
// refused, in the account they connected the assistant for, and nobody finds
// anything else.

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
)

// What the door answers an action, and what Work tells of it.
type (
	// toldAction is an answer either way: a refused action is on record too.
	toldAction struct {
		Done    bool
		Work    toldWork
		Changed []string
	}
	toldWork struct{ Goal, Run, Step string }
	toldGoal struct {
		Statement, Client, Surface, State string
		Steps                             int       // in the list
		Runs                              []toldRun // of one goal
	}
	toldRun struct {
		ID, State string
		Steps     []toldStep
	}
	toldStep struct {
		Seq                                            int
		App, Task, RecordID, Status, Refusal, ErrorRef string
	}
	toldGoals struct {
		Rows []struct {
			ID     string
			Fields toldGoal
		}
	}
)

func TestAssistantActionLive(t *testing.T) {
	signIn, api, sites := os.Getenv("LIVE_SIGNIN_HTTP"), os.Getenv("LIVE_API_STREAM"), os.Getenv("LIVE_SITES_HTTP")
	if signIn == "" || api == "" || sites == "" {
		t.Fatal("run this through `make test-live`, which starts the nodes and names them")
	}
	logs := scriptLogs(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	owner := instanceOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	machine := memql.BareShortId(instanceMachine(t, ctx, owner, sites))
	// The other person has Fleet too, which a viewer has not.
	other := enrol(t, ctx, signIn, owner, "user")
	giveRole(t, ctx, owner, "user-one", "member")
	access, _ := connectAssistant(t, ctx, owner)
	ownerDoor := openDoor(t, ctx, access)
	access, _ = connectAssistant(t, ctx, other)
	otherDoor := openDoor(t, ctx, access)
	// The owner connects it a second time, for another account of theirs.
	owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", fm{"accountId": "workshop", "name": "Workshop"}))
	access, _ = connectAssistantIn(t, ctx, owner, "workshop")
	workshopDoor := openDoor(t, ctx, access)

	const pause, resume = "fleetPause.pause", "fleetPause.resume"
	// machines are those an assistant is told of, each with whether it is paused.
	machines := func(t *testing.T, door *doorClient) map[string]bool {
		t.Helper()
		var list struct {
			Rows []struct {
				ID     string
				Fields struct{ Paused bool }
			}
		}
		door.tell(t, ctx, "read_data", fm{"app": "fleet", "task": "fleetMachines.list"}, &list)
		told := map[string]bool{}
		for _, row := range list.Rows {
			told[row.ID] = row.Fields.Paused
		}
		return told
	}
	// paused holds the owner's machine, the only one they have, to being paused
	// or not.
	paused := func(t *testing.T, is bool) {
		t.Helper()
		if got, want := machines(t, ownerDoor), map[string]bool{machine: is}; !maps.Equal(got, want) {
			t.Errorf("the owner's machines, with whether each is paused, are %v, want %v", got, want)
		}
	}
	// offer is whether the owner can have the machine paused or resumed now, and
	// the revision a page about it is drawn from.
	offer := func(t *testing.T) (task, revision string) {
		t.Helper()
		var fleet struct {
			Actions []struct{ Task, Revision string }
		}
		ownerDoor.tell(t, ctx, "describe_app", fm{"app": "fleet", "record": machine}, &fleet)
		for _, action := range fleet.Actions {
			if action.Task != pause && action.Task != resume {
				continue
			}
			if task != "" || action.Revision == "" {
				t.Fatalf("what can be done with the machine is %+v, want one of pausing and resuming, with its revision", fleet.Actions)
			}
			task, revision = action.Task, action.Revision
		}
		if task == "" {
			t.Fatalf("what can be done with the machine is %+v, without pausing or resuming", fleet.Actions)
		}
		return task, revision
	}
	// act asks for a task on the machine. It has to be done or, when refused is
	// a code, refused with that one. It returns where it is on record. requests
	// are the words of each that was made.
	requests := map[string]bool{}
	act := func(t *testing.T, door *doorClient, refused, task, request string, more fm) toldWork {
		t.Helper()
		requests[request] = true
		inputs := fm{"app": "fleet", "task": task, "record": machine, "request": request, "surface": "chat"}
		maps.Copy(inputs, more)
		want := toldAction{Done: true, Changed: []string{"fleetMachines.list"}}
		if refused != "" {
			want = toldAction{}
		}
		var told toldAction
		code := door.ask(t, ctx, "run_action", inputs, &told)
		want.Work = told.Work
		if code != refused || !reflect.DeepEqual(told, want) || told.Work.Goal == "" || told.Work.Run == "" || told.Work.Step == "" {
			t.Fatalf("%s is answered %+v, refused %q, want %+v, refused %q, and its record named", task, told, code, want, refused)
		}
		return told.Work
	}
	// goals are the person's own, from the last on.
	goals := func(t *testing.T, door *doorClient) (list toldGoals) {
		t.Helper()
		door.tell(t, ctx, "read_data", fm{"app": "work", "task": "workMine.list"}, &list)
		return list
	}
	// lists holds the person's goals to these, each an id and a state.
	lists := func(t *testing.T, door *doorClient, want ...string) {
		t.Helper()
		var got []string
		for _, goal := range goals(t, door).Rows {
			got = append(got, goal.ID+" "+goal.Fields.State)
		}
		if !slices.Equal(got, want) {
			t.Errorf("Work lists %v, want %v", got, want)
		}
	}
	step := func(seq int, task, status, refusal string) toldStep {
		return toldStep{Seq: seq, App: "fleet", Task: task, RecordID: machine, Status: status, Refusal: refusal}
	}
	// holds reads one goal of the person's and compares all of it but its times.
	holds := func(t *testing.T, door *doorClient, at toldWork, statement, surface, state string, steps ...toldStep) {
		t.Helper()
		want := toldGoal{Statement: statement, Client: assistantLabel, Surface: surface, State: state,
			Runs: []toldRun{{ID: at.Run, State: state, Steps: steps}}}
		var got toldGoals
		door.tell(t, ctx, "read_data", fm{"app": "work", "task": "workOne.read", "record": at.Goal}, &got)
		if len(got.Rows) != 1 || got.Rows[0].ID != at.Goal || !reflect.DeepEqual(got.Rows[0].Fields, want) {
			t.Errorf("Work tells %+v, want the goal %s with %+v", got.Rows, at.Goal, want)
		}
	}

	// asked is what two people say. The owner's goal is first, and the other's
	// is others. button is what the owner asks for next, which is second, and
	// what a button on a page says. owned are the owner's goals, each with its
	// state, from the last on.
	const asked, button = "pause this machine for a moment", "Pause this machine"
	var first, second, others toldWork
	var owned []string
	if !t.Run("it does what the person asked for", func(t *testing.T) {
		paused(t, false)
		if task, _ := offer(t); task != pause {
			t.Fatalf("what can be done with the machine is %s, want %s", task, pause)
		}
		first = act(t, ownerDoor, "", pause, asked, nil)
		paused(t, true)
	}) {
		return // the rest is about what this one left
	}
	on := fm{"goal": first.Goal, "run": first.Run}

	t.Run("Work has it in the person's words", func(t *testing.T) {
		list, want := goals(t, ownerDoor), toldGoal{Statement: asked, Client: assistantLabel, Surface: "chat", State: "active", Steps: 1}
		if len(list.Rows) != 1 || list.Rows[0].ID != first.Goal || !reflect.DeepEqual(list.Rows[0].Fields, want) {
			t.Errorf("Work lists %+v, want the goal %s alone, with %+v", list.Rows, first.Goal, want)
		}
		holds(t, ownerDoor, first, asked, "chat", "active", step(1, pause, "done", ""))
		// The row itself, read by the person in their own session.
		rows := owner.mustRows(t, ctx, "work", `concept==v1:work:workGoal && row.id=="`+first.Goal+`"`)
		if len(rows) != 1 || rows[0]["origin"] != "user" || rows[0]["requestedVia"] != "assistant" {
			t.Errorf("the goal's row is %v, want it asked for by the user, through the assistant", rows)
		}
	})

	t.Run("the goal is described as the person has it", func(t *testing.T) {
		describesApps(t, ctx, owner, ownerDoor, describedRecord{"work", "work", first.Goal})
	})

	t.Run("a conversation goes on in the goal of its request", func(t *testing.T) {
		// A machine that is paused can only be resumed.
		again := act(t, ownerDoor, "stale_offer", pause, asked, on)
		paused(t, true)
		// Other words are another request, though they come with the same ids.
		second = act(t, ownerDoor, "stale_offer", pause, button, on)
		done := act(t, ownerDoor, "", resume, asked, on)
		paused(t, false)
		for _, at := range []toldWork{again, done} {
			if at.Goal != first.Goal || at.Run != first.Run {
				t.Errorf("the request goes on in %+v, want it in %+v", at, first)
			}
		}
		if second.Goal == first.Goal || second.Run == first.Run {
			t.Errorf("another request is in %+v, which is the first one's", second)
		}
		holds(t, ownerDoor, first, asked, "chat", "active",
			step(1, pause, "done", ""), step(2, pause, "refused", "stale_offer"), step(3, resume, "done", ""))
		holds(t, ownerDoor, second, button, "chat", "active", step(1, pause, "refused", "stale_offer"))
		owned = []string{second.Goal + " active", first.Goal + " active"}
		lists(t, ownerDoor, owned...)
	})

	t.Run("somebody else cannot have it paused", func(t *testing.T) {
		// They have Fleet, and no machine they may see.
		if told := machines(t, otherDoor); len(told) != 0 {
			t.Errorf("another person is told of the machines %v", told)
		}
		// Naming the owner's goal does not get them into it.
		others = act(t, otherDoor, "not_allowed", pause, asked, on)
		paused(t, false)
		if others.Goal == first.Goal {
			t.Errorf("what they asked for is in the owner's goal, %s", first.Goal)
		}
		lists(t, otherDoor, others.Goal+" active")
		holds(t, otherDoor, others, asked, "chat", "active", step(1, pause, "refused", "not_allowed"))
	})

	t.Run("each press on a page is a goal of its own", func(t *testing.T) {
		// Each names a goal of a conversation, and two of them say its very words.
		press := func(refused, task, words, revision string) toldWork {
			t.Helper()
			return act(t, ownerDoor, refused, task, words, fm{"surface": "page", "goal": second.Goal, "run": second.Run, "revision": revision})
		}
		// A press on a page that was drawn from something else changes nothing.
		old := press("stale_offer", pause, button, "000000000000")
		paused(t, false)
		_, revision := offer(t)
		pressed := press("", pause, button, revision)
		paused(t, true)
		_, revision = offer(t)
		back := press("", resume, "Resume this machine", revision)
		paused(t, false)
		holds(t, ownerDoor, old, button, "page", "ended", step(1, pause, "refused", "stale_offer"))
		holds(t, ownerDoor, pressed, button, "page", "ended", step(1, pause, "done", ""))
		holds(t, ownerDoor, back, "Resume this machine", "page", "ended", step(1, resume, "done", ""))
		owned = slices.Insert(owned, 0, back.Goal+" ended", pressed.Goal+" ended", old.Goal+" ended")
		lists(t, ownerDoor, owned...)
	})

	t.Run("it works in the account it was connected for, wherever the person is", func(t *testing.T) {
		// A stream that is open may answer from memory where its session is.
		worksIn := func(account string) {
			t.Helper()
			owner.connect(t, ctx, api)
			if at := owner.mustRows(t, ctx, "myAccounts", call(t, "builtin myAccounts", nil))[0]["sessionAccountId"]; at != account {
				t.Errorf("the person works in %v, want %s", at, account)
			}
		}
		moveTo := func(account string) {
			t.Helper()
			owner.mustRows(t, ctx, "accountSwitch", call(t, "builtin accountSwitch", fm{"accountId": account}))
			worksIn(account)
		}
		moveTo("workshop")
		defer moveTo("self") // where their next session starts
		const request = "pause it while I am away"
		away := act(t, ownerDoor, "", pause, request, nil)
		paused(t, true)
		// The other account has Fleet too, and not this machine.
		if told := machines(t, workshopDoor); len(told) != 0 {
			t.Errorf("in another account the owner is told of the machines %v", told)
		}
		there := act(t, workshopDoor, "not_allowed", resume, "let it work again", nil)
		paused(t, true)
		act(t, ownerDoor, "", resume, request, fm{"goal": away.Goal, "run": away.Run})
		paused(t, false)
		worksIn("workshop")
		owned = slices.Insert(owned, 0, away.Goal+" active")
		lists(t, ownerDoor, owned...)
		lists(t, workshopDoor, there.Goal+" active")
		holds(t, ownerDoor, away, request, "chat", "active", step(1, pause, "done", ""), step(2, resume, "done", ""))
		holds(t, workshopDoor, there, "let it work again", "chat", "active", step(1, resume, "refused", "not_allowed"))
	})

	t.Run("nobody else's work is there, nor another account's", func(t *testing.T) {
		// The owner may read in their own session what was done for everybody in
		// the account. Their assistant may not.
		for asking, c := range map[string]struct {
			door *doorClient
			goal string
		}{
			"somebody else asks for the owner's goal":     {otherDoor, first.Goal},
			"the owner asks for somebody else's":          {ownerDoor, others.Goal},
			"the owner asks for one of another account's": {workshopDoor, first.Goal},
		} {
			read := func(goal string) (refused string, told fm) {
				refused = c.door.ask(t, ctx, "read_data", fm{"app": "work", "task": "workOne.read", "record": goal}, &told)
				return refused, told
			}
			refused, told := read(c.goal)
			if _, missing := read("NOSUCHGOAL"); refused == "" || !reflect.DeepEqual(told, missing) {
				t.Errorf("%s: %v, want what is told of a goal that does not exist, %v", asking, told, missing)
			}
		}
	})

	t.Run("no log holds a secret or what the person said", func(t *testing.T) {
		nothingLogged(t, logs...)
		for _, log := range logs {
			for request := range requests {
				if lines := linesWith(t, log, request); len(lines) > 0 {
					t.Errorf("%s has the words %q in %d lines", filepath.Base(log), request, len(lines))
				}
			}
		}
	})
}

//go:build live

package live

// fleet_people_live_test.go -- a machine and a group, from beginning to end, on
// running nodes. A person adds a Mac, makes a group and lends the Mac to it, takes
// somebody out of the group again, and gives the Mac another name before they
// remove it and add it anew. They do all of it as the Fleet page does: at the
// door for assistants, with their passkey where something gives access or cannot
// be undone. Machines, people and touches are each tested alone elsewhere. This
// is about what one of them has to know of the others.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/fleet/machine"
	"github.com/uptrace/bun/driver/pgdriver"
)

// atDoor is a person at the door for assistants, where the page calls for them.
type atDoor struct {
	*doorClient
	person *livePerson
}

// pageRow is one row of a read, by the id of its record.
type pageRow struct {
	ID     string
	Fields fm
}

func (d atDoor) rows(t *testing.T, ctx context.Context, app, task string) (rows []pageRow) {
	t.Helper()
	var told struct{ Rows []pageRow }
	d.tell(t, ctx, "read_data", fm{"app": app, "task": task}, &told)
	return told.Rows
}

// one is the row of a record, or nil when it is not in the list.
func (d atDoor) one(t *testing.T, ctx context.Context, app, task, id string) fm {
	t.Helper()
	for _, row := range d.rows(t, ctx, app, task) {
		if row.ID == id {
			return row.Fields
		}
	}
	return nil
}

// presses is a button of the page. When the change needs a touch, the person
// reads on the sign-in node's page what the page was told, and approves it. says
// is what they read, or nothing when they are not asked.
func (d atDoor) presses(t *testing.T, ctx context.Context, app, task, record string, inputs fm) (says []string) {
	t.Helper()
	call := fm{"app": app, "task": task, "request": "press " + task, "surface": "page"}
	if record != "" {
		call["record"], call["recordType"] = record, map[string]string{"fleet": "machine", "people": "group"}[app]
	}
	if inputs != nil {
		call["inputs"] = inputs
	}
	var told struct {
		Done       bool
		RetryAfter int `json:"retryAfterSeconds"`
		Approval   struct {
			ID, Says, URL string
			Details       []string
		}
	}
	// The door takes so many changes in a minute, and says when it takes the next.
	run := func() {
		t.Helper()
		for refused := "try_again"; refused != ""; {
			if refused = d.ask(t, ctx, "run_action", call, &told); refused == "try_again" && told.RetryAfter > 0 && told.RetryAfter <= 60 {
				time.Sleep(time.Duration(told.RetryAfter) * time.Second)
			} else if refused != "" {
				t.Fatalf("%s is refused: %s", task, refused)
			}
		}
	}
	if run(); told.Done {
		return nil
	}
	asked := told.Approval
	connectionSecret("approval", asked.ID)
	says = append([]string{asked.Says}, asked.Details...)
	page := fromSignIn(t, ctx, http.MethodGet, strings.TrimPrefix(asked.URL, liveOrigin), nil)
	for _, line := range says {
		if page.status != http.StatusOK || !strings.Contains(html.UnescapeString(string(page.body)), line) {
			t.Errorf("%s: the page to approve on (%d) does not say %q", task, page.status, line)
		}
	}
	if !touch(t, ctx, d.person, map[string]string{"purpose": "approve", "request": asked.ID}).Approved {
		t.Fatalf("%s: the touch does not count as the approval", task)
	}
	call["approval"] = asked.ID
	if run(); !told.Done {
		t.Fatalf("%s is not done after the touch", task)
	}
	return says
}

func TestFleetAndPeopleLive(t *testing.T) {
	signIn, api, sites := os.Getenv("LIVE_SIGNIN_HTTP"), os.Getenv("LIVE_API_STREAM"), os.Getenv("LIVE_SITES_HTTP")
	if signIn == "" || api == "" || sites == "" {
		t.Fatal("run this through `make test-live`, which starts the nodes and names them")
	}
	logs := scriptLogs(t)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	person := instanceOwner(t, ctx, signIn)
	person.connect(t, ctx, api)
	const friend = "cleo-lent"
	cleo := enrolAs(t, ctx, signIn, person, friend, "user")
	giveRole(t, ctx, person, friend, "member")
	open := func(p *livePerson) atDoor {
		t.Helper()
		access, _ := connectAssistant(t, ctx, p)
		return atDoor{openDoor(t, ctx, access), p}
	}
	owner, guest := open(person), open(cleo)
	mac := aMac(t, sites)

	// adds presses "Add machine" and has the Mac join with the owner's touch.
	adds := func(name string) machine.Join {
		t.Helper()
		var inputs fm
		if name != "" {
			inputs = fm{"name": name}
		}
		owner.presses(t, ctx, "fleet", "fleetExpect.add", "", inputs)
		request, err := mac.Ask(ctx, "Studio Mac")
		if err != nil {
			t.Fatal("the Mac asks", err)
		}
		connectionSecret("request to add a machine", request.ID)
		if !touch(t, ctx, person, map[string]string{"purpose": "approve", "request": request.ID, "number": request.Number}).Approved {
			t.Fatal("the touch does not add the Mac")
		}
		joined, err := mac.Joined(ctx, request)
		if err != nil || joined.State != machine.Added {
			t.Fatalf("after the touch the Mac is %q (%v)", joined.State, err)
		}
		connectionSecret("machine's key", joined.Key)
		return joined
	}
	lentTo := func(id string) string {
		t.Helper()
		has, _ := json.Marshal(owner.one(t, ctx, "fleet", "fleetMachines.list", id)["capabilities"])
		var capabilities []struct {
			ID     string
			Shares []struct{ Kind, ID, Name string }
		}
		if json.Unmarshal(has, &capabilities) != nil || len(capabilities) == 0 || capabilities[0].ID != "inference" {
			t.Fatalf("the machine has the capabilities %s", has)
		}
		var names []string
		for _, share := range capabilities[0].Shares {
			names = append(names, share.Kind+" "+share.ID+" "+share.Name)
		}
		return strings.Join(names, ", ")
	}

	first := adds("Front desk")
	if got := owner.one(t, ctx, "fleet", "fleetMachines.list", first.ID); got["name"] != "Front desk" || got["mine"] != true || got["chip"] != "Apple M4 Max" || got["memory"] != 64.0 || got["system"] != "macOS 26.1" || lentTo(first.ID) != "" {
		t.Errorf("the Mac that joined is listed as %v", got)
	}
	added := "It was added on " + time.Now().UTC().Format("2 January 2006") + `, and has "Apple M4 Max" and 64 GiB.`

	// An assistant keeps what it is told of an app in mind for its whole
	// conversation. Nobody is told more of Fleet than the owner of a machine.
	var described json.RawMessage
	owner.tell(t, ctx, "describe_app", fm{"app": "fleet", "record": first.ID}, &described)
	if len(described) >= 8000 || !strings.Contains(string(described), "fleetLend.share") || !strings.Contains(string(described), "fleetRemove.remove") {
		t.Errorf("an assistant is told %d bytes of Fleet: %s", len(described), described)
	}

	// The group is made in People, and Fleet knows it at once.
	owner.presses(t, ctx, "people", "peopleGroupCreate.create", "", fm{"name": "Reading group"})
	groups := owner.rows(t, ctx, "people", "peopleGroups.list")
	at := slices.IndexFunc(groups, func(row pageRow) bool { return row.Fields["name"] == "Reading group" })
	if at < 0 {
		t.Fatalf("the new group is not in %v", groups)
	}
	group := groups[at].ID
	owner.presses(t, ctx, "people", "peopleGroupAdd.add", group, fm{"person": friend})
	if got := owner.one(t, ctx, "fleet", "fleetRecipients.list", "group."+group); got["name"] != "Reading group" || got["detail"] != "1 person" {
		t.Errorf("Fleet can lend to the group as %v", got)
	}
	if got := guest.one(t, ctx, "fleet", "fleetMachines.list", first.ID); got != nil {
		t.Errorf("before it is lent, somebody in the group sees %v", got)
	}

	lend := fm{"capability": "inference", "kind": "group", "who": group}
	says := owner.presses(t, ctx, "fleet", "fleetLend.share", first.ID, lend)
	if want := []string{`Let the group "Reading group" use inference on "Front desk".`, added, "The group has 1 person now, and whoever joins it later can use it too."}; len(says) < 3 || !slices.Equal(says[:3], want) {
		t.Errorf("lending it is approved as %q, want %q", says, want)
	}
	if got := lentTo(first.ID); got != "group "+group+" Reading group" {
		t.Errorf("it is lent to %q", got)
	}
	// Whoever is in the group sees it, whose it is, and nothing that is the owner's.
	seen := guest.one(t, ctx, "fleet", "fleetMachines.list", first.ID)
	if seen["name"] != "Front desk" || seen["mine"] != false || seen["owner"] == nil || seen["chip"] != nil || strings.Contains(marshal(t, seen), group) {
		t.Errorf("somebody in the group sees it as %v", seen)
	}

	// Out of the group, in People, is out of the fleet.
	owner.presses(t, ctx, "people", "peopleGroupRemove.takeOut", group, fm{"person": friend})
	if got := guest.one(t, ctx, "fleet", "fleetMachines.list", first.ID); got != nil {
		t.Errorf("whoever was taken out of the group still sees %v", got)
	}

	owner.presses(t, ctx, "fleet", "fleetRename.rename", first.ID, fm{"name": "Reading room"})
	if got := owner.one(t, ctx, "fleet", "fleetMachines.list", first.ID); got["name"] != "Reading room" {
		t.Errorf("after the new name it is listed as %v", got)
	}
	says = owner.presses(t, ctx, "fleet", "fleetRemove.remove", first.ID, nil)
	if want := []string{`Remove your machine "Reading room" from the fleet.`, added}; len(says) < 2 || !slices.Equal(says[:2], want) {
		t.Errorf("removing it is approved as %q, want %q", says, want)
	}
	if got := owner.one(t, ctx, "fleet", "fleetMachines.list", first.ID); got != nil {
		t.Errorf("after it was removed it is listed as %v", got)
	}
	if err := mac.Bye(ctx, first.Key); err == nil {
		t.Error("the key of a removed machine still opens the machines' routes")
	}

	// The same Mac comes back as another machine, which is lent to nobody.
	again := adds("")
	if got := owner.one(t, ctx, "fleet", "fleetMachines.list", again.ID); again.ID == first.ID || again.Key == first.Key || got["name"] != "Studio Mac" || lentTo(again.ID) != "" {
		t.Errorf("the Mac that was added again is listed as %v", got)
	}
	if err := mac.Bye(ctx, again.Key); err != nil {
		t.Error("its new key opens nothing", err)
	}

	// A group that is archived in People gives nobody a machine any more. The
	// share stays in the owner's list without a name, and can be taken back.
	owner.presses(t, ctx, "people", "peopleGroupAdd.add", group, fm{"person": friend})
	owner.presses(t, ctx, "fleet", "fleetLend.share", again.ID, lend)
	if got := guest.one(t, ctx, "fleet", "fleetMachines.list", again.ID); got == nil {
		t.Error("somebody in the group does not see the machine that is lent to it")
	}
	owner.presses(t, ctx, "people", "peopleGroupArchive.archive", group, nil)
	if got := guest.one(t, ctx, "fleet", "fleetMachines.list", again.ID); got != nil {
		t.Errorf("after the group was archived somebody of it still sees %v", got)
	}
	if got := owner.one(t, ctx, "fleet", "fleetRecipients.list", "group."+group); got != nil {
		t.Errorf("a machine can still be lent to the archived group %v", got)
	}
	if got := lentTo(again.ID); got != "group "+group+" " {
		t.Errorf("the share of the archived group is listed as %q", got)
	}
	owner.presses(t, ctx, "fleet", "fleetUnlend.unshare", again.ID, lend)
	if got := lentTo(again.ID); got != "" {
		t.Errorf("after it was taken back it is lent to %q", got)
	}

	// Somebody else in the company has more machines than one answer holds. The owner sees
	// them all, page after page, and their own in the first one. That one says that it is
	// not all, so that whoever asks for no other knows it too.
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	stored := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	stored(`INSERT INTO fleet_machine(account,id,payload) SELECT account,'many'||n,(payload::jsonb
 || jsonb_build_object('agent',jsonb_build_object('Account',account,'ID','many'||n),'owner',jsonb_build_object('Account',account,'Person',$2::text)))::text
 FROM fleet_machine, generate_series(1,300) n WHERE id=$1`, again.ID, friend)
	stored(`INSERT INTO fleet_device(account,id,hardware) SELECT account,'many'||n,hardware FROM fleet_device, generate_series(1,300) n WHERE id=$1`, again.ID)
	ask, seenOnce := fm{"app": "fleet", "task": "fleetMachines.list"}, map[string]bool{}
	for page := 1; ; page++ {
		var told struct {
			Rows []pageRow
			Next string
			Cut  bool
		}
		owner.tell(t, ctx, "read_data", ask, &told)
		for _, row := range told.Rows {
			if seenOnce[row.ID] {
				t.Errorf("page %d has %s again", page, row.ID)
			}
			seenOnce[row.ID] = true
		}
		if told.Cut != (page == 1) || !seenOnce[again.ID] || (told.Next == "") != (page == 3) {
			t.Errorf("page %d has %d machines, says cut: %v, and the next one is %q", page, len(told.Rows), told.Cut, told.Next)
		}
		if ask["after"] = told.Next; told.Next == "" || page == 3 {
			break
		}
	}
	for n := 1; n <= 300; n++ {
		if !seenOnce[fmt.Sprintf("many%d", n)] {
			t.Fatalf("machine %d is on no page", n)
		}
	}
	stored("DELETE FROM fleet_device WHERE id LIKE 'many%'")
	stored("DELETE FROM fleet_machine WHERE id LIKE 'many%'")

	// The instance is the other tests' as well.
	owner.presses(t, ctx, "fleet", "fleetRemove.remove", again.ID, nil)
	nothingLogged(t, logs...)
}

func marshal(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

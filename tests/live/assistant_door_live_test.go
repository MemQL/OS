//go:build live

package live

// assistant_door_live_test.go -- the door for assistants on running nodes. A
// person connects an assistant with their passkey. From then on it reads as
// that person, in the one account they approved it for, until they end the
// connection.
//
// Most of this runs on the script's own nodes, which are built and set up as an
// instance's are, and whose logs are searched at the end for the secrets of
// every connection made. The last part starts nodes of its own, for what those
// are not set up for: the reports of a website, and an instance whose two
// owner's roles are in different hands.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/uptrace/bun/driver/pgdriver"
	"google.golang.org/grpc/status"

	"github.com/MemQL/Engine/component/database/dbtest"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
	_ "github.com/MemQL/OS/assistantdoor" // for the nodes this file starts
	"github.com/MemQL/OS/discovery"
)

// What the door answers, as far as it is compared here.
type (
	toldApps struct {
		Person, Account, Assistant string
		Apps                       []struct {
			App     string
			Offered bool
		}
	}
	toldTask struct {
		Task        string
		Fields      []discovery.OfferedField
		NeedsRecord bool
	}
	toldHeld struct{ Title, Why string }
	toldApp  struct {
		Reads, Actions []toldTask
		NotOffered     []toldHeld
	}
	toldRows    struct{ Rows []map[string]any }
	toldColours struct{ Background, Text, Accent, OnAccent string }
	toldMark    struct {
		MediaType string
		Data      []byte
	}
	toldBrand struct {
		Name                      string
		Light, Dark               toldColours
		Mark, MarkLight, MarkDark *toldMark
		LeftOut                   []string
	}
	toldPeriod struct {
		Interval string
		Totals   []toldTotal
	}
	toldTotal struct {
		ID    string
		Value *float64
	}
)

func (a toldApps) has(app string) (listed, offered bool) {
	for _, one := range a.Apps {
		if one.App == app {
			return true, one.Offered
		}
	}
	return false, false
}

func (a toldApps) names() (apps []string) {
	for _, one := range a.Apps {
		apps = append(apps, one.App)
	}
	return apps
}

// fields are the names of the values a read answers.
func (t toldTask) fields() (names []string) {
	for _, field := range t.Fields {
		names = append(names, field.Name)
	}
	return names
}

// ids are the ids of the rows, each of which has to be an id and exactly these
// fields.
func (r toldRows) ids(t *testing.T, fields ...string) (ids []string) {
	t.Helper()
	fields = slices.Sorted(slices.Values(fields))
	for _, row := range r.Rows {
		id, _ := row["id"].(string)
		has, _ := row["fields"].(map[string]any)
		if len(row) != 2 || id == "" || !slices.Equal(slices.Sorted(maps.Keys(has)), fields) {
			t.Fatalf("a row holds %v with the fields %v, want an id and the fields %v", slices.Sorted(maps.Keys(row)), slices.Sorted(maps.Keys(has)), fields)
		}
		ids = append(ids, id)
	}
	return ids
}

// scriptOwner is the owner of the script's own nodes, which are claimed once in
// a run.
var scriptOwner *livePerson

// instanceOwner signs in the owner of the script's own nodes. The first test
// that asks claims the instance.
func instanceOwner(t *testing.T, ctx context.Context, signIn string) *livePerson {
	t.Helper()
	if scriptOwner == nil {
		scriptOwner = claimOwner(t, ctx, signIn)
	}
	p := &livePerson{passkey: scriptOwner.passkey, handle: scriptOwner.handle}
	p.signIn(t, ctx, signIn, "owner")
	return p
}

// pairMachine gives the person a machine, as a machine's own program does with
// the code they were shown, and returns its id.
func pairMachine(t *testing.T, ctx context.Context, p *livePerson, sites, name string) string {
	t.Helper()
	// What a role may do in Fleet is written just after a new instance's start.
	var code string
	for deadline := time.Now().Add(30 * time.Second); code == ""; {
		result, err := p.queries.ExecuteNamed(ctx, "fleetPairCode", call(t, "builtin fleetPairCode", nil))
		if err == nil && len(result.Rows()) == 1 {
			code, _ = result.Rows()[0]["code"].(string)
		} else if time.Now().After(deadline) {
			t.Fatalf("a code for a machine: %v", err)
		} else {
			time.Sleep(500 * time.Millisecond)
		}
	}
	connectionSecret("pairing code", code)
	answer := pageRequest{method: http.MethodPost, address: sites, host: "os.test", path: "/fleet/v1/pair",
		body: fm{"code": code, "name": name, "chip": "local", "memory": 16, "system": "test", "version": "1"}}.send(t, ctx)
	var paired struct{ ID, Key string }
	if answer.status != http.StatusOK || json.Unmarshal(answer.body, &paired) != nil || paired.ID == "" || paired.Key == "" {
		t.Fatalf("pairing a machine: %s", said(answer))
	}
	connectionSecret("machine's key", paired.Key)
	return paired.ID
}

// scriptMachine is the machine of the script's own nodes' owner.
var scriptMachine string

// instanceMachine is the one machine the owner of the script's own nodes has.
// The first test that asks pairs it, and a test that changes it puts it back.
func instanceMachine(t *testing.T, ctx context.Context, owner *livePerson, sites string) string {
	t.Helper()
	if scriptMachine == "" {
		scriptMachine = pairMachine(t, ctx, owner, sites, "studio")
	}
	return scriptMachine
}

func addWebsite(t *testing.T, ctx context.Context, p *livePerson, account, id string) {
	t.Helper()
	p.mustRows(t, ctx, "createSite", call(t, "mutation createSite", fm{"siteId": id, "accountId": account,
		"hostname": id + ".example.test", "bundleRef": "blob://sites/" + id + "/pending/"}))
}

// ownAnswer is what the catalogue of apps tells the person's own session.
func ownAnswer(t *testing.T, ctx context.Context, p *livePerson, operation string, args fm) (answer discovery.Answer) {
	t.Helper()
	if err := json.Unmarshal([]byte(discoveryRead(t, ctx, p, operation, args)), &answer); err != nil {
		t.Fatal(err)
	}
	return answer
}

// ownApps are the apps the person has in the account they work in.
func ownApps(t *testing.T, ctx context.Context, p *livePerson) (apps []string) {
	t.Helper()
	for _, app := range ownAnswer(t, ctx, p, "myApps", nil).Apps {
		apps = append(apps, app.ID)
	}
	return apps
}

// describedRecord is a record an app is described for. Without an id it is the
// app alone.
type describedRecord struct{ app, kind, id string }

// describesApps holds what the door tells of every app the person has, and of
// the records, to what the person's own session is told: the same apps, and of
// each every task and every protected step, either open or held back by its
// title for the right reason. An app is offered when something in it is open.
// Of every value that a read answers it is told what the value is, and of an
// app no more than an assistant can keep in mind. What the owner's roles let a
// person do is told to nobody else. The result is how much of that there was.
func describesApps(t *testing.T, ctx context.Context, p *livePerson, door *doorClient, records ...describedRecord) (ownership int) {
	t.Helper()
	var told toldApps
	door.tell(t, ctx, "list_apps", nil, &told)
	theirs := ownApps(t, ctx, p)
	// Everybody has Identity, for their own settings.
	if !slices.Contains(theirs, "identity") || !slices.Equal(told.names(), theirs) {
		t.Fatalf("list_apps names %v, and the person has %v", told.names(), theirs)
	}
	for _, app := range theirs {
		records = append(records, describedRecord{app: app})
	}
	for _, of := range records {
		mine, asked := fm{"app": of.app}, fm{"app": of.app}
		if of.id != "" {
			mine["recordId"], mine["recordType"] = of.id, of.kind
			asked["record"], asked["recordType"] = of.id, of.kind
		}
		has := ownAnswer(t, ctx, p, "appForMe", mine).App
		var said json.RawMessage
		var app toldApp
		door.tell(t, ctx, "describe_app", asked, &said)
		if err := json.Unmarshal(said, &app); err != nil {
			t.Fatal(err)
		}
		if has == nil {
			t.Fatalf("%v: the person's own session is told nothing", of)
		}
		if len(said) >= 8000 {
			t.Errorf("%v: it is described in %d bytes, want less than 8000", of, len(said))
		}
		for _, read := range app.Reads {
			if len(read.Fields) == 0 || slices.ContainsFunc(read.Fields, func(f discovery.OfferedField) bool { return f.Name == "" || f.Says == "" }) {
				t.Errorf("%v: %s does not say what each of its values is: %q", of, read.Task, read.Fields)
			}
		}
		open := map[string]bool{}
		for _, task := range slices.Concat(app.Reads, app.Actions) {
			open[task.Task] = true
			// Only a task that waits for a record is told before the person has it.
			if !(of.id == "" && task.NeedsRecord) && !slices.ContainsFunc(has.Tasks, func(own discovery.Task) bool { return own.ID == task.Task }) {
				t.Errorf("%v: %s is open, and the person does not have it", of, task.Task)
			}
		}
		if _, offered := told.has(of.app); of.id == "" && offered != (len(open) > 0) {
			t.Errorf("%v: list_apps says %v for whether anything is open, and %d tasks are", of, offered, len(open))
		}
		want := map[toldHeld]bool{}
		for _, task := range has.Tasks {
			title := task.Label
			if title == "" {
				title = strings.ToUpper(task.Intent[:1]) + task.Intent[1:] + " " + task.Subject
			}
			switch {
			case task.Operation == "ownership":
				ownership++
			case open[task.ID]:
			case task.Confirm:
				want[toldHeld{title, "needs you, signed in"}] = true
			default:
				want[toldHeld{title, "not open to assistants"}] = true
			}
		}
		for _, step := range has.Workflows {
			want[toldHeld{step.Title, "needs you, signed in"}] = true
		}
		for _, held := range app.NotOffered {
			if !want[held] {
				t.Errorf("%v: the assistant is told %q, %s, and the person has no such thing", of, held.Title, held.Why)
			}
			delete(want, held)
		}
		for held := range want {
			t.Errorf("%v: the assistant is not told %q, %s", of, held.Title, held.Why)
		}
		t.Logf("%v: of the person's %d tasks and %d protected steps, %d are open and %d titles held back, in %d bytes", of, len(has.Tasks), len(has.Workflows), len(open), len(app.NotOffered), len(said))
	}
	return ownership
}

func TestAssistantDoorLive(t *testing.T) {
	signIn, api, sites := os.Getenv("LIVE_SIGNIN_HTTP"), os.Getenv("LIVE_API_STREAM"), os.Getenv("LIVE_SITES_HTTP")
	signInLog, apiLog := os.Getenv("LIVE_SIGNIN_LOG"), os.Getenv("LIVE_API_LOG")
	if signIn == "" || api == "" || sites == "" || signInLog == "" || apiLog == "" {
		t.Fatal("run this through `make test-live`, which starts the nodes and names them")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// The owner has a machine and a website with a version in its sandbox. A
	// viewer is in the instance's own account beside them.
	const website = "assistant-web"
	owner := instanceOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	viewer := enrol(t, ctx, signIn, owner, "viewer")
	owner.mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", fm{"groupId": "acct-self", "userId": "viewer-one"}))
	viewer.signIn(t, ctx, signIn, "viewer")
	viewer.connect(t, ctx, api)
	machine := instanceMachine(t, ctx, owner, sites)
	addWebsite(t, ctx, owner, "self", website)
	owner.mustRows(t, ctx, "setSiteCandidate", call(t, "mutation setSiteCandidate", fm{"siteId": website, "candidateRef": "blob://sites/" + website + "/v2/"}))

	ownerAccess, ownerRefresh := connectAssistant(t, ctx, owner)
	ownerDoor := openDoor(t, ctx, ownerAccess)
	viewerAccess, viewerRefresh := connectAssistant(t, ctx, viewer)
	viewerDoor := openDoor(t, ctx, viewerAccess)
	machines := fm{"app": "fleet", "task": "fleetMachines.list"}
	// because holds a refusal to the reason on the API node's log, which the
	// answer only gives a reference to.
	because := func(t *testing.T, reference, reason string) {
		t.Helper()
		if lines := linesWith(t, apiLog, reference); reference == "" || len(lines) != 1 || !strings.Contains(lines[0], `"`+reason+`"`) {
			t.Errorf("the API node's log has %d lines under the refusal's reference %q, want one with %s", len(lines), reference, reason)
		}
	}
	// query asks who is calling, at the address every other client calls.
	query := func(t *testing.T, token string) shellAnswer {
		t.Helper()
		return pageRequest{method: http.MethodPost, address: os.Getenv("LIVE_API_HTTP"), host: apiHost, path: "/memql/query",
			authorization: "Bearer " + token, body: fm{"query": call(t, "query currentUser", nil), "variables": fm{}}}.send(t, ctx)
	}

	// In the order an assistant goes, in one session.
	t.Run("it reads as the person it works for", func(t *testing.T) {
		listed, err := ownerDoor.session.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		var tools []string
		for _, tool := range listed.Tools {
			tools = append(tools, tool.Name)
		}
		slices.Sort(tools)
		if want := []string{"describe_app", "get_brand", "list_apps", "read_data", "run_action"}; !slices.Equal(tools, want) {
			t.Errorf("the door has the tools %v, want %v", tools, want)
		}
		var apps toldApps
		ownerDoor.tell(t, ctx, "list_apps", nil, &apps)
		if apps.Person != "Instance Owner" || apps.Account != "Example Organization" || apps.Assistant != assistantLabel {
			t.Errorf("the assistant %q works for %q in %q", apps.Assistant, apps.Person, apps.Account)
		}
		for _, app := range []string{"fleet", "deployables"} {
			if listed, offered := apps.has(app); !listed || !offered {
				t.Errorf("the owner's %s: listed %v, offered %v", app, listed, offered)
			}
		}

		fields := []string{"name", "online", "available", "paused", "revoked", "seen"}
		var fleet toldApp
		ownerDoor.tell(t, ctx, "describe_app", fm{"app": "fleet"}, &fleet)
		if len(fleet.Reads) != 1 || fleet.Reads[0].Task != "fleetMachines.list" || !slices.Equal(fleet.Reads[0].fields(), fields) {
			t.Errorf("the reads of Fleet are %v, want fleetMachines.list with the fields %v", fleet.Reads, fields)
		}
		var rows toldRows
		ownerDoor.tell(t, ctx, "read_data", machines, &rows)
		if ids := rows.ids(t, fields...); !slices.Equal(ids, []string{memql.BareShortId(machine)}) {
			t.Fatalf("the owner's machines are %v, want the one they paired, %s", ids, machine)
		}
		if of := rows.Rows[0]["fields"].(map[string]any); of["name"] != "studio" || of["paused"] != false || of["revoked"] != false {
			t.Errorf("the owner's machine reads %v", of)
		}

		var site toldApp
		ownerDoor.tell(t, ctx, "describe_app", fm{"app": "deployables", "record": website}, &site)
		var reads []string
		for _, read := range site.Reads {
			reads = append(reads, read.Task)
		}
		if want := []string{"deployableInventory.list", "deployableDetails.read", "deployableHealth.read"}; !slices.Equal(reads, want) {
			t.Errorf("the reads for a website are %v, want %v", reads, want)
		}
		ownerDoor.tell(t, ctx, "read_data", fm{"app": "deployables", "task": "deployableInventory.list"}, &rows)
		if ids := rows.ids(t, "label", "note"); !slices.Contains(ids, website) {
			t.Errorf("the websites are %v, without %s", ids, website)
		}
		ownerDoor.tell(t, ctx, "read_data", fm{"app": "deployables", "task": "deployableDetails.read", "record": website}, &rows)
		if ids := rows.ids(t, "hostname", "kind", "status", "domains"); !slices.Equal(ids, []string{website}) || rows.Rows[0]["fields"].(map[string]any)["hostname"] != website+".example.test" {
			t.Errorf("the website %s reads %v", website, rows.Rows)
		}
		var brand fm
		ownerDoor.tell(t, ctx, "get_brand", nil, &brand)
		if want := (fm{"name": "Example Organization"}); !reflect.DeepEqual(brand, want) {
			t.Errorf("without a kit of the company's own the brand is %v, want %v", brand, want)
		}
	})

	t.Run("another person gets their own answers", func(t *testing.T) {
		var apps toldApps
		viewerDoor.tell(t, ctx, "list_apps", nil, &apps)
		if apps.Person != "viewer" || apps.Account != "Example Organization" {
			t.Errorf("the assistant works for %q in %q", apps.Person, apps.Account)
		}
		if listed, _ := apps.has("fleet"); listed {
			t.Error("Fleet is listed for a person whose role does not have it")
		}
		if listed, offered := apps.has("deployables"); !listed || !offered {
			t.Errorf("the viewer's deployables: listed %v, offered %v", listed, offered)
		}
		if refused := viewerDoor.ask(t, ctx, "describe_app", fm{"app": "fleet"}, nil); refused != "not_allowed" {
			t.Errorf("Fleet described for the viewer: %q, want not_allowed", refused)
		}
		if refused := viewerDoor.ask(t, ctx, "read_data", machines, nil); refused != "not_allowed" {
			t.Errorf("Fleet read for the viewer: %q, want not_allowed", refused)
		}
		// Whether to leave is for the viewer to say. Their assistant is told that
		// they do it themselves, signed in, and takes neither step for them.
		var identity toldApp
		viewerDoor.tell(t, ctx, "describe_app", fm{"app": "identity"}, &identity)
		if own := (toldHeld{"Schedule my account deletion or call it off", "needs you, signed in"}); !slices.Contains(identity.NotOffered, own) {
			t.Errorf("of Identity the viewer's assistant is told %v, without %v", identity.NotOffered, own)
		}
		for _, task := range []string{"scheduleMyAccountDeletion", "cancelMyScheduledDeletion"} {
			if refused := viewerDoor.ask(t, ctx, "run_action", fm{"app": "identity", "task": task, "request": "close my account", "surface": "chat"}, nil); refused != "not_offered" {
				t.Errorf("%s by the viewer's assistant: %q, want not_offered", task, refused)
			}
		}
	})

	t.Run("the owner's says where replacing the master key stands", func(t *testing.T) {
		var app toldApp
		ownerDoor.tell(t, ctx, "describe_app", fm{"app": "cluster"}, &app)
		if len(app.Reads) != 1 || app.Reads[0].Task != "masterKeyReplacement.read" || len(app.Actions) != 0 ||
			!slices.Equal(app.NotOffered, []toldHeld{{"Replace the master key", "needs you, signed in"}}) {
			t.Fatalf("Cluster is described as %+v", app)
		}
		var text json.RawMessage
		ownerDoor.tell(t, ctx, "read_data", fm{"app": "cluster", "task": app.Reads[0].Task}, &text)
		var told toldRows
		if err := json.Unmarshal(text, &told); err != nil || len(told.Rows) != 1 || len(told.Rows[0]) != 1 {
			t.Fatalf("the read answers %s (%v), want one row without an id", text, err)
		}
		is, _ := told.Rows[0]["fields"].(map[string]any)
		if want := []string{"finishedAt", "gone", "heldBy", "next", "page", "quietSince", "sealedAgain", "startedAt", "state"}; !slices.Equal(slices.Sorted(maps.Keys(is)), want) {
			t.Errorf("the read holds %v, want the fields %v", slices.Sorted(maps.Keys(is)), want)
		}
		if is["state"] != "one_key" || is["next"] == "" || is["page"] != liveOrigin+"/master-key" {
			t.Fatalf("nobody has replaced a key here, and the read says %v", is)
		}
		page := fromSignIn(t, ctx, http.MethodGet, "/master-key", nil)
		if page.status != http.StatusOK || !bytes.Contains(page.body, []byte(`id="master-key"`)) {
			t.Fatalf("at the address it gives there is no page to replace the key on: %s", said(page))
		}
		filesOf(t, ctx, page.body)
		// To the owner the Engine names every node in the same answer, and the mark of
		// its key once the node has said it, which one that just started has not. The
		// assistant is told the names of nodes that are in the way, and none is here.
		// It is never told a mark.
		nodes, _ := owner.mustRows(t, ctx, "masterKeyReplacement", call(t, "builtin masterKeyReplacement", nil))[0]["nodes"].([]any)
		marks := 0
		for _, one := range nodes {
			node, _ := one.(map[string]any)
			id, _ := node["id"].(string)
			mark, _ := node["seals"].(string)
			if mark != "" {
				marks++
			}
			if id == "" || bytes.Contains(text, []byte(id)) || mark != "" && bytes.Contains(text, []byte(mark)) {
				t.Errorf("the assistant is told of the node %q, which is not in the way, or of the mark %q of its key: %s", id, mark, text)
			}
		}
		if marks == 0 {
			t.Errorf("of %d nodes none has said the mark of its key, so there was nothing to look for", len(nodes))
		}
	})

	t.Run("its token opens the door alone", func(t *testing.T) {
		if a := query(t, owner.token); a.status != http.StatusOK {
			t.Fatalf("the owner's own token at /memql/query: %s", said(a))
		}
		a := query(t, ownerAccess)
		var refused struct {
			Reference string `json:"error_id"`
		}
		if a.status != http.StatusUnauthorized || json.Unmarshal(a.body, &refused) != nil {
			t.Fatalf("the assistant's token at /memql/query: %s", said(a))
		}
		because(t, refused.Reference, "caller_class_rejected")
		stream, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		conn, err := client.Connect(stream, client.ConnectConfig{Endpoint: api, Token: ownerAccess})
		if err == nil {
			conn.Close()
			t.Fatal("the assistant's token opens the API's stream")
		}
		// The reference is in a detail of the stream's status.
		var reference string
		for _, detail := range status.Convert(err).Details() {
			if of, ok := detail.(interface{ GetMetadata() map[string]string }); ok {
				reference = of.GetMetadata()["error_id"]
			}
		}
		because(t, reference, "caller_class_rejected")
	})

	t.Run("every app is described as the person has it", func(t *testing.T) {
		at := describedRecord{"deployables", "website", website}
		// The step that opens the sandbox is among what is compared.
		checkWorkflows(t, ctx, owner, fm{"app": at.app, "recordId": at.id, "recordType": at.kind}, "deployables.preview")
		describesApps(t, ctx, owner, ownerDoor, at, describedRecord{"fleet", "machine", memql.BareShortId(machine)})
		describesApps(t, ctx, viewer, viewerDoor, at)
	})

	t.Run("it stays in its account wherever the person works", func(t *testing.T) {
		const other = "assistant-other"
		person := instanceOwner(t, ctx, signIn) // in a session of their own
		person.connect(t, ctx, api)
		person.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", fm{"accountId": "second", "name": "Second"}))
		addWebsite(t, ctx, person, "second", other)
		light := toldColours{"#ffffff", "#111111", "#004488", "#ffffff"}
		dark := toldColours{"#111111", "#ffffff", "#bbddff", "#111111"}
		mark := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 40"><title>Example</title><path d="M0 0h120v40H0z" fill="#1F6F4A"/></svg>`)
		chooseKit(t, ctx, person, "second", "Ocean", light, dark, mark)

		worksIn := func(p *livePerson, account string) {
			t.Helper()
			if at := p.mustRows(t, ctx, "myAccounts", call(t, "builtin myAccounts", nil))[0]["sessionAccountId"]; at != account {
				t.Fatalf("the person works in %v, want %s", at, account)
			}
		}
		moveTo := func(account string) {
			t.Helper()
			person.mustRows(t, ctx, "accountSwitch", call(t, "builtin accountSwitch", fm{"accountId": account}))
			person.connect(t, ctx, api)
			worksIn(person, account)
		}
		// What the door has to tell of an account: its name, the apps the
		// person's own session has in it, which of the two websites is its, and
		// the name of its brand.
		type place struct {
			name           string
			apps           []string
			website, lacks string
			brand          string
		}
		answersFor := func(when string, door *doorClient, in place) {
			t.Helper()
			var apps toldApps
			var rows toldRows
			var brand toldBrand
			door.tell(t, ctx, "list_apps", nil, &apps)
			door.tell(t, ctx, "read_data", fm{"app": "deployables", "task": "deployableInventory.list"}, &rows)
			door.tell(t, ctx, "get_brand", nil, &brand)
			if ids := rows.ids(t, "label", "note"); apps.Account != in.name || !slices.Equal(apps.names(), in.apps) ||
				!slices.Contains(ids, in.website) || slices.Contains(ids, in.lacks) || brand.Name != in.brand {
				t.Errorf("%s, the door answers for %q with the apps %v, the websites %v and the brand %q, want %+v", when, apps.Account, apps.names(), ids, brand.Name, in)
			}
			for record, its := range map[string]bool{in.website: true, in.lacks: false} {
				var site toldApp
				door.tell(t, ctx, "describe_app", fm{"app": "deployables", "record": record}, &site)
				if slices.ContainsFunc(site.Reads, func(read toldTask) bool { return read.Task == "deployableDetails.read" }) != its {
					t.Errorf("%s, the door describes %s as a website of %q: %v, want %v", when, record, in.name, !its, its)
				}
			}
		}
		first := place{"Example Organization", ownApps(t, ctx, person), website, other, "Example Organization"}
		answersFor("while the person works in the same account", ownerDoor, first)
		// Whatever fails from here, no later test finds the owner in the other
		// account.
		defer func() {
			if _, err := person.queries.ExecuteNamed(ctx, "accountSwitch", call(t, "builtin accountSwitch", fm{"accountId": "self"})); err != nil {
				t.Logf("the owner may still be in the other account: %v", err)
			}
		}()
		moveTo("second")
		second := place{"Second", ownApps(t, ctx, person), other, website, "Ocean"}
		if slices.Equal(first.apps, second.apps) {
			t.Fatalf("both accounts have the apps %v, so a list does not say whose it is", first.apps)
		}
		answersFor("while the person works in the other account", ownerDoor, first)
		// The person is still where they were before the door's calls. A stream
		// remembers for a moment where that is, so they ask over a new one.
		person.connect(t, ctx, api)
		worksIn(person, "second")

		access, _ := connectAssistantIn(t, ctx, person, "second")
		secondDoor := openDoor(t, ctx, access)
		answersFor("connected for the other account", secondDoor, second)
		var brand toldBrand
		secondDoor.tell(t, ctx, "get_brand", nil, &brand)
		if brand.Name != "Ocean" || brand.Light != light || brand.Dark != dark {
			t.Errorf("the brand is %q with %v and %v, want Ocean with %v and %v", brand.Name, brand.Light, brand.Dark, light, dark)
		}
		if brand.Mark != nil || brand.MarkDark != nil || brand.LeftOut != nil || brand.MarkLight == nil ||
			brand.MarkLight.MediaType != "image/svg+xml" || !bytes.Equal(brand.MarkLight.Data, mark) {
			t.Errorf("the brand's mark for light pages is not the one uploaded, or there is another: %+v", brand)
		}

		moveTo("self")
		answersFor("once the person is back", ownerDoor, first)
		answersFor("once the person is back", secondDoor, second)
		// The person's next session starts where they last worked, and not where
		// the door last answered, which is the other account.
		next := instanceOwner(t, ctx, signIn)
		next.connect(t, ctx, api)
		worksIn(next, "self")
	})

	t.Run("a new role counts at the next call", func(t *testing.T) {
		door, refresh := viewerDoor, viewerRefresh
		for _, now := range []struct {
			role  string
			fleet bool
		}{{"user", true}, {"developer", true}, {"viewer", false}} {
			reply, err := owner.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{
				Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
					RequestId: "role-" + now.role,
					Request:   &memqlv1.IdentityAdminMsg_SetUserRole{SetUserRole: &memqlv1.SetUserRoleRequest{UserId: "viewer-one", Role: now.role}},
				}},
			})
			if err != nil || !reply.GetIdentityAdminResult().GetOk() {
				t.Fatalf("the role %s: %v", now.role, err)
			}
			because(t, door.shut(t, ctx, "with the role "+now.role), "token_revoked")
			access, next, refused := refreshAssistant(t, ctx, refresh)
			if refused != "" || connectionClaims(t, access) != connectionClaims(t, viewerAccess) {
				t.Fatalf("with the role %s, the refresh is refused (%q) or for another connection", now.role, refused)
			}
			door, refresh = openDoor(t, ctx, access), next
			var apps toldApps
			var rows toldRows
			door.tell(t, ctx, "list_apps", nil, &apps)
			refused = door.ask(t, ctx, "read_data", machines, &rows)
			if listed, _ := apps.has("fleet"); listed != now.fleet || (refused == "") != now.fleet || !now.fleet && refused != "not_allowed" {
				t.Errorf("with the role %s, Fleet is listed: %v, and its read is refused: %q", now.role, listed, refused)
			}
			if len(rows.Rows) != 0 {
				t.Errorf("with the role %s, the person is told of %d machines, and has none", now.role, len(rows.Rows))
			}
			// Cluster is for the owner alone.
			if listed, _ := apps.has("cluster"); listed {
				t.Errorf("with the role %s, Cluster is listed", now.role)
			}
			for tool, inputs := range map[string]fm{"describe_app": {"app": "cluster"}, "read_data": {"app": "cluster", "task": "masterKeyReplacement.read"}} {
				if refused := door.ask(t, ctx, tool, inputs, nil); refused != "not_allowed" {
					t.Errorf("with the role %s, %s of Cluster: %q, want not_allowed", now.role, tool, refused)
				}
			}
		}
	})

	t.Run("an ended connection is over and no other is", func(t *testing.T) {
		access, _ := connectAssistant(t, ctx, owner)
		beside := openDoor(t, ctx, access)
		beside.tell(t, ctx, "list_apps", nil, nil)
		ownerDoor.tell(t, ctx, "list_apps", nil, nil)

		before, after := endConnection(t, ctx, owner, ownerAccess)
		ended, kept := connectionClaims(t, ownerAccess).ID, connectionClaims(t, access).ID
		at := func(list []connection, id string) int {
			return slices.IndexFunc(list, func(c connection) bool { return c.ID == id })
		}
		first, other := at(before, ended), at(before, kept)
		if first < 0 || other < 0 {
			t.Fatalf("the page lists %d connections, without one of the two made here", len(before))
		}
		if c := before[first]; c.Assistant != assistantName || c.Account != "Example Organization" || c.Door == "" || c.Since == "" || c.LastUsed == "" {
			t.Errorf("the page says of the connection %+v", c)
		}
		if want := slices.Delete(slices.Clone(before), first, first+1); !slices.Equal(after, want) {
			t.Errorf("after the ending the page lists %d connections, want the %d others", len(after), len(want))
		}
		because(t, ownerDoor.shut(t, ctx, "after the person ended the connection"), "session_revoked")
		if _, _, refused := refreshAssistant(t, ctx, ownerRefresh); refused != "invalid_grant" {
			t.Errorf("the ended connection's refresh token: %q, want invalid_grant", refused)
		}
		beside.tell(t, ctx, "list_apps", nil, nil)
		if a := query(t, owner.token); a.status != http.StatusOK {
			t.Errorf("the owner's own session after they ended the connection: %s", said(a))
		}
		access, _ = connectAssistant(t, ctx, owner)
		var apps toldApps
		openDoor(t, ctx, access).tell(t, ctx, "list_apps", nil, &apps)
		if apps.Person != "Instance Owner" {
			t.Errorf("connected anew, the assistant works for %q", apps.Person)
		}
	})

	t.Run("no log holds a secret of a connection", func(t *testing.T) {
		// The logs are of these connections: the API node's gave the reasons
		// above, and the sign-in node's tells of the one that was ended.
		ended := connectionClaims(t, ownerAccess).ID
		if !slices.ContainsFunc(linesWith(t, signInLog, "assistant_connection_ended"), func(line string) bool { return strings.Contains(line, ended) }) {
			t.Error("the sign-in node's log does not tell of the connection that was ended")
		}
		nothingLogged(t, scriptLogs(t)...)
	})

	t.Run("on nodes of its own", onNodesWithReports)
}

// chooseKit gives an account a kit of its own with a mark for light pages.
func chooseKit(t *testing.T, ctx context.Context, p *livePerson, account, name string, light, dark toldColours, mark []byte) {
	t.Helper()
	one := func(operation string, args fm) client.Row {
		t.Helper()
		args["accountId"] = account
		rows := p.mustRows(t, ctx, operation, call(t, "builtin "+operation, args))
		if len(rows) != 1 {
			t.Fatalf("%s answered %d rows", operation, len(rows))
		}
		return rows[0]
	}
	mode := func(c toldColours) fm {
		return fm{"background": c.Background, "text": c.Text, "accent": c.Accent, "onAccent": c.OnAccent}
	}
	was := one("brandKitResolve", fm{})
	kit := one("brandKitCreate", fm{"name": name, "light": mode(light), "dark": mode(dark)})
	one("brandAssetUpload", fm{"kitId": kit["kitId"], "expectedRevision": kit["revision"], "kind": "logo", "mode": "light",
		"content": base64.StdEncoding.EncodeToString(mark), "description": "Example"})
	one("brandKitSelectDefault", fm{"kitId": kit["kitId"], "expectedDefaultId": was["kitId"]})
}

// onNodesWithReports is the part of TestAssistantDoorLive on nodes that report
// on their websites, and whose owner's roles change hands.
func onNodesWithReports(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	dsn := dbtest.EmptyDatabase(t, "the door for assistants")
	for setting, value := range map[string]string{"MEMQL_DATABASE_DSN": dsn, "MEMQL_FILE_STORAGE_DIR": t.TempDir(), "MEMQL_DOMAIN": "example.test",
		"MEMQL_FLEET": "on", "MEMQL_FLEET_PREVIEW": "", "MEMQL_PUBLIC_REQUEST_HEALTH": "on", "MEMQL_CONSENTED_AUDIENCE": "on",
		"MEMQL_ASSISTANT_DOOR_URL": "https://" + apiHost + "/mcp"} {
		t.Setenv(setting, value)
	}
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	node, apiHTTP, api := startSourceTestNode(t, ctx, "bff")
	t.Setenv("LIVE_SIGNIN_HTTP", identity)
	t.Setenv("LIVE_API_HTTP", apiHTTP)
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	addWebsite(t, ctx, owner, "self", "web")

	// A view now, one five days ago and one twenty days ago.
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	defer db.Close()
	tables, err := os.ReadFile("deployables/health/audience.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(tables)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO deployables_audience (account_id,site_id,at,visitor,event,page,source,device,browser,os)
		SELECT 'v1:accounts:account:self','web',now()-days*interval '24 hours','visitor-'||days,'event-'||days,'/','Direct','Desktop','Other','Other'
		FROM (VALUES (0),(5),(20)) AS visits(days)`); err != nil {
		t.Fatal(err)
	}
	access, _ := connectAssistant(t, ctx, owner)
	door := openDoor(t, ctx, access)
	report := func(inputs fm) (periods []toldPeriod) {
		t.Helper()
		var answer struct {
			Rows []struct {
				Fields struct {
					Summary struct{ Windows []toldPeriod }
				}
			}
		}
		door.tell(t, ctx, "read_data", fm{"app": "deployables", "task": "deployableHealth.read", "record": "web", "inputs": inputs}, &answer)
		if len(answer.Rows) != 1 {
			t.Fatalf("the report has %d rows", len(answer.Rows))
		}
		return answer.Rows[0].Fields.Summary.Windows
	}
	whole := report(fm{"metric": "views"})
	for period, views := range map[string]float64{"day": 1, "week": 2, "month": 3} {
		got := report(fm{"metric": "views", "period": period})
		at := slices.IndexFunc(whole, func(p toldPeriod) bool { return p.Interval == period })
		if len(got) != 1 || at < 0 || !reflect.DeepEqual(got[0], whole[at]) {
			t.Fatalf("asked for one %s, the report has %d periods, want that one of the %d alone", period, len(got), len(whole))
		}
		if !slices.ContainsFunc(got[0].Totals, func(one toldTotal) bool { return one.ID == "views" && one.Value != nil && *one.Value == views }) {
			t.Errorf("the report for one %s does not count the %v views made in it", period, views)
		}
	}

	// The roles of the instance's owner and of its account's owner begin in one
	// hand. Once they are apart, and again once the owner has claimed the second,
	// there is something of ownership to do that no assistant is told of.
	at := describedRecord{"deployables", "website", "web"}
	describesApps(t, ctx, owner, door, at)
	person := memql.BareShortId(owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"].(string))
	for _, step := range []struct {
		name    string
		take    func() error
		records []describedRecord
	}{
		{"the roles are apart", func() error { return node.Engine().StartOwnership(ctx, person, "") }, nil},
		{"the owner has both", func() error {
			_, err := node.Engine().Ownership(ctx, memql.OwnershipRequest{Actor: person, Action: "claim"})
			return err
		}, []describedRecord{at}},
	} {
		if err := step.take(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		owner.signIn(t, ctx, identity, "owner")
		owner.connect(t, ctx, api)
		access, _ := connectAssistant(t, ctx, owner)
		if describesApps(t, ctx, owner, openDoor(t, ctx, access), step.records...) == 0 {
			t.Errorf("once %s, the owner has nothing to do about ownership, so nothing was kept from the assistant", step.name)
		}
	}
	withoutADoor(t, ctx, owner)
	nothingLogged(t, nodeLogPaths(t)...)
}

// withoutADoor starts one more API node, with no door address, as an instance
// that never set one runs. There /mcp is an address like any other that nothing
// answers at: nothing leads a program to sign in, and the person, signed in,
// reads as before.
func withoutADoor(t *testing.T, ctx context.Context, owner *livePerson) {
	t.Helper()
	t.Setenv("MEMQL_ASSISTANT_DOOR_URL", "")
	_, address, api := startSourceTestNode(t, ctx, "bff")
	asked := func(method, path, token string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, "http://"+address+path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = apiHost
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-Proto", "https")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		answer, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer answer.Body.Close()
		body, err := io.ReadAll(answer.Body)
		if err != nil {
			t.Fatal(err)
		}
		if pointer := answer.Header.Get("WWW-Authenticate"); pointer != "" || strings.Contains(string(body), "oauth") {
			t.Errorf("without a door, %s %s points to a sign-in: %q, %.200s", method, path, pointer, body)
		}
		return answer.StatusCode
	}
	// Without a token the node says of no address whether anything is there. The
	// document of a door comes with the door.
	for method, path := range map[string]string{http.MethodPost: "/mcp", http.MethodGet: "/.well-known/oauth-protected-resource/mcp"} {
		if got, other := asked(method, path, ""), asked(method, "/nothing", ""); got != other {
			t.Errorf("without a door and without a token, %s is answered %d and an address nobody has %d", path, got, other)
		}
	}
	if got := asked(http.MethodPost, "/mcp", owner.token); got != http.StatusNotFound {
		t.Errorf("without a door, /mcp is answered %d to the person, want 404", got)
	}
	owner.connect(t, ctx, api)
	for name, text := range map[string]string{"currentUser": "query currentUser", "myApps": "builtin myApps"} {
		if rows := owner.mustRows(t, ctx, name, call(t, text, nil)); len(rows) != 1 {
			t.Errorf("without a door, %s answers %d rows", name, len(rows))
		}
	}
}

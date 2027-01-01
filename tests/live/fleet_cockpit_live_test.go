//go:build live

package live

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/fleet/cockpit"
	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
)

// aMac is a made-up Mac whose MemQL Cockpit talks to the instance at this sites
// node, over HTTPS as it does at home.
func aMac(t *testing.T, sites string) *machine.Client {
	t.Helper()
	target, _ := url.Parse("http://" + sites)
	instance := httptest.NewTLSServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = "os.test"
		r.Out.Header.Set("X-Forwarded-Proto", "https")
	}, Transport: &http.Transport{DisableKeepAlives: true}})
	t.Cleanup(instance.Close)
	mac, err := machine.New(instance.URL, machine.DefaultRuntime, instance.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, func() (host.Info, error) {
		return host.Info{Chip: "Apple M4 Max", System: "macOS 26.1", MemoryGB: 64, FreeBytes: 40 << 30}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mac.Close)
	return mac
}

// TestFleetCockpitLive adds a machine as MemQL Cockpit does: it asks at the sites
// node, a person reads the page of the sign-in node and touches their passkey, and
// the machine gets its key once. The machine is made up, and so is the person.
// Nothing is installed.
func TestFleetCockpitLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "adding a machine"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_FLEET", "on")
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	t.Setenv("LIVE_SIGNIN_HTTP", signIn)
	_, apiHTTP, api := startSourceTestNode(t, ctx, "bff")
	t.Setenv("LIVE_API_HTTP", apiHTTP)
	_, sites, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	op := func(p *livePerson, name string) (fm, error) {
		result, err := p.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, nil))
		if err != nil || len(result.Rows()) != 1 {
			return nil, err
		}
		return result.Rows()[0], nil
	}
	var expected fm
	for deadline := time.Now().Add(30 * time.Second); expected == nil; {
		var err error
		if expected, err = op(owner, "fleetExpected"); expected == nil {
			if time.Now().After(deadline) {
				t.Fatal("what Fleet expects", err)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	command, _ := expected["command"].(string)
	why, _ := expected["why"].(string)
	systems, _ := expected["systems"].([]any)
	included := cockpit.Programs() != nil
	if expected["open"] != false || (command == "") == included || (why == "") != included || (len(systems) == 0) == included {
		t.Fatalf("before the press: %v, and the programs are included: %v", expected, included)
	}

	mac := aMac(t, sites)
	// asks is the Mac's request, whose page says what is asked, and touches is the
	// person's answer to it.
	asks := func() *machine.Request {
		t.Helper()
		request, err := mac.Ask(ctx, "Studio Mac")
		if err != nil {
			t.Fatal("asking", err)
		}
		connectionSecret("request to add a machine", request.ID)
		if at := liveOrigin + "/approve?request=" + request.ID; request.URL != at {
			t.Fatal("the page is not the sign-in node's")
		}
		page := fromSignIn(t, ctx, http.MethodGet, "/approve?request="+url.QueryEscape(request.ID), nil)
		shown := html.UnescapeString(string(page.body))
		for _, want := range []string{`Add "Studio Mac" to your fleet`, "Apple M4 Max, 64 GB of memory, macOS 26.1", "It joins the company where you pressed Add machine, and gets the name you chose there, if any.", "It will read what is sent to it to work on."} {
			if page.status != http.StatusOK || !strings.Contains(shown, want) {
				t.Errorf("the page (%d) does not say %q", page.status, want)
			}
		}
		if strings.Contains(shown, "Front desk") {
			t.Error("whoever opens the page reads the name that the person chose")
		}
		if strings.Contains(shown, request.Number) {
			t.Error("the page tells the number that it asks for")
		}
		return request
	}
	// types is the number that somebody types on the page before they touch, and
	// what the page is told.
	types := func(request *machine.Request, number string) (int, string) {
		t.Helper()
		answer := fromSignIn(t, ctx, http.MethodPost, "/auth/webauthn/login/begin", fm{"purpose": "approve", "request": request.ID, "number": number})
		return answer.status, string(answer.body)
	}
	touches := func(p *livePerson, request *machine.Request) {
		t.Helper()
		var begun struct {
			ChallengeID    string
			RequestOptions struct{ PublicKey struct{ Challenge string } }
		}
		var answer struct{ Approved bool }
		fromPage(t, ctx, "/auth/webauthn/login/begin", fm{"purpose": "approve", "request": request.ID, "number": request.Number}, &begun)
		fromPage(t, ctx, "/auth/webauthn/login/finish", fm{"challengeId": begun.ChallengeID,
			"credential": p.passkey.assert(t, begun.RequestOptions.PublicKey.Challenge, p.handle)}, &answer)
		if !answer.Approved {
			t.Fatal("the touch approved nothing")
		}
	}
	becomes := func(request *machine.Request, state string) machine.Join {
		t.Helper()
		j, err := mac.Joined(ctx, request)
		if err != nil || j.State != state {
			t.Fatalf("the request is %q (%v), want %q", j.State, err, state)
		}
		return j
	}
	// The page presses through the door for assistants, and reads there how it
	// stands.
	access, _ := connectAssistant(t, ctx, owner)
	door := openDoor(t, ctx, access)
	stands := func() fm {
		t.Helper()
		var rows toldRows
		door.tell(t, ctx, "read_data", fm{"app": "fleet", "task": "fleetExpected.status"}, &rows)
		if len(rows.Rows) != 1 {
			t.Fatal("how it stands has the rows", rows.Rows)
		}
		return rows.Rows[0]["fields"].(fm)
	}
	press := func() {
		t.Helper()
		var done fm
		door.tell(t, ctx, "run_action", fm{"app": "fleet", "task": "fleetExpect.add", "inputs": fm{"name": "Front desk"}, "request": "Add machine", "surface": "page"}, &done)
		until, _ := stands()["until"].(string)
		if at, err := time.Parse(time.RFC3339, until); err != nil || stands()["open"] != true || stands()["name"] != "Front desk" || time.Until(at) < 29*time.Minute || time.Until(at) > 31*time.Minute {
			t.Fatal("after the press", stands())
		}
	}

	// A touch by whoever pressed nothing adds nothing.
	request := asks()
	becomes(request, machine.Waiting)
	touches(owner, request)
	becomes(request, machine.NotExpected)

	// Without the number on the Mac nobody gets as far as a touch. After five wrong
	// ones the Mac is told that it was declined, and waits no longer.
	request = asks()
	wrong := "000000"
	if request.Number == wrong {
		wrong = "000001"
	}
	if status, said := types(request, ""); status != http.StatusBadRequest || !strings.Contains(said, "number_missing") {
		t.Error("without a number", status, said)
	}
	for try := 1; try <= 5; try++ {
		want, status := "number_wrong", http.StatusForbidden
		if try == 5 {
			want, status = "approval_ended", http.StatusConflict
		}
		if got, said := types(request, wrong); got != status || !strings.Contains(said, want) {
			t.Errorf("wrong number %d: %d %s", try, got, said)
		}
	}
	becomes(request, machine.Declined)
	if status, _ := types(request, request.Number); status == http.StatusOK {
		t.Error("the right number counts after five wrong ones")
	}

	// A press is for what comes after it: a link from before stays without effect.
	early := asks()
	touches(owner, early)
	press()
	becomes(early, machine.NotExpected)
	request = asks()
	touches(owner, request)
	added := becomes(request, machine.Added)
	connectionSecret("machine's key", added.Key)
	if added.Name != "Front desk" || added.Company != "Example Organization" || added.Owner == "" {
		t.Errorf("the Mac is told %q, %q and %q", added.Name, added.Company, added.Owner)
	}
	becomes(request, machine.Ended)
	if row := stands(); row["open"] != false || row["until"] != nil || row["name"] != nil {
		t.Error("the press still counts", row)
	}
	fleet, err := op(owner, "fleetMachines")
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := fleet["machines"].([]any); len(list) != 1 || list[0].(fm)["name"] != "Front desk" || list[0].(fm)["agent"].(fm)["ID"] != added.ID {
		t.Error("the fleet is", fleet["machines"])
	}
	// While it gets ready it is at work already and says how far it is, and its
	// owner's list says it too.
	can := contract.Ability{System: contract.Mac, Models: contract.Part{State: contract.Getting, Percent: 12}, Workbench: contract.Part{State: contract.Ready}}
	mac.Can, mac.At = func() *contract.Ability { return &can }, func() string { return "" }
	// A program that can run jobs says so, and only then is its workbench one.
	mac.Bench = func(context.Context, []byte, contract.Step, time.Duration) (contract.Done, error) {
		return contract.Done{}, nil
	}
	working, stop := context.WithCancel(ctx)
	ended := make(chan error, 1)
	go func() {
		ended <- mac.Run(working, machine.Settings{Instance: mac.Origin(), ID: added.ID, AnyModel: true}, added.Key, nil)
	}()
	var listed fm
	for deadline := time.Now().Add(20 * time.Second); listed["uses"] == nil && time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if fleet, err = op(owner, "fleetMachines"); err != nil {
			t.Fatal(err)
		}
		listed = fleet["machines"].([]any)[0].(fm)
	}
	if uses, _ := json.Marshal(listed["uses"]); listed["state"] != "setting_up" || string(uses) != `{"inference":{"percent":12,"state":"getting"},"workbench":{"state":"ready"}}` {
		t.Errorf("the machine is %v, and can be used for %s", listed["state"], uses)
	}
	stop()
	if err := <-ended; err != nil {
		t.Error("the machine stopped with", err)
	}
	// What goes wrong on a machine is in the log of the instance, under the reference
	// that its person gets. Before it is added there is no key yet.
	references := map[string]string{}
	for machineID, key := range map[string]string{added.ID: added.Key, "": ""} {
		reference, err := mac.Tell(ctx, key, contract.Report{Step: contract.StepOllama, System: contract.Mac, Chip: "Apple M4 Max", Release: "macOS 26.1", Version: machine.Version, Detail: "the disk said no"})
		if err != nil {
			t.Fatal("telling of trouble", err)
		}
		references[reference] = machineID
	}
	// One press is one machine.
	request = asks()
	touches(owner, request)
	becomes(request, machine.NotExpected)
	if err := mac.Bye(ctx, added.Key); err != nil {
		t.Error("the key does not open the machine's door", err)
	}

	// In another company of the instance the machine joins that one, and says so.
	person := &livePerson{passkey: owner.passkey, handle: owner.handle} // in a session of their own
	person.signIn(t, ctx, signIn, "owner")
	person.connect(t, ctx, api)
	person.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", fm{"accountId": "second", "name": "Second Example"}))
	person.mustRows(t, ctx, "accountSwitch", call(t, "builtin accountSwitch", fm{"accountId": "second"}))
	person.connect(t, ctx, api)
	if _, err := op(person, "fleetExpect"); err != nil {
		t.Fatal("pressing in another company", err)
	}
	request = asks()
	touches(person, request)
	if there := becomes(request, machine.Added); there.Company != "Second Example" || there.Name != "Studio Mac" {
		t.Errorf("the Mac is told %q and %q", there.Name, there.Company)
	} else {
		connectionSecret("second machine's key", there.Key)
	}

	// A role without machines can neither press nor add one.
	viewer := enrol(t, ctx, signIn, owner, "viewer")
	viewer.connect(t, ctx, api)
	if row, err := op(viewer, "fleetExpect"); err == nil {
		t.Error("a viewer pressed", row)
	}
	request = asks()
	touches(viewer, request)
	becomes(request, machine.NotExpected)

	script := pageRequest{method: http.MethodGet, address: sites, host: "os.test", path: cockpit.Path}.send(t, ctx)
	if included {
		if command != cockpit.CommandFor("https://os.test", contract.Mac) || script.status != http.StatusOK || !bytes.HasPrefix(script.body, []byte("#!/bin/sh\n")) {
			t.Errorf("the command is %q, and at its address is %d", command, script.status)
		}
	} else if script.status != http.StatusOK || !strings.Contains(string(script.body), why) {
		t.Errorf("without a program the script (%d) does not say %q", script.status, why)
	}
	t.Log("one press, one touch and one key, and nothing without the press")
	// After a wrong touch the machine is found by this line.
	written := 0
	for _, path := range nodeLogPaths(t) {
		log, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(log)) {
			if strings.Contains(line, "a machine was added after a touch") && strings.Contains(line, added.ID) {
				written++
			}
			for reference, machineID := range references {
				if strings.Contains(line, reference) {
					if !strings.Contains(line, "the disk said no") || strings.Contains(line, added.ID) != (machineID != "") {
						t.Errorf("under the reference of the machine %q stands %s", machineID, line)
					}
					delete(references, reference)
				}
			}
		}
	}
	if len(references) != 0 {
		t.Error("no log has the references", references)
	}
	if written != 1 {
		t.Errorf("%d lines of the logs say that the machine was added", written)
	}
	nothingLogged(t, nodeLogPaths(t)...)
}

// Where the sign-in node takes no assistants it has no page to approve on. Only
// that node knows, and still the instance says so, instead of sending the person
// to a page that is not there.
func TestFleetCockpitNotSwitchedOnLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "adding a machine without the page"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_FLEET", "on")
	t.Setenv("MEMQL_ASSISTANT_CLIENTS", "")
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	_, sites, _ := startSourceTestNode(t, ctx, "sites")
	if page := (pageRequest{method: http.MethodGet, address: signIn, host: signIn, path: "/approve"}).send(t, ctx); page.status != http.StatusNotFound {
		t.Fatal("the sign-in node has the page", page.status)
	}
	script := pageRequest{method: http.MethodGet, address: sites, host: "os.test", path: cockpit.Path}.send(t, ctx)
	if script.status != http.StatusOK || !strings.Contains(string(script.body), "Adding a machine is not switched on here.") || strings.Contains(string(script.body), "/program") {
		t.Errorf("the script (%d) says %q", script.status, script.body)
	}
	join := pageRequest{method: http.MethodPost, address: sites, host: "os.test", path: "/fleet/v1/join",
		body: fm{"name": "Studio Mac", "chip": "Apple M4 Max", "memory": 64, "system": "macOS 26.1", "version": "1", "proof": strings.Repeat("a", 64)}}.send(t, ctx)
	if join.status != http.StatusNotImplemented {
		t.Error("a machine that asks is told", join.status)
	}
	t.Log("without the page nothing is asked, and it is said why")
}

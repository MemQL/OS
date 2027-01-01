package fleet

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/queue"
)

func v2Poll(p *provider, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "https://os.test/fleet/v1/work", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+machinesKey)
	r.Header.Set(contract.CockpitVersionHeader, contract.CockpitVersion)
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w
}

// A v2 worker can distinguish removal from a pause. Preserve v1's refusal.
func TestV2WorkerCanDistinguishPausedAndRemoved(t *testing.T) {
	for change, want := range map[string]int{"paused": http.StatusLocked, "revoked": http.StatusGone, "missing": http.StatusGone} {
		p, store := withACall(t)
		if change == "missing" {
			store.reads[readDevice] = sql.ErrNoRows
		} else {
			store.stored = []byte(strings.Replace(string(store.stored), `"`+change+`":false`, `"`+change+`":true`, 1))
		}
		if got := send(p, "work"); got != http.StatusUnauthorized {
			t.Errorf("v1 %s: %d", change, got)
		}
		if got := v2Poll(p, strings.Replace(sent["work"], `"1"`, `"2"`, 1)); got.Code != want || got.Body.Len() != 0 {
			t.Errorf("v2 %s: %d %q", change, got.Code, got.Body.String())
		}
	}
}

func TestV2WorkerPollAndDowngrade(t *testing.T) {
	p, store := withACall(t)
	store.reads["SELECT payload FROM fleet_call"] = storedRows{}
	const body = `{"version":"2","state":"ready","wait":0,"models":[],"jobs":1,"can":{"system":"mac","models":{"state":"getting","percent":12},"workbench":{"state":"ready"},"extensions":[{"id":"codex","installed":true,"authenticated":true,"version":"1.2.3"}]}}`
	for _, bad := range []string{
		strings.Replace(body, `"jobs":1`, `"jobs":-1`, 1),
		strings.Replace(body, `"installed"`, `"Installed"`, 1),
		strings.Replace(body, `"installed"`, `"installed":true,"installed"`, 1),
		strings.Replace(body, `"codex"`, `"unknown"`, 1),
	} {
		if got := v2Poll(p, bad); got.Code != http.StatusUnauthorized || store.can != "" {
			t.Errorf("invalid report: %d, %q", got.Code, store.can)
		}
	}
	if got := v2Poll(p, body); got.Code != 200 || strings.TrimSpace(got.Body.String()) != `{"nothing":true}` || store.running != contract.CockpitVersion || strings.Contains(store.can, "extensions") {
		t.Fatalf("worker poll: %d %s, kept %q", got.Code, got.Body.String(), store.can)
	}
	// A failed second authorization check must not erase the current report,
	// even if the request does not include an ability.
	before := store.can
	store.reads["SELECT EXISTS("] = []driver.Value{false}
	for _, poll := range []string{sent["work"], strings.Replace(body, "getting", "trouble", 1), strings.Replace(body, "12", "57", 1)} {
		if got := v2Poll(p, poll); got.Code != http.StatusUnauthorized || store.can != before || store.running != contract.CockpitVersion {
			t.Fatalf("refused request changed the worker report: %d %q %q", got.Code, store.can, store.running)
		}
	}
	store.reads["SELECT EXISTS("] = []driver.Value{true}
	if got := send(p, "work"); got != 200 || store.can != "" || store.running != "" {
		t.Fatalf("old worker inherited a newer worker's report: %d %s %s", got, store.can, store.running)
	}
}

// A worker advertising more than inference can still take an ordinary
// inference request. Nothing on the wire grants a new kind of work.
func TestV2WorkerTakesInference(t *testing.T) {
	p, store := withACall(t)
	const query = "SELECT payload FROM fleet_call"
	var call queue.StoredCall
	if err := json.Unmarshal(store.reads[query].([]driver.Value)[0].([]byte), &call); err != nil {
		t.Fatal(err)
	}
	call.Machine, call.Assigned, call.Model, call.Attempt = queue.Agent{}, 0, "", 0
	available, err := json.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	store.reads[query] = []driver.Value{available}
	poll := `{"version":"2","state":"ready","wait":0,"models":[{"name":"small-model","context":4096,"tested":true}],"jobs":1,"can":{"system":"linux","models":{"state":"ready"},"workbench":{"state":"ready"}}}`
	got := v2Poll(p, poll)
	var lease map[string]any
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &lease) != nil || lease["ticket"] != "1" || lease["model"] != "small-model" || lease["attempt"] != float64(1) || lease["messages"] == nil || lease["schema"] == nil || lease["job"] != nil || lease["extension"] != nil || lease["typed"] != nil {
		t.Fatalf("expected inference assignment: %d %s", got.Code, got.Body.String())
	}
	store.reads[query] = []driver.Value{[]byte(store.call)}
	for _, path := range []string{"calls/1/alive", "calls/1/answer"} {
		if code := send(p, path); code != 200 {
			t.Fatalf("%s: %d", path, code)
		}
	}
}

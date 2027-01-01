package fleet

import (
	"fmt"
	"github.com/MemQL/OS/fleet/machine/contract"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReleaseOrder(t *testing.T) {
	for _, tc := range []struct {
		running, latest string
		want            bool
	}{
		{"1", "2.0.0", true}, {"2.0.0", "2.0.0", false}, {"2.0.1", "2.0.0", false},
		{"2.9.9", "2.10.0", true}, {"2.0.10", "2.0.2", false}, {"2.0.0", "2.0.1", true},
		{"10.1.2", "9.22.3", false}, {"1.4.3", "", false}, {"", "2.0.0", false},
		{"2.0.0-dev", "2.0.0", false}, {"02.1.1", "3.0.0", false}, {"1", "bad", false},
	} {
		got := cockpitStatus(tc.running, tc.latest)
		if (got != nil && got.Update) != tc.want {
			t.Errorf("%s -> %s: %v", tc.running, tc.latest, got)
		}
	}
}

func TestCockpitReleaseUsesLivePoll(t *testing.T) {
	for _, system := range contract.Systems {
		t.Run(system, func(t *testing.T) {
			p, st := withACall(t)
			st.reads["SELECT payload FROM fleet_call"] = storedRows{}
			st.published = "2.0.0"
			poll := func(key, protocol string, releases ...string) int {
				t.Helper()
				body := fmt.Sprintf(`{"version":%q,"state":"ready","jobs":1,"wait":0,"models":[],"can":{"system":%q,"models":{"state":"ready"},"workbench":{"state":"ready"}}}`, protocol, system)
				req := httptest.NewRequest("POST", "https://os.test/fleet/v1/work", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				if key != "" {
					req.Header.Set("Authorization", "Bearer "+key)
				}
				for _, v := range releases {
					req.Header.Add(contract.CockpitVersionHeader, v)
				}
				w := httptest.NewRecorder()
				p.ServeHTTP(w, req)
				return w.Code
			}
			check := func(running, latest string, update bool) {
				t.Helper()
				got := row(t, p)
				uses, _ := got["uses"].(map[string]any)
				if running == "" {
					if uses["cockpit"] != nil {
						t.Fatalf("Unexpected release %v", uses)
					}
					return
				}
				c, ok := uses["cockpit"].(map[string]any)
				if !ok || c["running"] != running || c["latest"] != latest || (c["update"] == true) != update || uses["workbench"].(map[string]any)["state"] != "ready" {
					t.Fatalf("Unexpected abilities %v", uses)
				}
			}
			check("", "", false)
			if status := poll(machinesKey, "1"); status != 200 {
				t.Fatal(status)
			}
			check("1", "2.0.0", true)
			old, _, err := wait(t, p, ownersCall(nil), "")
			if err != nil {
				t.Fatal(err)
			}
			if poll("", "2", "2.0.0") != 401 {
				t.Fatal("anonymous report accepted")
			}
			check("1", "2.0.0", true)
			if status := poll(machinesKey, "2", "2.0.0"); status != 200 {
				t.Fatal(status)
			}
			check("2.0.0", "2.0.0", false)
			current, _, err := wait(t, p, ownersCall(nil), "")
			if err != nil || current == old {
				t.Fatal("unchanged mark", err)
			}
			st.published = "2.0.1"
			check("2.0.0", "2.0.1", true)
			next, _, err := wait(t, p, ownersCall(nil), "")
			if err != nil || current == next {
				t.Fatal("missed release", err)
			}
			st.published = "1.9.9"
			check("2.0.0", "1.9.9", false)
			st.published = ""
			check("", "", false)
			st.published = "2.0.1"
			for _, bad := range [][]string{{"bad"}, {"1.0.0", "3.0.0"}, {"1.2"}, {"1.2.3.4"}, {strings.Repeat("9", 100)}, nil} {
				if status := poll(machinesKey, "2", bad...); status != 200 {
					t.Fatal(status)
				}
				check("", "", false)
			}
		})
	}
}

// Neither a program update nor a bundle change should reveal its owner's
// private capability information to someone borrowing the machine.
func TestBorrowerCannotObserveCockpitVersion(t *testing.T) {
	p, st := withOneMachine(t)
	p.resolve = roles(map[string]string{"u1": "owner", "u2": "user"})
	st.can = `{"system":"mac","models":{"state":"ready"},"workbench":{"state":"ready"}}`
	st.published = "2.0.0"
	who := callOf("v1:identity:user:u2", nil)
	st.running = "1"
	mark, _, err := wait(t, p, who, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range [][2]string{{"2.0.0", "2.0.0"}, {"2.0.0", "2.1.0"}, {"", ""}} {
		st.running, st.published = test[0], test[1]
		var reply map[string][]map[string]any
		payload(t, p, who, "machines", nil, &reply)
		if len(reply["machines"]) != 1 || reply["machines"][0]["uses"] != nil || reply["machines"][0]["version"] != nil {
			t.Fatalf("borrower saw details: %v", reply)
		}
		if now, _, err := wait(t, p, who, ""); err != nil || now != mark {
			t.Fatalf("borrower saw release change: %v", err)
		}
	}
}

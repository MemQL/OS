package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/fleet/queue"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInstanceContract(t *testing.T) {
	p := &provider{}
	if p.IntegrationName() != "fleet" || len(p.Capabilities()) < 8 {
		t.Fatal("missing operations")
	}
	if _, ok := areaVerb(queue.Area("app:fleet/typo")); ok {
		t.Fatal("unknown area")
	}
	if _, ok := areaVerb(queue.Read); !ok {
		t.Fatal("read")
	}
	if _, err := p.actor(context.Background()); err == nil {
		t.Fatal("anonymous became system")
	}
	a, err := p.actor(auth.ContextWithSystemActor(context.Background(), "test"))
	if err != nil || !a.System || a.Account != "self" {
		t.Fatal("system scope")
	}
	if _, err = p.actor(auth.ContextWithUserActor(context.Background(), "user")); err == nil {
		t.Fatal("borrowed session")
	}
	for _, name := range []string{"ask", "collect", "pair", "machines", "pause", "share", "revoke", "settings", "cancel"} {
		if _, ok := operations[name]; !ok {
			t.Fatal(name)
		}
	}
}
func TestMachineRouteRefusesInvalidInputBeforeDatabase(t *testing.T) {
	p := &provider{}
	for _, body := range []string{"", `{"code":"a","code":"b"}`, `{"code":"a","accountId":"foreign"}`, strings.Repeat("a", 70000)} {
		r := httptest.NewRequest("POST", "https://os.test/fleet/v1/pair", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Code < 400 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code)
		}
	}
}

func TestFleetCapabilityMatrix(t *testing.T) {
	data, e := tree.ReadFile("seeds.memql")
	if e != nil {
		t.Fatal(e)
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		parts := strings.Split(line, "\"")
		if len(parts) != 7 {
			t.Fatal("unrecognized seed")
		}
		role, verb, area := parts[1], parts[3], queue.Area(parts[5])
		expected, ok := areaVerb(area)
		if !ok || expected != verb || !(queue.Access{Role: role}).Allows(area) || seen[role+string(area)] {
			t.Fatal("unexpected seed", role, area)
		}
		seen[role+string(area)] = true
	}
	for _, role := range []string{"owner", "developer", "admin", "user", "viewer"} {
		for _, area := range []queue.Area{queue.Read, queue.Machines, queue.Lend, queue.Inference, queue.Manage} {
			if (queue.Access{Role: role}).Allows(area) != seen[role+string(area)] {
				t.Fatal("role and seed disagree", role, area)
			}
		}
	}
	if validateAreas(map[string]queue.Area{"test": "app:fleet/unregistered"}) == nil {
		t.Fatal("boot accepted unknown area")
	}
}
func TestMachineRequestShape(t *testing.T) {
	for _, body := range []string{`{"attempt":1,"Attempt":2}`, `{"tokensIn":1,"tokensin":2}`, `{"attempt":1,"json":{"a":2,"a":3}}`, `{"attempt":1,"machineId":"a"}`, `{"attempt":1}{}`} {
		if requestBody([]byte(body), &answer{}) {
			t.Fatal("invalid machine body accepted")
		}
	}
}

func TestReadAssignmentsUsesSameNamesAsWrite(t *testing.T) {
	s := queue.DefaultSettings()
	s.Models[queue.Small] = []string{"local"}
	raw, e := json.Marshal(publicSettings(s))
	if e != nil || !bytes.Contains(raw, []byte(`"small":["local"]`)) || bytes.Contains(raw, []byte(`"1":`)) {
		t.Fatal("model names")
	}
}

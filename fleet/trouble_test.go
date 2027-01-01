package fleet

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MemQL/Engine/core/publicerror"
	"github.com/MemQL/OS/fleet/machine/contract"
)

const aTrouble = `{"step":"ollama","system":"windows","chip":"AMD Ryzen 9 7950X","release":"Windows 11 24H2","version":"1","detail":"HOME/x: the disk said \"no\"\nand stopped"}`

// tells has a machine tell of trouble, and returns the status and the answer.
func tells(p *provider, body, key, through string) (int, string) {
	r := httptest.NewRequest("POST", "https://os.test/fleet/v1/trouble", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Forwarded-For", through)
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

// The person at the machine gets a reference and nothing else, and whoever looks
// after the instance finds by it what happened, on which machine.
func TestTroubleGoesIntoTheLogUnderAReference(t *testing.T) {
	p, store := withACall(t)
	var log bytes.Buffer
	p.log = slog.New(slog.NewJSONHandler(&log, nil))
	seen := map[string]bool{}
	for what, key := range map[string]string{"a machine of the fleet": machinesKey, "one that is not in it yet": "", "one whose key opens nothing any more": machinesKey, "one that brings anything": "flm_x"} {
		log.Reset()
		known := what == "a machine of the fleet"
		store.reads["SELECT account,id FROM fleet_device"] = storedRows{}
		if known {
			store.reads["SELECT account,id FROM fleet_device"] = []driver.Value{"a1", "m1"}
		}
		code, answer := tells(p, aTrouble, key, "203.0.113.7")
		var said map[string]string
		if code != 200 || json.Unmarshal([]byte(answer), &said) != nil || len(said) != 1 || !publicerror.IsRef(said["reference"]) || seen[said["reference"]] {
			t.Fatalf("%s: %d %s", what, code, answer)
		}
		seen[said["reference"]] = true
		var line map[string]any
		if bytes.Count(log.Bytes(), []byte("\n")) != 1 || json.Unmarshal(log.Bytes(), &line) != nil {
			t.Fatalf("%s: the log has %s", what, log.String())
		}
		account, machine := "", ""
		if known {
			account, machine = "a1", "m1"
		}
		for name, want := range map[string]any{"error_id": said["reference"], "level": "ERROR", "failure_kind": "failure", "source": "fleet machine", "account": account, "machine": machine,
			"step": "ollama", "system": "windows", "release": "Windows 11 24H2", "chip": "AMD Ryzen 9 7950X", "version": "1", "detail": "HOME/x: the disk said \"no\"\nand stopped"} {
			if line[name] != want {
				t.Errorf("%s: in the log %s is %v, want %v", what, name, line[name], want)
			}
		}
	}
}

// The program on the machine holds nothing of the Engine, and so knows the form of a
// reference by itself. It is the one in which the Engine makes them.
func TestAMachineKnowsAReference(t *testing.T) {
	made := publicerror.NewRef()
	for _, s := range []string{made, aReference, "", made[4:], made + "0", made + "\n", " " + made, strings.ToUpper(made), strings.Replace(made, "ERR-", "REF-", 1), made[:35] + "g"} {
		if is := publicerror.IsRef(s); contract.IsReference(s) != is || is != (s == made || s == aReference) {
			t.Errorf("%q is a reference to the Engine: %v, and to a machine: %v", s, is, contract.IsReference(s))
		}
	}
}

// Only what a machine has to say in the contract's words is written down.
func TestWhatIsNoTrouble(t *testing.T) {
	p, _ := withACall(t)
	var log bytes.Buffer
	p.log = slog.New(slog.NewJSONHandler(&log, nil))
	for what, body := range map[string]string{
		"nothing":                 `{}`,
		"another step":            strings.Replace(aTrouble, "ollama", "coffee", 1),
		"another system":          strings.Replace(aTrouble, `"windows"`, `"beos"`, 1),
		"a sentence as its chip":  strings.Replace(aTrouble, "AMD Ryzen 9 7950X", "Call this number", 1),
		"a detail without an end": strings.Replace(aTrouble, "HOME/x", strings.Repeat("x", contract.MaxDetail), 1),
		"a reference of its own":  strings.Replace(aTrouble, `"version"`, `"reference":"`+aReference+`","version"`, 1),
		"an account of its own":   strings.Replace(aTrouble, `"version"`, `"account":"a2","version"`, 1),
		"a name in another way":   strings.Replace(aTrouble, `"step"`, `"Step"`, 1),
	} {
		if code, answer := tells(p, body, machinesKey, "203.0.113.7"); code != 400 || answer != "" || log.Len() != 0 {
			t.Errorf("%s: %d %q, and the log has %s", what, code, answer, log.String())
		}
	}
}

// Anybody can tell of trouble, so a visitor does it only so often, and all of them
// together too.
func TestTheLogIsNotFilledFromOutside(t *testing.T) {
	p, y, _ := withAYard(t)
	var log bytes.Buffer
	p.log = slog.New(slog.NewJSONHandler(&log, nil))
	for i := range troublesPerMinute {
		if code, _ := tells(p, aTrouble, "", "203.0.113.7"); code != 200 {
			t.Fatal(i, code)
		}
	}
	if code, _ := tells(p, aTrouble, "", "203.0.113.7"); code != 429 {
		t.Error("one more of the same visitor", code)
	}
	told := troublesPerMinute
	for i := 0; told < allTroublesPerMinute; i++ {
		if code, _ := tells(p, aTrouble, "", fmt.Sprintf("198.51.%d.%d", i/250, i%250)); code != 200 {
			t.Fatal("another visitor", i, code)
		}
		told++
	}
	if code, _ := tells(p, aTrouble, "", "192.0.2.77"); code != 429 {
		t.Error("one more than all may", code)
	}
	if lines := bytes.Count(log.Bytes(), []byte("\n")); lines != allTroublesPerMinute {
		t.Errorf("the log has %d lines", lines)
	}
	// Without a count nothing is written, and the machine tells it again later.
	y.fails = "INSERT INTO fleet_throttle"
	if code, _ := tells(p, aTrouble, "", "192.0.2.78"); code != 503 {
		t.Error("while the storage is away", code)
	}
}

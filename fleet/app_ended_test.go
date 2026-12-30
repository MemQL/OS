package fleet

import (
	"maps"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/cockpit"
	"github.com/MemQL/OS/fleet/queue"
	"github.com/MemQL/OS/internal/licensetest"
)

// Without the app no machine is added, by whichever way, and whoever types the command reads why.
func TestNoMachineIsAddedWithoutTheApp(t *testing.T) {
	p, _, page := withAYard(t)
	handsOut(p)
	license := licensetest.Names(t)
	mac := studio()
	for _, way := range []string{"pair", "join", "joined", "workstation/check", "workstation/begin", "workstation/request", "workstation/claim"} {
		if code, got := mac.tell(p, way, map[string]any{"proof": digest(mac.secret)}); code != 501 || got != nil {
			t.Error(way, code, got)
		}
	}
	p.media = &workstationRelease{origin: "https://os.example.test"}
	if p.canEnrollWorkstation(t.Context()) {
		t.Error("a workstation may join without the app")
	}
	p.media = nil
	if len(page.asked) != 0 {
		t.Error("somebody was asked", page.asked)
	}
	handler, err := p.handOut("https://os.example.test", []byte("a program"))
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "https://os.example.test"+path, nil))
		return w
	}
	if w := get(cockpit.Path); !strings.Contains(w.Body.String(), noFleet) || strings.Contains(w.Body.String(), "origin=") {
		t.Error("the command is handed out")
	}
	if w := get(cockpit.Path + "/program"); w.Code != 404 {
		t.Error("the program is handed out", w.Code)
	}

	license.Undecided()
	if w := get(cockpit.Path + "/program"); w.Code != 200 {
		t.Error("while nothing is decided", w.Code)
	}
	license.Change("fleet")
	if code, _ := mac.tell(p, "join", map[string]any{"proof": digest(mac.secret)}); code != 200 || len(page.asked) != 1 {
		t.Error("with the app", code, page.asked)
	}
}

// While nothing is decided a machine goes on working for whoever it was, and so a job costs it no
// try. Without the app nobody has a right to one.
func TestAMachineGoesOnWhileNothingIsDecided(t *testing.T) {
	p, _ := byPlace(t, "fleet/see", "fleet/add")
	who := queue.Actor{Account: "self", Person: discoverytest.Person}
	grants := func() map[queue.Area]bool {
		access, err := p.authority(t.Context(), who)
		if err != nil {
			t.Fatal(err)
		}
		return access.PersonGrants
	}
	before := grants()
	if !before[queue.Machines] || before[queue.Lend] {
		t.Fatal("before there is a license", before)
	}
	license := licensetest.Names(t, "fleet")
	license.Undecided()
	if now := grants(); !maps.Equal(now, before) {
		t.Errorf("while nothing is decided they have %v, and had %v", now, before)
	}
	license.Change()
	for area, has := range grants() {
		if has {
			t.Error("without the app they have", area)
		}
	}
}

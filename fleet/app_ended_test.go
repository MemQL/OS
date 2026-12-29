package fleet

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MemQL/OS/fleet/cockpit"
	"github.com/MemQL/OS/internal/licensetest"
)

// Without the app no machine is added, by whichever way, and whoever types the command reads why.
func TestNoMachineIsAddedWithoutTheApp(t *testing.T) {
	p, _, page := withAYard(t)
	handsOut(p)
	license := licensetest.Names(t)
	mac := studio()
	for _, way := range []string{"pair", "join", "joined"} {
		if code, got := mac.tell(p, way, map[string]any{"proof": digest(mac.secret)}); code != 501 || got != nil {
			t.Error(way, code, got)
		}
	}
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

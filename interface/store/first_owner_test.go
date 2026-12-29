package store

import (
	"encoding/json"
	"testing"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/interface/view"
)

func TestFirstOwnerPage(t *testing.T) {
	for _, mode := range []string{"", "invitation"} {
		t.Setenv("MEMQL_IDENTITY_FIRST_OWNER", mode)
		_, h := shellOf(t, nil)
		config := ask(t, h, "GET", "/_interface/settings.json", nil)
		var settings struct{ FirstOwner bool }
		if json.Unmarshal(config.body, &settings) != nil || settings.FirstOwner != (mode != "") {
			t.Fatal("setup mode mismatch")
		}
		page := ask(t, h, "GET", "/identity/setup", nil)
		answering := ask(t, h, "GET", "/_interface/view?screen=identity/first-owner", nil)
		if mode == "" {
			if answering.status == 200 || page.status == 200 {
				t.Fatal("setup unexpectedly enabled")
			}
			continue
		}
		var v view.View
		if page.status != 200 || page.header.Get("Referrer-Policy") != "no-referrer" || answering.status != 200 || json.Unmarshal(answering.body, &v) != nil || v.Screen != "identity/first-owner" || !v.Contents.BeforeSignIn || v.Look.ID != "quiet" || v.Brand.Name != "MemQL" {
			t.Fatal("expected generated first-owner screen")
		}
	}
}

func TestGeneratedOwnershipScreens(t *testing.T) {
	for _, mode := range []string{"", "invitation"} {
		t.Setenv("MEMQL_IDENTITY_FIRST_OWNER", mode)
		_, h := shellOf(t, nil)
		for screen, before := range map[string]bool{"identity/ownership": false, "identity/accept-owner": true} {
			response := ask(t, h, "GET", "/_interface/view?screen="+screen, nil)
			if mode == "" {
				if response.status == 200 {
					t.Fatalf("%s enabled without invitations", screen)
				}
				continue
			}
			var v view.View
			if response.status != 200 || json.Unmarshal(response.body, &v) != nil || v.Screen != screen || v.Contents.BeforeSignIn != before || v.Look.ID != "quiet" || v.Brand.Name != "MemQL" {
				t.Fatalf("missing generated screen %s", screen)
			}
		}
	}
}

// The pages about who has the instance have an address of their own where one person owns it.
func TestTheTeamsPages(t *testing.T) {
	_, h := shellOf(t, nil)
	want := 200
	if discovery.ByPlace(func() bool { return true }, func() bool { return false }) {
		want = 404
	}
	for _, path := range teamPaths {
		if got := ask(t, h, "GET", path, nil).status; got != want {
			t.Errorf("%s answers %d, want %d", path, got, want)
		}
	}
}

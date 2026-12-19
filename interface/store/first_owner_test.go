package store

import (
	"encoding/json"
	"github.com/MemQL/OS/interface/view"
	"testing"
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

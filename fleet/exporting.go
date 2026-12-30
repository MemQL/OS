package fleet

import "github.com/MemQL/OS/internal/exporting"

func init() {
	exporting.Register("fleet", exporting.Answer{
		Tables: map[string]exporting.Line{
			"fleet_account": {
				Account: "account",
				In:      []string{"account", "settings"},
				Left:    map[string]string{"next_ticket": "a counter", "revision": "a counter"},
				Whole:   map[string]string{"settings": "what the organization chose for its computers"},
			},
			"fleet_ws_profile": {
				Account: "account",
				In:      []string{"account", "id", "payload"},
				Left:    map[string]string{"revision": "the revision is already part of the profile"},
				Whole:   map[string]string{"payload": "the organization's workstation settings, which hold no credentials"},
			},
			"fleet_workstation": {Out: "one person's computer, enrollment and backup checks", Personal: true},
			"fleet_ws_download": {Out: "temporary downloads for one person's computer", Personal: true},
			"fleet_ws_rebuild":  {Out: "one person's requests to replace a computer", Personal: true},
			"fleet_ws_counter":  {Out: "a counter shared by all accounts"},
			"fleet_call":        {Out: "what one person asked, and what a computer answered", Personal: true},
			"fleet_cockpit":     {Out: "whether this version comes with MemQL Cockpit"},
			"fleet_device":      {Out: "one person's computer, and the mark of its key", Personal: true},
			"fleet_expected":    {Out: "a computer that one person is about to add", Personal: true},
			"fleet_invite":      {Out: "a code of one person, for some minutes", Personal: true},
			"fleet_machine":     {Out: "one person's computer", Personal: true},
			"fleet_presence":    {Out: "when one person's computer was last there", Personal: true},
			"fleet_throttle":    {Out: "tries by an address of the network, for a minute"},
		},
	})
}

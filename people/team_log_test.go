package people

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Each entry of the log is read in words. A Manager reads no address of the Owner's and not from
// where anybody came.
func TestTheLogIsInWords(t *testing.T) {
	withSales(t)
	names := map[string]string{"olive": "Olive", "max": "Max", "tim": "Tim", "vi": "Vi"}
	owners := map[string]bool{"olive": true, "olive@example.test": true, "olive@old.example.test": true}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for name, c := range map[string]struct {
		payload            string
		by, about          any
		says               string
		details            []string
		toOwner, toManager string // the address
	}{
		"a sign-in of the Owner": {`{"action":"session_created","actorUserId":"v1:identity:user:olive","actorEmail":"Olive@example.test","targetType":"session","targetId":"s1","sourceIP":"192.0.2.1"}`,
			named{"olive", "Olive"}, nil, "Signed in", []string{}, "Olive@example.test", ""},
		"a sign-in of a member": {`{"action":"session_created","actorUserId":"v1:identity:user:tim","actorEmail":"tim@example.test","sourceIP":"192.0.2.1"}`,
			named{"tim", "Tim"}, nil, "Signed in", []string{}, "tim@example.test", "tim@example.test"},
		"somebody else's entry with an address that was the Owner's": {`{"action":"user_invitation_issued","actorUserId":"max","targetEmail":"olive@old.example.test"}`,
			named{"max", "Max"}, nil, "Invited somebody", []string{}, "olive@old.example.test", ""},
		"an invitation": {`{"action":"user_invitation_issued","actorUserId":"olive","targetEmail":"ana@example.test","detail":{"roles":[{"roleId":"r1","name":"Guides"}],"expiresAt":"2026-01-09T03:04:05Z"}}`,
			named{"olive", "Olive"}, nil, "Invited somebody", []string{"Roles: Guides", "Until: 9 January 2026"}, "ana@example.test", "ana@example.test"},
		"a removal": {`{"action":"person_removed","actorUserId":"olive","detail":{"userId":"max","place":"manager","roles":[],"permissions":["commerce/sales"],"broughtIn":["tim","vi"],"kept":["vi"],"sessions":2}}`,
			named{"olive", "Olive"}, named{"max", "Max"}, "Took somebody off the team", []string{"Beside the roles: See the sales (commerce)", "Whom they brought in: Tim, Vi", "Kept: Vi"}, "", ""},
		"a role": {`{"action":"team_role_changed","actorUserId":"max","targetType":"permissionSet","targetId":"r1","detail":{"name":"Guides","oldName":"Hosts","given":["settings/automations"],"people":[{"userId":"tim","gained":["settings/automations"]}],"assistant":"Example"}}`,
			named{"max", "Max"}, nil, "Changed a role", []string{"Role: Guides", "Was called: Hosts", "Given: See the automations (Settings)", "People who have it: Tim", "Agent provider: Example"}, "", ""},
		"a download": {`{"action":"app_records_downloaded","actorUserId":"olive","detail":{"app":"Deployables, Pipelines"}}`,
			named{"olive", "Olive"}, nil, "Began to download the records of an app", []string{"App: Deployables, Pipelines"}, "", ""},
		"the program": {`{"action":"person_erased","actorUserId":"","targetType":"user","targetId":"v1:identity:user:tim","detail":{"userId":"tim"}}`,
			nil, named{"tim", "Tim"}, "The data of somebody was erased", []string{}, "", ""},
	} {
		one := entry{ID: "a1", At: at}
		if err := json.Unmarshal([]byte(c.payload), &one); err != nil {
			t.Fatal(name, err)
		}
		for who, to := range map[string]reader{"the Owner": {owner: true, signedIn: true}, "their agent provider": {owner: true}, "a Manager": {signedIn: true, owners: owners}, "a Manager's agent provider": {owners: owners}} {
			want := map[string]any{"id": "a1", "at": "2026-01-02T03:04:05Z", "by": c.by, "about": c.about, "says": c.says, "details": c.details, "address": c.toManager, "from": "", "role": ""}
			if name == "a role" {
				want["role"] = "Guides"
			}
			if to.owner {
				want["address"] = c.toOwner
			}
			if who == "the Owner" {
				want["from"] = one.SourceIP
			}
			if got := one.shown(to, names); !reflect.DeepEqual(got, want) {
				t.Errorf("%s, to %s:\ngot  %v\nwant %v", name, who, got, want)
			}
		}
	}
	// Words, no codes.
	for action, is := range inTheLog {
		if is.says == "" || strings.Contains(is.says, "_") || is.alone != (strings.HasPrefix(action, "recovery_key_") || action == "ownership_invite") {
			t.Errorf("%s says %q, to the Owner alone: %t", action, is.says, is.alone)
		}
	}
	if tim := (entry{Action: "person_removed", ActorUserID: "olive", Detail: map[string]any{"userId": "tim", "broughtIn": []any{"vi"}}}).people(); !slices.Equal(tim, []string{"olive", "tim", "vi"}) {
		t.Errorf("an entry names %v", tim)
	}
}

// A page ends with an entry, and the next one begins behind it. Its marker names nobody.
func TestTheLogComesInPages(t *testing.T) {
	var entries []entry
	for i := range entriesOfAPage + 1 {
		entries = append(entries, entry{ID: fmt.Sprintf("a%02d", i), At: time.Date(2026, 1, 2, 3, 4, 60-i, 0, time.UTC), Action: "session_created", ActorUserID: "tim", ActorEmail: "tim@example.test"})
	}
	names := map[string]string{"tim": "Tim"}
	page, err := logPage(entries, reader{owner: true}, names)
	if err != nil || len(page["entries"].([]json.RawMessage)) != entriesOfAPage {
		t.Fatalf("a page has %d entries, %v", len(page["entries"].([]json.RawMessage)), err)
	}
	if after, err := pageAfter(map[string]any{"after": page["next"]}); err != nil || !slices.Equal(after, []string{"2026-01-02T03:04:11Z", "a49"}) {
		t.Errorf("the next page is after %q, %v", after, err)
	}
	if page, _ := logPage(entries[1:], reader{owner: true}, names); page["next"] != nil {
		t.Errorf("there is a page after the last one: %v", page["next"])
	}
	for i := range entries {
		entries[i].Detail = map[string]any{"name": strings.Repeat("x", 10_000)}
		entries[i].Action = "team_role_created"
	}
	page, _ = logPage(entries, reader{owner: true}, names)
	if data, _ := json.Marshal(page); len(data) >= doorTakes || page["next"] == nil {
		t.Errorf("a page of long entries has %d bytes, and the next one is %v", len(data), page["next"])
	}
}

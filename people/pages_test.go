package people

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// doorTakes is how many bytes of rows the door for assistants gives on at most. It
// cuts off what is over, and has no next page for that.
const doorTakes = 100_000

// pageOf are the ids of the rows of one page, and the marker of the next one.
func pageOf(t *testing.T, s setting, p *provider, method, after string) (ids []string, next string) {
	t.Helper()
	args := map[string]any{}
	if after != "" {
		args["after"] = after
	}
	var got map[string]any
	if err := answer(t, s.assistant(), p, method, args, &got); err != nil {
		t.Fatal(method, after, err)
	}
	if data, _ := json.Marshal(got); len(data) >= doorTakes {
		t.Errorf("a page of %s has %d bytes", method, len(data))
	}
	next, _ = got["next"].(string)
	for name, rows := range got {
		if name == "next" {
			continue
		}
		for _, row := range rows.([]any) {
			ids = append(ids, row.(map[string]any)["id"].(string))
		}
	}
	return ids, next
}

// pages are all of them, one after the other.
func pages(t *testing.T, s setting, p *provider, method string) (all [][]string) {
	t.Helper()
	ids, next := pageOf(t, s, p, method, "")
	for all = append(all, ids); next != ""; all = append(all, ids) {
		if len(all) > 50 {
			t.Fatalf("%s goes on without an end", method)
		}
		ids, next = pageOf(t, s, p, method, next)
	}
	return all
}

// Each list that can grow comes in pages which hold everybody once, and which the door
// for assistants does not have to cut.
func TestALongListComesInPages(t *testing.T) { discoverytest.BothWays(t, testALongListComesInPages) }

func testALongListComesInPages(t *testing.T) {
	s := inCompany(auth.RoleOwner)
	rows := crowd(170)
	for i := range 230 {
		id := fmt.Sprintf("g%03d", i)
		rows = append(rows, group("self", id, "Group "+id), invited("self", fmt.Sprintf("i%03d", i), "viewer", "viewer", id))
	}
	// Many are in some of the groups, so that fewer of those fit into one page.
	for n := range 40 {
		id := fmt.Sprintf("b%03d-%s", n, strings.Repeat("x", 160))
		rows = append(rows, somebody(id, "B "+id, "user"), placed("self", "acct-self", id, "member"))
		for i := range 14 {
			rows = append(rows, placed("self", fmt.Sprintf("g%03d", i), id, ""))
		}
	}
	p, _ := company(t, s, rows...)
	for method, c := range map[string]struct{ all, pages int }{"list": {210 + 9, 2}, "groups": {230 + 3, 3}, "invitations": {230, 2}} {
		got := pages(t, s, p, method)
		ids := slices.Concat(got...)
		if once := len(slices.Compact(slices.Sorted(slices.Values(ids)))); len(ids) != c.all || once != c.all || len(got) != c.pages {
			t.Errorf("%s has %d pages with %d rows, %d of them once, want %d pages with %d", method, len(got), len(ids), once, c.pages, c.all)
		}
		for _, ids := range got {
			if len(ids) > 200 {
				t.Errorf("a page of %s has %d rows", method, len(ids))
			}
		}
	}
	// One that ends exactly with a page has no empty one after it.
	p, _ = company(t, s, crowd(200-9)...)
	if got := pages(t, s, p, "list"); len(got) != 1 || len(got[0]) != 200 {
		t.Errorf("200 people come in %d pages", len(got))
	}
}

// Whoever joins or leaves while somebody reads page after page changes nothing for the
// others: each of them is there once, also when the one a page ended with is gone.
func TestPagesHoldWhilePeopleComeAndGo(t *testing.T) {
	discoverytest.BothWays(t, testPagesHoldWhilePeopleComeAndGo)
}

func testPagesHoldWhilePeopleComeAndGo(t *testing.T) {
	s := inCompany(auth.RoleOwner)
	p, _ := company(t, s, crowd(300)...)
	first, next := pageOf(t, s, p, "list", "")
	if says, err := base64.RawURLEncoding.DecodeString(next); err != nil || strings.Contains(strings.ToLower(string(says)), "a a00") || strings.Contains(string(says), "@") {
		t.Errorf("the marker says %q, %v", says, err)
	}
	last := first[len(first)-1]
	gone := placed("self", "acct-self", last, "member")
	gone.Fields["status"] = "removed"
	// Somebody whose name comes first of all, and another in the middle of the next page.
	more := append(crowd(300), gone, somebody("new", "A", "user"), placed("self", "acct-self", "new", "member"),
		somebody("later", "A a00250 too", "user"), placed("self", "acct-self", "later", "member"))
	p, _ = company(t, s, more...)
	second, next := pageOf(t, s, p, "list", next)
	if next != "" {
		t.Errorf("there is a page after the second one")
	}
	all := slices.Concat(first, second)
	want := 300 + 9 + 1 // all who were there, and the one who came into the second page
	if once := len(slices.Compact(slices.Sorted(slices.Values(all)))); len(all) != want || once != want || !slices.Contains(second, "later") || slices.Contains(second, last) {
		t.Errorf("the pages have %d rows, %d of them once, want %d", len(all), once, want)
	}
}

// Two of one name, or of one address, always stand in the same order.
func TestRowsOfOneNameKeepTheirOrder(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inClient("admin")
	var rows []discoverytest.Row
	for _, id := range []string{"z1", "z3", "z2"} {
		row := invited(client, id, "viewer", "viewer", "acct-"+client)
		row.Fields["inviteeEmail"] = "same@example.test"
		rows = append(rows, row, somebody(id, "Same", "viewer"), placed(client, "acct-"+client, id, "viewer"))
	}
	p, _ := company(t, s, rows...)
	for range 5 {
		if ids, _ := pageOf(t, s, p, "invitations", ""); !slices.Equal(ids, []string{"z1", "z2", "z3"}) {
			t.Fatalf("the invitations are %q", ids)
		}
		if ids, _ := pageOf(t, s, p, "list", ""); !slices.Equal(ids[len(ids)-3:], []string{"z1", "z2", "z3"}) {
			t.Fatalf("the people are %q", ids)
		}
	}
}

// A marker that no page gave is refused, and so is any other input of a list. None of
// it is taken for a list that has ended.
func TestAListRefusesWhatIsNoMarker(t *testing.T) {
	s := inCompany(auth.RoleOwner)
	p, asked := company(t, s)
	code := func(text string) string { return base64.RawURLEncoding.EncodeToString([]byte(text)) }
	for _, after := range []any{"", "2", "%%", code("no list"), code(`["a"]`), code(`["a","b","c","d"]`), code(`{"a":"b"}`), code("null"), 7, nil, []any{"a"}} {
		for _, method := range []string{"list", "groups", "invitations"} {
			if err := answer(t, s.assistant(), p, method, map[string]any{"after": after}, new(any)); refusedAs(err) != "invalid" {
				t.Errorf("%s after %v: %v", method, after, err)
			}
		}
	}
	for method := range reads {
		if err := answer(t, s.assistant(), p, method, map[string]any{"accountId": client}, new(any)); refusedAs(err) != "invalid" {
			t.Errorf("%s with an account: %v", method, err)
		}
	}
	if err := answer(t, s.assistant(), p, "roles", map[string]any{"after": code(`["","a","b"]`)}, new(any)); refusedAs(err) != "invalid" {
		t.Errorf("the roles after one: %v", err)
	}
	if made := changesAsked(*asked); len(made) != 0 {
		t.Errorf("the Engine was asked %q", made)
	}
}

// The catalogue says how to get the next page, for the lists that have one.
func TestTheNextPageIsOffered(t *testing.T) {
	for _, m := range discovery.Marks() {
		if m.App != "people" || m.Offered.Read == nil {
			continue
		}
		next, after := "next", "after"
		if m.Operation == "peopleRoles" || m.Operation == "teamPermissions" || m.Intent != "list" {
			next, after = "", ""
		}
		if m.Offered.Read.Next != next || m.Offered.Read.After != after {
			t.Errorf("%s goes on with %q after %q", m.Operation, m.Offered.Read.Next, m.Offered.Read.After)
		}
	}
	s := inCompany(auth.RoleOwner)
	p, _ := company(t, s, crowd(250)...)
	ctx := s.assistant()
	rows, err := p.ask(ctx, "builtin peopleList()")
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	next, _ := rows[0]["next"].(string)
	if again, err := p.ask(ctx, fmt.Sprintf("builtin peopleList(after: %q)", next)); err != nil || len(again) != 1 || again[0]["next"] != nil {
		t.Errorf("the page after %q is %v, %v", next, again, err)
	}
}

package discovery

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// letters is an app that is there for one test: a list for whoever has its permission see, and
// two changes with a permission each, of which send opens two rights.
func letters(t *testing.T) {
	t.Helper()
	right := func(verb, part string) auth.VerbResource {
		return auth.VerbResource{Verb: verb, Resource: "app:letters" + part}
	}
	permission := func(id, needs string, opens ...auth.VerbResource) auth.Permission {
		return auth.Permission{ID: id, Says: id, For: auth.ForTeam, Money: auth.NotMoney, Needs: needs, Opens: opens}
	}
	auth.RegisterPermissions("letters", auth.Own, permission("see", "", right("read", "")), permission("write", "see", right("execute", "/write")),
		permission("send", "see", right("execute", "/send"), right("execute", "/stamp")))
	t.Cleanup(func() { auth.UnregisterPermissions("letters") })
	change := func(name, part string) string {
		return fmt.Sprintf(`
@actor
@requiresCapability("execute", "app:letters/%s")
mutation letter %s {
  args {
    letterId string!
    title    string!
  }
  insert {
    accept { title }
    stamp {
      id: args.letterId
      writerId: actor.userId
    }
  }
}
`, part, name)
	}
	seed := func(verb, resource string) string {
		return fmt.Sprintf("seed capability cap-owner-%s { roleSlug: \"owner\"  verb: %q  resourceType: %q  predefined: true }\n",
			strings.NewReplacer(":", "-", "/", "-").Replace(verb+"-"+resource), verb, resource)
	}
	dsl.RegisterTree("letters", fstest.MapFS{
		"memql.toml":      {Data: []byte("memql = \"1.0\"\nedition = \"2026\"\n")},
		"concepts.memql":  {Data: []byte("@rowAuthz(owner=\"writerId\")\nconcept letter {\n  title string!\n  writerId string!\n}\n")},
		"shapes.memql":    {Data: []byte("@row\nshape letter letterFull {\n  row.id\n  title\n}\n")},
		"queries.memql":   {Data: []byte("@requiresCapability(\"read\", \"app:letters\")\nquery letter lettersAll {\n  shape letterFull\n}\n")},
		"seeds.memql":     {Data: []byte(seed("read", "app:letters") + seed("execute", "app:letters/write") + seed("execute", "app:letters/send"))},
		"mutations.memql": {Data: []byte(change("writeLetter", "write") + change("sendLetter", "send"))},
	})
	t.Cleanup(func() { dsl.UnregisterTree("letters") })
	before, known := maps.Clone(apps), slices.Clone(order)
	t.Cleanup(func() { apps, order = before, known })
	binding := func(channel, operation, intent string, inputs map[string]string) Binding {
		return Binding{Channel: channel, Operation: operation, Subject: "letter", Intent: intent, Effect: intent, Shape: "one", Outputs: []string{"id"}, Inputs: inputs}
	}
	inputs := map[string]string{"letterId": Generated, "title": Person}
	Register(App{ID: "letters", Domain: "letters", Name: "Letters", Purpose: "Letters.", Resource: "app:letters", Tasks: []Binding{
		binding("query", "lettersAll", "list", nil), binding("mutation", "writeLetter", "write", inputs), binding("mutation", "sendLetter", "send", inputs)}})
}

// holding answers a question about a right as an account does in which these are held.
type holding []string

func (h holding) OrganizationCapable(_ context.Context, account, verb, resource string) bool {
	return account == "self" && slices.Contains(h, verb+" "+resource)
}

// A permission is held where every right that it opens is, in the account that was asked about.
func TestAPermissionIsAllItOpens(t *testing.T) {
	letters(t)
	for _, c := range []struct {
		what                string
		held                holding
		account, permission string
		want                bool
	}{
		{"with its one right", holding{"execute app:letters/write"}, "self", "letters/write", true},
		{"with both rights", holding{"execute app:letters/send", "execute app:letters/stamp"}, "self", "letters/send", true},
		{"with the first right alone", holding{"execute app:letters/send"}, "self", "letters/send", false},
		{"with the second right alone", holding{"execute app:letters/stamp"}, "self", "letters/send", false},
		{"with the right of another", holding{"read app:letters"}, "self", "letters/write", false},
		{"with the resource under another verb", holding{"execute app:letters"}, "self", "letters/see", false},
		{"in another account", holding{"execute app:letters/write"}, "client", "letters/write", false},
		{"one that the app does not have", holding{"execute app:letters/burn"}, "self", "letters/burn", false},
		{"of an app that there is not", holding{"read app:nothing"}, "self", "nothing/see", false},
		{"an app and no permission", holding{"read app:letters"}, "self", "letters", false},
		{"no name", holding{"read app:letters"}, "self", "", false},
	} {
		if got := Permitted(t.Context(), c.held, c.account, c.permission); got != c.want {
			t.Errorf("%s: %v", c.what, got)
		}
	}
	if Permitted(t.Context(), nil, "self", "letters/see") {
		t.Error("nobody to ask, and it is held")
	}
}

// One of the two answers is asked for, and the other is not: it may read what is not there.
func TestOneOfTheTwoAnswersIsAsked(t *testing.T) {
	for _, places := range []bool{false, true} {
		undo := auth.SetPlacesDecide(places)
		for _, yes := range []bool{false, true} {
			asked := ""
			got := ByPlace(func() bool { asked += "old"; return yes }, func() bool { asked += "now"; return yes })
			if want := map[bool]string{false: "old", true: "now"}[places]; got != yes || asked != want {
				t.Errorf("places decide: %v. Asked %q, which said %v, and answered %v", places, asked, yes, got)
			}
		}
		if NeedsDataRight() == places {
			t.Errorf("places decide: %v, and the right to data is asked for: %v", places, NeedsDataRight())
		}
		undo()
	}
}

// Nobody helps run the instance where places decide: in its own organization a Manager has the
// say that their permissions give them. No other account is more open than before.
func TestWithPlacesNobodyIsAHelper(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleManager, auth.RoleMember, ""} {
		if HelpsRunInstance(role, "v1:accounts:account:self") {
			t.Errorf("%q has no say in the instance's own organization", role)
		}
	}
	for _, account := range []string{"client", ""} {
		if !HelpsRunInstance(auth.RoleOwner, account) || !HelpsRunInstance(auth.RoleManager, account) {
			t.Errorf("the Owner or a Manager has a say in %q", account)
		}
	}
	for role, want := range map[auth.Role]bool{auth.RoleOwner: true, auth.RoleManager: false, auth.RoleMember: false} {
		ctx := auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: thePerson, Role: role})
		if InstanceOwnerIn(ctx, "self", thePerson) != want || InstanceOwnerIn(ctx, "client", thePerson) {
			t.Errorf("%q as the one who owns the instance", role)
		}
	}
}

// theSwitch is a reading of whether places decide, or of somebody's place itself, which tells the
// same.
var theSwitch = regexp.MustCompile(`\b(PlacesDecide|PlacesEnv|PlaceOnCall|NamesAPlace|PlaceOf|StoredRole|InstalledStandingSource|RoleManager|RoleMember)\b|MEMQL_PLACES`)

// Whether places decide is read in ByPlace and nowhere else in the apps, so that it can be found
// and taken out. Package discoverytest is for tests, and puts back what it finds.
func TestOnePlaceReadsTheSwitch(t *testing.T) {
	var found []string
	read := 0
	err := filepath.WalkDir("..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name := entry.Name(); entry.IsDir() {
			if name == "node_modules" || name == "discoverytest" || path != ".." && strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		read++
		for range theSwitch.FindAll(source, -1) {
			found = append(found, filepath.ToSlash(path))
		}
		return nil
	})
	if err != nil || read < 100 {
		t.Fatalf("%d files read: %v", read, err)
	}
	if want := []string{"../discovery/permission.go"}; !slices.Equal(found, want) {
		t.Errorf("the switch is read in %q, want %q: ask ByPlace", found, want)
	}
}

// What somebody is offered on a page goes by what is ticked for them, and so does the revision
// that a page keeps it under.
func TestAnOfferGoesByTheTicks(t *testing.T) {
	letters(t)
	t.Cleanup(auth.SetPlacesDecide(true))
	person := func(id string) discoverytest.Row {
		return discoverytest.Row{Kind: "v1:identity:user", ID: id, Fields: map[string]any{"role": "viewer", "active": true, "displayName": id, "primaryEmail": id + "@example.test"}}
	}
	tick := func(id, permission string) discoverytest.Row {
		return discoverytest.Row{Kind: "v1:rbac:tick", ID: id + "-" + strings.ReplaceAll(permission, "/", "-"), Fields: map[string]any{"userId": id, "permission": permission, "active": true}}
	}
	asks := func(t *testing.T, id string, rows ...discoverytest.Row) (offer []string, answer Answer) {
		t.Helper()
		e := discoverytest.Instance(t, auth.RoleOwner, false, "", append([]discoverytest.Row{person("writes"), person("sends")}, rows...)...)
		answer, err := Read(discoverytest.CallOf(id, auth.RoleMember, "self", nil), e, "appForMe", map[string]any{"app": "letters"})
		if err != nil {
			t.Fatal(id, err)
		}
		for _, task := range answer.App.Tasks {
			offer = append(offer, task.Intent)
		}
		return offer, answer
	}
	rows := []discoverytest.Row{tick("writes", "letters/see"), tick("writes", "letters/write"), tick("sends", "letters/see"), tick("sends", "letters/send")}
	writes, theirs := asks(t, "writes", rows...)
	sends, others := asks(t, "sends", rows...)
	if !slices.Equal(writes, []string{"list", "write"}) || !slices.Equal(sends, []string{"list", "send"}) {
		t.Errorf("who may write is offered %q, and who may send %q", writes, sends)
	}
	if theirs.Revision == others.Revision || theirs.Scope == others.Scope {
		t.Error("the two have one revision or one scope")
	}
	if _, again := asks(t, "writes", rows...); again.Revision != theirs.Revision || again.Scope != theirs.Scope {
		t.Error("the same offer has another revision")
	}
	rows[1].Fields["active"] = false
	left, after := asks(t, "writes", rows...)
	if !slices.Equal(left, []string{"list"}) {
		t.Errorf("without the tick they are offered %q", left)
	}
	if after.Revision == theirs.Revision || after.Scope == theirs.Scope {
		t.Error("the offer without the tick is kept under what the one with it was")
	}
}

// Where places decide the report of what no app offers is the Owner's and the Manager's.
func TestTheReportOfGapsIsTheOwnersAndTheManagers(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	for _, c := range []struct {
		fields map[string]any
		role   auth.Role
		want   bool
	}{
		{map[string]any{"role": "owner"}, auth.RoleOwner, true},
		{map[string]any{"role": "developer", "place": "manager"}, auth.RoleManager, true},
		{map[string]any{"role": "developer"}, auth.RoleMember, false},
	} {
		c.fields["active"], c.fields["displayName"], c.fields["primaryEmail"] = true, "A Person", "person@example.test"
		e := discoverytest.Instance(t, auth.RoleOwner, false, "", discoverytest.Row{Kind: "v1:identity:user", ID: discoverytest.Person, Fields: c.fields})
		if answer, err := Read(discoverytest.CallIn(c.role, "self", nil), e, "appDiscoveryGaps", nil); (err == nil) != c.want || c.want == (len(answer.Gaps) == 0) {
			t.Errorf("%v: %d gaps, %v", c.fields, len(answer.Gaps), err)
		}
	}
}

// What the instance writes for somebody has its rights and their name.
func TestTheInstanceWritesInSomebodysName(t *testing.T) {
	discoverytest.BothWays(t, testTheInstanceWritesInSomebodysName)
}

func testTheInstanceWritesInSomebodysName(t *testing.T) {
	asked := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), map[string]any{"sub": "member-1", "email": "member@example.test", "role": "viewer"}), &auth.AccessContext{UserId: "member-1", Role: auth.RoleMember})
	for what, c := range map[string]struct {
		ctx context.Context
		by  string
	}{"a person": {asked, "member@example.test"}, "nobody": {context.Background(), "system:test"}} {
		ctx, err := InstanceFor(c.ctx, "system:test")
		if err != nil {
			t.Fatal(err)
		}
		ac, _ := auth.AccessFromContext(ctx)
		if ac == nil || !ac.Synthetic || !ac.Unranked || ac.UserId != "system:test" || ac.Role != auth.RoleOwner || auth.ActorFromContext(ctx) != c.by {
			t.Errorf("for %s: the rights of %+v, on record for %q", what, ac, auth.ActorFromContext(ctx))
		}
	}
	if _, err := InstanceFor(asked, "member-2"); err == nil {
		t.Error("the instance goes by a person's name")
	}
}

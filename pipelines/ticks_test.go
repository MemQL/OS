package pipelines_test

// ticks_test.go -- repositories where places decide: whoever is ticked for "Connect a
// repository" does everything with every one of them, with a connection of their own, and
// whoever added one has nothing by that. The other tests of the package ask where places
// don't decide.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/pipelines"
)

const (
	aPackage    = "v1:deployables:package"
	aCredential = "v1:pipelines:sourceCredential"
)

// ofTheTeam is an instance with a repository that somebody added who connects repositories,
// and one that somebody added who no longer does. asked hears what GitHub is asked, and with
// which token.
func ofTheTeam(t *testing.T, status string, automatic bool, asked *[]string, more ...discoverytest.Row) (*memql.MemQLEngine, *pipelines.Sources) {
	t.Helper()
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	token := sampleRepositories(t, func(what string) {
		if strings.Contains(what, "/") {
			*asked = append(*asked, what)
		}
	})
	source := func(id, adder, credential string) discoverytest.Row {
		return discoverytest.Row{Kind: aPackage, ID: id, Fields: map[string]any{
			"accountId": "v1:accounts:account:self", "name": id, "sourceKind": "repo", "repoUrl": "https://github.com/example/" + id, "repoRef": "main",
			"credentialId": credential, "autoDeploy": automatic, "status": status, "ownerUserId": "v1:identity:user:" + adder}}
	}
	e := discoverytest.Instance(t, auth.RoleOwner, false, "", slices.Concat(
		discoverytest.OnTheTeam("adder", auth.PlaceMember, "pipelines/see", "pipelines/connect"),
		discoverytest.OnTheTeam("connects", auth.PlaceMember, "pipelines/see", "pipelines/connect"),
		discoverytest.OnTheTeam("manages", auth.PlaceManager),
		discoverytest.OnTheTeam("former", auth.PlaceMember, "pipelines/see", "deployables/see", "deployables/build"),
		[]discoverytest.Row{token("theirs", "v1:identity:user:adder"), token("mine", "v1:identity:user:connects"), token("managers", "v1:identity:user:manages"), token("formers", "v1:identity:user:former"),
			source("shop", "adder", aCredential+":theirs"), source("left", "former", "")}, more)...)
	return e, sourcesOf(t, e)
}

func reviewed(t *testing.T, e *memql.MemQLEngine, id, person string) (tracking, connection pipelines.SourceTracking) {
	t.Helper()
	found, err := e.Execute(discoverytest.CallIn(auth.RoleOwner, "self", nil), `query packageById(packageId="`+aPackage+`:`+id+`")`)
	if err != nil {
		t.Fatal(err)
	}
	row := memql.MaterializeRows(found.OutputPayload())[0]
	tracking, _ = pipelines.ReviewSourceTracking(t.Context(), row, person)
	connection, _ = pipelines.ReviewSourceConnection(t.Context(), row, person)
	return tracking, connection
}

// Whoever connects repositories checks, archives and restores one that somebody else added,
// and turns its automatic builds on and off. Whoever added one and has the permission no
// longer does none of it.
func TestWhoeverConnectsRepositoriesLooksAfterEachOfThem(t *testing.T) {
	for _, c := range []struct {
		who  string
		role auth.Role
		id   string
		may  bool
	}{{"connects", auth.RoleMember, "shop", true}, {"connects", auth.RoleMember, "left", true}, {"manages", auth.RoleManager, "shop", true}, {"former", auth.RoleMember, "left", false}, {"former", auth.RoleMember, "shop", false}} {
		for operation, status := range map[string]string{"checkSource": "active", "archiveSource": "active", "restoreSource": "archived"} {
			var asked []string
			e, sources := ofTheTeam(t, status, false, &asked)
			review, _ := reviewed(t, e, c.id, "v1:identity:user:"+c.who)
			err := sources.ChangeTracking(discoverytest.CallOf(c.who, c.role, "self", nil), review, operation)
			if c.may != (err == nil) || !c.may && (!errors.Is(err, memql.ErrCapabilityNotHeld) || asked != nil) {
				t.Errorf("%s does %s with %s: %v, after %q", c.who, operation, c.id, err, asked)
			}
		}
		for _, on := range []string{"true", "false"} {
			var asked []string
			e, _ := ofTheTeam(t, "active", on == "false", &asked)
			call := `builtin packageSetAutoDeploy(packageId="` + aPackage + `:` + c.id + `", autoDeploy=` + on + `)`
			_, err := e.Execute(discoverytest.CallOf(c.who, c.role, "self", nil), call)
			if c.may != (err == nil) || !c.may && !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("%s sets the automatic builds of %s to %s: %v", c.who, c.id, on, err)
			}
		}
	}
}

// Nobody learns of a repository by turning its builds on, and neither a badge nor a program
// does that for its person.
func TestAutomaticBuildsAreTurnedOnByAPerson(t *testing.T) {
	var asked []string
	e, _ := ofTheTeam(t, "active", false, &asked)
	set := func(who, id, on string, claims map[string]any) error {
		ctx := discoverytest.CallOf(who, auth.RoleMember, "self", claims)
		if claims != nil {
			ctx = auth.ContextWithAccess(ctx, auth.FallbackFromClaims(map[string]any{"sub": who, "role": "member", "class": claims["class"]}))
		}
		_, err := e.Execute(ctx, `builtin packageSetAutoDeploy(packageId="`+aPackage+`:`+id+`", autoDeploy=`+on+`)`)
		return err
	}
	there, none := set("former", "shop", "true", nil), set("former", "none", "true", nil)
	if there == nil || none == nil || there.Error() != none.Error() {
		t.Errorf("of a repository: %v, and of none: %v", there, none)
	}
	if err := set("connects", "none", "true", nil); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("of none by whoever connects them: %v", err)
	}
	if err := set("connects", "shop", "true", map[string]any{"class": "app_session"}); !auth.IsPersonSessionRequired(err) {
		t.Errorf("by a program: %v", err)
	}
}

// Somebody else's repository is connected again with a connection of one's own, and with
// nobody else's. Whoever added it does that by the permission too.
func TestARepositoryOfSomebodyElseIsConnectedWithOnesOwn(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		who, id, with string
		role          auth.Role
		may           bool
	}{
		{"connects", "shop", "mine", auth.RoleMember, true}, {"connects", "left", "mine", auth.RoleMember, true}, {"manages", "shop", "managers", auth.RoleManager, true},
		{"connects", "shop", "theirs", auth.RoleMember, false}, {"connects", "left", "theirs", auth.RoleMember, false},
		{"former", "left", "formers", auth.RoleMember, false}, {"former", "shop", "formers", auth.RoleMember, false},
	} {
		var asked []string
		e, sources := ofTheTeam(t, "active", false, &asked)
		_, review := reviewed(t, e, c.id, "v1:identity:user:"+c.who)
		connection, ok := review.Connection(aCredential+":"+c.with, at)
		if !ok {
			t.Fatalf("%s has no review of %s", c.who, c.id)
		}
		err := sources.ChangeConnection(discoverytest.CallOf(c.who, c.role, "self", nil), connection)
		if c.may != (err == nil) || c.may != (asked != nil) {
			t.Errorf("%s connects %s with %s: %v, after %q", c.who, c.id, c.with, err, asked)
		}
		for _, what := range asked {
			if !strings.HasPrefix(what, "Bearer "+c.with+" ") {
				t.Errorf("%s connects %s, and GitHub is asked %q", c.who, c.id, what)
			}
		}
	}
}

// A connection goes by its person's place and permissions, and not by the word that is stored
// for a role. It ends for whoever is suspended, gone or without the permission.
func TestAConnectionGoesByThePlaceOfItsPerson(t *testing.T) {
	adder := func(change func(map[string]any)) discoverytest.Row {
		row := discoverytest.OnTheTeam("adder", auth.PlaceMember)[0]
		change(row.Fields)
		return row
	}
	tick := discoverytest.OnTheTeam("adder", auth.PlaceMember, "pipelines/connect")[2]
	tick.Fields["active"] = false
	for what, c := range map[string]struct {
		row    discoverytest.Row
		stands bool
	}{
		"an empty role":          {adder(func(f map[string]any) { f["role"] = "" }), true},
		"no role":                {adder(func(f map[string]any) { delete(f, "role") }), true},
		"an older role":          {adder(func(f map[string]any) { f["role"] = "writer" }), true},
		"no place":               {adder(func(f map[string]any) { delete(f, "place") }), true},
		"suspended":              {adder(func(f map[string]any) { f["suspendedAt"] = "2026-01-01T00:00:00Z" }), false},
		"not active":             {adder(func(f map[string]any) { f["active"] = false }), false},
		"without the permission": {tick, false},
	} {
		var asked []string
		e, sources := ofTheTeam(t, "active", false, &asked, c.row)
		review, _ := reviewed(t, e, "shop", "v1:identity:user:connects")
		err := sources.ChangeTracking(discoverytest.CallOf("connects", auth.RoleMember, "self", nil), review, "checkSource")
		if c.stands != (err == nil) || c.stands != (asked != nil) {
			t.Errorf("%s: %v, after %q", what, err, asked)
		}
	}
}

// Whoever has the permission adds a repository, which the instance records as theirs, with a
// connection of their own. An identifier that somebody else's repository has is not told apart.
func TestARepositoryIsAddedByThePermission(t *testing.T) {
	for _, c := range []struct {
		who, id, with string
		written       bool
	}{
		{"connects", "new", "mine", true}, {"connects", "new", "", true},
		{"connects", "new", "theirs", false}, {"connects", "shop", "mine", false}, {"former", "new", "formers", false}, {"former", "left", "", false},
	} {
		var asked []string
		e, sources := ofTheTeam(t, "active", false, &asked)
		var written []string
		sources.Hears(func(statement string) {
			if strings.HasPrefix(statement, "mutation ") {
				written = append(written, statement)
			}
		})
		call := `builtin packageRegisterSource(packageId="` + c.id + `", accountId="self", repoUrl="https://github.com/example/shop", repoRef="main", credentialId="` + c.with + `")`
		_, err := e.Execute(discoverytest.CallOf(c.who, auth.RoleMember, "self", nil), call)
		// This database keeps nothing. So a repository that was written is not found after that, and
		// every other refusal comes before GitHub answered.
		if c.written != (errors.Is(err, memql.ErrInvalidArgument) && asked != nil) || !c.written && (err == nil || asked != nil) {
			t.Errorf("%s adds %s with %q: %v, after %q", c.who, c.id, c.with, err, asked)
		}
		if c.written != (len(written) == 1) {
			t.Fatalf("%s adds %s with %q, and what is written is %q", c.who, c.id, c.with, written)
		}
		if c.written && (!strings.HasPrefix(written[0], "mutation registerPackage(") || !strings.Contains(written[0], `ownerUserId: "v1:identity:user:`+c.who+`"`) ||
			strings.Contains(written[0], `credentialId: "`+aCredential+`:`+c.with+`"`) != (c.with != "") || strings.Contains(written[0], "credentialId") != (c.with != "")) {
			t.Errorf("%s adds %s with %q as %s", c.who, c.id, c.with, written[0])
		}
		for _, what := range asked {
			if c.with != "" && !strings.HasPrefix(what, "Bearer "+c.with+" ") {
				t.Errorf("%s adds %s, and GitHub is asked %q", c.who, c.id, what)
			}
		}
	}
}

// What cannot be read on the way is told as that, and is no refusal.
func TestAutomaticBuildsAreNotRefusedForWhatWasNotRead(t *testing.T) {
	var asked []string
	_, sources := ofTheTeam(t, "active", true, &asked)
	capabilities := sources.Capabilities()
	at := slices.IndexFunc(capabilities, func(c memql.IntegrationCapability) bool { return c.Name == "setAutoDeploy" })
	discoverytest.NeverRefused(t, "automatic builds", discoverytest.CallOf("connects", auth.RoleMember, "self", nil), func(ctx context.Context) error {
		return discoverytest.Told(ctx, func(ctx context.Context) error {
			_, err := capabilities[at].Handler(ctx, map[string]any{"packageId": aPackage + ":shop", "autoDeploy": false}, 0)
			return err
		})
	})
}

// Another write of the same repository in between, as after a website of it was published, is no
// failure: what it goes by is read and judged again, and it is written then. It ends when that goes on.
func TestAutomaticBuildsAreSwitchedBesideAnotherWrite(t *testing.T) {
	for times, want := range map[int]int{0: 1, 1: 2, 2: 3, 9: 3} {
		var asked []string
		_, sources := ofTheTeam(t, "active", false, &asked)
		calls := sources.Races(times)
		capabilities := sources.Capabilities()
		at := slices.IndexFunc(capabilities, func(c memql.IntegrationCapability) bool { return c.Name == "setAutoDeploy" })
		_, err := capabilities[at].Handler(discoverytest.CallOf("connects", auth.RoleMember, "self", nil), map[string]any{"packageId": aPackage + ":shop", "autoDeploy": true}, 0)
		if lost := times == 9; errors.Is(err, memql.ErrRowVersionChanged) != lost || !lost && err != nil || *calls != want {
			t.Errorf("after %d other writes: %v, written %d times", times, err, *calls)
		}
	}
}

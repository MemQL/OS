package assistantdoor

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// ofTheInstance answers the door's reads with the catalogue itself, and where
// replacing the master key stands with this row.
type ofTheInstance struct {
	catalogueOf
	stands map[string]any
}

func (i ofTheInstance) Run(r *http.Request, operation string, args map[string]any, cursor string) (app.QueryResult, error) {
	if operation == "masterKeyReplacement" {
		return app.QueryResult{Rows: []map[string]any{i.stands}}, nil
	}
	return i.catalogueOf.Run(r, operation, args, cursor)
}

// plugIn has the name of one and does nothing. The catalogue shows no app whose
// plug-in is missing.
type plugIn string

func (p plugIn) IntegrationName() string                   { return string(p) }
func (plugIn) Capabilities() []memql.IntegrationCapability { return nil }

// An owner's assistant reads where replacing the master key stands. It is told
// that starting it is the owner's to do, and on which page. It has nothing to
// start it with. The app is not told to anybody else's assistant, and what is
// asked for in it is refused alike, whether there is such a task or not.
func TestAnAssistantIsToldWhereAnOwnerReplacesTheMasterKey(t *testing.T) {
	for name, c := range map[string]struct {
		role    auth.Role
		account string
		theirs  bool
	}{
		"an owner in the instance's account": {auth.RoleOwner, "self", true},
		"an owner in a client account":       {auth.RoleOwner, discoverytest.Client, false},
		"a developer":                        {auth.RoleDeveloper, "self", false},
	} {
		t.Run(name, func(t *testing.T) {
			engine := discoverytest.Instance(t, c.role, false, "")
			if err := engine.RegisterIntegration(plugIn("masterkey")); err != nil {
				t.Fatal(err)
			}
			d := testDoor(ofTheInstance{catalogueOf{discoverytest.AssistantIn(c.role, c.account), engine}, providersAnswer(t, "masterKeyReplacement")})
			d.marks, d.registered = discovery.Marks(), registeredApp
			d.tools = slices.Concat(d.catalogueTools(), d.readTools())
			// Everybody has Identity, so the list is one.
			if listed := ask(t, d, "list_apps", nil); !strings.Contains(listed, `"identity"`) || strings.Contains(listed, `"cluster"`) != c.theirs {
				t.Errorf("the apps are %s", listed)
			}
			described := ask(t, d, "describe_app", map[string]any{"app": "cluster"})
			read := func(task string) string {
				return ask(t, d, "read_data", map[string]any{"app": "cluster", "task": task})
			}
			if !c.theirs {
				for what, got := range map[string]string{"the app": described, "its task": read("masterKeyReplacement.read"), "a task it does not have": read("masterKeyReplacement.start")} {
					if want := `{"refused":{"code":"not_allowed","message":"` + refusalMessages["not_allowed"] + `"}}`; got != want {
						t.Errorf("asked for %s, the door answers %s, want %s", what, got, want)
					}
				}
				return
			}
			var is struct{ Value appDescription }
			if err := json.Unmarshal([]byte(described), &is); err != nil {
				t.Fatal(err)
			}
			if reads := is.Value.Reads; len(reads) != 1 || reads[0].Task != "masterKeyReplacement.read" ||
				!strings.Contains(reads[0].Says, "on the instance's own page") || !slices.ContainsFunc(reads[0].Fields, func(f fieldEntry) bool { return f.Name == "page" }) {
				t.Errorf("the reads are %+v", reads)
			}
			// Both are lists of bare names, and a name does not say what it is of.
			for _, field := range []string{"heldBy", "gone"} {
				if says := is.Value.Reads[0].Says; !strings.Contains(says, field+" names ") {
					t.Errorf("the assistant is not told what %s names: %s", field, says)
				}
			}
			if len(is.Value.Actions) != 0 || !slices.Equal(is.Value.NotOffered, []heldBack{{"Replace the master key", needsYou}}) {
				t.Errorf("the assistant can do %+v, and is told that the rest is %v", is.Value.Actions, is.Value.NotOffered)
			}
			if page := shownBy(t, read("masterKeyReplacement.read")).Value.Rows[0].Fields["page"]; page != "https://identity.example.test/master-key" {
				t.Errorf("the page is at %v", page)
			}
		})
	}
}

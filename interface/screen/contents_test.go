package screen_test

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/screen"
)

func TestParseContentsRefusesUnknownFields(t *testing.T) {
	good := `{"format":1,"screen":"a/b","steps":[{"id":"s","title":"T"}]}`
	if _, err := screen.ParseContents([]byte(good)); err != nil {
		t.Fatalf("plain contents refused: %v", err)
	}
	bad := `{"format":1,"screen":"a/b","steps":[{"id":"s","title":"T","colour":"red"}]}`
	if _, err := screen.ParseContents([]byte(bad)); err == nil {
		t.Fatal("an unknown field was accepted")
	}
	if _, err := screen.ParseContents([]byte(good + good)); err == nil {
		t.Fatal("data after the contents was accepted")
	}
	big := good[:len(good)-1] + strings.Repeat(" ", 32*1024) + "}"
	if _, err := screen.ParseContents([]byte(big)); err == nil {
		t.Fatal("contents over 32 KiB were accepted")
	}
}

func validContents() screen.Contents {
	return screen.Contents{
		Format: 1,
		Screen: "identity/sign-in",
		Words:  map[string]string{"reference": "Reference"},
		Steps: []screen.Step{
			{
				ID:     "start",
				Title:  "Sign in",
				Lead:   "Use the passkey saved on this device.",
				Fields: []screen.Field{{ID: "email", Label: "Email", Kind: "email"}},
				Actions: []screen.Action{
					{ID: "go", Label: "Continue", Weight: "primary", Does: "passkeySignIn"},
					{ID: "back", Label: "Back", Weight: "quiet", Does: "cancel"},
				},
			},
			{
				ID:      "problem",
				Title:   "That didn't work",
				Notices: []screen.Notice{{ID: "rejected", Tone: "problem", Text: "Try again."}},
			},
		},
	}
}

func TestContentsCheck(t *testing.T) {
	if err := validContents().Check(); err != nil {
		t.Fatalf("valid contents refused: %v", err)
	}
	cases := []struct {
		name   string
		change func(*screen.Contents)
		phrase string
	}{
		{"format 2", func(c *screen.Contents) { c.Format = 2 }, "format"},
		{"no steps", func(c *screen.Contents) { c.Steps = nil }, "step"},
		{"two steps with id start", func(c *screen.Contents) { c.Steps[1].ID = "start" }, `"start"`},
		{"two primary actions", func(c *screen.Contents) { c.Steps[0].Actions[1].Weight = "primary" }, "one primary action"},
		{"a field with no label", func(c *screen.Contents) { c.Steps[0].Fields[0].Label = "" }, "label"},
		{"a field of kind password", func(c *screen.Contents) { c.Steps[0].Fields[0].Kind = "password" }, "kind"},
		{"an action with no does", func(c *screen.Contents) { c.Steps[0].Actions[0].Does = "" }, "does"},
		{"a title of 81 characters", func(c *screen.Contents) { c.Steps[0].Title = strings.Repeat("é", 81) }, "80"},
		{"a screen named SignIn", func(c *screen.Contents) { c.Screen = "SignIn" }, "screen"},
		{"13 steps", func(c *screen.Contents) {
			for i := range 11 {
				c.Steps = append(c.Steps, screen.Step{ID: "s" + string(rune('a'+i)), Title: "T"})
			}
		}, "12"},
		{"a step id with a capital", func(c *screen.Contents) { c.Steps[0].ID = "Start" }, "Start"},
		{"an empty title", func(c *screen.Contents) { c.Steps[0].Title = "" }, "title"},
		{"a notice of an unknown tone", func(c *screen.Contents) { c.Steps[1].Notices[0].Tone = "loud" }, "tone"},
		{"an action of an unknown weight", func(c *screen.Contents) { c.Steps[0].Actions[0].Weight = "heavy" }, "weight"},
		{"a word of 41 characters", func(c *screen.Contents) { c.Words["reference"] = strings.Repeat("w", 41) }, "40"},
		{"a lead of 241 characters", func(c *screen.Contents) { c.Steps[0].Lead = strings.Repeat("l", 241) }, "240"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validContents()
			tc.change(&c)
			err := c.Check()
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.Contains(err.Error(), tc.phrase) {
				t.Fatalf("error %q does not hold %q", err, tc.phrase)
			}
		})
	}
}

func screenOf(t testing.TB, name string) screen.Contents {
	t.Helper()
	c, ok := identity.Screen(name)
	if !ok {
		t.Fatalf("no screen %s", name)
	}
	return c
}

func TestRolesAndShape(t *testing.T) {
	want := map[string][]screen.Role{
		"identity/sign-in":     {"brand", "title", "lead", "notices", "actions"},
		"identity/add-passkey": {"brand", "title", "lead", "notices", "fields", "actions"},
		"identity/signed-out":  {"brand", "title", "lead", "actions"},
	}
	for name, roles := range want {
		c := screenOf(t, name)
		if got := c.Roles(); !slices.Equal(got, roles) {
			t.Errorf("%s: Roles() = %v, want %v", name, got, roles)
		}
		s := c.Shape()
		if s.Screen != name || !slices.Equal(s.Roles, roles) {
			t.Errorf("%s: Shape() = %+v", name, s)
		}
	}

	signIn := screenOf(t, "identity/sign-in")
	sum := sha256.Sum256([]byte("shape/1\nidentity/sign-in\nbrand,title,lead,notices,actions"))
	shape := signIn.Shape()
	if shape.Hash != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash = %s", shape.Hash)
	}
	if !shape.Has("notices") || shape.Has("fields") {
		t.Fatal("Has does not follow the roles")
	}

	more := screenOf(t, "identity/sign-in")
	more.Steps = append(slices.Clone(more.Steps), screen.Step{ID: "later", Title: "Later", Lead: "Soon."})
	if more.Shape().Hash != shape.Hash {
		t.Fatal("a step that uses no new role changed the hash")
	}
	withField := screenOf(t, "identity/sign-in")
	withField.Steps = slices.Clone(withField.Steps)
	withField.Steps[0].Fields = []screen.Field{{ID: "email", Label: "Email", Kind: "email"}}
	if withField.Shape().Hash == shape.Hash {
		t.Fatal("a new field did not change the hash")
	}
}

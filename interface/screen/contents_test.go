package screen_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
		{"17 steps", func(c *screen.Contents) {
			for i := range 15 {
				c.Steps = append(c.Steps, screen.Step{ID: "s" + string(rune('a'+i)), Title: "T"})
			}
		}, "16"},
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

// listJSON is contents with a step that uses facts, a collection and a
// choice, written as encoding/json writes them back.
const listJSON = `{"format":1,"screen":"test/lists","words":{"reference":"Reference"},"steps":[` +
	`{"id":"manage","title":"Screens",` +
	`"facts":[{"id":"name","label":"Name"},{"id":"role","label":"Role"}],` +
	`"notices":[{"id":"saved","tone":"success","text":"Saved."}],` +
	`"fields":[{"id":"screen","label":"Screen","kind":"choice","required":true,"does":"pickScreen"},` +
	`{"id":"mode","label":"Preview in","kind":"choice","required":true,"options":[{"id":"light","label":"Light"},{"id":"dark","label":"Dark"}],"does":"pickMode"}],` +
	`"actions":[{"id":"generate","label":"Generate more","weight":"primary","does":"generateMore"}],` +
	`"collection":{"id":"versions","label":"Versions","empty":"No versions yet.","actions":[` +
	`{"id":"like","label":"Like","weight":"quiet","does":"like","toggle":true},` +
	`{"id":"make-default","label":"Make default","weight":"secondary","does":"makeDefault"}]}}]}`

func listContents(t *testing.T) screen.Contents {
	t.Helper()
	c, err := screen.ParseContents([]byte(listJSON))
	if err != nil {
		t.Fatalf("ParseContents: %v", err)
	}
	return c
}

func TestContentsWithFactsACollectionAndAChoice(t *testing.T) {
	c := listContents(t)
	if err := c.Check(); err != nil {
		t.Fatalf("Check: %v", err)
	}
	s := c.Steps[0]
	if len(s.Facts) != 2 || s.Collection == nil || len(s.Collection.Actions) != 2 || len(s.Fields[1].Options) != 2 {
		t.Fatalf("the step was not read whole: %+v", s)
	}
	if !s.Collection.Actions[0].Toggle || s.Fields[0].Does != "pickScreen" || s.Fields[1].Options[1].Label != "Dark" {
		t.Fatalf("a toggle, a does or an option was lost: %+v", s)
	}
	out, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != listJSON {
		t.Fatalf("marshalled back as\n%s\nwant\n%s", out, listJSON)
	}
}

func TestCheckRefusesBadLists(t *testing.T) {
	options := func(n int) []screen.FieldOption {
		var o []screen.FieldOption
		for i := range n {
			o = append(o, screen.FieldOption{ID: "o" + string(rune('a'+i)), Label: "Option"})
		}
		return o
	}
	cases := []struct {
		name   string
		change func(*screen.Step)
		phrase string
	}{
		{"9 facts", func(s *screen.Step) {
			s.Facts = nil
			for i := range 9 {
				s.Facts = append(s.Facts, screen.Fact{ID: "f" + string(rune('a'+i)), Label: "Fact"})
			}
		}, "8"},
		{"a fact label of 61 characters", func(s *screen.Step) { s.Facts[0].Label = strings.Repeat("é", 61) }, "60"},
		{"two facts with one id", func(s *screen.Step) { s.Facts[1].ID = "name" }, `"name"`},
		{"a choice with 1 option", func(s *screen.Step) { s.Fields[1].Options = options(1) }, "options"},
		{"a choice with 9 options", func(s *screen.Step) { s.Fields[1].Options = options(9) }, "options"},
		{"two options with one id", func(s *screen.Step) { s.Fields[1].Options[1].ID = "light" }, `"light"`},
		{"options on a text field", func(s *screen.Step) {
			s.Fields[1].Kind = "text"
			s.Fields[1].Does = ""
		}, "choice"},
		{"does on a text field", func(s *screen.Step) {
			s.Fields[0].Kind = "text"
		}, "choice"},
		{"a primary action in a collection", func(s *screen.Step) { s.Collection.Actions[1].Weight = "primary" }, "primary"},
		{"toggle on a step's action", func(s *screen.Step) { s.Actions[0].Toggle = true }, "toggle"},
		{"a collection action sharing an id with a step's action", func(s *screen.Step) {
			s.Collection.Actions[1].ID = "generate"
		}, `"generate"`},
		{"a collection with 5 actions", func(s *screen.Step) {
			for _, id := range []string{"a", "b", "c"} {
				s.Collection.Actions = append(s.Collection.Actions, screen.Action{ID: id, Label: "A", Weight: "quiet", Does: "act"})
			}
		}, "4"},
		{"an empty collection label", func(s *screen.Step) { s.Collection.Label = "" }, "label"},
		{"an option label of 41 characters", func(s *screen.Step) { s.Fields[1].Options[0].Label = strings.Repeat("o", 41) }, "40"},
		{"a collection label of 81 characters", func(s *screen.Step) { s.Collection.Label = strings.Repeat("c", 81) }, "80"},
		{"an empty text for an empty collection", func(s *screen.Step) { s.Collection.Empty = "" }, "empty"},
		{"a choice that does no name", func(s *screen.Step) { s.Fields[0].Does = "pick screen" }, "does"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := listContents(t)
			tc.change(&c.Steps[0])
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

func TestNoticesNeedTheWordReference(t *testing.T) {
	c := validContents()
	c.Words = nil
	err := c.Check()
	if err == nil || !strings.Contains(err.Error(), "reference") {
		t.Fatalf("a step with a notice and no word reference: %v", err)
	}
	c.Words = map[string]string{"reference": "Reference"}
	if err := c.Check(); err != nil {
		t.Fatalf("with the word: %v", err)
	}
	c.Words = nil
	c.Steps[1].Notices = nil
	if err := c.Check(); err != nil {
		t.Fatalf("no notice and no word: %v", err)
	}
}

func TestRolesOfListScreens(t *testing.T) {
	c := listContents(t)
	want := []screen.Role{"brand", "title", "notices", "fields", "actions", "facts", "collection"}
	if got := c.Roles(); !slices.Equal(got, want) {
		t.Fatalf("Roles() = %v, want %v", got, want)
	}
	c.Steps[0].Collection = nil
	if slices.Contains(c.Roles(), screen.RoleCollection) {
		t.Fatal("collection without a collection")
	}
	c.Steps[0].Facts = nil
	if slices.Contains(c.Roles(), screen.RoleFacts) {
		t.Fatal("facts without facts")
	}
}

// TestSignInShapesAreUnchanged holds the shape hashes of the three sign-in
// screens to the values they had before contents could list things.
func TestSignInShapesAreUnchanged(t *testing.T) {
	want := map[string]string{
		"identity/sign-in":     "44d78ddfcb3943dbdf281f7463d62febac4c58f10fd9794c8d23e49bb2b6b9ed",
		"identity/add-passkey": "d8e1deb6c026c6cc7281f33b014066e14b263dd3e29aa22314332ea407ebffa0",
		"identity/signed-out":  "9e600eab04369d41ac0b8ad9b5ded621cbcbb8c4f6f6656bad638101533fa803",
	}
	for name, hash := range want {
		if got := screenOf(t, name).Shape().Hash; got != hash {
			t.Errorf("%s: hash %s, want %s", name, got, hash)
		}
	}
}

func TestCloneCopiesEveryList(t *testing.T) {
	c := listContents(t)
	d := c.Clone()
	d.Words["reference"] = "changed"
	d.Steps[0].Title = "changed"
	d.Steps[0].Facts[0].Label = "changed"
	d.Steps[0].Notices[0].Text = "changed"
	d.Steps[0].Fields[1].Options[0].Label = "changed"
	d.Steps[0].Actions[0].Label = "changed"
	d.Steps[0].Collection.Label = "changed"
	d.Steps[0].Collection.Actions[0].Label = "changed"
	out, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != listJSON {
		t.Fatalf("changing the clone changed the original:\n%s", out)
	}
}

// piecesJSON is contents with a step that has a field and each of the six
// pieces, and every word the pieces need, written as encoding/json writes
// them back.
const piecesJSON = `{"format":1,"screen":"test/pieces","words":{"all-day":"All day","before":"The period before","change":"Change","day":"24 hours","from":"From","group":"Group","link":"Link","month":"30 days","more":"more","none":"No group","now":"Now","other":"Other","part":"Part","period":"Period","person":"Person","share":"Share","step":"Step","table":"Show as a table","then":"Then","to":"To","week":"7 days","when":"When"},"steps":[` +
	`{"id":"report","title":"Report",` +
	`"fields":[{"id":"note","label":"Note","kind":"text","required":false}],` +
	`"figures":{"id":"visits","label":"Visits","empty":"No visits yet."},` +
	`"shares":{"id":"sources","label":"Where visits come from","empty":"No visits yet."},` +
	`"calendar":{"id":"events","label":"Events","empty":"Nothing planned."},` +
	`"links":{"id":"sites","label":"How the sites link","empty":"No links yet."},` +
	`"process":{"id":"review","label":"How a page is reviewed","empty":"No steps yet."},` +
	`"groups":{"id":"teams","label":"Teams","empty":"No people yet.","does":"movePerson"}}]}`

func piecesContents(t *testing.T) screen.Contents {
	t.Helper()
	c, err := screen.ParseContents([]byte(piecesJSON))
	if err != nil {
		t.Fatalf("ParseContents: %v", err)
	}
	return c
}

// pieceOf returns the step's piece of the role, which a test may change.
func pieceOf(s *screen.Step, role string) *screen.Piece {
	return map[string]*screen.Piece{
		"figures": s.Figures, "shares": s.Shares, "calendar": s.Calendar,
		"links": s.Links, "process": s.Process, "groups": s.Groups,
	}[role]
}

var pieceRoles = []string{"figures", "shares", "calendar", "links", "process", "groups"}

func TestAStepsPiecesAreReadClonedAndUsed(t *testing.T) {
	c := piecesContents(t)
	if err := c.Check(); err != nil {
		t.Fatalf("Check: %v", err)
	}
	s := &c.Steps[0]
	for _, role := range pieceRoles {
		if p := pieceOf(s, role); p == nil || p.ID == "" || p.Label == "" || p.Empty == "" {
			t.Fatalf("the %s piece was not read whole: %+v", role, p)
		}
	}
	if s.Groups.Does != "movePerson" {
		t.Fatalf("the groups piece does %q", s.Groups.Does)
	}
	out, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != piecesJSON {
		t.Fatalf("marshalled back as\n%s\nwant\n%s", out, piecesJSON)
	}

	want := []screen.Role{"brand", "title", "fields", "figures", "shares", "calendar", "links", "process", "groups"}
	if got := c.Roles(); !slices.Equal(got, want) {
		t.Fatalf("Roles() = %v, want %v", got, want)
	}
	for _, role := range pieceRoles {
		d := piecesContents(t)
		d.Steps = append(d.Steps, screen.Step{ID: "later", Title: "Later"})
		switch role {
		case "figures":
			d.Steps[0].Figures = nil
		case "shares":
			d.Steps[0].Shares = nil
		case "calendar":
			d.Steps[0].Calendar = nil
		case "links":
			d.Steps[0].Links = nil
		case "process":
			d.Steps[0].Process = nil
		case "groups":
			d.Steps[0].Groups = nil
		}
		if slices.Contains(d.Roles(), screen.Role(role)) {
			t.Errorf("%s is used with no step that has it", role)
		}
		if d.Shape().Hash == c.Shape().Hash {
			t.Errorf("leaving out %s kept the shape's hash", role)
		}
	}

	d := c.Clone()
	for _, role := range pieceRoles {
		p := pieceOf(&d.Steps[0], role)
		p.ID, p.Label, p.Empty, p.Does = "changed", "changed", "changed", "changed"
	}
	if out, _ := json.Marshal(c); string(out) != piecesJSON {
		t.Fatalf("changing the clone's pieces changed the original:\n%s", out)
	}
}

func TestCheckRefusesBadPieces(t *testing.T) {
	cases := []struct {
		name   string
		change func(*screen.Step)
		phrase []string
	}{
		{"a piece with an empty label", func(s *screen.Step) { s.Figures.Label = "" }, []string{"figures", "label"}},
		{"a piece with an empty text for no data", func(s *screen.Step) { s.Shares.Empty = "" }, []string{"shares", "empty"}},
		{"a piece id that is not an id", func(s *screen.Step) { s.Calendar.ID = "Events" }, []string{"calendar", `"Events"`}},
		{"an empty piece id", func(s *screen.Step) { s.Links.ID = "" }, []string{"links", "id"}},
		{"a piece label of 81 characters", func(s *screen.Step) { s.Links.Label = strings.Repeat("é", 81) }, []string{"links", "80"}},
		{"a piece's empty text of 241 characters", func(s *screen.Step) { s.Process.Empty = strings.Repeat("e", 241) }, []string{"process", "240"}},
		{"does on a piece that is not groups", func(s *screen.Step) { s.Figures.Does = "pickPeriod" }, []string{"figures", "does", "groups"}},
		{"does on a process", func(s *screen.Step) { s.Process.Does = "movePerson" }, []string{"process", "does"}},
		{"a groups piece with no does", func(s *screen.Step) { s.Groups.Does = "" }, []string{"groups", "does"}},
		{"a groups piece whose does is no name", func(s *screen.Step) { s.Groups.Does = "move person" }, []string{"groups", "does"}},
		{"a piece id that is a field's id", func(s *screen.Step) { s.Figures.ID = "note" }, []string{"figures", `"note"`}},
		{"two pieces with one id", func(s *screen.Step) { s.Shares.ID = "visits" }, []string{"shares", `"visits"`}},
		{"the last piece with the first's id", func(s *screen.Step) { s.Groups.ID = "visits" }, []string{"groups", `"visits"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := piecesContents(t)
			tc.change(&c.Steps[0])
			err := c.Check()
			if err == nil {
				t.Fatal("accepted")
			}
			for _, phrase := range tc.phrase {
				if !strings.Contains(err.Error(), phrase) {
					t.Fatalf("error %q does not hold %q", err, phrase)
				}
			}
		})
	}
	// A piece id may be that of a fact, a notice, an action or a list: a
	// move is reported beside the fields' values only.
	c := piecesContents(t)
	c.Steps[0].Actions = []screen.Action{{ID: "visits", Label: "Open", Weight: "primary", Does: "open"}}
	if err := c.Check(); err != nil {
		t.Fatalf("a piece with an action's id: %v", err)
	}
}

func TestThePiecesWords(t *testing.T) {
	want := map[screen.Role][]string{
		"figures":  {"table", "when", "before", "change", "period", "day", "week", "month"},
		"shares":   {"table", "part", "share", "before", "other"},
		"calendar": {"table", "now", "more", "all-day"},
		"links":    {"table", "from", "to", "link"},
		"process":  {"table", "step", "then"},
		"groups":   {"none", "group", "person"},
	}
	if len(screen.PieceWords) != len(want) {
		t.Fatalf("PieceWords has %d rows, want %d", len(screen.PieceWords), len(want))
	}
	for role, words := range want {
		if got := screen.PieceWords[role]; !slices.Equal(got, words) {
			t.Errorf("the words of %s are %v, want %v", role, got, words)
		}
	}
}

// onlyPiece is piecesJSON's contents with the piece of the role alone, and
// the words of that role alone.
func onlyPiece(t *testing.T, role string) screen.Contents {
	t.Helper()
	c := piecesContents(t)
	s := &c.Steps[0]
	keep := *pieceOf(s, role)
	s.Figures, s.Shares, s.Calendar, s.Links, s.Process, s.Groups = nil, nil, nil, nil, nil, nil
	switch role {
	case "figures":
		s.Figures = &keep
	case "shares":
		s.Shares = &keep
	case "calendar":
		s.Calendar = &keep
	case "links":
		s.Links = &keep
	case "process":
		s.Process = &keep
	case "groups":
		s.Groups = &keep
	}
	words := map[string]string{}
	for _, w := range screen.PieceWords[screen.Role(role)] {
		words[w] = c.Words[w]
	}
	c.Words = words
	return c
}

// A step with a piece needs the piece's words, since its drawing writes no
// word of its own: contents without one, or with one empty, are refused,
// naming the first missing word.
func TestAPieceNeedsItsWords(t *testing.T) {
	for _, role := range pieceRoles {
		words := screen.PieceWords[screen.Role(role)]
		if err := onlyPiece(t, role).Check(); err != nil {
			t.Fatalf("%s with its words: %v", role, err)
		}
		for _, word := range words {
			c := onlyPiece(t, role)
			delete(c.Words, word)
			err := c.Check()
			if err == nil || !strings.Contains(err.Error(), role) || !strings.Contains(err.Error(), "word "+word) {
				t.Errorf("%s without the word %s: %v", role, word, err)
			}
			c = onlyPiece(t, role)
			c.Words[word] = ""
			if err := c.Check(); err == nil || !strings.Contains(err.Error(), word) {
				t.Errorf("%s with the word %s empty: %v", role, word, err)
			}
		}
		c := onlyPiece(t, role)
		c.Words = nil
		if err := c.Check(); err == nil || !strings.Contains(err.Error(), "word "+words[0]) {
			t.Errorf("%s with no words: %v, want the first, %s, named", role, err, words[0])
		}
		c = onlyPiece(t, role)
		c.Words["unused"] = "Unused"
		if err := c.Check(); err != nil {
			t.Errorf("%s with a word more: %v", role, err)
		}
	}
	c := validContents()
	if err := c.Check(); err != nil {
		t.Fatalf("contents with no piece need no piece's words: %v", err)
	}
}

func TestTextFieldValidationRules(t *testing.T) {
	c := validContents()
	f := &c.Steps[0].Fields[0]
	f.Kind = "text"
	for _, rule := range []string{"hostname", "settingName", "publicValue", "storeId"} {
		f.Validation = rule
		if err := c.Check(); err != nil {
			t.Fatal(err)
		}
	}
	f.Validation = "customPattern"
	if err := c.Check(); err == nil {
		t.Fatal("unrecognized field rule accepted")
	}
	f.Kind = "email"
	f.Validation = "hostname"
	if err := c.Check(); err == nil {
		t.Fatal("text constraint on an email")
	}
}

func TestSubmitMustNameAStepAction(t *testing.T) {
	c := validContents()
	c.Steps[0].Submit = "missing"
	if err := c.Check(); err == nil {
		t.Fatal("nonexistent submit action")
	}
	c.Steps[0].Submit = "go"
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
}

func TestReportPageBudget(t *testing.T) {
	c := validContents()
	for i := range 14 {
		c.Steps = append(c.Steps, screen.Step{ID: "s" + string(rune('a'+i)), Title: "Report"})
	}
	for i := range 3 {
		c.Steps[0].Actions = append(c.Steps[0].Actions, screen.Action{ID: "a" + string(rune('a'+i)), Label: "Read", Does: "read", Weight: "secondary"})
	}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	c.Steps[0].Actions = append(c.Steps[0].Actions, screen.Action{ID: "extra", Label: "More", Does: "more", Weight: "secondary"})
	if err := c.Check(); err == nil {
		t.Fatal("six page actions accepted")
	}
}

func TestMultilineFieldValidation(t *testing.T) {
	c := validContents()
	f := &c.Steps[0].Fields[0]
	for _, pair := range []struct{ kind, rule string }{{"text", "versionLabel"}, {"text", "evidenceRef"}, {"multiline", "document"}} {
		f.Kind, f.Validation = pair.kind, pair.rule
		if err := c.Check(); err != nil {
			t.Fatal(err)
		}
		f.Kind = "text"
		if pair.kind == "text" {
			f.Kind = "multiline"
		}
		if err := c.Check(); err == nil {
			t.Fatalf("accepted %s on %s", pair.rule, f.Kind)
		}
	}
}

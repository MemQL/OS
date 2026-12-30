package catalogue

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
)

func TestCatalogueListsTheScreens(t *testing.T) {
	want := []struct{ name, label string }{
		{"identity/sign-in", "Sign in"},
		{"identity/add-passkey", "Add a passkey"},
		{"identity/signed-out", "Signed out"},
		{"identity/email-sign-in", "Email sign-in"},
		{"os/home", "Home"},
		{"os/screens", "Screens"},
		{"os/sandbox", "Sandbox"},
		{"os/look", "Your look"},
		{"deployables/sites", "Deployables"},
	}
	all := All()
	if len(all) != len(want) {
		t.Fatalf("the catalogue has %d screens, want %d", len(all), len(want))
	}
	for i, w := range want {
		e := all[i]
		if e.Contents.Screen != w.name || e.Label != w.label {
			t.Errorf("entry %d is %q %q, want %q %q", i, e.Contents.Screen, e.Label, w.name, w.label)
		}
		if err := e.Contents.Check(); err != nil {
			t.Errorf("%s: %v", w.name, err)
		}
		if before := i < 4; e.Contents.BeforeSignIn != before {
			t.Errorf("%s: beforeSignIn %t, want %t", w.name, e.Contents.BeforeSignIn, before)
		}
		got, ok := Screen(w.name)
		if !ok || got.Label != w.label || got.Contents.Screen != w.name {
			t.Errorf("Screen(%q) = %q %q %t", w.name, got.Contents.Screen, got.Label, ok)
		}
	}
	if _, ok := Screen("identity/nosuch"); ok {
		t.Error("an unknown screen was found")
	}
}

func TestCatalogueGivesCopies(t *testing.T) {
	first := All()
	first[0].Label = "changed"
	first[0].Contents.Steps[0].Title = "changed"
	first[0].Contents.Words = map[string]string{"changed": "changed"}
	if len(first[0].Contents.Steps[0].Actions) > 0 {
		first[0].Contents.Steps[0].Actions[0].Label = "changed"
	}
	one, _ := Screen("identity/sign-in")
	one.Contents.Steps[0].Title = "changed too"

	again := All()
	if again[0].Label != "Sign in" {
		t.Errorf("the label became %q", again[0].Label)
	}
	step := again[0].Contents.Steps[0]
	if step.Title == "changed" || step.Title == "changed too" {
		t.Errorf("the step's title became %q", step.Title)
	}
	if len(step.Actions) > 0 && step.Actions[0].Label == "changed" {
		t.Error("an action's label changed")
	}
	if again[0].Contents.Words["changed"] != "" {
		t.Error("the words changed")
	}
	if again, _ := Screen("identity/sign-in"); again.Contents.Steps[0].Title == "changed too" {
		t.Error("Screen gave the catalogue's own contents")
	}
}

func TestSignedInScreensHaveStarters(t *testing.T) {
	for _, name := range []string{"os/home", "os/screens", "os/sandbox", "os/look"} {
		e, ok := Screen(name)
		if !ok {
			t.Fatalf("no screen %s", name)
		}
		s := e.Contents.Shape()
		made := generate.Starters(s)
		if len(made) < 6 {
			t.Errorf("%s: %d starters, want at least 6", name, len(made))
		}
		for _, m := range made {
			if err := screen.Check(m.Arrangement, s); err != nil {
				t.Errorf("%s %s: %v", name, m.Origin.Choices["name"], err)
			}
		}
	}
}

func TestCatalogueGivesCopiesOfLists(t *testing.T) {
	first, _ := Screen("os/screens")
	var manage *screen.Step
	for i := range first.Contents.Steps {
		if first.Contents.Steps[i].ID == "manage" {
			manage = &first.Contents.Steps[i]
		}
	}
	if manage == nil || manage.Collection == nil || len(manage.Fields) < 3 || len(manage.Fields[2].Options) == 0 {
		t.Fatal("os/screens has no step manage with a collection and a choice with options")
	}
	manage.Collection.Label = "changed"
	manage.Collection.Actions[0].Label = "changed"
	manage.Fields[2].Options[0].Label = "changed"
	home, _ := Screen("os/home")
	home.Contents.Steps[1].Facts[0].Label = "changed"

	again, _ := Screen("os/screens")
	for _, s := range again.Contents.Steps {
		if s.ID != "manage" {
			continue
		}
		if s.Collection.Label == "changed" || s.Collection.Actions[0].Label == "changed" || s.Fields[2].Options[0].Label == "changed" {
			t.Error("a change to a copy reached the catalogue")
		}
	}
	if h, _ := Screen("os/home"); h.Contents.Steps[1].Facts[0].Label == "changed" {
		t.Error("a fact's label changed")
	}
}

func TestScreensProblemSaysARefusal(t *testing.T) {
	e, ok := Screen("os/screens")
	if !ok {
		t.Fatal("no screen os/screens")
	}
	for _, s := range e.Contents.Steps {
		if s.ID != "problem" {
			continue
		}
		for _, n := range s.Notices {
			if n.ID == "refused" {
				if n.Tone != "problem" || n.Text != "Your account can't see these screens." {
					t.Fatalf("the notice refused is %q %q", n.Tone, n.Text)
				}
				return
			}
		}
		t.Fatal("the step problem of os/screens has no notice refused")
	}
	t.Fatal("os/screens has no step problem")
}

// TestYourLookSaysItsWords holds os/look to the brief: its title and lead,
// the four choices whose options the flow supplies, the fact Combination,
// Pick from examples and Home, and a problem step with Try again; and home
// offers it.
func TestYourLookSaysItsWords(t *testing.T) {
	e, ok := Screen("os/look")
	if !ok {
		t.Fatal("no screen os/look")
	}
	var steps []string
	for _, s := range e.Contents.Steps {
		steps = append(steps, s.ID)
		switch s.ID {
		case "look":
			if s.Title != "Your look" || s.Lead != "How your screens are drawn. A change is saved at once." {
				t.Errorf("the step look says %q %q", s.Title, s.Lead)
			}
			want := [][2]string{{"look", "Style"}, {"kit", "Colour"}, {"density", "Room"}, {"mode", "Light or dark"}}
			if len(s.Fields) != len(want) {
				t.Fatalf("%d fields, want %d", len(s.Fields), len(want))
			}
			for i, w := range want {
				f := s.Fields[i]
				if f.ID != w[0] || f.Label != w[1] || f.Kind != "choice" || len(f.Options) != 0 || f.Does == "" {
					t.Errorf("field %d is %q %q %q with %d options, does %q", i, f.ID, f.Label, f.Kind, len(f.Options), f.Does)
				}
			}
			if len(s.Actions) != 2 || s.Actions[0] != (screen.Action{ID: "examples", Label: "Pick from examples", Weight: "secondary", Does: "pickFromExamples"}) ||
				s.Actions[1].Label != "Home" || s.Actions[1].Weight != "quiet" {
				t.Errorf("the step look's actions are %+v", s.Actions)
			}
			if len(s.Facts) != 1 || s.Facts[0] != (screen.Fact{ID: "combination", Label: "Combination"}) {
				t.Errorf("the step look's facts are %+v", s.Facts)
			}
		case "problem":
			if len(s.Actions) == 0 || s.Actions[0].Label != "Try again" || s.Actions[0].Weight != "primary" {
				t.Errorf("the step problem's actions are %+v", s.Actions)
			}
		}
	}
	if len(steps) != 3 || steps[0] != "loading" || steps[1] != "look" || steps[2] != "problem" {
		t.Errorf("the steps are %v", steps)
	}
	home, _ := Screen("os/home")
	found := false
	for _, a := range home.Contents.Steps[1].Actions {
		if a.Label == "Your look" && a.Weight == "secondary" && a.Does == "openLook" {
			found = true
		}
	}
	if !found {
		t.Error("home has no secondary action Your look that does openLook")
	}
}

// The Screens page names each look of its Look choice by a word of its own
// screen, so it needs no other read to name them. Every look has one, and it
// is the look's name.
func TestScreensNamesEveryLookByAWord(t *testing.T) {
	e, ok := Screen("os/screens")
	if !ok {
		t.Fatal("no screen os/screens")
	}
	for _, l := range look.Looks() {
		got, has := e.Contents.Words["look-"+l.ID]
		if !has {
			t.Errorf("os/screens has no word look-%s", l.ID)
			continue
		}
		if got != l.Name {
			t.Errorf("os/screens word look-%s is %q, want the look's name %q", l.ID, got, l.Name)
		}
	}
}

// TestHomeOffersItsCards holds home's two cards to the brief: each a step of
// its own beside home, an invitation with the card's own title and its words
// as the lead, so that Start follows them; nothing between them and Start;
// Start as the one primary action, Not now, Your look and Sign out; the
// notices of a save of picks that did not go through, which the welcome shows
// in place; and the words of the way back to home.
func TestHomeOffersItsCards(t *testing.T) {
	home, ok := Screen("os/home")
	if !ok {
		t.Fatal("no screen os/home")
	}
	want := map[string][2]string{
		"first":   {"Start with a look you like.", "Three picks, about a minute. Your screens follow them."},
		"checkin": {"A quick check-in.", "Three picks keep your screens fitted to you."},
	}
	found := 0
	for _, s := range home.Contents.Steps {
		words, isCard := want[s.ID]
		if !isCard {
			continue
		}
		found++
		if s.Title != words[0] || s.Lead != words[1] || len(s.Facts) != 0 {
			t.Errorf("the card %s says %q %q with %d facts", s.ID, s.Title, s.Lead, len(s.Facts))
		}
		var actions []string
		for _, a := range s.Actions {
			actions = append(actions, a.Label+"/"+a.Weight+"/"+a.Does)
		}
		if strings.Join(actions, " ") != "Start/primary/startPicking Not now/secondary/notNow Your look/secondary/openLook Settings · Ownership/secondary/openOwnership Sign out/quiet/signOut" {
			t.Errorf("the card %s's actions are %v", s.ID, actions)
		}
		if got := noticesOf(s); got != unsaved {
			t.Errorf("the card %s's notices are %s, want %s", s.ID, got, unsaved)
		}
	}
	if found != len(want) {
		t.Errorf("home has %d of the %d cards", found, len(want))
	}
	if got := home.Contents.Words["back"]; got != "Back to home" {
		t.Errorf("home's word back is %q, want the way back from the welcome to home", got)
	}
}

// Home says what somebody is in a word, whatever they are.
func TestHomeHasAWordForEveryPlace(t *testing.T) {
	home, _ := Screen("os/home")
	for place, word := range map[auth.Place]string{auth.PlaceOwner: "Owner", auth.PlaceManager: "Manager", auth.PlaceMember: "Member"} {
		if says := home.Contents.Words["role-"+string(place.Role())]; says != word {
			t.Errorf("%s is called %q", place, says)
		}
	}
}

// TestHomeSaysThatEarlierAccessEnded holds what a person is told once, after
// the sign-in that first showed that their email address is theirs: a step of
// home with its sentences, no notice of a problem, and two ways on: a new
// passkey, which they need for approving and for connecting an assistant, first.
func TestHomeSaysThatEarlierAccessEnded(t *testing.T) {
	home, _ := Screen("os/home")
	for _, s := range home.Contents.Steps {
		if s.ID != "access-ended" {
			continue
		}
		if s.Title != "Your email address is confirmed" || s.Lead != "Every passkey, sign-in and connection from before has ended. Until you have a new passkey, sign in the way you just did." {
			t.Errorf("the step says %q %q", s.Title, s.Lead)
		}
		if len(s.Actions) != 2 || s.Actions[0] != (screen.Action{ID: "passkey", Label: "Add a passkey", Weight: "primary", Does: "addPasskey"}) ||
			s.Actions[1] != (screen.Action{ID: "continue", Label: "Continue", Weight: "secondary", Does: "goOn"}) {
			t.Errorf("the step's actions are %+v", s.Actions)
		}
		if len(s.Notices)+len(s.Facts)+len(s.Fields) != 0 || s.Busy {
			t.Errorf("the step holds more than its sentences: %+v", s)
		}
		return
	}
	t.Fatal("home has no step access-ended")
}

// TestHomeSaysThatSomebodyHasNoPlace holds what somebody reads who has signed in and is not on the
// team: that, whom to ask, and the way out.
func TestHomeSaysThatSomebodyHasNoPlace(t *testing.T) {
	home, _ := Screen("os/home")
	for _, s := range home.Contents.Steps {
		if s.ID != "no-place" {
			continue
		}
		if s.Title != "You aren't on the team here" || !strings.Contains(s.Lead, "ask its Owner or a Manager") {
			t.Errorf("the step says %q %q", s.Title, s.Lead)
		}
		if len(s.Actions) != 1 || s.Actions[0].Does != "signOut" || len(s.Facts)+len(s.Fields) != 0 || s.Busy {
			t.Errorf("the step holds more than its sentences and the way out: %+v", s)
		}
		return
	}
	t.Fatal("home has no step no-place")
}

// unsaved are the notices of a save of picks that did not go through, as
// home's cards and Your look give them to the welcome: the same on both.
const unsaved = "unsaved/problem/Your picks weren't saved. Try again. " +
	"changed/problem/Your look changed in another tab. Try again. " +
	"unreachable/problem/Can't reach the instance. Check your connection, then try again. " +
	"server/problem/Something went wrong on our side. Try again in a moment."

// noticesOf lists a step's notices as id/tone/text, in order, those of a
// save of picks only.
func noticesOf(s screen.Step) string {
	var out []string
	for _, n := range s.Notices {
		switch n.ID {
		case "unsaved", "changed", "unreachable", "server":
			out = append(out, n.ID+"/"+n.Tone+"/"+n.Text)
		}
	}
	return strings.Join(out, " ")
}

// TestYourLookGivesTheSameNoticesOfPicks holds Your look to the same notices
// for a save of picks as home's cards, with its own way back: a refused save
// of picks says so, not that the person cannot change their look.
func TestYourLookGivesTheSameNoticesOfPicks(t *testing.T) {
	e, ok := Screen("os/look")
	if !ok {
		t.Fatal("no screen os/look")
	}
	for _, s := range e.Contents.Steps {
		if s.ID == "look" {
			if got := noticesOf(s); got != unsaved {
				t.Errorf("the step look's notices of picks are %s, want %s", got, unsaved)
			}
		}
	}
	if got := e.Contents.Words["back"]; got != "Back to Your look" {
		t.Errorf("Your look's word back is %q, want the way back from the welcome to Your look", got)
	}
}

func TestGeneratedAudience(t *testing.T) {
	c, _ := Screen("deployables/sites")
	for _, s := range c.Contents.Steps {
		if s.ID == "audience" && s.Collection != nil && s.Figures != nil && len(s.Fields) == 3 && s.Fields[2].ID == "source" {
			return
		}
	}
	t.Fatal("no generated audience")
}

// Whoever came in by a link and whose address nobody has shown yet reads what to do, in the
// words that every app has for it.
func TestAWebsiteIsChangedOnceTheAddressIsShown(t *testing.T) {
	c, _ := Screen("deployables/sites")
	i := slices.IndexFunc(c.Contents.Steps, func(s screen.Step) bool { return s.ID == "problem" })
	want := screen.Notice{ID: "address-not-shown", Tone: "problem", Text: "Sign in once by email or with your work account first: until then you can't change a website."}
	if i < 0 || !slices.Contains(c.Contents.Steps[i].Notices, want) {
		t.Errorf("no step of the page says %q", want.Text)
	}
}

func TestSectionNavigation(t *testing.T) {
	c, _ := Screen("deployables/sites")
	for _, s := range c.Contents.Steps {
		if s.ID == "section" {
			if len(s.Fields) != 2 || s.Fields[0].ID != "search" || s.Fields[0].Required || s.Fields[0].Validation != "search" || s.Fields[0].Autofill != "off" {
				t.Fatal("missing optional search field")
			}
			stage := s.Fields[1]
			if stage.ID != "stage" || stage.Kind != "choice" || stage.Does != "selectStage" || len(stage.Options) != 5 || stage.Options[1].ID != "ready" {
				t.Fatal("missing optional stage selector")
			}
			if len(s.Actions) != 5 || s.Actions[0].ID != "search" || s.Actions[1].ID != "clear" {
				t.Fatal("keep search and clear together on searchable lists")
			}
			// The flow hides the first two actions and both fields on ordinary sections.
			s.Actions = s.Actions[2:]
			if len(s.Actions) != 3 || s.Actions[0].ID != "parent" || s.Actions[1].ID != "reload" || s.Actions[2].ID != "home" {
				t.Fatal("keep back, refresh and home on ordinary sections")
			}
			return
		}
	}
	t.Fatal("missing section")
}

func TestGeneratedRepositoryForm(t *testing.T) {
	c, _ := Screen("deployables/sites")
	entry, form, review := false, false, false
	for _, s := range c.Contents.Steps {
		switch s.ID {
		case "inventory":
			for _, a := range s.Actions {
				if a.ID == "register" && a.Does == "register" {
					entry = true
				}
			}
		case "repository":
			if len(s.Fields) != 4 || len(s.Actions) != 3 || s.Actions[0].Does != "prepare" || s.Actions[0].Weight != "primary" || s.Actions[1].Does != "place" || s.Actions[2].Does != "cancel" {
				t.Fatal("expected review and cancel")
			}
			for i, rule := range []string{"packageId", "repoUrl", "repoRef"} {
				f := s.Fields[i]
				if f.Validation != rule || f.Kind != "text" || f.Required != (i < 2) || f.Autofill != "off" {
					t.Fatalf("missing %s validation", rule)
				}
			}
			f := s.Fields[3]
			if f.Kind != "choice" || f.ID != "connection" || len(f.Options) != 0 {
				t.Fatal("only supplied connections")
			}
			form = true
		case "review":
			for _, a := range s.Actions {
				if a.Does == "apply" {
					review = true
				}
			}
		}
	}
	if !entry || !form || !review {
		t.Fatal("missing generated registration")
	}
}

func TestGeneratedActionForms(t *testing.T) {
	c, _ := Screen("deployables/sites")
	for _, step := range c.Contents.Steps {
		if step.ID != "form" {
			continue
		}
		if len(step.Actions) != 2 || step.Actions[0].Does != "prepare" || step.Actions[1].Does != "cancel" {
			t.Fatal("form requires a review and cancel path")
		}
		want := map[string]string{"entry": "hostname", "version": "versionLabel", "body": "document", "reference": "evidenceRef", "pass-subject": "evidenceRef", "pass-minutes": "passTime"}
		for _, f := range step.Fields {
			if f.Required == (f.ID == "pass-subject") || f.Validation == "" || want[f.ID] != f.Validation || f.Autofill != "off" || (f.ID == "body") != (f.Kind == "multiline") {
				t.Fatalf("unexpected field %+v", f)
			}
			delete(want, f.ID)
		}
		if len(want) > 0 {
			t.Fatal("missing fields", want)
		}
		return
	}
	t.Fatal("missing declared action form")
}

// Home leads to the page about the people only where places decide and MemQL OS is at its address.
func TestHomeLeadsToThePeopleWhereThereIsAPage(t *testing.T) {
	t.Setenv(auth.PlacesEnv, "")
	leads := func() (actions []string) {
		home, _ := Screen("os/home")
		for _, s := range identity.AsHere(home.Contents).Steps {
			for _, a := range s.Actions {
				if a.Does == "openPeople" {
					actions = append(actions, s.ID+" "+a.Label)
				}
			}
		}
		return actions
	}
	for _, tc := range []struct {
		places bool
		page   string
		want   []string
	}{{true, "on", []string{"home People"}}, {true, "", nil}, {false, "on", nil}} {
		t.Run(fmt.Sprint(tc.places, tc.page), func(t *testing.T) {
			t.Cleanup(auth.SetPlacesDecide(tc.places))
			t.Setenv("MEMQL_OS_PAGE", tc.page)
			if got := leads(); !slices.Equal(got, tc.want) {
				t.Errorf("it leads by %q, want %q", got, tc.want)
			}
		})
	}
}

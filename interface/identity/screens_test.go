package identity_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/screen"
)

func TestScreensAreValid(t *testing.T) {
	screens := identity.Screens()
	var names []string
	for _, c := range screens {
		names = append(names, c.Screen)
		if err := c.Check(); err != nil {
			t.Errorf("%s: %v", c.Screen, err)
		}
		if !c.BeforeSignIn {
			t.Errorf("%s is not shown before sign-in", c.Screen)
		}
		if got, ok := identity.Screen(c.Screen); !ok || got.Screen != c.Screen {
			t.Errorf("Screen(%q) did not find it", c.Screen)
		}
	}
	want := []string{"identity/sign-in", "identity/add-passkey", "identity/signed-out", "identity/email-sign-in"}
	if !slices.Equal(names, want) {
		t.Fatalf("screens = %v, want %v", names, want)
	}
	if _, ok := identity.Screen("identity/nothing"); ok {
		t.Fatal("found a screen that does not exist")
	}
}

func TestScreensAreCopies(t *testing.T) {
	first, _ := identity.Screen("identity/sign-in")
	first.Steps[0].Title = "changed"
	first.Words["reference"] = "changed"
	again, _ := identity.Screen("identity/sign-in")
	if again.Steps[0].Title != "Sign in" || again.Words["reference"] != "Reference" {
		t.Fatal("a caller's change reached the shared contents")
	}
}

func get(t *testing.T, name string) screen.Contents {
	t.Helper()
	c, ok := identity.Screen(name)
	if !ok {
		t.Fatalf("no screen %s", name)
	}
	return c
}

func stepIDs(c screen.Contents) []string {
	var ids []string
	for _, s := range c.Steps {
		ids = append(ids, s.ID)
	}
	return ids
}

func step(t *testing.T, c screen.Contents, id string) screen.Step {
	t.Helper()
	for _, s := range c.Steps {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("%s has no step %s", c.Screen, id)
	return screen.Step{}
}

func noticeIDs(s screen.Step) []string {
	var ids []string
	for _, n := range s.Notices {
		ids = append(ids, n.ID)
	}
	return ids
}

func TestSignInSteps(t *testing.T) {
	c := get(t, "identity/sign-in")
	if got := stepIDs(c); !slices.Equal(got, []string{"start", "waiting", "finishing", "problem", "unsupported"}) {
		t.Fatalf("steps = %v", got)
	}
	if got := noticeIDs(step(t, c, "problem")); !slices.Equal(got, []string{"rejected", "expired", "busy", "account-not-active", "person-removed", "unreachable", "server"}) {
		t.Fatalf("problem's notices = %v", got)
	}
	start := step(t, c, "start")
	want := screen.Action{ID: "passkey", Label: "Continue with a passkey", Weight: "primary", Does: "passkeySignIn"}
	if len(start.Actions) != 2 || start.Actions[0] != want {
		t.Fatalf("start's actions = %+v", start.Actions)
	}
}

func TestAddPasskeySteps(t *testing.T) {
	c := get(t, "identity/add-passkey")
	if got := stepIDs(c); !slices.Equal(got, []string{"start", "waiting", "done", "another", "added", "problem", "refused", "unsupported"}) {
		t.Fatalf("steps = %v", got)
	}
	start := step(t, c, "start")
	if len(start.Fields) != 1 || start.Fields[0].ID != "label" || start.Fields[0].Kind != "text" || start.Fields[0].Required {
		t.Fatalf("start's fields = %+v", start.Fields)
	}
	if got := noticeIDs(start); !slices.Equal(got, []string{"fresh-sign-in"}) {
		t.Fatalf("start's notices = %v", got)
	}
	if got := noticeIDs(step(t, c, "problem")); !slices.Equal(got, []string{"rejected", "duplicate", "expired", "busy", "account-not-active", "account-check-unavailable", "unreachable", "server"}) {
		t.Fatalf("problem's notices = %v", got)
	}
	if got := noticeIDs(step(t, c, "refused")); !slices.Equal(got, []string{"link-expired", "link-used", "link-invalid"}) {
		t.Fatalf("refused's notices = %v", got)
	}
	// Somebody who is signed in goes on to their page from every step that
	// waits for them, but for the one about a link: they have none.
	for id, want := range map[string]screen.Action{
		"start":       {ID: "not-now", Label: "Not now", Weight: "secondary", Does: "goOn"},
		"problem":     {ID: "not-now", Label: "Not now", Weight: "secondary", Does: "goOn"},
		"added":       {ID: "continue", Label: "Continue", Weight: "primary", Does: "goOn"},
		"unsupported": {ID: "continue", Label: "Continue", Weight: "primary", Does: "goOn"},
	} {
		if s := step(t, c, id); !slices.Contains(s.Actions, want) {
			t.Errorf("%s's actions = %+v, want %+v among them", id, s.Actions, want)
		}
	}
}

// Somebody whom Identity refuses because of their account or their address
// reads what they can do next and who can help them.
func TestARefusedAccountSaysWhatToDoNext(t *testing.T) {
	for code, next := range map[string]string{
		"account_suspended":         "try again",
		"account_not_active":        "try again",
		"account_check_unavailable": "try again",
		"address_in_use":            "sign in",
	} {
		if words := identity.Refusal(code); !strings.Contains(words, next) || !strings.Contains(words, "administrator") && !strings.Contains(words, "the Owner or the Manager") {
			t.Errorf("%s: %q says no next step, or nobody who can help", code, words)
		}
	}
	for _, code := range []string{"", "server", "retry", "unsupported", "rate_limited", "invalid_grant"} {
		if words := identity.Refusal(code); words != "" {
			t.Errorf("%q is not about an account, and has the words %q", code, words)
		}
	}
}

func TestEmailSignInHasExplicitConfirmation(t *testing.T) {
	c := get(t, "identity/email-sign-in")
	if step(t, c, "email").Fields[0].Kind != "email" || step(t, c, "confirm").Actions[0].Does != "completeEmail" {
		t.Fatal("missing email sign-in")
	}
}

func TestEmailTransferIsGeneratedWithARequiredCode(t *testing.T) {
	c := get(t, "identity/email-sign-in")
	f := step(t, c, "await-code").Fields[0]
	if !f.Required || f.Kind != "code" || f.Validation != "eightDigits" || step(t, c, "other-browser").Actions[0].Does != "generateCode" || step(t, c, "show-code").Facts[0].ID != "code" {
		t.Fatal("missing code flow")
	}
}

func TestSignedOutAppearanceAction(t *testing.T) {
	for name, ids := range map[string][]string{"identity/sign-in": {"start"}, "identity/email-sign-in": {"methods", "email"}} {
		c := get(t, name)
		for _, s := range c.Steps {
			found := false
			for _, a := range s.Actions {
				if a.Does == "changeLook" {
					if a.Label != "Change the look" || a.Weight != "quiet" || found {
						t.Fatalf("unexpected look action on %s", s.ID)
					}
					found = true
				}
			}
			if found != slices.Contains(ids, s.ID) {
				t.Errorf("appearance availability on %s/%s", name, s.ID)
			}
		}
	}
}

// An owner's role goes to nobody whose address was never shown. Whoever gives it reads what
// the other person does first, and that they send the invitation again afterwards: none was
// sent. Whoever gets it reads the same of themselves, and opens the link that they have.
func TestAnOwnersAddressIsShownFirst(t *testing.T) {
	discoverytest.RolesDecide(t)
	said := func(c screen.Contents, id string) string {
		for _, notice := range step(t, c, id).Notices {
			if notice.ID == "address-not-shown" && notice.Tone == "problem" {
				return notice.Text
			}
		}
		return ""
	}
	give, get := identity.OwnershipContents(false), identity.OwnershipContents(true)
	for _, id := range []string{"invite", "bound", "transfer-organization", "transfer-instance"} {
		if words := said(give, id); words != "Nobody has shown yet that this address is this person’s, so nothing was sent. Ask them to sign in once by email and to add a passkey, then send the invitation again." {
			t.Errorf("%s says %q", id, words)
		}
	}
	if words := said(get, "account"); words != "Nobody has shown yet that this address is yours. Sign in once by email and add a passkey, then open this link again." {
		t.Errorf("account says %q", words)
	}
}

// Whoever holds or accepts an owner role reads what the Instance Owner can do in the
// organization, whichever of the two roles it is.
func TestOwnersReadWhatTheInstanceOwnerCanDo(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, id := range []string{"instance", "organization"} {
		if lead := step(t, identity.OwnershipContents(false), id).Lead; !strings.Contains(lead, "can see and change everything in the organization") {
			t.Errorf("%s says %q", id, lead)
		}
	}
	for _, id := range []string{"new", "existing"} {
		if lead := step(t, identity.OwnershipContents(true), id).Lead; !strings.HasSuffix(lead, " The Instance Owner can see and change everything in the organization.") {
			t.Errorf("accepting, %s says %q", id, lead)
		}
	}
}

func TestOwnershipInvitationCopy(t *testing.T) {
	discoverytest.RolesDecide(t)
	contents := identity.OwnershipContents(false)
	// What the person inviting has left once the recipient accepts.
	const everything = "see and change everything in the organization"
	for _, tc := range []struct {
		step, title, effect string
		fields              int
		cost                string
	}{
		{"reminder", "You hold both owner roles", "You can keep both roles.", 0, "After a handover you stay the Instance Owner, who can still " + everything + "."},
		{"invite", "Invite the Organization Owner", "You’ll stay the Instance Owner.", 1, "You can still " + everything + "."},
		{"bound", "Invite the Organization Owner", "You’ll stay the Instance Owner.", 0, "You can still " + everything + "."},
		{"transfer-organization", "Transfer the Organization Owner role", "You keep this role until the recipient accepts.", 1, "Then, unless you’re the Instance Owner, most apps are closed to you until they give you a role in the organization."},
		{"transfer-instance", "Transfer the Instance Owner role", "You keep this role until the recipient accepts.", 1, "Then you’re a Viewer, and you leave the organization unless you own it. They can see and change everything there."},
	} {
		t.Run(tc.step, func(t *testing.T) {
			for _, step := range contents.Steps {
				if step.ID != tc.step {
					continue
				}
				if step.Title != tc.title || !strings.Contains(step.Lead, tc.effect) || len(step.Fields) != tc.fields {
					t.Errorf("unexpected invitation form %q %q with %d fields", step.Title, step.Lead, len(step.Fields))
				}
				for _, notice := range step.Notices {
					switch notice.ID {
					case "account-suspended", "address-in-use":
						if !strings.Contains(notice.Text, "nothing was sent") || !strings.Contains(notice.Text, "administrator") {
							t.Errorf("%s: %q does not say that nothing was sent and who can help", notice.ID, notice.Text)
						}
						if strings.Contains(notice.Text, "another address") && tc.fields == 0 {
							t.Errorf("%s: %q asks for another address, and this form takes none", notice.ID, notice.Text)
						}
					}
				}
				if !strings.Contains(step.Lead, tc.cost) {
					t.Errorf("%q does not say what a handover costs", step.Lead)
				}
				return
			}
			t.Fatalf("missing step %s", tc.step)
		})
	}
}

// Where places decide an instance has one Owner, who hands on all of it at once. No step that
// they or the next Owner sees speaks of two roles, and the address can always be typed.
func TestTheOneOwnerHandsOnEverything(t *testing.T) {
	setup, give, get := identity.FirstOwnerContents(), identity.OwnershipContents(false), identity.OwnershipContents(true)
	seen := map[*screen.Contents][]string{
		&setup: stepIDs(setup),
		&give:  stepIDs(give),
		&get:   stepIDs(get),
	}
	for contents, ids := range seen {
		for _, id := range ids {
			raw, err := json.Marshal(step(t, *contents, id))
			if err != nil {
				t.Fatal(err)
			}
			for _, older := range []string{"Instance Owner", "Organization Owner", "Viewer", "owner role", "this role", "the role", "both roles", "assignments"} {
				if strings.Contains(string(raw), older) {
					t.Errorf("%s of %s speaks of %q: %s", id, contents.Screen, older, raw)
				}
			}
		}
	}
	for _, contents := range identity.TeamContents() {
		if err := contents.Check(); err != nil {
			t.Error(err)
		}
	}
	if got := stepIDs(give); slices.Contains(got, "transfer-organization") || !slices.Contains(got, "team") || !slices.Contains(got, "waiting") {
		t.Errorf("the page goes through %v", got)
	}
	if got := stepIDs(get); !slices.Contains(got, "reading") || !slices.Contains(got, "former") || !slices.Contains(got, "waiting") {
		t.Errorf("whoever accepts goes through %v", got)
	}
	if done := step(t, setup, "done"); done.Title != "You’re the Owner" || done.Lead != "Your first passkey is saved. Sign in to open the workspace." {
		t.Errorf("the setup ends with %+v", done)
	}
	form := step(t, give, "transfer-instance")
	if len(form.Fields) != 1 || form.Fields[0].ID != "email" || form.Title != "Hand over the instance" {
		t.Errorf("the form is %+v", form)
	}
	for _, words := range []string{"You stay the Owner until they accept", "goes to them at once", "as the Manager, as a member or not at all"} {
		if !strings.Contains(form.Lead, words) {
			t.Errorf("the form does not say %q: %s", words, form.Lead)
		}
	}
	for _, action := range step(t, give, "both").Actions {
		if action.Does == "business" || action.Does == "disable" || action.Does == "enable" {
			t.Errorf("the page offers %q", action.Label)
		}
	}
}

// Whoever has a link for a passkey that is over reads who gives them another one, by who there is.
func TestALinkThatIsOverSaysWhomToAsk(t *testing.T) {
	want := discovery.ByPlace(func() bool { return false }, func() bool { return true })
	c := identity.AsHere(get(t, "identity/add-passkey"))
	for _, notice := range step(t, c, "refused").Notices {
		if notice.ID == "link-invalid" && strings.Contains(notice.Text, "Ask the Owner or the Manager for a new one, or use your recovery key") != want {
			t.Errorf("it says %q", notice.Text)
		}
	}
	if err := c.Check(); err != nil {
		t.Error(err)
	}
	if again := get(t, "identity/add-passkey"); strings.Contains(step(t, again, "refused").Notices[2].Text, "Manager") {
		t.Error("the words of this instance reached the shared contents")
	}
}

package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const (
	testDomain    = "example.test"
	testHost      = "test--sample." + testDomain
	testSite      = "5f0c2d4e8a1b3c6d7e9f0a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d"
	testChallenge = "9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b"
	testTicket    = "1111111111111111111111111111111111111111111111111111111111111111"
)

type recordedCall struct{ name, text string }

func fakeAPI(rows []map[string]any) (namedCaller, *[]recordedCall) {
	var calls []recordedCall
	return func(_ context.Context, name, text string) ([]map[string]any, error) {
		calls = append(calls, recordedCall{name, text})
		return rows, nil
	}, &calls
}

func TestTicketAuthorizesThisBrowsersChallenge(t *testing.T) {
	call, calls := fakeAPI([]map[string]any{{"ticket": testTicket}})
	got, err := authorizeBrowser(context.Background(), call, testDomain, testSite, testHost, testChallenge)
	if err != nil {
		t.Fatal(err)
	}
	if got != testTicket {
		t.Errorf("ticket %q", got)
	}
	if len(*calls) != 1 {
		t.Fatalf("%d calls", len(*calls))
	}
	c := (*calls)[0]
	if c.name != "siteSandboxAuthorizeBrowser" || !strings.HasPrefix(c.text, "builtin siteSandboxAuthorizeBrowser") {
		t.Errorf("called %q with %q", c.name, c.text)
	}
	for _, v := range []string{testSite, testHost, testChallenge} {
		if !strings.Contains(c.text, v) {
			t.Errorf("the call %q lacks %s", c.text, v)
		}
	}
}

func TestTicketRefusesInputThatIsNotThisSandboxsChallenge(t *testing.T) {
	for name, in := range map[string][3]string{
		"a host outside the domain":    {testSite, "test--sample.other.test", testChallenge},
		"a host with no domain":        {testSite, "test--sample", testChallenge},
		"a host that is not a sandbox": {testSite, "sample." + testDomain, testChallenge},
		"a nested host":                {testSite, "test--a.b." + testDomain, testChallenge},
		"an empty site name":           {testSite, "test--." + testDomain, testChallenge},
		"a short challenge":            {testSite, testHost, testChallenge[:63]},
		"a typed site ID":              {"v1:deployables:site:" + testSite[20:], testHost, testChallenge},
		"a short site ID":              {testSite[:63], testHost, testChallenge},
	} {
		call, calls := fakeAPI([]map[string]any{{"ticket": testTicket}})
		if _, err := authorizeBrowser(context.Background(), call, testDomain, in[0], in[1], in[2]); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if len(*calls) != 0 {
			t.Errorf("%s: called the API", name)
		}
	}
}

func TestTicketRefusesAnUnexpectedReply(t *testing.T) {
	for name, rows := range map[string][]map[string]any{
		"no rows":        nil,
		"two rows":       {{"ticket": testTicket}, {"ticket": testTicket}},
		"a short ticket": {{"ticket": testTicket[:63]}},
		"no ticket":      {{"other": testTicket}},
	} {
		call, _ := fakeAPI(rows)
		if got, err := authorizeBrowser(context.Background(), call, testDomain, testSite, testHost, testChallenge); err == nil {
			t.Errorf("%s: got %q, want an error", name, got)
		}
	}
}

// A ticket is good for as long as the session of who asked for it stands, so
// the tool leaves that one open and says what ends it. One that got no ticket
// ends like any other.
func TestATicketKeepsItsSession(t *testing.T) {
	refused := errors.New("the API refused")
	for _, refusal := range []error{nil, refused} {
		f := newFakeIdentity(t, atARealName(t))
		var notes strings.Builder
		who := f.signer(t, savedPasskey(t, f))
		who.notes = &notes
		closed := 0
		open := func(_ context.Context, token string) (namedCaller, func(), error) {
			if token != tok {
				t.Errorf("the API was opened with %q, want the new sign-in's token", token)
			}
			return func(context.Context, string, string) ([]map[string]any, error) {
				return []map[string]any{{"ticket": testTicket}}, refusal
			}, func() { closed++ }, nil
		}
		ticket, err := ownerTicket(t.Context(), who, open, testSite, testHost, testChallenge)
		if err != refusal || (ticket == testTicket) != (refusal == nil) || closed != 1 {
			t.Errorf("got %q, %v, with the connection closed %d times; want %v", ticket, err, closed, refusal)
		}
		want, standing := "The ticket works while this tool's session stands, so that one stays open. memql-owner signout ends it, with all your others.\n", 1
		if refusal != nil {
			want, standing = "", 0
		}
		if _, got := f.standing(); got != standing || notes.String() != want {
			t.Errorf("with %v: %d sessions stand, and the tool said %q", refusal, got, notes.String())
		}
	}
}

// A mistyped option costs no sign-in.
func TestATicketsOptionsAreCheckedBeforeSigningIn(t *testing.T) {
	f := newFakeIdentity(t, atARealName(t))
	open := func(context.Context, string) (namedCaller, func(), error) {
		t.Error("the API was opened")
		return nil, nil, errors.New("not here")
	}
	if _, err := ownerTicket(t.Context(), f.signer(t, savedPasskey(t, f)), open, testSite, "sample."+testDomain, testChallenge); err == nil {
		t.Error("took a host that is no sandbox")
	}
	if f.begun.Load() != 0 {
		t.Error("signed in for options that cannot work")
	}
}

func TestDomainFollowsTheIdentityAddress(t *testing.T) {
	if got, err := instanceDomain("https://identity." + testDomain); err != nil || got != testDomain {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := instanceDomain("https://login." + testDomain); err == nil {
		t.Error("accepted an address that is not the identity service")
	}
}

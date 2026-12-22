package main

import (
	"context"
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

func TestDomainFollowsTheIdentityAddress(t *testing.T) {
	if got, err := instanceDomain("https://identity." + testDomain); err != nil || got != testDomain {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := instanceDomain("https://login." + testDomain); err == nil {
		t.Error("accepted an address that is not the identity service")
	}
}

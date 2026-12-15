package live

// sandbox_way_test.go -- how the live walk to a sandbox reads the gate's
// answer to a browser's navigation with no pass. The walk itself is in
// sandbox_live_test.go; this part needs no node.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// sandboxWayIn reads the gate's answer to a navigation with no pass and
// returns the three values the sign-in page hands to
// siteSandboxAuthorizeBrowser: site, host and challenge.
//
// A node whose setting names the sign-in node's address sends the browser to
// the page, page+"/sandbox#site=…&host=…&challenge=…", in that order. A node
// with no setting has no page to send it to and answers today's 401 with the
// same values in JSON. named is whether the node is known to have the
// setting: then a 401 is a failure; otherwise either answer is taken.
func sandboxWayIn(status int, location string, body []byte, page string, named bool) (url.Values, error) {
	switch status {
	case http.StatusFound:
		prefix := page + "/sandbox#"
		if page == "" || !strings.HasPrefix(location, prefix+"site=") {
			// Only what comes before the # is shown: what follows may be secret.
			before, _, _ := strings.Cut(location, "#")
			return nil, fmt.Errorf("sent to %q, not to the page %s/sandbox", before, page)
		}
		values, err := url.ParseQuery(strings.TrimPrefix(location, prefix))
		if err != nil || len(values) != 3 || len(values["site"]) != 1 || len(values["host"]) != 1 || len(values["challenge"]) != 1 {
			return nil, fmt.Errorf("the page's address does not carry exactly site, host and challenge")
		}
		if !strings.HasPrefix(location, prefix+"site="+values.Get("site")+"&host="+url.QueryEscape(values.Get("host"))+"&challenge=") {
			return nil, fmt.Errorf("the values are not in the order site, host, challenge")
		}
		return values, nil
	case http.StatusUnauthorized:
		if named {
			return nil, fmt.Errorf("the node names its sign-in page %s, but answered a navigation with 401", page)
		}
		var fields map[string]string
		if err := json.Unmarshal(body, &fields); err != nil || fields["siteId"] == "" || fields["hostname"] == "" || fields["challenge"] == "" {
			return nil, fmt.Errorf("the 401 does not carry siteId, hostname and challenge")
		}
		return url.Values{"site": {fields["siteId"]}, "host": {fields["hostname"]}, "challenge": {fields["challenge"]}}, nil
	}
	return nil, fmt.Errorf("a navigation with no pass: status %d", status)
}

func TestSandboxWayInReadsBothAnswers(t *testing.T) {
	const page = "https://os.example.test"
	site, host, challenge := strings.Repeat("a", 64), "test--shop.example.test", strings.Repeat("b", 64)
	location := page + "/sandbox#site=" + site + "&host=" + host + "&challenge=" + challenge
	body, _ := json.Marshal(map[string]string{"message": "Sign in.", "signIn": "https://identity.example.test/auth/webauthn/login/begin", "hostname": host, "siteId": site, "challenge": challenge})
	want := url.Values{"site": {site}, "host": {host}, "challenge": {challenge}}

	for _, named := range []bool{true, false} {
		got, err := sandboxWayIn(http.StatusFound, location, nil, page, named)
		if err != nil || got.Encode() != want.Encode() {
			t.Errorf("a 302 to the page, named %t: %v", named, err)
		}
	}
	if got, err := sandboxWayIn(http.StatusUnauthorized, "", body, page, false); err != nil || got.Encode() != want.Encode() {
		t.Errorf("a 401 from a node with no setting: %v", err)
	}

	for name, c := range map[string]struct {
		status   int
		location string
		body     []byte
		named    bool
	}{
		"a 401 from a node that names its page": {http.StatusUnauthorized, "", body, true},
		"a 401 with no values":                  {http.StatusUnauthorized, "", []byte(`{"message":"Sign in."}`), false},
		"a 302 to another page":                 {http.StatusFound, "https://os.other.test/sandbox#site=" + site + "&host=" + host + "&challenge=" + challenge, nil, false},
		"a 302 to a short address":              {http.StatusFound, "https://o.test/sandbox#site=" + site + "&host=" + host + "&challenge=" + challenge, nil, false},
		"a 302 with the values out of order":    {http.StatusFound, page + "/sandbox#site=" + site + "&challenge=" + challenge + "&host=" + host, nil, true},
		"a 302 with a fourth value":             {http.StatusFound, location + "&ticket=x", nil, true},
		"a 200":                                 {http.StatusOK, "", nil, false},
	} {
		if _, err := sandboxWayIn(c.status, c.location, c.body, page, c.named); err == nil {
			t.Errorf("%s: taken", name)
		} else if strings.Contains(err.Error(), challenge) {
			t.Errorf("%s: the refusal shows the challenge", name)
		} else if strings.Contains(err.Error(), site[:7]) {
			t.Errorf("%s: the refusal shows more than 6 characters of the site", name)
		}
	}
}

package email

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	signin "github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/magiclink"
)

type captureLogin func(*http.Request) (*http.Response, error)

func (f captureLogin) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestIsolatedSignInDelivery(t *testing.T) {
	const endpoint = "https://mail.communication.azure.com"
	const from = "login@example.org"
	link := "https://os.example.org/look#signin=" + strings.Repeat("a", 43)
	called := 0
	s := Service{secret: func(_ context.Context, k string) (string, error) {
		switch k {
		case EndpointSecret:
			return endpoint, nil
		case AccessKeySecret:
			return base64.StdEncoding.EncodeToString(make([]byte, 32)), nil
		}
		t.Fatal("unexpected scope")
		return "", nil
	}}
	s.transport = captureLogin(func(r *http.Request) (*http.Response, error) {
		called++
		var body struct {
			SenderAddress                  string
			Content                        struct{ PlainText, HTML string }
			UserEngagementTrackingDisabled bool
		}
		if r.URL.Host != "mail.communication.azure.com" || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || !body.UserEngagementTrackingDisabled || body.SenderAddress != from || !strings.Contains(body.Content.PlainText, link) || !strings.Contains(body.Content.HTML, link) || r.Header.Get("Operation-Id") == "" {
			t.Fatal("delivery contract")
		}
		return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if s.deliverSignIn(context.Background(), endpoint, from, "reader@example.org", link, time.Minute) != nil || called != 1 {
		t.Fatal("mail")
	}
	if s.deliverSignIn(context.Background(), "https://other.communication.azure.com", from, "reader@example.org", link, time.Minute) == nil || called != 1 {
		t.Fatal("connection drift")
	}
}

func TestAnOwnerInvitationHasItsOwnLetter(t *testing.T) {
	const endpoint = "https://mail.communication.azure.com"
	invitation := magiclink.OwnerInvitation{
		From: "login@example.org", To: "next@example.org", Role: "Organization Owner",
		Link: "https://os.example.org/identity/setup#handoff=" + strings.Repeat("b", 43), Lifetime: 24 * time.Hour,
	}
	var sent []string
	s := Service{secret: func(_ context.Context, k string) (string, error) {
		return map[string]string{EndpointSecret: endpoint, AccessKeySecret: base64.StdEncoding.EncodeToString(make([]byte, 32))}[k], nil
	}}
	s.transport = captureLogin(func(r *http.Request) (*http.Response, error) {
		var body struct {
			SenderAddress string
			Recipients    struct{ To []struct{ Address string } }
			Content       struct{ Subject, PlainText, HTML string }

			UserEngagementTrackingDisabled bool
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || !body.UserEngagementTrackingDisabled || body.SenderAddress != invitation.From ||
			len(body.Recipients.To) != 1 || body.Recipients.To[0].Address != invitation.To {
			t.Fatal("delivery contract")
		}
		sent = append(sent, body.Content.Subject, body.Content.PlainText, body.Content.HTML)
		return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if err := s.deliverInvitation(t.Context(), endpoint, invitation); err != nil || len(sent) != 3 {
		t.Fatalf("%d parts sent: %v", len(sent), err)
	}
	if sent[0] != "You are invited to become Organization Owner" {
		t.Errorf("the subject is %q", sent[0])
	}
	for _, text := range sent[1:] {
		for _, want := range []string{"Organization Owner on os.example.org", invitation.Link, "passkey", "24 hours"} {
			if !strings.Contains(text, want) {
				t.Errorf("the letter lacks %q: %s", want, text)
			}
		}
		if strings.Contains(strings.ToLower(text), "sign in") {
			t.Errorf("the letter reads like a sign-in: %s", text)
		}
	}
	if s.deliverInvitation(t.Context(), "https://other.communication.azure.com", invitation) == nil || len(sent) != 3 {
		t.Error("an invitation went out through another connection")
	}
	invitation.Link = "not a link"
	if s.deliverInvitation(t.Context(), endpoint, invitation) == nil || len(sent) != 3 {
		t.Error("an invitation went out without its link")
	}
}

// The letter of the connect page lets whoever opens it add a passkey, and says so. The one of the
// shell signs somebody in, in the words that it always had. The sign-in node says which it is.
func TestALetterSaysWhatItsLinkIsFor(t *testing.T) {
	const endpoint, origin, base = "https://mail.communication.azure.com", "https://os.example.org", "https://identity.example.org"
	for name, value := range map[string]string{"PROVIDER": "acs", "ORIGIN": origin, "FROM": "login@example.org"} {
		t.Setenv("MEMQL_IDENTITY_BROWSER_"+name, value)
	}
	var sent []string
	s := Service{secret: func(_ context.Context, k string) (string, error) {
		return map[string]string{EndpointSecret: endpoint, AccessKeySecret: base64.StdEncoding.EncodeToString(make([]byte, 32))}[k], nil
	}}
	s.transport = captureLogin(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Content struct{ Subject, PlainText, HTML string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		sent = []string{body.Content.Subject, body.Content.PlainText, body.Content.HTML}
		return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	_, mail, err := magiclink.BrowserMailWithDelivery(signin.Config{BaseURL: base, CORSAllowedOrigins: []string{origin}},
		func(ctx context.Context, from, to, link string, lifetime time.Duration) error {
			return s.deliverSignIn(ctx, endpoint, from, to, link, lifetime)
		})
	if err != nil {
		t.Fatal(err)
	}
	shell, connect := origin+"/look#signin="+strings.Repeat("a", 43), base+magiclink.ConnectLetterPath+"#signin="+strings.Repeat("b", 43)
	for _, one := range []struct {
		purpose                    magiclink.LetterPurpose
		link                       string
		subject, lead, label, note string
	}{
		{magiclink.ForSignIn, shell, "Sign in to MemQL",
			"Open this link to sign in. If it opens in a different browser, choose Generate code and enter it where you started. Never share the code. The link works once and expires in 10 minutes.",
			"Sign in to MemQL", "If you did not request this email, ignore it."},
		{magiclink.ForPasskey, connect, "Add a passkey to your account",
			"Open this link to add a passkey to your account. With that passkey you then approve what you began. The link itself approves nothing. In a different browser, choose Generate code and enter the code in the browser where you started. Whoever has this code can add a passkey to your account and sign in as you. Give it to nobody. The link works once and expires in 10 minutes.",
			"Add a passkey", "If you did not request this email, ignore it."},
	} {
		sent = nil
		if err := mail.SendMagicLink(t.Context(), magiclink.SendInput{Email: "reader@example.org", LinkURL: one.link, ExpiresIn: 10 * time.Minute, For: one.purpose}); err != nil {
			t.Fatal(err)
		}
		want := []string{one.subject, one.lead + "\n\n" + one.link + "\n\n" + one.note,
			"<p>" + one.lead + "</p><p><a href=\"" + one.link + "\">" + one.label + "</a></p><p>" + one.note + "</p>"}
		if !slices.Equal(sent, want) {
			t.Errorf("sent %q, want %q", sent, want)
		}
	}
}

// What the sign-in node writes to an owner goes out in its own words, over the same connection
// and tracked by nobody. A page shows the text as text.
func TestALetterToAnOwnerGoesOutAsItWasWritten(t *testing.T) {
	const endpoint, from, to = "https://mail.communication.azure.com", "login@example.org", "owner@example.org"
	const subject, text = "Somebody used your key", "It opens nothing before tomorrow.\n\nWas it <you>? See https://identity.example.org/recover"
	var sent []string
	s := Service{secret: func(_ context.Context, k string) (string, error) {
		return map[string]string{EndpointSecret: endpoint, AccessKeySecret: base64.StdEncoding.EncodeToString(make([]byte, 32))}[k], nil
	}}
	s.transport = captureLogin(func(r *http.Request) (*http.Response, error) {
		var body struct {
			SenderAddress string
			Recipients    struct{ To []struct{ Address string } }
			Content       struct{ Subject, PlainText, HTML string }

			UserEngagementTrackingDisabled bool
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || !body.UserEngagementTrackingDisabled || body.SenderAddress != from ||
			len(body.Recipients.To) != 1 || body.Recipients.To[0].Address != to {
			t.Fatal("delivery contract")
		}
		sent = []string{body.Content.Subject, body.Content.PlainText, body.Content.HTML}
		return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if err := s.deliverOwnerLetter(t.Context(), endpoint, from, to, subject, text); err != nil {
		t.Fatal(err)
	}
	want := []string{subject, text, "<p>It opens nothing before tomorrow.</p><p>Was it &lt;you&gt;? See https://identity.example.org/recover</p>"}
	if !slices.Equal(sent, want) {
		t.Errorf("sent %q, want %q", sent, want)
	}
	sent = nil
	if s.deliverOwnerLetter(t.Context(), "https://other.communication.azure.com", from, to, subject, text) == nil || sent != nil {
		t.Error("a letter went out through another connection")
	}
}

// Identity is told only that a letter did not go. What stopped it is in the
// log of the node that sends, which names no link, address or key.
func TestALetterThatDidNotGoLeavesItsCauseInTheLog(t *testing.T) {
	const endpoint = "https://mail.communication.azure.com"
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	link := strings.Repeat("b", 43)
	answers := func(status int) captureLogin {
		return func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("denied for next@example.org"))}, nil
		}
	}
	for name, tc := range map[string]struct {
		stored, to string
		transport  http.RoundTripper
		cause      string
	}{
		"the provider refuses the key": {endpoint, "next@example.org", answers(http.StatusUnauthorized), "status 401"},
		"the provider throttles":       {endpoint, "next@example.org", answers(http.StatusTooManyRequests), "status 429"},
		"the provider does not answer": {endpoint, "next@example.org", captureLogin(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial " + endpoint)
		}), "acceptance is unknown"},
		"nothing is connected":   {"", "next@example.org", answers(http.StatusAccepted), "no email connection"},
		"another connection":     {"https://other.communication.azure.com", "next@example.org", answers(http.StatusAccepted), "MEMQL_IDENTITY_BROWSER_ACS_ENDPOINT"},
		"an address with a name": {endpoint, "Next <next@example.org>", answers(http.StatusAccepted), "address"},
	} {
		t.Run(name, func(t *testing.T) {
			var logs strings.Builder
			s := Service{transport: tc.transport, logger: slog.New(slog.NewJSONHandler(&logs, nil)), secret: func(_ context.Context, k string) (string, error) {
				return map[string]string{EndpointSecret: tc.stored, AccessKeySecret: key}[k], nil
			}}
			err := s.deliverInvitation(t.Context(), endpoint, magiclink.OwnerInvitation{From: "login@example.org", To: tc.to,
				Role: "Organization Owner", Link: "https://os.example.org/identity/setup#handoff=" + link, Lifetime: 24 * time.Hour})
			if !errors.Is(err, errLogin) {
				t.Fatalf("Identity is told %v", err)
			}
			if got := logs.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, tc.cause) || !strings.Contains(got, "Organization Owner") {
				t.Errorf("the log lacks the letter or %q: %s", tc.cause, got)
			}
			if err := s.deliverOwnerLetter(t.Context(), endpoint, "login@example.org", tc.to, "Somebody used your key", "It opens nothing yet."); !errors.Is(err, errLogin) {
				t.Fatalf("Identity is told %v", err)
			}
			if got := logs.String(); strings.Count(got, "\n") != 2 || strings.Count(got, tc.cause) != 2 || !strings.Contains(got, "a letter to an owner was not sent") {
				t.Errorf("the log lacks the letter to an owner or %q: %s", tc.cause, got)
			}
			for _, private := range []string{link, "@example.org", key} {
				if strings.Contains(logs.String(), private) {
					t.Errorf("the log names %q: %s", private, logs.String())
				}
			}
		})
	}
}

// back is an Engine that hears of letters that came back.
type back struct {
	heard  []string
	knows  bool
	broken error
}

func (b *back) IdentityLetterBounced(_ context.Context, letter string, _ time.Time) (bool, error) {
	b.heard = append(b.heard, letter)
	return b.knows, b.broken
}

const waitedFor = "0b9e4c1e-3f55-4c0b-9b0e-6f0f3f1c2d3a"

// A letter that something waits for goes under its own id, so that a report names it. Sent once
// more it is one that Azure has: that counts when it goes, and as one that came back when not.
func TestALetterThatIsWaitedForGoesUnderItsOwnID(t *testing.T) {
	const endpoint = "https://mail.communication.azure.com"
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for name, c := range map[string]struct {
		letter string
		status int
		state  string
		sent   bool
		heard  int
	}{
		"it goes":                       {waitedFor, http.StatusAccepted, "", true, 0},
		"it is no such letter":          {"", http.StatusAccepted, "", true, 0},
		"it went before":                {waitedFor, http.StatusConflict, "Succeeded", true, 0},
		"it is on its way":              {waitedFor, http.StatusConflict, "Running", true, 0},
		"it failed before":              {waitedFor, http.StatusConflict, "Failed", false, 1},
		"what became of it is not said": {waitedFor, http.StatusConflict, "", false, 0},
		"it is refused":                 {waitedFor, http.StatusUnauthorized, "", false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			hears := &back{knows: true}
			var under string
			s := Service{letters: hears, secret: func(_ context.Context, k string) (string, error) {
				return map[string]string{EndpointSecret: endpoint, AccessKeySecret: key}[k], nil
			}, transport: captureLogin(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodPost {
					under = r.Header.Get("Operation-Id")
					return &http.Response{StatusCode: c.status, Body: io.NopCloser(strings.NewReader(""))}, nil
				}
				if !strings.Contains(r.URL.Path, waitedFor) || c.state == "" {
					return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(""))}, nil
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"` + waitedFor + `","status":"` + c.state + `"}`))}, nil
			})}
			s.goesUnder = func() string { return c.letter }
			err := s.deliverOwnerLetter(t.Context(), endpoint, "login@example.org", "owner@example.org", "A letter", "Words")
			if (err == nil) != c.sent || len(hears.heard) != c.heard {
				t.Errorf("sent: %v, and heard of %v", err, hears.heard)
			}
			if !azureUUID.MatchString(under) || (under == waitedFor) != (c.letter != "") {
				t.Errorf("it went under %q", under)
			}
		})
	}
}

// A letter with a link of its own gets another id at each try, since the link of the try before
// opens nothing any more. So when the answer to the first try is lost, the second still goes, and
// with the link that opens.
func TestALetterWithALinkGoesAgainWithItsNewLink(t *testing.T) {
	const endpoint, again = "https://mail.communication.azure.com", "7d2f5a90-08c1-4b7e-9d55-2a1c6b0e4f11"
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	has := map[string]string{} // what Azure has, by its id
	s := Service{letters: &back{knows: true}, secret: func(_ context.Context, k string) (string, error) {
		return map[string]string{EndpointSecret: endpoint, AccessKeySecret: key}[k], nil
	}}
	s.transport = captureLogin(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost {
			t.Errorf("it asks %s of another try", r.URL.Path)
			return nil, errors.New("no answer")
		}
		var body struct{ Content struct{ PlainText string } }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		under := r.Header.Get("Operation-Id")
		if has[under] != "" {
			return &http.Response{StatusCode: http.StatusConflict, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		has[under] = body.Content.PlainText
		if len(has) == 1 {
			return nil, errors.New("the answer is lost")
		}
		return &http.Response{StatusCode: http.StatusAccepted, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	for _, try := range []struct {
		id, link string
		sent     bool
	}{{waitedFor, "https://os.example.org/#first", false}, {again, "https://os.example.org/#second", true}} {
		s.goesUnder = func() string { return try.id }
		if err := s.deliverOwnerLetter(t.Context(), endpoint, "login@example.org", "owner@example.org", "A way back", try.link); (err == nil) != try.sent {
			t.Errorf("under %s: %v", try.id, err)
		}
		if has[try.id] != try.link {
			t.Errorf("under %s Azure has %q, want %q", try.id, has[try.id], try.link)
		}
	}
}

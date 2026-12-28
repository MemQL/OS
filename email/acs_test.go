package email

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The ACS sender is each kind of sender a caller asks for.
var (
	_ Sender           = (*ACSSender)(nil)
	_ Reserver         = (*ACSSender)(nil)
	_ DeliveryOutcomes = (*ACSSender)(nil)
	_ AcceptanceTimes  = (*ACSSender)(nil)
)

type acsRoundTrip func(*http.Request) (*http.Response, error)

func (f acsRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func acsFixture(t *testing.T) *ACSSender {
	t.Helper()
	s, err := NewACSSender(ACSConfig{Endpoint: "https://client.communication.azure.com", AccessKey: base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))})
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC) }
	s.operations = &memoryACSOperations{}
	return s
}

func TestACSSendsTheCallersMailboxAndASignedPayload(t *testing.T) {
	s := acsFixture(t)
	s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if r.URL.String() != "https://client.communication.azure.com/emails:send?api-version=2025-09-01" {
			t.Fatal(r.URL)
		}
		var payload map[string]any
		if err = json.Unmarshal(body, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["senderAddress"] != "news@client.test" || payload["userEngagementTrackingDisabled"] != true {
			t.Fatal("sender or tracking policy lost")
		}
		if len(payload["replyTo"].([]any)) != 1 || payload["headers"].(map[string]any)["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" {
			t.Fatal("reply or unsubscribe headers lost")
		}
		digest := sha256.Sum256(body)
		hash := base64.StdEncoding.EncodeToString(digest[:])
		date := "Thu, 01 Oct 2026 12:00:00 GMT"
		mac := hmac.New(sha256.New, []byte(strings.Repeat("k", 32)))
		_, _ = io.WriteString(mac, "POST\n/emails:send?api-version=2025-09-01\n"+date+";client.communication.azure.com;"+hash)
		want := "HMAC-SHA256 SignedHeaders=x-ms-date;host;x-ms-content-sha256&Signature=" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
		if r.Header.Get("Authorization") != want || r.Header.Get("x-ms-date") != date || r.Header.Get("x-ms-content-sha256") != hash {
			t.Fatal("request signature differs from ACS wire contract")
		}
		return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"status":"Running"}`))}, nil
	})
	err := s.Send(context.Background(), Message{To: "Reader <reader@example.test>", Subject: "Welcome", TextBody: "Hello", HTMLBody: "<p>Hello</p>", Headers: map[string]string{"Reply-To": "Help <help@client.test>", "List-Unsubscribe-Post": "List-Unsubscribe=One-Click"}}, SendAs{AccountID: "client", Address: "news@client.test", FromName: "Client"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestACSRefusesAMailboxItCannotSendAsBeforeNetwork(t *testing.T) {
	s := acsFixture(t)
	s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("refused identity reached network")
		return nil, nil
	})
	for _, as := range []SendAs{{AccountID: "client"}, {Address: "News <news@client.test>"}, {Address: "not-a-mailbox"}, {Address: "news@client.test\r\nBcc:secret@example.test"}, {}} {
		if err := s.Send(context.Background(), Message{To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}, as); !IsPermanent(err) || !IsNotAccepted(err) {
			t.Fatalf("identity %+v was not refused: %v", as, err)
		}
	}
}

// TestTheRequestCarriesTheMessageAndNothingElse: the rest of the wire. The body
// is the message and nothing more: the recipient with its name, the subject, both
// bodies and the inline picture, the headers that say something, Reply-To only as
// replyTo, and the mailbox lowercased with no display name, which ACS takes from
// the address's registration. The request gives up 30 s after it starts, and a
// redirect is an answer, never a second request: the signed request does not
// leave the endpoint.
func TestTheRequestCarriesTheMessageAndNothingElse(t *testing.T) {
	data, uri := inlinePNG(t)
	s := acsFixture(t)
	var requests []string
	var payload map[string]any
	s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.Method+" "+r.URL.String())
		if len(requests) > 1 {
			return &http.Response{StatusCode: 307, Header: http.Header{"Location": []string{"https://elsewhere.test/emails:send"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) <= 29*time.Second || time.Until(deadline) > 30*time.Second {
			t.Errorf("the request gives up at %s (%v), want 30 s after it starts", deadline, ok)
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	msg := Message{IntentID: "wire:one", To: "Reader <reader@example.test>", Subject: "Welcome", TextBody: "Hello", HTMLBody: `<p>Hello</p><img src="` + uri + `">`, Headers: map[string]string{"Reply-To": "Help <help@client.test>", "List-Unsubscribe": "<https://example.test/u>"}}
	if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "News@Client.TEST", FromName: "Another Name"}); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{
		"senderAddress": "news@client.test",
		"recipients": {"to": [{"address": "reader@example.test", "displayName": "Reader"}]},
		"content": {"subject": "Welcome", "plainText": "Hello", "html": "<p>Hello</p><img src=\"cid:image-1@memql\">"},
		"headers": {"List-Unsubscribe": "<https://example.test/u>"},
		"replyTo": [{"address": "help@client.test", "displayName": "Help"}],
		"attachments": [{"name": "image-1@memql.png", "contentType": "image/png", "contentInBase64": %q, "contentId": "image-1@memql"}],
		"userEngagementTrackingDisabled": true
	}`, base64.StdEncoding.EncodeToString(data))), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(payload, want) {
		t.Fatalf("the body is\n%v\nwant\n%v", payload, want)
	}
	msg.IntentID = "wire:two"
	err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"})
	if len(requests) != 2 || !IsPermanent(err) || IsNotAccepted(err) {
		t.Fatalf("a redirect led to the requests %q (%v), want one more, to the endpoint, and an unconfirmed send", requests, err)
	}
}

// TestATextOnlyMessageNamesNoHTMLBody: Azure takes a message with either body. One
// with no HTML body leaves the field out: an empty one could be what a mail reader
// shows in place of the text.
func TestATextOnlyMessageNamesNoHTMLBody(t *testing.T) {
	s := acsFixture(t)
	var payload struct{ Content map[string]any }
	s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	if err := s.Send(context.Background(), Message{To: "reader@example.test", Subject: "Welcome", TextBody: "Hello"}, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"subject": "Welcome", "plainText": "Hello"}; !reflect.DeepEqual(payload.Content, want) {
		t.Fatalf("the content is %v, want %v", payload.Content, want)
	}
}

// TestNewACSSenderTellsItsRefusalsApart: an endpoint outside Azure or with a bare
// query mark, and a key that cannot sign, are two refusals, told apart, and
// neither holds the key. A good endpoint is kept without its trailing slash.
func TestNewACSSenderTellsItsRefusalsApart(t *testing.T) {
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	for _, endpoint := range []string{"https://client.communication.azure.com.evil.test", "https://x.communication.azure.com?"} {
		if _, err := NewACSSender(ACSConfig{Endpoint: endpoint, AccessKey: key}); !errors.Is(err, errEndpointInvalid) || strings.Contains(err.Error(), key) {
			t.Fatalf("the endpoint %q: %v, want the endpoint refused", endpoint, err)
		}
	}
	for _, bad := range []string{"", "not base64", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 31)))} {
		_, err := NewACSSender(ACSConfig{Endpoint: "https://client.communication.azure.com", AccessKey: bad})
		if !errors.Is(err, errAccessKeyInvalid) || errors.Is(err, errEndpointInvalid) || bad != "" && strings.Contains(err.Error(), bad) {
			t.Fatalf("the key %q: %v, want the key refused", bad, err)
		}
	}
	s, err := NewACSSender(ACSConfig{Endpoint: " https://client.communication.azure.com/ ", AccessKey: key})
	if err != nil {
		t.Fatalf("a good connection was refused: %v", err)
	}
	if s.cfg.Endpoint != "https://client.communication.azure.com" {
		t.Fatalf("a good connection keeps the endpoint %q, want it without its slash", s.cfg.Endpoint)
	}
}

// A refusal Azure answered with is a definite non-acceptance: the message may be
// submitted again. Only an answer that says nothing about acceptance -- none came
// back, a redirect, or 409 (Azure already has an operation under this
// Operation-Id) -- is ambiguous, and an ambiguous POST is never retried blindly.
func TestACSDoesNotRetryAmbiguousAcceptanceOrEchoProviderSecrets(t *testing.T) {
	for _, tc := range []struct {
		code                           int
		notAccepted, permanent, paused bool
	}{
		{code: 400, notAccepted: true, permanent: true},
		{code: 401, notAccepted: true, permanent: true},
		{code: 403, notAccepted: true, permanent: true},
		{code: 408, notAccepted: true},
		{code: 429, notAccepted: true, paused: true},
		{code: 500, notAccepted: true},
		{code: 503, notAccepted: true, paused: true},
		{code: 302, permanent: true},
		{code: 409, permanent: true},
	} {
		t.Run(http.StatusText(tc.code), func(t *testing.T) {
			s := acsFixture(t)
			s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.code, Header: http.Header{"Retry-After": []string{"15"}}, Body: io.NopCloser(strings.NewReader("private-body-and-credential"))}, nil
			})
			err := s.Send(context.Background(), Message{To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}, SendAs{AccountID: "client", Address: "news@client.test"})
			if err == nil || strings.Contains(err.Error(), "private-body") {
				t.Fatal("unsafe provider failure", err)
			}
			if IsNotAccepted(err) != tc.notAccepted || IsPermanent(err) != tc.permanent {
				t.Fatalf("not accepted %v, permanent %v, want %v and %v: %v", IsNotAccepted(err), IsPermanent(err), tc.notAccepted, tc.permanent, err)
			}
			if IsKeyRefused(err) != (tc.code == http.StatusUnauthorized || tc.code == http.StatusForbidden) {
				t.Fatal("said the wrong thing of the key", err)
			}
			if delay, throttle := IsThrottled(err); throttle != tc.paused || tc.paused && delay != 15*time.Second {
				t.Fatal("lost throttle", err)
			}
		})
	}
	s := acsFixture(t)
	s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("network secret") })
	err := s.Send(context.Background(), Message{To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}, SendAs{AccountID: "client", Address: "news@client.test"})
	if !IsPermanent(err) || IsNotAccepted(err) || strings.Contains(err.Error(), "network secret") {
		t.Fatal("uncertain POST must not blindly retry", err)
	}
}

// TestASendWithoutACampaignHasNoCampaignHeader: a single send (a welcome, an
// automation step) belongs to no campaign. An empty header says nothing, and is
// not sent.
func TestASendWithoutACampaignHasNoCampaignHeader(t *testing.T) {
	s := acsFixture(t)
	var headers map[string]any
	s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		headers, _ = payload["headers"].(map[string]any)
		return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	msg := Message{To: "reader@example.test", Subject: "Hello", TextBody: "Hello", Headers: map[string]string{
		"X-Campaign-Id": "", "List-Unsubscribe": "<https://example.test/u>", "List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
	}}
	if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil {
		t.Fatal(err)
	}
	if _, present := headers["X-Campaign-Id"]; present {
		t.Fatalf("an empty campaign header was sent: %v", headers)
	}
	if headers["List-Unsubscribe"] != "<https://example.test/u>" || headers["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" {
		t.Fatalf("the headers that say something were lost: %v", headers)
	}
}

// TestARefusedSendIsSubmittedAgainUnderItsOperationId: after Azure refused a
// delivery, its next submission goes -- rendered afresh, as a retry is (its links
// are minted again) -- under the receipt's Operation-Id, so a request Azure did
// accept despite answering with an error cannot be accepted a second time.
func TestARefusedSendIsSubmittedAgainUnderItsOperationId(t *testing.T) {
	for _, tc := range []struct {
		name       string
		code       int
		retryAfter string
		saved      string
	}{
		{"a refusal", 400, "", "rejected"},
		{"a throttle", 429, "15", "throttled"},
		{"a server error", 500, "", "rejected"},
		{"an unavailable service", 503, "", "rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := acsFixture(t)
			ops := s.operations.(*memoryACSOperations)
			var posted []string
			s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
				posted = append(posted, r.Header.Get("Operation-Id"))
				if len(posted) == 1 {
					return &http.Response{StatusCode: tc.code, Header: http.Header{"Retry-After": []string{tc.retryAfter}}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
				}
				return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			})
			msg := Message{IntentID: "campaign-single:refused", To: "reader@example.test", Subject: "Hello", TextBody: "Hello, token one"}
			if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); !IsNotAccepted(err) {
				t.Fatalf("a refusal is not a definite non-acceptance: %v", err)
			}
			if got := ops.rows[operationKey("client", msg.IntentID)].Status; got != tc.saved {
				t.Fatalf("the receipt says %q, want %q", got, tc.saved)
			}
			later := s.now().Add(time.Minute)
			s.now = func() time.Time { return later }
			msg.TextBody = "Hello, token two"
			if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil {
				t.Fatalf("the second submission: %v", err)
			}
			if len(posted) != 2 || posted[0] == "" || posted[0] != posted[1] {
				t.Fatalf("submissions went under Operation-Ids %q, want two under one", posted)
			}
			if got := ops.rows[operationKey("client", msg.IntentID)].Status; got != "accepted" {
				t.Fatalf("the receipt says %q after Azure accepted it, want accepted", got)
			}
		})
	}
}

// TestARevisedMessageGoesUnderAFreshOperationId: after Azure did not accept a
// delivery, its caller changed what the delivery sends (another sender, another
// template) and says so (Message.Revised). Only a refusal that proves Azure took
// nothing under the earlier Operation-Id -- a client refusal (a 4xx other than
// 408, 409 and 429) or a throttle (429), as the receipt recorded it -- gives the
// revised message a fresh id. After a server error, a timeout, a refusal the
// receipt recorded no class for, or Azure saying it had NO RECORD of the earlier
// submission (notfound), the id is kept: a first POST Azure took after all is
// matched by it, and the person gets at most the earlier message, once. The same
// message sent again keeps its id (TestARefusedSendIsSubmittedAgainUnderItsOperationId);
// a revised message whose earlier submission Azure may have accepted is not
// submitted at all.
func TestARevisedMessageGoesUnderAFreshOperationId(t *testing.T) {
	// Each case: Azure answers the first submission with code (Retry-After as
	// given), the receipt records what kind of refusal it was, and the revised
	// message goes under a fresh id only if that proves Azure took nothing under the
	// old one: a client refusal or a throttle. A server error can follow a request
	// Azure took, and a timeout says nothing either way: the id is kept, so a
	// request Azure did take is matched by it and not taken twice.
	for _, tc := range []struct {
		name, retryAfter, class string
		code                    int
		fresh                   bool
	}{
		{"after a client refusal (400)", "", "client", 400, true},
		{"after a throttle (429)", "15", "throttle", 429, true},
		{"not after a server error (503)", "", "server", 503, false},
		{"not after a server error that names a wait (503)", "15", "server", 503, false},
		{"not after a server error (504)", "", "server", 504, false},
		{"not after a timeout (408)", "", "", 408, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := acsFixture(t)
			ops := s.operations.(*memoryACSOperations)
			var posted []string
			s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
				posted = append(posted, r.Header.Get("Operation-Id"))
				if len(posted) == 1 {
					return &http.Response{StatusCode: tc.code, Header: http.Header{"Retry-After": []string{tc.retryAfter}}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
				}
				return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			})
			msg := Message{IntentID: "campaign-single:revised", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
			if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); !IsNotAccepted(err) {
				t.Fatalf("a %d is not a definite non-acceptance: %v", tc.code, err)
			}
			if got := ops.rows[operationKey("client", msg.IntentID)].Refusal; got != tc.class {
				t.Fatalf("the receipt records a %d as a %q refusal, want %q", tc.code, got, tc.class)
			}
			later := s.now().Add(time.Hour) // past any wait Azure named
			s.now = func() time.Time { return later }
			msg.Subject, msg.TextBody, msg.Revised = "Welcome", "Welcome aboard", true
			if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil {
				t.Fatalf("the revised message: %v", err)
			}
			if len(posted) != 2 || (posted[0] != posted[1]) != tc.fresh || !azureUUID.MatchString(posted[1]) {
				t.Fatalf("after a %d the earlier and the revised message went under Operation-Ids %q, want a fresh id: %v", tc.code, posted, tc.fresh)
			}
			if op := ops.rows[operationKey("client", msg.IntentID)]; op.ID != posted[1] || op.Status != "accepted" || op.Refusal != "" {
				t.Fatalf("the receipt is %+v, want the revised message's operation, accepted, with no refusal", op)
			}
		})
	}
	// A receipt written before refusals had a class says nothing that proves Azure
	// took nothing: the id is kept.
	for _, status := range []string{"rejected", "throttled"} {
		t.Run("not after a refusal of no recorded class ("+status+")", func(t *testing.T) {
			s := acsFixture(t)
			ops := s.operations.(*memoryACSOperations)
			msg := Message{IntentID: "campaign-single:revised-unclassified-" + status, To: "reader@example.test", Subject: "Welcome", TextBody: "Welcome aboard", Revised: true}
			op := "12345678-1234-1234-1234-123456789012"
			ops.rows = map[string]acsOperation{operationKey("client", msg.IntentID): {ID: op, AccountID: "client", Endpoint: s.cfg.Endpoint, Digest: "the earlier message", Intent: msg.IntentID, Status: status}}
			var posted []string
			s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
				posted = append(posted, r.Header.Get("Operation-Id"))
				return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			})
			if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil || len(posted) != 1 || posted[0] != op {
				t.Fatalf("a revised message after a %s receipt with no class went under %q (%v), want the receipt's id %q", status, posted, err, op)
			}
		})
	}
	// Azure had no operation under the receipt's id: the earlier POST was lost,
	// and may yet be taken.
	missing := func(t *testing.T) (*ACSSender, *memoryACSOperations, Message, acsOperation) {
		t.Helper()
		s := acsFixture(t)
		ops := s.operations.(*memoryACSOperations)
		msg := Message{IntentID: "campaign-single:revised-missing", DeliveryID: "delivery-1", To: "reader@example.test", Subject: "Welcome", TextBody: "Welcome aboard", Revised: true}
		earlier := acsOperation{ID: "12345678-1234-1234-1234-123456789012", AccountID: "client", Endpoint: s.cfg.Endpoint, Digest: "the earlier message", Intent: msg.IntentID,
			DeliveryID: "delivery-1", RecipientDigest: azureMailboxDigest("reader@example.test"), SenderDigest: azureMailboxDigest("news@client.test"),
			Status: "notfound", SubmittedAt: s.now().Add(-time.Hour)}
		ops.rows = map[string]acsOperation{operationKey("client", msg.IntentID): earlier}
		return s, ops, msg, earlier
	}
	t.Run("not after Azure had no record of the earlier one: same id", func(t *testing.T) {
		s, ops, msg, earlier := missing(t)
		var posted []string
		s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
			posted = append(posted, r.Header.Get("Operation-Id"))
			return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})
		if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "hello@client.test"}); err != nil {
			t.Fatalf("the revised message: %v", err)
		}
		if len(posted) != 1 || posted[0] != earlier.ID {
			t.Fatalf("after Azure had no record of the earlier submission the revised one went under %q, want the receipt's id %q", posted, earlier.ID)
		}
		if op := ops.rows[operationKey("client", msg.IntentID)]; op.ID != earlier.ID || op.Status != "accepted" || op.SenderDigest != azureMailboxDigest("hello@client.test") {
			t.Fatalf("the receipt is %+v, want the revised message accepted under the same id", op)
		}
	})
	t.Run("not after Azure had no record of the earlier one, which it then took late", func(t *testing.T) {
		s, ops, msg, earlier := missing(t)
		posts := 0
		s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
			posts++
			if got := r.Header.Get("Operation-Id"); got != earlier.ID {
				t.Errorf("the revised message went under %q, want the receipt's id %q", got, earlier.ID)
			}
			return &http.Response{StatusCode: 409, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})
		err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "hello@client.test"})
		if err == nil || IsNotAccepted(err) || !HeldEarlier(err) || posts != 1 {
			t.Fatalf("Azure holding the earlier submission under the id: %v after %d posts, want this message not taken and the earlier one being confirmed", err, posts)
		}
		// The receipt still describes the submission Azure holds, so its sender and
		// its acceptance time are the earlier message's, and nothing is said about
		// the revised one. The window for asking Azure about it starts at this POST.
		op := ops.rows[operationKey("client", msg.IntentID)]
		if op.ID != earlier.ID || op.Status != "unknown" || op.Digest != earlier.Digest || op.SenderDigest != earlier.SenderDigest || op.DeliveryID != earlier.DeliveryID || !op.HeldSubmittedAt.Equal(earlier.SubmittedAt) || !op.SubmittedAt.Equal(s.now()) {
			t.Fatalf("the receipt is %+v, want the earlier submission's, being confirmed (%+v)", op, earlier)
		}
		if outcome, _ := s.DeliveryOutcome(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); outcome != OutcomeUnknown {
			t.Fatalf("while Azure's outcome is being confirmed the delivery reads %v, want unknown", outcome)
		}
		// Once Azure says the earlier operation succeeded, the delivery was taken,
		// once, when the earlier message was submitted.
		op.Status = "succeeded"
		ops.rows[operationKey("client", msg.IntentID)] = op
		if outcome, _ := s.DeliveryOutcome(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); outcome != OutcomeAccepted {
			t.Fatalf("after Azure's answer the delivery reads %v, want accepted", outcome)
		}
		if at, err := s.AcceptedAt(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil || !at.Equal(earlier.SubmittedAt) {
			t.Fatalf("the delivery was taken at %s (%v), want when the earlier message was submitted", at, err)
		}
	})
	for _, status := range []string{"submitting", "unknown", "accepted", "succeeded"} {
		t.Run("not while Azure may have the earlier one ("+status+")", func(t *testing.T) {
			s := acsFixture(t)
			ops := s.operations.(*memoryACSOperations)
			msg := Message{IntentID: "campaign-single:revised-" + status, To: "reader@example.test", Subject: "Welcome", TextBody: "Welcome aboard", Revised: true}
			op := "12345678-1234-1234-1234-123456789012"
			ops.rows = map[string]acsOperation{operationKey("client", msg.IntentID): {ID: op, AccountID: "client", Endpoint: s.cfg.Endpoint, Digest: "the earlier message", Intent: msg.IntentID, Status: status}}
			posts := 0
			s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) {
				posts++
				return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			})
			if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err == nil || IsNotAccepted(err) || posts != 0 {
				t.Fatalf("a revised message whose earlier submission Azure may have: %v after %d posts, want it held back unsent", err, posts)
			}
			if got := ops.rows[operationKey("client", msg.IntentID)]; got.ID != op || got.Status != status {
				t.Fatalf("the receipt became %+v", got)
			}
		})
	}
}

// TestAnAcceptedSendSaysWhenAzureTookIt: the receipt of a send Azure accepted says
// when it was submitted, the time its acceptance is dated by. Nothing else does: a
// send not accepted, another account's, or one with no receipt answers the zero
// time.
func TestAnAcceptedSendSaysWhenAzureTookIt(t *testing.T) {
	submitted := time.Date(2026, 10, 1, 11, 59, 0, 0, time.UTC)
	for _, tc := range []struct {
		status  string
		account string
		want    time.Time
	}{
		{"accepted", "client", submitted},
		{"succeeded", "client", submitted},
		{"running", "client", submitted},
		{"unknown", "client", time.Time{}},
		{"rejected", "client", time.Time{}},
		{"accepted", "another", time.Time{}},
	} {
		t.Run(tc.status+" for "+tc.account, func(t *testing.T) {
			s := acsFixture(t)
			msg := Message{IntentID: "campaign-single:taken"}
			s.operations.(*memoryACSOperations).rows = map[string]acsOperation{operationKey("client", msg.IntentID): {ID: "12345678-1234-1234-1234-123456789012", AccountID: "client", Status: tc.status, SubmittedAt: submitted}}
			if got, err := s.AcceptedAt(context.Background(), msg, SendAs{AccountID: tc.account}); err != nil || !got.Equal(tc.want) {
				t.Fatalf("AcceptedAt = %s (%v), want %s", got, err, tc.want)
			}
		})
	}
	if got, err := acsFixture(t).AcceptedAt(context.Background(), Message{IntentID: "campaign-single:none"}, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil || !got.IsZero() {
		t.Fatalf("a send with no receipt says it was taken at %s (%v)", got, err)
	}
}

// TestAReceiptOfAnotherAccountReadsAsMissing: a receipt is read under the key of
// the account its caller names, and answers only if it names that account too,
// as a send checks: one that names another reads as no receipt at all.
func TestAReceiptOfAnotherAccountReadsAsMissing(t *testing.T) {
	s := acsFixture(t)
	msg := Message{IntentID: "campaign-single:another"}
	s.operations.(*memoryACSOperations).rows = map[string]acsOperation{operationKey("client", msg.IntentID): {ID: "12345678-1234-1234-1234-123456789012", AccountID: "another", Endpoint: s.cfg.Endpoint, Status: "accepted", SubmittedAt: s.now()}}
	if outcome, err := s.DeliveryOutcome(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil || outcome != OutcomeUnknown {
		t.Errorf("a receipt that names another account reads %v (%v), want unknown, as no receipt does", outcome, err)
	}
	if at, err := s.AcceptedAt(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil || !at.IsZero() {
		t.Errorf("a receipt that names another account says it was taken at %s (%v), want the zero time", at, err)
	}
}

// TestAnOperationIdIsRenewedOnlyWhileEveryPOSTUnderItTookNothing: the receipt's
// latest refusal is not enough. A revised message gets a fresh Operation-Id only
// while EVERY POST made under the receipt's current id provably took nothing --
// each was a client refusal or a throttle. A server error, a lost answer, Azure
// having no record (notfound), or a receipt written before the proof existed
// leaves a POST under the id that Azure may have taken, and a later refusal under
// the same id does not undo that: the id is kept, so that submission is matched by
// it and the person gets at most one message.
func TestAnOperationIdIsRenewedOnlyWhileEveryPOSTUnderItTookNothing(t *testing.T) {
	down := noConnection(t)["nobody listens"]
	answer := func(code int) *http.Response {
		header := http.Header{}
		if code == http.StatusTooManyRequests {
			header.Set("Retry-After", "15")
		}
		return &http.Response{StatusCode: code, Header: header, Body: io.NopCloser(strings.NewReader("{}"))}
	}
	for _, tc := range []struct {
		name string
		// seed is the status of a receipt already there, written before refusals
		// had a class or a proof; "" for none, the chain's first POST making it.
		seed  string
		chain []int // Azure's answers to the unchanged message, in order; 0 for none, no connection being made
		fresh bool  // whether the revised message then gets a fresh id
	}{
		{"504 then 429", "", []int{504, 429}, false},
		{"504 then 400", "", []int{504, 400}, false},
		{"notfound then 429", "notfound", []int{429}, false},
		{"unclassified rejected then 429", "rejected", []int{429}, false},
		{"unclassified rejected then 400", "rejected", []int{400}, false},
		{"400", "", []int{400}, true},
		{"400 then 429", "", []int{400, 429}, true},
		{"429", "", []int{429}, true},
		{"unreached", "", []int{0}, true},
		{"unreached then 400", "", []int{0, 400}, true},
		{"504 then unreached", "", []int{504, 0}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := acsFixture(t)
			ops := s.operations.(*memoryACSOperations)
			msg := Message{IntentID: "campaign-single:chain", To: "reader@example.test", Subject: "Hello", TextBody: "Hello", RetriesUnreached: true}
			first := ""
			if tc.seed != "" {
				first = "12345678-1234-1234-1234-123456789012"
				ops.rows = map[string]acsOperation{operationKey("client", msg.IntentID): {ID: first, AccountID: "client", Endpoint: s.cfg.Endpoint, Digest: "the first message", Intent: msg.IntentID, Status: tc.seed}}
			}
			answers := append(append([]int(nil), tc.chain...), http.StatusAccepted)
			var posted []string
			s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
				posted = append(posted, r.Header.Get("Operation-Id"))
				code := answers[0]
				answers = answers[1:]
				if code == 0 {
					return down.RoundTrip(r)
				}
				return answer(code), nil
			})
			clock := s.now()
			s.now = func() time.Time { return clock }
			for range tc.chain {
				if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); !IsNotAccepted(err) {
					t.Fatalf("an answer of the chain is not a definite non-acceptance: %v", err)
				}
				clock = clock.Add(time.Hour) // past any wait Azure named
			}
			if first == "" {
				first = posted[0]
			}
			for _, id := range posted {
				if id != first {
					t.Fatalf("the unchanged message moved off its Operation-Id: %q", posted)
				}
			}
			msg.Subject, msg.TextBody, msg.Revised = "Welcome", "Welcome aboard", true
			if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil {
				t.Fatalf("the revised message: %v", err)
			}
			if revised := posted[len(posted)-1]; (revised != first) != tc.fresh {
				t.Fatalf("after %s the revised message went under %q (the earlier id %q), want a fresh id: %v", tc.name, revised, first, tc.fresh)
			}
		})
	}
}

// TestAnAmbiguousAnswerIsNeverSubmittedAgain: no answer, a redirect and a 409 say
// nothing about whether Azure accepted the message. A second Send does not POST;
// it waits for Azure's own record of the operation.
func TestAnAmbiguousAnswerIsNeverSubmittedAgain(t *testing.T) {
	for name, answer := range map[string]func() (*http.Response, error){
		"no answer": func() (*http.Response, error) { return nil, errors.New("connection reset") },
		"a redirect": func() (*http.Response, error) {
			return &http.Response{StatusCode: 302, Body: io.NopCloser(strings.NewReader(""))}, nil
		},
		"a conflict": func() (*http.Response, error) {
			return &http.Response{StatusCode: 409, Body: io.NopCloser(strings.NewReader(""))}, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := acsFixture(t)
			posts := 0
			s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) { posts++; return answer() })
			msg := Message{IntentID: "campaign-single:ambiguous", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
			for range 2 {
				if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err == nil || IsNotAccepted(err) {
					t.Fatalf("an ambiguous answer reads as %v", err)
				}
			}
			if posts != 1 {
				t.Fatalf("an ambiguous submission was POSTed %d times", posts)
			}
			if outcome, err := s.DeliveryOutcome(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil || outcome != OutcomeUnknown {
				t.Fatalf("the outcome of an ambiguous submission is %v (%v), want unknown", outcome, err)
			}
		})
	}
}

// noConnection are the networks Azure cannot be reached on, by what goes wrong
// before a request has a connection to go out on.
func noConnection(t *testing.T) map[string]http.RoundTripper {
	t.Helper()
	listen := func() net.Listener {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	nobody, mute := listen(), listen()
	nobody.Close()
	go func() { // answers, and hangs up before the handshake
		for {
			conn, err := mute.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	nameless := &net.Dialer{Resolver: &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("no name server answers")
	}}}
	to := func(l net.Listener) *http.Transport {
		return &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, network, l.Addr().String())
		}}
	}
	return map[string]http.RoundTripper{
		"nobody listens":      to(nobody),
		"the handshake fails": to(mute),
		"no name resolves":    &http.Transport{DialContext: nameless.DialContext},
		"nobody ever answers": &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }},
	}
}

// TestASendThatNeverReachedAzureGoesAgain: with no connection made, nothing was
// submitted. To a caller that tries again by itself (Message.RetriesUnreached) the
// delivery reads as not accepted and not for good, and goes once when Azure can be
// reached.
func TestASendThatNeverReachedAzureGoesAgain(t *testing.T) {
	for name, down := range noConnection(t) {
		t.Run(name, func(t *testing.T) {
			s := acsFixture(t)
			s.client.Transport, s.client.Timeout = down, 100*time.Millisecond
			msg := Message{IntentID: "store-notice:unreached", To: "reader@example.test", Subject: "Hello", TextBody: "Hello", RetriesUnreached: true}
			as := SendAs{AccountID: "client", Address: "news@client.test"}
			err := s.Send(context.Background(), msg, as)
			if _, throttled := IsThrottled(err); !IsNotAccepted(err) || IsPermanent(err) || throttled {
				t.Fatalf("a send that never reached Azure reads as %v, want it not accepted, and not for good", err)
			}
			if outcome, err := s.DeliveryOutcome(context.Background(), msg, as); err != nil || outcome != OutcomeNotAccepted {
				t.Fatalf("its outcome is %v (%v), want not accepted", outcome, err)
			}
			posts := 0
			s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) {
				posts++
				return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			})
			for range 2 {
				if err := s.Send(context.Background(), msg, as); err != nil {
					t.Fatalf("the send once Azure can be reached: %v", err)
				}
			}
			if posts != 1 {
				t.Fatalf("Azure got the message %d times, want once", posts)
			}
		})
	}
}

// TestASendThatNeverReachedAzureIsInDoubtToAnyOtherCaller: a newsletter gives up
// after a few attempts, so an outage of minutes would end it. To a caller that does
// not say it tries again by itself, a send with no connection made is in doubt like
// any lost answer: it waits, however long, for Azure's record.
func TestASendThatNeverReachedAzureIsInDoubtToAnyOtherCaller(t *testing.T) {
	for name, down := range noConnection(t) {
		t.Run(name, func(t *testing.T) {
			s := acsFixture(t)
			s.client.Transport, s.client.Timeout = down, 100*time.Millisecond
			msg := Message{IntentID: "campaign-single:unreached", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
			as := SendAs{AccountID: "client", Address: "news@client.test"}
			posts := 0
			for range 2 { // and again once Azure can be reached
				if err := s.Send(context.Background(), msg, as); err == nil || IsNotAccepted(err) || !IsPermanent(err) {
					t.Fatalf("a send that never reached Azure reads as %v, want it in doubt", err)
				}
				if outcome, err := s.DeliveryOutcome(context.Background(), msg, as); err != nil || outcome != OutcomeUnknown {
					t.Fatalf("its outcome is %v (%v), want unknown", outcome, err)
				}
				s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) {
					posts++
					return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
				})
			}
			if posts != 0 {
				t.Fatalf("a delivery in doubt was submitted %d times before Azure's record decided it", posts)
			}
		})
	}
}

// TestAConnectionLostAfterItWasMadeIsInDoubt: Azure read the request before the
// connection went, so it may have taken the message.
func TestAConnectionLostAfterItWasMadeIsInDoubt(t *testing.T) {
	azure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		// Cut beneath TLS and at once, so the caller reads a reset.
		cut := conn.(interface{ NetConn() net.Conn }).NetConn().(*net.TCPConn)
		_ = cut.SetLinger(0)
		cut.Close()
	}))
	defer azure.Close()
	transport := azure.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.ServerName = "example.com" // the test certificate's
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, azure.Listener.Addr().String())
	}
	s := acsFixture(t)
	s.client.Transport = transport
	msg := Message{IntentID: "campaign-single:lost", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
	as := SendAs{AccountID: "client", Address: "news@client.test"}
	if err := s.Send(context.Background(), msg, as); err == nil || IsNotAccepted(err) || !IsPermanent(err) {
		t.Fatalf("a connection lost after the request reads as %v, want it in doubt", err)
	}
	if outcome, err := s.DeliveryOutcome(context.Background(), msg, as); err != nil || outcome != OutcomeUnknown {
		t.Fatalf("its outcome is %v (%v), want unknown", outcome, err)
	}
}

// TestAzureHavingNoRecordOfASendLetsItGoAgain: Azure is asked for the operation
// of a submission whose answer was lost. No record means Azure never took it, and
// the next submission goes under the same Operation-Id. An operation Azure took
// and could not finish goes again under a new one: its own id names that failed
// operation.
func TestAzureHavingNoRecordOfASendLetsItGoAgain(t *testing.T) {
	s := acsFixture(t)
	op := "12345678-1234-1234-1234-123456789012"
	s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"private"}}`))}, nil
	})
	if status, _, err := s.getOperation(context.Background(), op); err != nil || status != "notfound" {
		t.Fatalf("an operation Azure has no record of reads %q (%v), want notfound", status, err)
	}
	for _, tc := range []struct {
		status   string
		reuseID  bool
		outcome  Outcome
		resubmit bool
	}{
		{"notfound", true, OutcomeNotAccepted, true},
		{"failed", false, OutcomeNotAccepted, true},
		{"canceled", false, OutcomeNotAccepted, true},
		{"accepted", true, OutcomeAccepted, false},
		{"succeeded", true, OutcomeAccepted, false},
		{"unknown", true, OutcomeUnknown, false},
		{"unconfirmed", true, OutcomeUnknown, false},
	} {
		t.Run(tc.status, func(t *testing.T) {
			s := acsFixture(t)
			ops := s.operations.(*memoryACSOperations)
			msg := Message{IntentID: "campaign-single:" + tc.status, To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
			body := []byte(`{"stored":"elsewhere"}`)
			key := operationKey("client", msg.IntentID)
			ops.rows = map[string]acsOperation{key: {ID: op, AccountID: "client", Endpoint: s.cfg.Endpoint, Digest: fmt.Sprintf("%x", sha256.Sum256(body)), Intent: msg.IntentID, Status: tc.status}}
			if outcome, err := s.DeliveryOutcome(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil || outcome != tc.outcome {
				t.Fatalf("the outcome of a %s operation is %v (%v), want %v", tc.status, outcome, err, tc.outcome)
			}
			if outcome, _ := s.DeliveryOutcome(context.Background(), msg, SendAs{AccountID: "another"}); outcome != OutcomeUnknown {
				t.Fatalf("another account read this delivery's receipt: %v", outcome)
			}
			var posted []string
			s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
				posted = append(posted, r.Header.Get("Operation-Id"))
				return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			})
			err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"})
			if !tc.resubmit {
				if len(posted) != 0 {
					t.Fatalf("a %s delivery was submitted again", tc.status)
				}
				return
			}
			if err != nil || len(posted) != 1 {
				t.Fatalf("a %s delivery was not submitted again: %v, %d posts", tc.status, err, len(posted))
			}
			if (posted[0] == op) != tc.reuseID || !azureUUID.MatchString(posted[0]) {
				t.Fatalf("a %s delivery went under Operation-Id %q (the receipt's is %q)", tc.status, posted[0], op)
			}
		})
	}
}

// TestAReportOfAFailedOperationIsNotTheNextOnes: a delivery report is about the
// Operation-Id it names. A message sent again under a new one has no report until
// its own comes: the failed operation's would say it did not arrive.
func TestAReportOfAFailedOperationIsNotTheNextOnes(t *testing.T) {
	msg := Message{IntentID: "campaign-single:failed", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
	s, ops, posted := leftAt(t, msg, "failed")
	key, reported := operationKey("client", msg.IntentID), s.now().Add(-time.Minute)
	op := ops.rows[key]
	op.DeliveryStatus, op.DeliveryAt, op.DeliveryEvents = "failed", reported, map[string]time.Time{"failed": reported}
	ops.rows[key] = op
	if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil || len(*posted) != 1 {
		t.Fatalf("sent again: %v, with %d posts", err, len(*posted))
	}
	if now := ops.rows[key]; now.ID == op.ID || now.DeliveryStatus != "" || !now.DeliveryAt.IsZero() || len(now.DeliveryEvents) != 0 {
		t.Errorf("the receipt of %s says %q at %v %v, want no report yet", now.ID, now.DeliveryStatus, now.DeliveryAt, now.DeliveryEvents)
	}
}

// acsAnswer is how Azure answers a POST: its status and its Retry-After. The
// zero answer is none, no connection being made.
type acsAnswer struct {
	code       int
	retryAfter string
}

// acsRequest is a request that reached Azure: its method, the resource it went
// to and the Operation-Id it carried.
type acsRequest struct{ method, host, operation string }

// leftAt leaves msg's receipt at https://client.communication.azure.com: the
// resource answers the message with chain, in order, or the receipt is seed's, as
// Azure's record of the operation left it. It gives back that sender, the
// receipts, and the log of every request made by it or by a sender built from it
// (acsSenderAt). Azure accepts every POST after the chain.
func leftAt(t *testing.T, msg Message, seed string, chain ...acsAnswer) (*ACSSender, *memoryACSOperations, *[]acsRequest) {
	t.Helper()
	s := acsFixture(t)
	ops := s.operations.(*memoryACSOperations)
	if seed != "" {
		ops.rows = map[string]acsOperation{operationKey("client", msg.IntentID): {ID: "12345678-1234-1234-1234-123456789012", AccountID: "client", Endpoint: s.cfg.Endpoint, Digest: "the earlier message", Intent: msg.IntentID, Status: seed, SubmittedAt: s.now().Add(-time.Hour)}}
	}
	log := &[]acsRequest{}
	answers, down := chain, noConnection(t)["nobody listens"]
	s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		answer := acsAnswer{code: http.StatusAccepted}
		if len(answers) > 0 {
			answer, answers = answers[0], answers[1:]
		}
		if answer == (acsAnswer{}) {
			return down.RoundTrip(r)
		}
		*log = append(*log, acsRequest{r.Method, r.URL.Host, r.Header.Get("Operation-Id")})
		return &http.Response{StatusCode: answer.code, Header: http.Header{"Retry-After": []string{answer.retryAfter}}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	clock := s.now()
	s.now = func() time.Time { return clock }
	for i := range chain {
		if i > 0 {
			clock = clock.Add(time.Hour) // past any wait Azure named
		}
		if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); !IsNotAccepted(err) {
			t.Fatalf("answer %d of the chain is not a definite non-acceptance: %v", i+1, err)
		}
	}
	return s, ops, log
}

// acsSenderAt is the sender a changed connection builds, at endpoint, with s's
// key, clock, receipts and network.
func acsSenderAt(t *testing.T, s *ACSSender, endpoint string) *ACSSender {
	t.Helper()
	at, err := NewACSSender(ACSConfig{Endpoint: endpoint, AccessKey: base64.StdEncoding.EncodeToString(s.key)})
	if err != nil {
		t.Fatal(err)
	}
	at.now, at.operations, at.client.Transport = s.now, s.operations, s.client.Transport
	return at
}

// TestASendInDoubtIsNotSentToAnotherResource: a receipt's Operation-Id is matched
// only by the resource it was posted to, through its 409. After the connection
// moves to another resource, a delivery the old one may hold -- a server error, a
// timeout, a 503 that named a wait, Azure having no record of it, a client
// refusal after a server error -- is held in doubt (heldElsewhere): a send, and a
// reservation before it, get a permanent refusal that does not say it was not
// accepted, at once (not after the wait Azure named), with no request of any kind
// and its receipt exactly as it was. Its outcome reads unknown through the moved
// sender and not accepted through the old one.
func TestASendInDoubtIsNotSentToAnotherResource(t *testing.T) {
	for _, tc := range []struct {
		name  string
		seed  string
		chain []acsAnswer
	}{
		{"after a server error (500)", "", []acsAnswer{{500, ""}}},
		{"after a timeout (408)", "", []acsAnswer{{408, ""}}},
		{"after a server error that named a wait (503)", "", []acsAnswer{{503, "15"}}},
		{"after Azure had no record of it (notfound)", "notfound", nil},
		{"after a client refusal that followed a server error (504, then 400)", "", []acsAnswer{{504, ""}, {400, ""}}},
		{"after no connection that followed a server error (504, then none)", "", []acsAnswer{{504, ""}, {}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := Message{IntentID: "campaign-single:moved", To: "reader@example.test", Subject: "Hello", TextBody: "Hello", RetriesUnreached: true}
			s, ops, log := leftAt(t, msg, tc.seed, tc.chain...)
			moved := acsSenderAt(t, s, "https://moved.communication.azure.com")
			key := operationKey("client", msg.IntentID)
			before, _ := json.Marshal(ops.rows[key])
			writes, requests := ops.writes, len(*log)
			if _, _, err := moved.Reserve(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); !IsPermanent(err) || IsNotAccepted(err) {
				t.Fatalf("a delivery the old resource may hold, reserved through another: %v, want it held, permanently, and not as unaccepted", err)
			}
			if lockHeldBy(ops) {
				t.Fatal("the refused reservation kept the delivery's lock")
			}
			err := moved.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"})
			if !IsPermanent(err) || IsNotAccepted(err) {
				t.Fatalf("a delivery the old resource may hold, sent through another: %v, want it held, permanently, and not as unaccepted", err)
			}
			if made := (*log)[requests:]; len(made) != 0 {
				t.Fatalf("a delivery held in doubt made the requests %+v", made)
			}
			if after, _ := json.Marshal(ops.rows[key]); string(after) != string(before) || ops.writes != writes {
				t.Fatalf("the receipt became %s after %d writes, want it as it was: %s", after, ops.writes-writes, before)
			}
			if outcome, err := moved.DeliveryOutcome(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil || outcome != OutcomeUnknown {
				t.Fatalf("a delivery held in doubt reads %v (%v) through the moved sender, want unknown", outcome, err)
			}
			if outcome, err := s.DeliveryOutcome(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil || outcome != OutcomeNotAccepted {
				t.Fatalf("a delivery held in doubt reads %v (%v) through the old resource's sender, want not accepted", outcome, err)
			}
		})
	}
}

// TestASendThatTookNothingGoesToAnotherResource: after the connection moves to
// another resource, a delivery the old one provably holds nothing of reads not
// accepted and goes to the new one: every POST under its id was refused outright
// or throttled, or Azure recorded the operation failed or canceled. Those last go
// under a fresh Operation-Id, as anywhere: the old one names the failed
// operation.
func TestASendThatTookNothingGoesToAnotherResource(t *testing.T) {
	for _, tc := range []struct {
		name  string
		seed  string
		chain []acsAnswer
		fresh bool // whether the id must be a fresh one
	}{
		{"after a client refusal (400)", "", []acsAnswer{{400, ""}}, false},
		{"after a throttle (429)", "", []acsAnswer{{429, "15"}}, false},
		{"after no connection was made", "", []acsAnswer{{}}, false},
		{"after Azure recorded it failed", "failed", nil, true},
		{"after Azure recorded it canceled", "canceled", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := Message{IntentID: "campaign-single:moved", To: "reader@example.test", Subject: "Hello", TextBody: "Hello", RetriesUnreached: true}
			s, ops, log := leftAt(t, msg, tc.seed, tc.chain...)
			key := operationKey("client", msg.IntentID)
			old := ops.rows[key].ID
			moved := acsSenderAt(t, s, "https://moved.communication.azure.com")
			later := s.now().Add(time.Hour) // past any wait Azure named
			moved.now = func() time.Time { return later }
			if outcome, err := moved.DeliveryOutcome(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil || outcome != OutcomeNotAccepted {
				t.Fatalf("a delivery that took nothing reads %v (%v) through another resource's sender, want not accepted", outcome, err)
			}
			requests := len(*log)
			if err := moved.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil {
				t.Fatalf("a delivery that took nothing, sent through another resource: %v", err)
			}
			made := (*log)[requests:]
			if len(made) != 1 || made[0].method != http.MethodPost || made[0].host != "moved.communication.azure.com" || !azureUUID.MatchString(made[0].operation) {
				t.Fatalf("a delivery that took nothing made the requests %+v, want one POST to the new resource", made)
			}
			if tc.fresh && made[0].operation == old {
				t.Fatalf("an operation Azure recorded %s went again under its own id %q, want a fresh one", tc.seed, old)
			}
			if op := ops.rows[key]; op.ID != made[0].operation || op.Status != "accepted" || op.Endpoint != moved.cfg.Endpoint {
				t.Fatalf("the receipt is %+v, want the new resource's operation, accepted", op)
			}
		})
	}
}

// TestAConnectionToTheSameResourceIsNotAMove: the same resource is the same host
// name, in any case, and a bare colon after it names no port. A delivery Azure
// answered with a server error goes again there as it always has, once, under the
// receipt's Operation-Id, which that resource matches if it took the first POST.
// Once accepted, sending it again through the first spelling is no request.
func TestAConnectionToTheSameResourceIsNotAMove(t *testing.T) {
	for _, tc := range []struct{ name, endpoint string }{
		{"in upper case", "https://CLIENT.communication.azure.com"},
		{"with a bare colon", "https://client.communication.azure.com:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := Message{IntentID: "campaign-single:same", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
			s, ops, log := leftAt(t, msg, "", acsAnswer{500, ""})
			first := (*log)[0].operation
			same := acsSenderAt(t, s, tc.endpoint)
			requests := len(*log)
			if err := same.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil {
				t.Fatalf("a delivery after a server error, sent through the same resource %s: %v", tc.name, err)
			}
			if made := (*log)[requests:]; len(made) != 1 || made[0].method != http.MethodPost || made[0].operation != first {
				t.Fatalf("the same resource %s got the requests %+v, want one POST under the receipt's id %q", tc.name, made, first)
			}
			if op := ops.rows[operationKey("client", msg.IntentID)]; op.Status != "accepted" {
				t.Fatalf("the receipt says %q, want accepted", op.Status)
			}
			requests = len(*log)
			if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil {
				t.Fatalf("the accepted delivery, sent again through the first spelling: %v, want it known as accepted", err)
			}
			if made := (*log)[requests:]; len(made) != 0 {
				t.Fatalf("an accepted delivery made the requests %+v", made)
			}
		})
	}
}

func TestACSRejectsCredentialsDirectedOutsideAzure(t *testing.T) {
	for _, endpoint := range []string{"http://client.communication.azure.com", "https://communication.azure.com.evil.test", "https://client.communication.azure.com@evil.test", "https://client.communication.azure.com/path", "https://client.communication.azure.com?target=other", "https://client.communication.azure.com:443"} {
		cfg := acsFixture(t).cfg
		cfg.Endpoint = endpoint
		if _, err := NewACSSender(cfg); err == nil {
			t.Fatal("invalid endpoint accepted", endpoint)
		}
	}
}

// TestADeliveryAzureAskedToWaitIsRefusedBeforeItIsAttempted: after a throttle,
// Azure's receipt keeps the delivery waiting until the time Azure named. A caller
// that reserves the delivery before recording an attempt is refused there, with
// the wait, so it records no attempt and spends none; once the wait is over the
// delivery is reserved and submitted again.
func TestADeliveryAzureAskedToWaitIsRefusedBeforeItIsAttempted(t *testing.T) {
	s := acsFixture(t)
	ops := s.operations.(*memoryACSOperations)
	posts := 0
	s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) {
		posts++
		if posts == 1 {
			return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"600"}}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}
		return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	msg := Message{IntentID: "campaign-single:throttled", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
	if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); !IsNotAccepted(err) {
		t.Fatalf("a throttle is not a definite non-acceptance: %v", err)
	}
	start := s.now()
	later := start.Add(2 * time.Minute)
	s.now = func() time.Time { return later }
	_, _, err := s.Reserve(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"})
	if wait, throttled := IsThrottled(err); !throttled || !IsNotAccepted(err) || wait != 8*time.Minute {
		t.Fatalf("a delivery inside Azure's wait was reserved: %v (throttled %v, wait %s)", err, throttled, wait)
	}
	if !ops.gate.TryLock() {
		t.Fatal("the refusal kept the delivery's lock")
	}
	ops.gate.Unlock()
	later = start.Add(11 * time.Minute)
	reserved, release, err := s.Reserve(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"})
	if err != nil {
		t.Fatalf("a delivery whose wait is over was refused: %v", err)
	}
	err = s.Send(reserved, msg, SendAs{AccountID: "client", Address: "news@client.test"})
	release()
	if err != nil || posts != 2 {
		t.Fatalf("the delivery after its wait: %v, %d submissions", err, posts)
	}
}

// TestASenderWithNoRecordOfItsSubmissionsSaysSo: a sender that keeps no record of
// what it submitted can never say what became of a message, and says that, rather
// than "not yet".
func TestASenderWithNoRecordOfItsSubmissionsSaysSo(t *testing.T) {
	msg := Message{IntentID: "campaign-single:unrecorded", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
	s := acsFixture(t)
	s.operations = nil
	if outcome, err := s.DeliveryOutcome(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil || outcome != OutcomeUnrecorded {
		t.Fatalf("an Azure sender with no receipt storage answered %v (%v), want unrecorded", outcome, err)
	}
}

// TestAMessageOverTheSizeCapIsRefusedBeforeAnything: a request body over 10 MiB
// is refused for good, before any lock, receipt or request.
func TestAMessageOverTheSizeCapIsRefusedBeforeAnything(t *testing.T) {
	s := acsFixture(t)
	ops := s.operations.(*memoryACSOperations)
	s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("a message over the size cap reached the network")
		return nil, nil
	})
	msg := Message{IntentID: "campaign-single:oversize", To: "reader@example.test", Subject: "Hello", TextBody: strings.Repeat("a", 10<<20)}
	if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); !IsPermanent(err) || !IsNotAccepted(err) {
		t.Fatalf("a message over the size cap: %v, want a permanent refusal of a message not accepted", err)
	}
	if ops.locks != 0 || ops.writes != 0 {
		t.Fatalf("a message over the size cap took %d locks and made %d receipt writes, want none", ops.locks, ops.writes)
	}
}

// TestACSTracksAMessageOnlyWhenAsked: a message's opens and followed links are
// recorded when its caller asked for it, and never otherwise.
func TestACSTracksAMessageOnlyWhenAsked(t *testing.T) {
	for _, tracked := range []bool{false, true} {
		s := acsFixture(t)
		var payload map[string]any
		s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"status":"Running"}`))}, nil
		})
		if err := s.Send(t.Context(), Message{To: "reader@example.test", Subject: "News", TextBody: "Hello", Tracked: tracked}, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil {
			t.Fatal(err)
		}
		if payload["userEngagementTrackingDisabled"] != !tracked {
			t.Errorf("tracked %v: userEngagementTrackingDisabled is %v", tracked, payload["userEngagementTrackingDisabled"])
		}
	}
}

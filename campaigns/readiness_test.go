package campaigns

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/email"
)

// readiness_test.go -- campaignSendingReadiness: whether an organization can
// send now, asked of the caller's right to send there and answered without
// sending: the instance's email connection first, then its link key, then the
// sender when one is named.

// connectSentence is the reason of an instance with no email connection,
// spelled out here so that a change of wording is a change of a test.
const connectSentence = "Connect this instance to ACS with os-deploy email-connection."

// ambiguousSentence is the reason of an instance that holds more than one
// secret under one of the connection's names: reconnecting cannot help, so it
// is not the sentence that says to connect.
const ambiguousSentence = "The instance holds more than one secret under one of the connection's names, so it cannot tell which one sends."

// secretRead is the statement that reads the instance's secret rows of one
// name.
func secretRead(name string) string {
	return "concept==v1:platform:globalSecret&&payload.name==" + parser.QuoteString(name)
}

// secretRowOf is an instance secret row as a raw read answers it: its payload
// nested, the sealed value beside the fingerprint.
func secretRowOf(id, name, fingerprint string) map[string]any {
	return map[string]any{"id": "v1:platform:globalSecret:" + id, "concept": "v1:platform:globalSecret", "payload": map[string]any{
		"name": name, "encryptedValue": "sealed-" + id, "fingerprint": fingerprint, "kind": "vendor_api_key",
	}}
}

// connectedRows is a connection: one endpoint row and one key row, whose
// fingerprint is ...k3y9.
func connectedRows() map[string][]map[string]any {
	return map[string][]map[string]any{
		email.EndpointSecret:  {secretRowOf("endpoint-1", email.EndpointSecret, "...test")},
		email.AccessKeySecret: {secretRowOf("key-1", email.AccessKeySecret, "...k3y9")},
	}
}

// readinessWorker is a worker whose engine answers senderIdentityById for the
// senders given, and each of the connection's two secret reads with the rows
// connection holds for its name. The instance has made its link key, of
// fingerprint ...lnk1, with none before it, and the node reads it. Each
// organization's links open on a host that serves its site, on the link host
// fixture (fakes_test.go): self's on s1's shop.example.test, client-b's on
// s3's b-shop.example.test. Its caller may send in self and client-b.
func readinessWorker(t *testing.T, connection map[string][]map[string]any, senders ...map[string]any) (*Worker, *fakeEngine) {
	t.Helper()
	w, engine := identityWorker(t, senders...)
	for _, name := range []string{email.EndpointSecret, email.AccessKeySecret} {
		engine.answers[secretRead(name)] = fakeAnswer{rows: connection[name]}
	}
	engine.answers[secretRead(linkKeySecret)] = fakeAnswer{rows: []map[string]any{secretRowOf("link-1", linkKeySecret, "...lnk1")}}
	w.secret = readableLinkKey
	answerLinkHosts(t, engine)
	answerEmailLinks(t, engine, "self", "s1", "shop.example.test")
	answerEmailLinks(t, engine, "client-b", "s3", "b-shop.example.test")
	w.holder = registerHolder(linkHostRegister())
	w.capable = func(_ context.Context, account, verb, resource string) bool {
		return (account == "self" || account == "client-b") && (verb == auth.VerbUpdate && resource == auth.ResourceData || verb == auth.VerbRead && resource == appResource)
	}
	return w, engine
}

// readinessLinkKey is the link key a readiness worker's node reads.
const readinessLinkKey = "readiness-link-key-of-the-test-lnk1"

// readableLinkKey is a node that reads the link key and finds none before it;
// unreadableLinkKey, a node that reads neither.
func readableLinkKey(_ context.Context, name string) (string, error) {
	if name == linkKeySecret {
		return readinessLinkKey, nil
	}
	return "", memql.ErrVariableNotFound
}

func unreadableLinkKey(context.Context, string) (string, error) { return "", memql.ErrVariableNotFound }

// readinessOf runs campaignSendingReadiness as the owner, and answers its
// answer and the answer as it is sent.
func readinessOf(t *testing.T, w *Worker, args map[string]any) (map[string]any, string) {
	t.Helper()
	nodes, err := w.handleSendingReadiness(ownerCall(), args, 0)
	if err != nil {
		t.Fatalf("campaignSendingReadiness: %v", err)
	}
	if len(nodes) != 1 || nodes[0].ID != "campaignSendingReadiness" {
		t.Fatalf("expected one campaignSendingReadiness node, got %+v", nodes)
	}
	var answer map[string]any
	if err := json.Unmarshal(nodes[0].Payload, &answer); err != nil {
		t.Fatalf("decoding the answer: %v", err)
	}
	return answer, string(nodes[0].Payload)
}

// TestSendingReadinessUsesSelectedOrganizationAndNeverSends: readiness is the
// selected organization's, with the sender named for it, and asking writes
// nothing. Who may not send there is refused before anything is read.
func TestSendingReadinessUsesSelectedOrganizationAndNeverSends(t *testing.T) {
	discoverytest.BothWays(t, testSendingReadinessUsesSelectedOrganizationAndNeverSends)
}

func testSendingReadinessUsesSelectedOrganizationAndNeverSends(t *testing.T) {
	news := senderRow("news", "self", "news@example.test", "Example News", "active")
	for _, tc := range []struct {
		name, account, sender, answered, reason string
		connected                               bool
	}{
		{"self's sender in self", "self", "news", "self", "", true},
		{"no sender named", "self", "", "self", "", true},
		{"the organization named canonically", "v1:accounts:account:self", "news", "self", "", true},
		{"self's sender named for client-b", "client-b", "news", "client-b", "campaign and sending identity must belong to the same organization", true},
		{"no connection", "self", "news", "self", connectSentence, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var connection map[string][]map[string]any
			if tc.connected {
				connection = connectedRows()
			}
			w, engine := readinessWorker(t, connection, news)
			answer, _ := readinessOf(t, w, map[string]any{"accountId": tc.account, "senderIdentityId": tc.sender})
			if answer["ready"] != (tc.reason == "") || answer["reason"] != tc.reason || answer["accountId"] != tc.answered {
				t.Errorf("answered %v, want ready %v with the reason %q for %s", answer, tc.reason == "", tc.reason, tc.answered)
			}
			if writes := callsWithPrefix(engine, "mutation "); len(writes) != 0 {
				t.Errorf("readiness wrote: %v", writes)
			}
		})
	}

	for _, tc := range []struct {
		name, account, want string
		denied              bool
	}{
		{"an organization the caller may not send in", "client-b", without(errNoSendAuthority, "see").Error(), true},
		{"no organization", " ", "choose an organization", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, engine := readinessWorker(t, connectedRows(), news)
			// Here the caller may send in self alone.
			w.capable = func(_ context.Context, account, verb, resource string) bool {
				return account == "self" && verb == auth.VerbUpdate && resource == auth.ResourceData
			}
			_, err := w.handleSendingReadiness(ownerCall(), map[string]any{"accountId": tc.account, "senderIdentityId": "news"}, 0)
			if err == nil || err.Error() != tc.want || errors.Is(err, memql.ErrCapabilityNotHeld) != tc.denied || errors.Is(err, memql.ErrInvalidArgument) == tc.denied {
				t.Fatalf("error = %v, want %q, a refusal of permission %v", err, tc.want, tc.denied)
			}
			if len(engine.calls) != 0 {
				t.Errorf("a refused caller read %d statements", len(engine.calls))
			}
		})
	}
}

// TestSendingReadinessNamesTheSenderRefusal: a sender a send would refuse
// keeps the organization from being ready, and senderRefusal says what an
// automation holding its sends would say of it, so a page can flag the sender
// without reading the reason. A missing connection is the reason before the
// sender's, and the sender's refusal is still said.
func TestSendingReadinessNamesTheSenderRefusal(t *testing.T) {
	discoverytest.BothWays(t, testSendingReadinessNamesTheSenderRefusal)
}

func testSendingReadinessNamesTheSenderRefusal(t *testing.T) {
	senders := []map[string]any{
		senderRow("news", "self", "news@example.test", "Example News", "active"),
		senderRow("off", "self", "news@example.test", "Example News", "disabled"),
		senderRow("b-news", "client-b", "news@example.test", "B News", "active"),
	}
	const (
		turnedOff = "The sender news@example.test is turned off. Turn it on to send this email."
		gone      = "The sender of this email no longer exists. Choose another sender to send it."
	)
	for _, tc := range []struct {
		name, sender, refusal string
		ready                 bool
	}{
		{"an active sender", "news", "", true},
		{"a sender turned off", "off", turnedOff, false},
		{"a sender that no longer exists", "gone", gone, false},
		{"another organization's sender", "b-news", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := readinessWorker(t, connectedRows(), senders...)
			answer, _ := readinessOf(t, w, map[string]any{"accountId": "self", "senderIdentityId": tc.sender})
			reason, _ := answer["reason"].(string)
			if answer["ready"] != tc.ready || answer["senderRefusal"] != tc.refusal || tc.ready != (reason == "") || reason == connectSentence {
				t.Errorf("answered %v, want ready %v and the sender's refusal %q", answer, tc.ready, tc.refusal)
			}
		})
	}

	w, _ := readinessWorker(t, nil, senders...)
	answer, _ := readinessOf(t, w, map[string]any{"accountId": "self", "senderIdentityId": "off"})
	if answer["ready"] != false || answer["reason"] != connectSentence || answer["senderRefusal"] != turnedOff {
		t.Errorf("with no connection and a sender turned off, answered %v", answer)
	}
}

// TestSendingReadinessNeedsTheConnection: an instance is connected when each
// of the connection's two secrets is one row, read as the instance; the
// fingerprint is the key row's. A deleted row, another name and a node a raw
// read brings along are not rows of the secret. The answer never carries a
// sealed value.
func TestSendingReadinessNeedsTheConnection(t *testing.T) {
	discoverytest.BothWays(t, testSendingReadinessNeedsTheConnection)
}

func testSendingReadinessNeedsTheConnection(t *testing.T) {
	endpoint := secretRowOf("endpoint-1", email.EndpointSecret, "...test")
	key := secretRowOf("key-1", email.AccessKeySecret, "...k3y9")
	deleted := secretRowOf("key-0", email.AccessKeySecret, "...old0")
	deleted["deleted"] = true
	removed := secretRowOf("key-00", email.AccessKeySecret, "...old1")
	removed["payload"].(map[string]any)["deleted"] = true
	other := secretRowOf("other-1", "EMAIL_OTHER", "...othr")
	related := map[string]any{"id": "v1:identity:user:owner-1", "name": email.AccessKeySecret, "fingerprint": "...user"}
	flat := map[string]any{"id": "v1:platform:globalSecret:key-1", "name": email.AccessKeySecret, "encryptedValue": "sealed-key-1", "fingerprint": "...k3y9"}
	for _, tc := range []struct {
		name        string
		rows        map[string][]map[string]any
		connected   bool
		fingerprint string
		reason      string // the reason when not connected; connectSentence by default
	}{
		{"nothing stored", nil, false, "", ""},
		{"no key row", map[string][]map[string]any{email.EndpointSecret: {endpoint}}, false, "", ""},
		{"no endpoint row", map[string][]map[string]any{email.AccessKeySecret: {key}}, false, "", ""},
		{"both rows", connectedRows(), true, "...k3y9", ""},
		{"both rows, among what is not a row of the key", map[string][]map[string]any{
			email.EndpointSecret:  {endpoint, other},
			email.AccessKeySecret: {deleted, key, flat, removed, related, other},
		}, true, "...k3y9", ""},
		{"two key rows", map[string][]map[string]any{
			email.EndpointSecret:  {endpoint},
			email.AccessKeySecret: {key, secretRowOf("key-2", email.AccessKeySecret, "...k3y2")},
		}, false, "", ambiguousSentence},
		{"two endpoint rows", map[string][]map[string]any{
			email.EndpointSecret:  {endpoint, secretRowOf("endpoint-2", email.EndpointSecret, "...two")},
			email.AccessKeySecret: {key},
		}, false, "", ambiguousSentence},
		{"two key rows and no endpoint row", map[string][]map[string]any{
			email.AccessKeySecret: {key, secretRowOf("key-2", email.AccessKeySecret, "...k3y2")},
		}, false, "", connectSentence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, engine := readinessWorker(t, tc.rows)
			answer, sent := readinessOf(t, w, map[string]any{"accountId": "self"})
			connection, _ := answer["connection"].(map[string]any)
			if connection["connected"] != tc.connected || connection["fingerprint"] != tc.fingerprint || len(connection) != 2 {
				t.Errorf("connection = %v, want connected %v with the fingerprint %q", answer["connection"], tc.connected, tc.fingerprint)
			}
			want := ""
			if !tc.connected {
				if want = tc.reason; want == "" {
					want = connectSentence
				}
			}
			if answer["ready"] != tc.connected || answer["reason"] != want {
				t.Errorf("answered %v, want ready %v with the reason %q", answer, tc.connected, want)
			}
			if strings.Contains(sent, "sealed-") {
				t.Errorf("the answer carries a sealed value: %s", sent)
			}
			reads := callsWithPrefix(engine, "concept==v1:platform:globalSecret")
			if len(reads) != 4 {
				t.Fatalf("the secrets were read %d times, want once for each of the connection's two and the link key's two", len(reads))
			}
			for _, read := range reads {
				part := "connection"
				if read.statement == secretRead(linkKeySecret) || read.statement == secretRead(previousLinkKeySecret) {
					part = "link-key"
				}
				ac, _ := auth.AccessFromContext(read.ctx)
				if ac == nil || !ac.Synthetic || ac.UserId != "system:campaigns:"+part {
					t.Errorf("%s ran as %+v, want the instance's system:campaigns:%s", read.statement, ac, part)
				}
			}
		})
	}
}

// TestSendingReadinessAnswersAFailedSenderReadAsAnError: a sender read that
// fails is the node's failure, not a reason for the page. The caller is told a
// code and a reference, and the engine's words are never in an answer.
func TestSendingReadinessAnswersAFailedSenderReadAsAnError(t *testing.T) {
	discoverytest.BothWays(t, testSendingReadinessAnswersAFailedSenderReadAsAnError)
}

func testSendingReadinessAnswersAFailedSenderReadAsAnError(t *testing.T) {
	w, engine := readinessWorker(t, connectedRows())
	engine.answers[rendered(t, "query senderIdentityById", map[string]any{"senderIdentityId": "news"})] = fakeAnswer{err: errors.New("storage unavailable at db-7")}
	nodes, err := w.handleSendingReadiness(ownerCall(), map[string]any{"accountId": "self", "senderIdentityId": "news"}, 0)
	if err == nil {
		t.Fatalf("a failed sender read was answered: %+v", nodes)
	}
	if errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a failed read is a refusal or a permission: %v", err)
	}
	for _, node := range nodes {
		if strings.Contains(string(node.Payload), "storage unavailable") {
			t.Errorf("the answer carries the engine's words: %s", node.Payload)
		}
	}
}

// TestSendingReadinessNeedsTheLinkKey: an organization's links need the
// instance's link key: one row of EMAIL_LINK_KEY, read as the instance, beside
// at most one row of the key before it, and a key this node reads. The answer
// names whether the key is made, the fingerprints of the key and of the one
// before it, and whether this node reads it. With no key row the reason says
// to make it; with either name held twice, that the instance cannot tell which
// key links use, and nothing is made; with a key this node cannot read, that
// every node needs the same master key. The connection's reason comes first,
// and the sender's after. The answer never carries a sealed value or a key.
func TestSendingReadinessNeedsTheLinkKey(t *testing.T) {
	discoverytest.BothWays(t, testSendingReadinessNeedsTheLinkKey)
}

func testSendingReadinessNeedsTheLinkKey(t *testing.T) {
	const (
		makeLinkKeySentence   = "Make this instance's link key with os-deploy email-link-key."
		unreadableKeySentence = "This node cannot read the link key. Every node needs the same MEMQL_MASTER_KEY."
		turnedOff             = "The sender news@example.test is turned off. Turn it on to send this email."
	)
	current := secretRowOf("link-1", linkKeySecret, "...lnk1")
	previous := secretRowOf("link-0", previousLinkKeySecret, "...lnk0")
	readsBoth := func(_ context.Context, name string) (string, error) {
		return map[string]string{linkKeySecret: readinessLinkKey, previousLinkKeySecret: "readiness-link-key-before-it-lnk0"}[name], nil
	}
	notMade := map[string]any{"made": false, "fingerprint": "", "previous": "", "readable": false}
	for _, tc := range []struct {
		name              string
		current, previous []map[string]any
		secret            func(context.Context, string) (string, error)
		linkKey           map[string]any
		reason            string
	}{
		{"no key row", nil, nil, unreadableLinkKey, notMade, makeLinkKeySentence},
		{"a previous key alone", nil, []map[string]any{previous}, unreadableLinkKey, notMade, makeLinkKeySentence},
		{"a key and none before it", []map[string]any{current}, nil, readableLinkKey,
			map[string]any{"made": true, "fingerprint": "...lnk1", "previous": "", "readable": true}, ""},
		{"a key and the one before it", []map[string]any{current}, []map[string]any{previous}, readsBoth,
			map[string]any{"made": true, "fingerprint": "...lnk1", "previous": "...lnk0", "readable": true}, ""},
		{"a key this node cannot read", []map[string]any{current}, []map[string]any{previous}, unreadableLinkKey,
			map[string]any{"made": true, "fingerprint": "...lnk1", "previous": "...lnk0", "readable": false}, unreadableKeySentence},
		{"two key rows", []map[string]any{current, secretRowOf("link-2", linkKeySecret, "...lnk2")}, []map[string]any{previous}, readsBoth,
			map[string]any{"made": false, "fingerprint": "", "previous": "", "readable": true}, ambiguousKeySentence},
		{"two previous rows", []map[string]any{current}, []map[string]any{previous, secretRowOf("link-00", previousLinkKeySecret, "...ln00")}, readsBoth,
			map[string]any{"made": false, "fingerprint": "", "previous": "", "readable": true}, ambiguousKeySentence},
		{"two previous rows and no key row", nil, []map[string]any{previous, secretRowOf("link-00", previousLinkKeySecret, "...ln00")}, unreadableLinkKey,
			notMade, ambiguousKeySentence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, engine := readinessWorker(t, connectedRows())
			engine.answers[secretRead(linkKeySecret)] = fakeAnswer{rows: tc.current}
			engine.answers[secretRead(previousLinkKeySecret)] = fakeAnswer{rows: tc.previous}
			w.secret = tc.secret
			answer, sent := readinessOf(t, w, map[string]any{"accountId": "self"})
			if !reflect.DeepEqual(answer["linkKey"], tc.linkKey) {
				t.Errorf("linkKey = %v, want %v", answer["linkKey"], tc.linkKey)
			}
			if answer["ready"] != (tc.reason == "") || answer["reason"] != tc.reason {
				t.Errorf("answered %v, want ready %v with the reason %q", answer, tc.reason == "", tc.reason)
			}
			if strings.Contains(sent, "sealed-") || strings.Contains(sent, "readiness-link-key") {
				t.Errorf("the answer carries a sealed value or a key: %s", sent)
			}
			for _, name := range []string{linkKeySecret, previousLinkKeySecret} {
				reads := callsWithPrefix(engine, secretRead(name))
				if len(reads) != 1 {
					t.Fatalf("%s was read %d times, want once", name, len(reads))
				}
				ac, _ := auth.AccessFromContext(reads[0].ctx)
				if ac == nil || !ac.Synthetic || ac.UserId != "system:campaigns:link-key" || !memql.FreshReadFromContext(reads[0].ctx) {
					t.Errorf("%s was read as %+v, fresh %v, want the instance's system:campaigns:link-key, fresh",
						name, ac, memql.FreshReadFromContext(reads[0].ctx))
				}
			}
		})
	}

	// The connection's reason comes before the link key's, and the link key's
	// before the sender's, whose refusal is still said.
	w, engine := readinessWorker(t, nil, senderRow("off", "self", "news@example.test", "Example News", "disabled"))
	engine.answers[secretRead(linkKeySecret)] = fakeAnswer{}
	w.secret = unreadableLinkKey
	answer, _ := readinessOf(t, w, map[string]any{"accountId": "self", "senderIdentityId": "off"})
	if answer["reason"] != connectSentence || answer["senderRefusal"] != turnedOff || !reflect.DeepEqual(answer["linkKey"], notMade) {
		t.Errorf("with no connection, no link key and a sender turned off, answered %v", answer)
	}
	w, engine = readinessWorker(t, connectedRows(), senderRow("off", "self", "news@example.test", "Example News", "disabled"))
	engine.answers[secretRead(linkKeySecret)] = fakeAnswer{}
	w.secret = unreadableLinkKey
	answer, _ = readinessOf(t, w, map[string]any{"accountId": "self", "senderIdentityId": "off"})
	if answer["ready"] != false || answer["reason"] != makeLinkKeySentence || answer["senderRefusal"] != turnedOff {
		t.Errorf("with no link key and a sender turned off, answered %v", answer)
	}

	// A read of the key that fails is the node's failure, not a reason.
	w, _ = readinessWorker(t, connectedRows())
	w.secret = func(context.Context, string) (string, error) { return "", errors.New("storage unavailable at db-7") }
	if nodes, err := w.handleSendingReadiness(ownerCall(), map[string]any{"accountId": "self"}, 0); err == nil ||
		errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a failed read of the key answered %v (%v), want the node's error", nodes, err)
	}
}

// TestSendingReadinessNeedsTheLinkHost: an organization's links need the host
// they open on, set and still serving one of its live sites. The answer names
// the stored host, its site, bare, and whether the host serves it. With no
// host the reason says to choose one, and the hostname is empty; a host that
// stopped serving gives its sentence, which says to choose it again. The link
// key's reason comes before the host's, and the host's before the sender's,
// whose refusal is still said. The host, its site and its custom domain are
// read fresh as the instance, and a read of them that fails is the node's
// failure, not a reason.
func TestSendingReadinessNeedsTheLinkHost(t *testing.T) {
	discoverytest.BothWays(t, testSendingReadinessNeedsTheLinkHost)
}

func testSendingReadinessNeedsTheLinkHost(t *testing.T) {
	const (
		makeLinkKeySentence = "Make this instance's link key with os-deploy email-link-key."
		turnedOff           = "The sender news@example.test is turned off. Turn it on to send this email."
	)
	selfLinks := rendered(t, "query emailLinksForAccount", map[string]any{"accountId": "self"})
	noLinks := map[string]any{"hostname": "", "siteId": "", "serving": false}

	w, engine := readinessWorker(t, connectedRows())
	delete(engine.answers, selfLinks)
	answer, _ := readinessOf(t, w, map[string]any{"accountId": "self"})
	if answer["ready"] != false || answer["reason"] != chooseLinkHostSentence || !reflect.DeepEqual(answer["links"], noLinks) {
		t.Errorf("with no link host, answered %v, want not ready, %q, and the links %v", answer, chooseLinkHostSentence, noLinks)
	}

	for _, tc := range []struct {
		name, site, hostname, reason string
	}{
		{"its site's production hostname", "s1", "shop.example.test", ""},
		{"a live custom domain of its site", "s1", "www.shop.example", ""},
		{"a custom domain being removed", "s1", "old.shop.example", notServingSentence("old.shop.example", "shop.example.test") + chooseAgainSentence},
		{"a site that is not live", "s4", "draft.example.test", "The site draft.example.test is not live, so its email links would not open." + chooseAgainSentence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, engine := readinessWorker(t, connectedRows())
			answerEmailLinks(t, engine, "self", tc.site, tc.hostname)
			for _, account := range []string{"self", "v1:accounts:account:self"} {
				answer, _ := readinessOf(t, w, map[string]any{"accountId": account})
				links := map[string]any{"hostname": tc.hostname, "siteId": tc.site, "serving": tc.reason == ""}
				if answer["ready"] != (tc.reason == "") || answer["reason"] != tc.reason || !reflect.DeepEqual(answer["links"], links) {
					t.Errorf("for %s, answered %v, want ready %v with the reason %q and the links %v", account, answer, tc.reason == "", tc.reason, links)
				}
			}
			linkHostReadsAsTheInstance(t, engine)
		})
	}

	// The link key's reason comes before the host's, and the host's before the
	// sender's, whose refusal is still said.
	w, engine = readinessWorker(t, connectedRows(), senderRow("off", "self", "news@example.test", "Example News", "disabled"))
	engine.answers[secretRead(linkKeySecret)] = fakeAnswer{}
	w.secret = unreadableLinkKey
	delete(engine.answers, selfLinks)
	answer, _ = readinessOf(t, w, map[string]any{"accountId": "self", "senderIdentityId": "off"})
	if answer["reason"] != makeLinkKeySentence || answer["senderRefusal"] != turnedOff || !reflect.DeepEqual(answer["links"], noLinks) {
		t.Errorf("with no link key, no link host and a sender turned off, answered %v", answer)
	}
	w, engine = readinessWorker(t, connectedRows(), senderRow("off", "self", "news@example.test", "Example News", "disabled"))
	delete(engine.answers, selfLinks)
	answer, _ = readinessOf(t, w, map[string]any{"accountId": "self", "senderIdentityId": "off"})
	if answer["ready"] != false || answer["reason"] != chooseLinkHostSentence || answer["senderRefusal"] != turnedOff {
		t.Errorf("with no link host and a sender turned off, answered %v", answer)
	}

	// A read of the host that fails is the node's failure, not a reason.
	for name, read := range map[string]string{
		"the link host": selfLinks,
		"its site":      rendered(t, "query siteById", map[string]any{"siteId": "v1:deployables:site:s1"}),
	} {
		w, engine := readinessWorker(t, connectedRows())
		engine.answers[read] = fakeAnswer{err: errors.New("storage unavailable at db-7")}
		if nodes, err := w.handleSendingReadiness(ownerCall(), map[string]any{"accountId": "self"}, 0); err == nil ||
			errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("a failed read of %s answered %v (%v), want the node's error", name, nodes, err)
		}
	}
}

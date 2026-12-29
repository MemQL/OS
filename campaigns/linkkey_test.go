package campaigns

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// linkkey_test.go -- campaignLinkKey: the instance's link key, made inside the
// instance by its signed-in owner alone, and rotated keeping the key it
// replaces, with only fingerprints in any answer; and the key as a node reads
// it.

// The sentences of the link key, spelled out here so that a change of wording
// is a change of a test.
const (
	rotateNothingSentence = "This instance has no link key to rotate. Run os-deploy email-link-key without --rotate to make one."
	ambiguousKeySentence  = "The instance holds more than one EMAIL_LINK_KEY or EMAIL_LINK_KEY_PREVIOUS secret, so it cannot tell which one links use."
	linkKeyBusySentence   = "Someone else is changing this instance's link key. Try again in a moment."
)

// keyExistsSentence is the refusal of a second key while one is held, which
// names the held key by its fingerprint.
func keyExistsSentence(fingerprint string) string {
	return "This instance already has a link key (" + fingerprint + "). Use --rotate to replace it; the current key is kept as the previous one."
}

// linkKeyForm is a key as the instance makes it: 32 bytes in base64url
// without padding. freshSecretID is the id of a row written where none was,
// rand.Text's.
var (
	linkKeyForm   = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	freshSecretID = regexp.MustCompile(`^[A-Z2-7]{26}$`)
)

// secretTable stands in for the engine behind the link key's Store. It keeps
// the instance secrets each mutation setGlobalSecret writes, by id, and
// answers a read of the secrets of one name with their rows as a raw read
// answers them, the payload nested, in the order they were first written. It
// records every statement with the context it ran on and how many locks gate
// held as it ran; refuse, when set, fails a write instead of keeping it.
type secretTable struct {
	mu     sync.Mutex
	ids    []string
	rows   map[string]map[string]any // each row's payload, by bare id
	calls  []tableCall
	gate   *holdLog
	refuse func(args map[string]any) error
}

// tableCall is one statement the secret table was given.
type tableCall struct {
	ctx       context.Context
	statement string
	held      int
}

func (s *secretTable) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	held := 0
	if s.gate != nil {
		_, held = s.gate.snapshot()
	}
	s.calls = append(s.calls, tableCall{ctx: ctx, statement: statement, held: held})
	if strings.HasPrefix(statement, "mutation ") {
		_, name, args := parseRenderedCall(statement)
		if name != "setGlobalSecret" {
			return nil, fmt.Errorf("the secret table keeps no %s", name)
		}
		if s.refuse != nil {
			if err := s.refuse(args); err != nil {
				return nil, err
			}
		}
		payload := maps.Clone(args)
		delete(payload, "id")
		s.keep(str(args, "id"), payload)
		return memql.NewResultWithOutput(nil), nil
	}
	var rows []any
	for _, id := range s.ids {
		if payload := s.rows[id]; secretRead(str(payload, "name")) == statement {
			rows = append(rows, map[string]any{"id": "v1:platform:globalSecret:" + id, "concept": "v1:platform:globalSecret", "payload": maps.Clone(payload)})
		}
	}
	return memql.NewResultWithOutput(rows), nil
}

// keep stores a row's payload under its id. Its caller holds s.mu.
func (s *secretTable) keep(id string, payload map[string]any) {
	if _, ok := s.rows[id]; !ok {
		s.ids = append(s.ids, id)
	}
	s.rows[id] = payload
}

// seal stores a row of the secret name under id, sealing value as a writer of
// setGlobalSecret does.
func (s *secretTable) seal(t *testing.T, id, name, value string) {
	t.Helper()
	cipher, fingerprint, err := secret.Encrypt(value)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keep(id, map[string]any{"name": name, "encryptedValue": cipher, "fingerprint": fingerprint, "kind": "signing_key", "addedBy": "owner-0"})
}

// row is the payload stored under id.
func (s *secretTable) row(id string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.rows[id])
}

// statements are every statement the table was given, in order.
func (s *secretTable) statements() []tableCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

// writes are the table's writes, in order, each with its arguments.
func (s *secretTable) writes() []map[string]any {
	var writes []map[string]any
	for _, call := range s.statements() {
		if strings.HasPrefix(call.statement, "mutation ") {
			_, _, args := parseRenderedCall(call.statement)
			writes = append(writes, args)
		}
	}
	return writes
}

// resolve reads a secret's value as the instance's resolver does: the first
// row of the name, opened under the master key.
func (s *secretTable) resolve(_ context.Context, name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.ids {
		if payload := s.rows[id]; str(payload, "name") == name {
			return secret.Decrypt(str(payload, "encryptedValue"))
		}
	}
	return "", memql.ErrVariableNotFound
}

// linkKeyWorker is a worker on an empty secret table, whose locks are
// recorded, under a master key of the test's own.
func linkKeyWorker(t *testing.T) (*Worker, *secretTable, *holdLog) {
	t.Helper()
	t.Setenv("MEMQL_MASTER_KEY", strings.Repeat("ab", 32))
	gate := &holdLog{}
	table := &secretTable{rows: map[string]map[string]any{}, gate: gate}
	return &Worker{store: NewStore(table), hold: gate.hold, capable: ticked("link-key")}, table, gate
}

// linkKeyAs runs campaignLinkKey as the caller of ctx, and answers its reply
// and the reply as it is sent.
func linkKeyAs(t *testing.T, w *Worker, ctx context.Context, rotate bool) (map[string]any, string, error) {
	t.Helper()
	nodes, err := w.handleLinkKey(ctx, map[string]any{"rotate": rotate}, 0)
	if err != nil {
		return nil, "", err
	}
	if len(nodes) != 1 || nodes[0].ID != "campaignLinkKey" || nodes[0].Concept != "integration:campaigns:campaignLinkKey" {
		t.Fatalf("expected one campaignLinkKey node, got %+v", nodes)
	}
	var reply map[string]any
	if err := json.Unmarshal(nodes[0].Payload, &reply); err != nil {
		t.Fatalf("decoding the reply: %v", err)
	}
	return reply, string(nodes[0].Payload), nil
}

// openedKey is the key a sealed value holds, which must be a key as the
// instance makes one: 43 characters of base64url, 32 bytes.
func openedKey(t *testing.T, sealed any) string {
	t.Helper()
	key, err := secret.Decrypt(fmt.Sprint(sealed))
	if err != nil {
		t.Fatalf("the sealed key does not open: %v", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(key)
	if !linkKeyForm.MatchString(key) || err != nil || len(raw) != 32 {
		t.Fatalf("the key is %d characters of %d bytes (%v), want 43 characters of base64url and 32 bytes", len(key), len(raw), err)
	}
	return key
}

// TestLinkKeyIsMadeInTheInstance: only a signed-in cluster owner makes the
// link key. Nobody, a developer, a synthetic owner, an owner with no user and
// the instance itself are refused before any lock is taken or anything read.
// The owner's key is 32 random bytes, sealed and written once, as the owner,
// under the lock campaign-link-key, after both names were read fresh as the
// instance; the answer is its fingerprint and never the key. A second key is
// refused while one is held, and a lock somebody else holds is a sentence.
func TestLinkKeyIsMadeInTheInstance(t *testing.T) {
	discoverytest.BothWays(t, testLinkKeyIsMadeInTheInstance)
}

func testLinkKeyIsMadeInTheInstance(t *testing.T) {
	instance, err := memql.ContextAsInstance(context.Background(), "system:campaigns:link-key")
	if err != nil {
		t.Fatal(err)
	}
	as := func(ac *auth.AccessContext) context.Context { return auth.ContextWithAccess(context.Background(), ac) }
	for name, ctx := range map[string]context.Context{
		"no access":             context.Background(),
		"a developer":           as(&auth.AccessContext{UserId: "developer-1", Role: auth.RoleDeveloper}),
		"a synthetic owner":     as(&auth.AccessContext{UserId: "owner-1", Role: auth.RoleOwner, Synthetic: true}),
		"an owner with no user": as(&auth.AccessContext{Role: auth.RoleOwner}),
		"the instance":          instance,
	} {
		t.Run(name, func(t *testing.T) {
			w, table, gate := linkKeyWorker(t)
			for _, rotate := range []bool{false, true} {
				reply, _, err := linkKeyAs(t, w, ctx, rotate)
				if !errors.Is(err, memql.ErrCapabilityNotHeld) && !(auth.PlacesDecide() && strings.HasPrefix(err.Error(), auth.PersonSessionRequired)) || errors.Is(err, memql.ErrInvalidArgument) || reply != nil {
					t.Errorf("rotate %v answered %v (%v), want a refusal of a capability not held", rotate, reply, err)
				}
			}
			if taken, _ := gate.snapshot(); len(taken) != 0 || len(table.statements()) != 0 {
				t.Errorf("a refused caller took the locks %v and ran %d statements", taken, len(table.statements()))
			}
		})
	}

	w, table, gate := linkKeyWorker(t)
	reply, sent, err := linkKeyAs(t, w, signedIn("owner-1", auth.RoleOwner, nil), false)
	if err != nil {
		t.Fatalf("the owner's call: %v", err)
	}
	calls := table.statements()
	if len(calls) != 3 {
		t.Fatalf("the owner's call ran %d statements, want the two names read and one write", len(calls))
	}
	for i, name := range []string{linkKeySecret, previousLinkKeySecret} {
		read := calls[i]
		ac, _ := auth.AccessFromContext(read.ctx)
		if read.statement != secretRead(name) || read.held != 1 || ac == nil || !ac.Synthetic || ac.UserId != "system:campaigns:link-key" ||
			!memql.FreshReadFromContext(read.ctx) {
			t.Errorf("read %d was %s, holding %d locks, as %+v, fresh %v; want %s under the lock, as the instance's system:campaigns:link-key, fresh",
				i, read.statement, read.held, ac, memql.FreshReadFromContext(read.ctx), name)
		}
	}
	written, writer := calls[2], "owner-1"
	if auth.PlacesDecide() { // the instance writes it for them, and it says who made it
		writer = "system:campaigns:link-key"
	}
	ac, _ := auth.AccessFromContext(written.ctx)
	if !strings.HasPrefix(written.statement, "mutation setGlobalSecret(") || written.held != 1 || ac == nil || ac.UserId != writer || ac.Synthetic != auth.PlacesDecide() {
		t.Errorf("the key was written holding %d locks, as %+v: want under campaign-link-key, as the owner", written.held, ac)
	}
	if taken, held := gate.snapshot(); !slices.Equal(taken, []string{"campaign-link-key"}) || held != 0 {
		t.Errorf("the locks taken were %v, %d still held; want campaign-link-key, given back", taken, held)
	}
	args := table.writes()[0]
	if id := str(args, "id"); args["name"] != linkKeySecret || args["kind"] != "signing_key" || args["addedBy"] != "owner-1" || len(args) != 6 ||
		!freshSecretID.MatchString(id) {
		t.Errorf("the key was written as %s under the id %q, kind %v, added by %v, with %d arguments; want EMAIL_LINK_KEY under a fresh id, signing_key, by owner-1",
			args["name"], id, args["kind"], args["addedBy"], len(args))
	}
	key := openedKey(t, args["encryptedValue"])
	if args["fingerprint"] != secret.Fingerprint(key) {
		t.Errorf("the key was written with the fingerprint %v, want its own", args["fingerprint"])
	}
	if reply["reason"] != "ok" || reply["status"] != "made" || reply["fingerprint"] != secret.Fingerprint(key) || reply["previous"] != "" || reply["dropped"] != "" {
		t.Errorf("the owner's call answered %s, want ok, made, with the key's fingerprint and no other", sent)
	}
	if strings.Contains(sent, key) || strings.Contains(sent, str(args, "encryptedValue")) {
		t.Error("the answer carries the key")
	}

	again, sent, err := linkKeyAs(t, w, signedIn("owner-1", auth.RoleOwner, nil), false)
	if err != nil || again["reason"] != "link_key_exists" || again["message"] != keyExistsSentence(secret.Fingerprint(key)) || len(again) != 2 {
		t.Errorf("a second key answered %s (%v), want link_key_exists and its sentence", sent, err)
	}
	if writes := table.writes(); len(writes) != 1 {
		t.Errorf("a second key wrote %d times in all, want the first write alone", len(writes))
	}

	other, otherTable, _ := linkKeyWorker(t)
	if _, _, err := linkKeyAs(t, other, signedIn("owner-1", auth.RoleOwner, nil), false); err != nil {
		t.Fatalf("the other instance's key: %v", err)
	}
	if otherArgs := otherTable.writes()[0]; openedKey(t, otherArgs["encryptedValue"]) == key || otherArgs["id"] == args["id"] {
		t.Error("two instances made the same key, or wrote it under the same id")
	}

	busy, busyTable, busyGate := linkKeyWorker(t)
	busyGate.err = fmt.Errorf("%w: lock wait ended", memql.ErrWriteGateBusy)
	_, _, err = linkKeyAs(t, busy, signedIn("owner-1", auth.RoleOwner, nil), false)
	refusedAs(t, err, linkKeyBusySentence)
	if calls := busyTable.statements(); len(calls) != 0 {
		t.Errorf("a call that found the lock busy ran %d statements", len(calls))
	}
}

// TestNeitherABadgeNorAProgramMakesALinkKey: the key lasts longer than a badge at a
// shared terminal or a program that runs for a person. So neither makes it or rotates
// it for an owner, whatever role the terminal leaves them. Both are told that the owner
// does it signed in as themselves, before any lock is taken or anything read.
func TestNeitherABadgeNorAProgramMakesALinkKey(t *testing.T) {
	discoverytest.BothWays(t, testNeitherABadgeNorAProgramMakesALinkKey)
}

func testNeitherABadgeNorAProgramMakesALinkKey(t *testing.T) {
	for who, claims := range map[string]map[string]any{
		"a badge limited to owner":     {"class": "badge", "role_ceiling": "owner"},
		"a badge limited to developer": {"class": "badge", "role_ceiling": "developer"},
		"a program":                    {"class": "app_session"},
	} {
		claims["sub"], claims["role"] = "owner-1", "owner"
		ctx := auth.ContextWithAccess(context.Background(), auth.FallbackFromClaims(claims))
		w, table, gate := linkKeyWorker(t)
		for _, rotate := range []bool{false, true} {
			reply, _, err := linkKeyAs(t, w, ctx, rotate)
			if !auth.IsPersonSessionRequired(err) || reply != nil {
				t.Errorf("rotate %v by %s answered %v (%v), want its refusal", rotate, who, reply, err)
			}
		}
		if taken, _ := gate.snapshot(); len(taken) != 0 || len(table.statements()) != 0 {
			t.Errorf("%s took the locks %v and ran %d statements", who, taken, len(table.statements()))
		}
	}
}

// TestRotationKeepsThePreviousKey: a rotation first copies the current row's
// sealed value, as it is, to EMAIL_LINK_KEY_PREVIOUS, over the previous row
// when there is one and else under a fresh id, and then writes a new key over
// the current row. No key is read to do it: the copy opens to the same key.
// The answer names the new key, the key kept and the key dropped. With no key
// to rotate, or a name held twice, nothing is written, and a node that cannot
// seal a key, or that lost its lock, writes nothing either. A rotation cut
// between its two writes leaves both names on one key, and the next one
// finishes it, dropping no key: the key it keeps is the one both names held.
func TestRotationKeepsThePreviousKey(t *testing.T) {
	discoverytest.BothWays(t, testRotationKeepsThePreviousKey)
}

func testRotationKeepsThePreviousKey(t *testing.T) {
	k0, k1 := strings.Repeat("a", 39)+"Key0", strings.Repeat("b", 39)+"Key1"
	noKeyRead := func(_ context.Context, name string) (string, error) {
		t.Errorf("the rotation read the secret %s", name)
		return "", memql.ErrVariableNotFound
	}

	w, table, _ := linkKeyWorker(t)
	w.secret = noKeyRead
	table.seal(t, "c1", linkKeySecret, k1)
	c1 := table.row("c1")
	reply, sent, err := linkKeyAs(t, w, signedIn("owner-1", auth.RoleOwner, nil), true)
	writes := table.writes()
	if err != nil || len(writes) != 2 {
		t.Fatalf("the rotation answered %s (%v) after %d writes, want two", sent, err, len(writes))
	}
	kept, made := writes[0], writes[1]
	if kept["name"] != previousLinkKeySecret || kept["id"] == "c1" || !freshSecretID.MatchString(str(kept, "id")) ||
		kept["encryptedValue"] != c1["encryptedValue"] || kept["fingerprint"] != c1["fingerprint"] || kept["kind"] != "signing_key" || kept["addedBy"] != "owner-1" {
		t.Errorf("the first write is %v under %v, want EMAIL_LINK_KEY_PREVIOUS under a fresh id, holding c1's sealed value and fingerprint", kept["name"], kept["id"])
	}
	k2 := openedKey(t, made["encryptedValue"])
	if made["name"] != linkKeySecret || made["id"] != "c1" || k2 == k1 || made["fingerprint"] != secret.Fingerprint(k2) {
		t.Errorf("the second write is %v under %v, want a new EMAIL_LINK_KEY over c1", made["name"], made["id"])
	}
	for _, call := range table.statements() {
		if call.held != 1 {
			t.Errorf("%.40s ran holding %d locks, want campaign-link-key", call.statement, call.held)
		}
	}
	if reply["reason"] != "ok" || reply["status"] != "rotated" || reply["fingerprint"] != secret.Fingerprint(k2) ||
		reply["previous"] != secret.Fingerprint(k1) || reply["dropped"] != "" {
		t.Errorf("the rotation answered %s, want rotated with the new key's fingerprint, the kept key's, and nothing dropped", sent)
	}
	if strings.Contains(sent, k1) || strings.Contains(sent, k2) {
		t.Error("the answer carries a key")
	}
	w.secret = table.resolve
	if keys, err := w.linkKeys(context.Background()); err != nil || keys != (linkKeys{Current: k2, Previous: k1}) {
		t.Errorf("after the rotation the node reads the keys of fingerprints %s and %s (%v), want the new key and the one it replaced",
			secret.Fingerprint(keys.Current), secret.Fingerprint(keys.Previous), err)
	}

	w, table, _ = linkKeyWorker(t)
	w.secret = noKeyRead
	table.seal(t, "c1", linkKeySecret, k1)
	table.seal(t, "p0", previousLinkKeySecret, k0)
	c1 = table.row("c1")
	reply, sent, err = linkKeyAs(t, w, signedIn("owner-1", auth.RoleOwner, nil), true)
	writes = table.writes()
	if err != nil || len(writes) != 2 || writes[0]["id"] != "p0" || writes[0]["name"] != previousLinkKeySecret ||
		writes[0]["encryptedValue"] != c1["encryptedValue"] || writes[1]["id"] != "c1" || writes[1]["name"] != linkKeySecret {
		t.Fatalf("with a previous key the rotation answered %s (%v) after the writes %v, want c1's value over p0 and then a new key over c1", sent, err, len(writes))
	}
	k2 = openedKey(t, writes[1]["encryptedValue"])
	if reply["status"] != "rotated" || reply["fingerprint"] != secret.Fingerprint(k2) || reply["previous"] != secret.Fingerprint(k1) || reply["dropped"] != secret.Fingerprint(k0) {
		t.Errorf("with a previous key the rotation answered %s, want the previous key's fingerprint dropped", sent)
	}
	w.secret = table.resolve
	if keys, err := w.linkKeys(context.Background()); err != nil || keys != (linkKeys{Current: k2, Previous: k1}) {
		t.Errorf("after the rotation the node reads the keys of fingerprints %s and %s (%v), want the new key and the one it replaced",
			secret.Fingerprint(keys.Current), secret.Fingerprint(keys.Previous), err)
	}

	for _, tc := range []struct {
		name, reason, message string
		rotate                bool
		rows                  [][2]string // id and name of each row held
	}{
		{"a rotation of no key", "link_key_missing", rotateNothingSentence, true, nil},
		{"a rotation of a previous key alone", "link_key_missing", rotateNothingSentence, true, [][2]string{{"p0", previousLinkKeySecret}}},
		{"a rotation with two previous keys", "secret_name_ambiguous", ambiguousKeySentence, true,
			[][2]string{{"c1", linkKeySecret}, {"p0", previousLinkKeySecret}, {"p1", previousLinkKeySecret}}},
		{"a key made beside two", "secret_name_ambiguous", ambiguousKeySentence, false, [][2]string{{"c1", linkKeySecret}, {"c2", linkKeySecret}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, table, gate := linkKeyWorker(t)
			for _, row := range tc.rows {
				table.seal(t, row[0], row[1], k1)
			}
			reply, sent, err := linkKeyAs(t, w, signedIn("owner-1", auth.RoleOwner, nil), tc.rotate)
			if err != nil || reply["reason"] != tc.reason || reply["message"] != tc.message || len(reply) != 2 {
				t.Errorf("answered %s (%v), want %s and its sentence", sent, err, tc.reason)
			}
			if writes := table.writes(); len(writes) != 0 {
				t.Errorf("a refused call wrote %d times", len(writes))
			}
			if _, held := gate.snapshot(); held != 0 {
				t.Errorf("%d locks still held", held)
			}
		})
	}

	w, table, _ = linkKeyWorker(t)
	table.seal(t, "c1", linkKeySecret, k1)
	t.Setenv("MEMQL_MASTER_KEY", "")
	if reply, sent, err := linkKeyAs(t, w, signedIn("owner-1", auth.RoleOwner, nil), true); err == nil || reply != nil || errors.Is(err, memql.ErrInvalidArgument) {
		t.Errorf("a rotation on a node that cannot seal answered %s (%v), want the node's error", sent, err)
	}
	if writes := table.writes(); len(writes) != 0 {
		t.Errorf("a rotation on a node that cannot seal wrote %d times", len(writes))
	}

	// A lock lost before a write is the node's failure, not a refusal:
	// nothing is written, whether the key is made or rotated.
	for _, rotate := range []bool{false, true} {
		w, table, gate := linkKeyWorker(t)
		if rotate {
			table.seal(t, "c1", linkKeySecret, k1)
		}
		gate.lost = true
		reply, sent, err := linkKeyAs(t, w, signedIn("owner-1", auth.RoleOwner, nil), rotate)
		if !errors.Is(err, memql.ErrWriteGateLost) || errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) || reply != nil {
			t.Errorf("rotate %v with the lock lost answered %s (%v), want the lost lock as the node's error", rotate, sent, err)
		}
		if writes := table.writes(); len(writes) != 0 {
			t.Errorf("rotate %v with the lock lost wrote %d times", rotate, len(writes))
		}
		if _, held := gate.snapshot(); held != 0 {
			t.Errorf("rotate %v with the lock lost still holds %d locks", rotate, held)
		}
	}

	w, table, _ = linkKeyWorker(t)
	table.seal(t, "c1", linkKeySecret, k1)
	table.refuse = func(args map[string]any) error {
		if args["name"] == linkKeySecret {
			return errors.New("the node stopped")
		}
		return nil
	}
	if reply, sent, err := linkKeyAs(t, w, signedIn("owner-1", auth.RoleOwner, nil), true); err == nil {
		t.Fatalf("a rotation whose second write failed answered %s", sent)
	} else if reply != nil {
		t.Errorf("a failed rotation answered %v", reply)
	}
	table.refuse = nil
	w.secret = table.resolve
	if keys, err := w.linkKeys(context.Background()); err != nil || keys != (linkKeys{Current: k1, Previous: k1}) {
		t.Errorf("a rotation cut between its writes left the keys of fingerprints %s and %s (%v), want both names on the current key",
			secret.Fingerprint(keys.Current), secret.Fingerprint(keys.Previous), err)
	}
	reply, sent, err = linkKeyAs(t, w, signedIn("owner-1", auth.RoleOwner, nil), true)
	keys, readErr := w.linkKeys(context.Background())
	if err != nil || reply["status"] != "rotated" || reply["previous"] != secret.Fingerprint(k1) || reply["dropped"] != "" ||
		readErr != nil || keys.Previous != k1 || keys.Current == k1 || reply["fingerprint"] != secret.Fingerprint(keys.Current) {
		t.Errorf("the next rotation answered %s (%v), and the node reads a previous key of fingerprint %s (%v); want the cut rotation finished, with the key it keeps not dropped",
			sent, err, secret.Fingerprint(keys.Previous), readErr)
	}
}

// TestLinkKeysComeFromTheInstanceSecrets: a node reads the link key and the
// one before it from the instance's secrets, through the wiring, each read
// fresh. A node not wired has neither. A secret nobody stored, one the master
// key cannot open and a name outside the app's are no key; any other failure
// is the node's.
func TestLinkKeysComeFromTheInstanceSecrets(t *testing.T) {
	if keys, err := (&Worker{}).linkKeys(context.Background()); err != nil || keys != (linkKeys{}) {
		t.Errorf("a node not wired reads %+v (%v), want no keys", keys, err)
	}

	var asked []string
	w := &Worker{secret: func(ctx context.Context, name string) (string, error) {
		if !memql.FreshReadFromContext(ctx) {
			t.Errorf("%s was read on a context not marked fresh", name)
		}
		asked = append(asked, name)
		return map[string]string{linkKeySecret: "the-current-key", previousLinkKeySecret: "the-previous-key"}[name], nil
	}}
	keys, err := w.linkKeys(context.Background())
	if err != nil || keys != (linkKeys{Current: "the-current-key", Previous: "the-previous-key"}) {
		t.Errorf("the node reads %+v (%v), want both keys", keys, err)
	}
	if !slices.Equal(asked, []string{linkKeySecret, previousLinkKeySecret}) {
		t.Errorf("the node asked for %v, want the two names of the link key", asked)
	}

	for name, failure := range map[string]error{
		"a secret nobody stored":          memql.ErrVariableNotFound,
		"a secret the key does not open":  fmt.Errorf("secret %q: %w", linkKeySecret, memql.ErrSecretUndecryptable),
		"a name outside the app's":        fmt.Errorf("app campaigns: secret %q: %w", linkKeySecret, app.ErrSecretOutOfScope),
		"a previous key nobody stored":    memql.ErrVariableNotFound,
		"a previous key that cannot open": fmt.Errorf("secret %q: %w", previousLinkKeySecret, memql.ErrSecretUndecryptable),
	} {
		t.Run(name, func(t *testing.T) {
			previousOnly := strings.HasPrefix(name, "a previous")
			w := &Worker{secret: func(_ context.Context, asked string) (string, error) {
				if previousOnly && asked == linkKeySecret {
					return "the-current-key", nil
				}
				return "", failure
			}}
			want := linkKeys{}
			if previousOnly {
				want.Current = "the-current-key"
			}
			if keys, err := w.linkKeys(context.Background()); err != nil || keys != want {
				t.Errorf("the node reads %+v (%v), want %+v", keys, err, want)
			}
		})
	}

	failure := errors.New("storage unavailable at db-7")
	w.secret = func(context.Context, string) (string, error) { return "", failure }
	if keys, err := w.linkKeys(context.Background()); !errors.Is(err, failure) || keys != (linkKeys{}) {
		t.Errorf("a read that failed answered %+v (%v), want its error", keys, err)
	}
}

// TestABlankLinkKeyIsNoKey -- a link key of blanks seals nothing and opens
// nothing, so a node that reads one reads no key, as a node whose key is empty
// does: every page asks to be tried again before it spends either budget, and
// never calls a good link bad; and a step's send is held with the sentence
// that says how to make a key.
func TestABlankLinkKeyIsNoKey(t *testing.T) {
	for name, value := range map[string]string{"empty": "", "blank": " \t "} {
		read := func(context.Context, string) (string, error) { return value, nil }
		if keys, err := (&Worker{secret: read}).linkKeys(context.Background()); err != nil || keys != (linkKeys{}) {
			t.Errorf("%s keys: the node reads %+v (%v), want no keys", name, keys, err)
		}
		pages := map[string]string{UnsubscribePath: unsubscribeToken(t, "r1", "self", linkSecretA)}
		for _, path := range linkPaths {
			pages[path] = pageLinkToken(t, path, "self", linkSecretA)
		}
		for path, token := range pages {
			w, e, g, _ := pageWorker(t)
			w.secret = read
			limit := &fakeLimit{}
			rr := sendPageRequest(t, w, limit, http.MethodGet, path, token, nil, selfSite, nil)
			if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" || limit.spent() {
				t.Errorf("%s keys, %s: %d, Retry-After %q, spent %d unverified and %v verified; want 503, 30 and neither budget",
					name, path, rr.Code, rr.Header().Get("Retry-After"), limit.unverified, limit.verified)
			}
			ranNothing(t, e, g, name+" keys, "+path)
		}
		sw := newSendWorld(t)
		sw.w.secret = read
		_, err := sw.step(stepRequest, singleSend{})
		var held sendHeld
		if !errors.As(err, &held) || err.Error() != errNoLinkKey.Error() {
			t.Errorf("%s keys: the step answered %v, want the hold %q", name, err, errNoLinkKey)
		}
	}
}

//go:build live

package main

// interface_store_live_test.go -- the interface's versions, votes and default,
// on fresh sign-in and API nodes of their own, through the engine's Go SDK.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"

	_ "github.com/MemQL/OS/interface/store"
)

func TestInterfaceStoreLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "the interface store on fresh nodes"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(key))
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, _, api := startSourceTestNode(t, ctx, "bff")

	// The owner claims the instance and enrols the others; the user and the
	// viewer are placed in the account, the outsider is not.
	people := map[string]*livePerson{"owner": claimOwner(t, ctx, identity)}
	people["owner"].connect(t, ctx, api)
	for _, role := range []string{"developer", "admin", "user", "viewer"} {
		people[role] = enrol(t, ctx, identity, people["owner"], role)
		people[role].connect(t, ctx, api)
	}
	people["outsider"] = enrolAs(t, ctx, identity, people["owner"], "outsider-one", "user")
	people["outsider"].connect(t, ctx, api)
	for _, id := range []string{"user-one", "viewer-one"} {
		people["owner"].mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", map[string]any{"groupId": "acct-self", "userId": id}))
	}
	for name, p := range people {
		rows := p.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
		if len(rows) != 1 {
			t.Fatalf("%s reads itself as %v", name, rows)
		}
		p.id, _ = rows[0]["id"].(string)
	}
	t.Log("the owner claimed the instance; developer, admin, user, viewer and outsider are enrolled; user and viewer are placed in acct-self")

	op := func(who, name string, args map[string]any) (map[string]any, error) {
		t.Helper()
		full := map[string]any{"accountId": "self", "screen": "identity/sign-in"}
		for k, v := range args {
			full[k] = v
		}
		res, err := people[who].queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, full))
		if err != nil {
			return nil, err
		}
		rows := res.Rows()
		if len(rows) != 1 {
			return nil, fmt.Errorf("%d rows", len(rows))
		}
		return rows[0], nil
	}
	ok := func(who, name string, args map[string]any) map[string]any {
		t.Helper()
		row, err := op(who, name, args)
		if err != nil {
			t.Fatalf("%s as %s: %v", name, who, err)
		}
		return row
	}
	refused := func(who, name string, args map[string]any) {
		t.Helper()
		_, err := op(who, name, args)
		var reply *client.QueryError
		if !errors.As(err, &reply) || reply.Code != "PermissionDenied" || reply.ProtocolCode != "capability_not_held" {
			t.Fatalf("%s as %s: want PermissionDenied capability_not_held, got %v", name, who, err)
		}
		if !engineReference.MatchString(reply.Reference) {
			t.Errorf("%s as %s: reference %q", name, who, reply.Reference)
		}
	}
	versions := func(row map[string]any) []map[string]any {
		t.Helper()
		list, _ := row["versions"].([]any)
		var out []map[string]any
		for _, v := range list {
			m, _ := v.(map[string]any)
			out = append(out, m)
		}
		return out
	}
	version := func(row map[string]any, id string) map[string]any {
		t.Helper()
		for _, v := range versions(row) {
			if v["id"] == id {
				return v
			}
		}
		t.Fatalf("version %s is not in the list", id)
		return nil
	}

	// A fresh screen: the starters, the first the default, nothing chosen.
	fresh := ok("owner", "interfaceVersionList", nil)
	starters := versions(fresh)
	if len(starters) != 8 || fresh["default"] != starters[0]["id"] || fresh["chosen"] != "" || fresh["generated"] != float64(0) || fresh["limit"] != float64(40) {
		t.Fatalf("a fresh list: %d versions, default %v, chosen %v, generated %v, limit %v", len(starters), fresh["default"], fresh["chosen"], fresh["generated"], fresh["limit"])
	}
	if fresh["accountId"] != "self" || fresh["label"] != "Sign in" || fresh["mayManage"] != true || starters[0]["made"] != "starter" || starters[0]["name"] == "" {
		t.Errorf("a fresh list: %v %v %v %v %v", fresh["accountId"], fresh["label"], fresh["mayManage"], starters[0]["made"], starters[0]["name"])
	}
	a, b := starters[0]["id"].(string), starters[1]["id"].(string)
	t.Logf("a fresh list: 8 starters, default %s… is the first, nothing chosen, accountId reads %q", a[:12], fresh["accountId"])

	// Each person, each operation.
	generated := ok("owner", "interfaceVersionGenerate", nil)
	if n := len(versions(generated)); n != 12 || generated["generated"] != float64(4) {
		t.Fatalf("the owner's generate: %d versions, %v generated", n, generated["generated"])
	}
	g := versions(generated)[8]["id"].(string)
	if versions(generated)[8]["made"] != "rules" {
		t.Errorf("a generated version is made %v", versions(generated)[8]["made"])
	}
	more := ok("developer", "interfaceVersionGenerate", map[string]any{"count": 2})
	if n := len(versions(more)); n != 14 || more["generated"] != float64(6) {
		t.Fatalf("the developer's generate of 2: %d versions, %v generated", n, more["generated"])
	}
	t.Log("generate: the owner made 4 with no count, the developer 2 with count 2; 14 versions, 6 generated")

	ok("owner", "interfaceDefaultSelect", map[string]any{"versionId": g})
	ok("developer", "interfaceDefaultSelect", map[string]any{"versionId": b})
	t.Log("default: the owner chose a generated version, then the developer a starter")

	for who, value := range map[string]string{"owner": "like", "developer": "like", "admin": "dislike", "user": "like", "viewer": "dislike"} {
		args := map[string]any{"versionId": a, "value": value}
		if who == "admin" {
			args["reason"] = "too busy for a sign-in"
		}
		ok(who, "interfaceVersionVote", args)
	}
	for _, who := range []string{"admin", "user", "viewer"} {
		row := ok(who, "interfaceVersionList", map[string]any{"accountId": "v1:accounts:account:self"})
		if row["mayManage"] != false || row["default"] != b {
			t.Errorf("%s's list: mayManage %v, default %v", who, row["mayManage"], row["default"])
		}
		refused(who, "interfaceVersionGenerate", nil)
		refused(who, "interfaceDefaultSelect", map[string]any{"versionId": a})
	}
	t.Log("admin, user and viewer: list and vote succeed; generate and default are refused with PermissionDenied capability_not_held")
	refused("outsider", "interfaceVersionList", nil)
	refused("outsider", "interfaceVersionGenerate", nil)
	refused("outsider", "interfaceVersionVote", map[string]any{"versionId": a, "value": "like"})
	refused("outsider", "interfaceDefaultSelect", map[string]any{"versionId": a})
	refused("owner", "interfaceVersionList", map[string]any{"accountId": "nosuch"})
	t.Log("the outsider is refused at all four with PermissionDenied; so is the owner with accountId nosuch")

	// After the votes: the counts and each person's own.
	list := ok("owner", "interfaceVersionList", nil)
	if v := version(list, a); v["likes"] != float64(3) || v["dislikes"] != float64(2) || v["mine"] != "like" {
		t.Errorf("the owner's list shows A as %v", v)
	}
	if list["default"] != b || list["chosen"] != b || list["generated"] != float64(6) {
		t.Errorf("the owner's list: default %v chosen %v generated %v", list["default"], list["chosen"], list["generated"])
	}
	t.Logf("the owner's list: A likes %v dislikes %v mine %q; default and chosen are the developer's starter", version(list, a)["likes"], version(list, a)["dislikes"], version(list, a)["mine"])
	viewed := ok("viewer", "interfaceVersionVote", map[string]any{"versionId": a, "value": "none"})
	if v := version(viewed, a); v["dislikes"] != float64(1) || v["mine"] != "" {
		t.Errorf("after the viewer's none, the viewer sees A as %v", v)
	}
	if v := version(ok("owner", "interfaceVersionList", nil), a); v["likes"] != float64(3) || v["dislikes"] != float64(1) || v["mine"] != "like" {
		t.Errorf("after the viewer's none, the owner sees A as %v", v)
	}
	t.Log("the viewer took back its dislike with none: A dislikes 1, the viewer's mine is empty")

	// The rows as stored: one vote a person, the first chooser kept.
	rows := func(concept string) []client.Row {
		t.Helper()
		res, err := people["owner"].queries.ExecuteNamed(ctx, "raw", fmt.Sprintf("concept==%s", parser.QuoteString(concept)))
		if err != nil {
			t.Fatalf("read %s: %v", concept, err)
		}
		return res.Rows()
	}
	choices := rows("v1:interface:interfaceChoice")
	if len(choices) != 1 || !sameUser(fmt.Sprint(choices[0]["firstChosenBy"]), people["owner"].id) || !sameUser(fmt.Sprint(choices[0]["chosenBy"]), people["developer"].id) || choices[0]["versionId"] != b {
		t.Errorf("the choice rows: %v", choices)
	}
	votes := rows("v1:interface:interfaceVote")
	if len(votes) != 5 {
		t.Errorf("%d vote rows, want one a person: %v", len(votes), votes)
	}
	for _, v := range votes {
		if sameUser(fmt.Sprint(v["voterId"]), people["admin"].id) && v["reason"] != "too busy for a sign-in" {
			t.Errorf("the admin's vote: %v", v)
		}
	}
	if n := len(rows("v1:interface:interfaceVersion")); n != 6 {
		t.Errorf("%d version rows, want 6", n)
	}
	t.Log("stored: one choice whose firstChosenBy is the owner and chosenBy the developer; 5 votes, one a person; 6 versions")

	// What a client may not do.
	_, err := people["owner"].queries.ExecuteNamed(ctx, "insert", fmt.Sprintf("insert(%s, id=%s, payload=%s)",
		parser.QuoteString("v1:interface:interfaceVote"), parser.QuoteString("v1:interface:interfaceVote:direct"),
		`{"accountId":"v1:accounts:account:self","screen":"identity/sign-in","versionId":"`+a+`","voterId":"x","value":"like","votedAt":"2026-12-14T00:00:00Z"}`))
	var reply *client.QueryError
	if !errors.As(err, &reply) {
		t.Errorf("the owner's direct insert of a vote: %v", err)
	} else {
		t.Logf("the owner's direct insert of a vote is refused: %s %s", reply.Code, reply.ProtocolCode)
	}
	_, err = people["owner"].queries.ExecuteNamed(ctx, "storedInterfaceVotes", call(t, "query storedInterfaceVotes", map[string]any{"accountId": "v1:accounts:account:self", "screen": "identity/sign-in"}))
	if !errors.As(err, &reply) {
		t.Errorf("a client's call of a stored query: %v", err)
	} else {
		t.Logf("a client's call of a stored query is refused: %s %s", reply.Code, reply.ProtocolCode)
	}
	if n := len(rows("v1:interface:interfaceVote")); n != 5 {
		t.Errorf("%d vote rows after the direct insert", n)
	}
}

// enrolAs enrols a person under an id of the test's choosing, so that two
// people may hold one role.
func enrolAs(t *testing.T, ctx context.Context, signIn string, owner *livePerson, id, role string) *livePerson {
	t.Helper()
	owner.mustRows(t, ctx, "createUser", call(t, "mutation createUser", map[string]any{"userId": id, "displayName": id, "primaryEmail": id + "@example.test", "role": role}))
	reply, err := owner.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{
		Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
			RequestId: "enrol-" + id,
			Request:   &memqlv1.IdentityAdminMsg_IssueEnrolmentLink{IssueEnrolmentLink: &memqlv1.IssueEnrolmentLinkRequest{UserId: id}},
		}},
	})
	if err != nil || !reply.GetIdentityAdminResult().GetOk() {
		t.Fatalf("the enrolment link of %s: %v", id, err)
	}
	link, err := url.Parse(reply.GetIdentityAdminResult().GetEnrolmentUrl())
	if err != nil {
		t.Fatal("the enrolment link does not parse")
	}
	p := &livePerson{passkey: newPasskey(t, owner.passkey.origin)}
	if status, _ := p.register(t, signIn, "Enrolment "+link.Query().Get("code")); status != http.StatusOK {
		t.Fatalf("the enrolment of %s: %d", id, status)
	}
	p.signIn(t, ctx, signIn, strings.SplitN(id, "-", 2)[0])
	return p
}

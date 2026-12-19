//go:build live

package live

// interface_store_live_test.go -- the interface's versions, votes, default,
// look and the view of a screen, on fresh sign-in and API nodes of their own,
// through the engine's Go SDK.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"

	_ "github.com/MemQL/OS/branding"
	"github.com/MemQL/OS/interface/store"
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
	_, apiHTTP, api := startSourceTestNode(t, ctx, "bff")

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

	// run calls a builtin with exactly these arguments; op adds the account
	// and the sign-in screen.
	run := func(who, name string, args map[string]any) (map[string]any, error) {
		t.Helper()
		res, err := people[who].queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args))
		if err != nil {
			return nil, err
		}
		rows := res.Rows()
		if len(rows) != 1 {
			return nil, fmt.Errorf("%d rows", len(rows))
		}
		return rows[0], nil
	}
	op := func(who, name string, args map[string]any) (map[string]any, error) {
		t.Helper()
		full := map[string]any{"accountId": "self", "screen": "identity/sign-in"}
		for k, v := range args {
			full[k] = v
		}
		return run(who, name, full)
	}
	ok := func(who, name string, args map[string]any) map[string]any {
		t.Helper()
		row, err := op(who, name, args)
		if err != nil {
			t.Fatalf("%s as %s: %v", name, who, err)
		}
		return row
	}
	refusedRun := func(who, name string, err error) {
		t.Helper()
		var reply *client.QueryError
		if !errors.As(err, &reply) || reply.Code != "PermissionDenied" || reply.ProtocolCode != "capability_not_held" {
			t.Fatalf("%s as %s: want PermissionDenied capability_not_held, got %v", name, who, err)
		}
		if !engineReference.MatchString(reply.Reference) {
			t.Errorf("%s as %s: reference %q", name, who, reply.Reference)
		}
	}
	refused := func(who, name string, args map[string]any) {
		t.Helper()
		_, err := op(who, name, args)
		refusedRun(who, name, err)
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
	if row := ok("developer", "interfaceVersionList", nil); row["mayManage"] != true || row["default"] != b || row["chosen"] != b || len(versions(row)) != 14 {
		t.Errorf("the developer's list: mayManage %v, default %v, chosen %v, %d versions", row["mayManage"], row["default"], row["chosen"], len(versions(row)))
	}
	t.Log("the developer's own list: mayManage true, the starter it chose is the default and the choice, 14 versions")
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
	refused("owner", "interfaceVersionGenerate", map[string]any{"accountId": "nosuch"})
	refused("owner", "interfaceVersionVote", map[string]any{"accountId": "nosuch", "versionId": a, "value": "like"})
	refused("owner", "interfaceDefaultSelect", map[string]any{"accountId": "nosuch", "versionId": a})
	t.Log("the outsider is refused at all four with PermissionDenied; so is the owner at all four with accountId nosuch")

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
	if !errors.As(err, &reply) || reply.Code != "Internal" || reply.ProtocolCode != "INVALID_ARGUMENT" {
		t.Errorf("the owner's direct insert of a vote: want Internal INVALID_ARGUMENT, got %v", err)
	} else {
		t.Logf("the owner's direct insert of a vote is refused: %s %s", reply.Code, reply.ProtocolCode)
	}
	_, err = people["owner"].queries.ExecuteNamed(ctx, "storedInterfaceVotes", call(t, "query storedInterfaceVotes", map[string]any{"accountId": "v1:accounts:account:self", "screen": "identity/sign-in"}))
	if !errors.As(err, &reply) || reply.Code != "Internal" {
		t.Errorf("a client's call of a stored query: want Internal, got %v", err)
	} else {
		t.Logf("a client's call of a stored query is refused: %s %s", reply.Code, reply.ProtocolCode)
	}
	if n := len(rows("v1:interface:interfaceVote")); n != 5 {
		t.Errorf("%d vote rows after the direct insert", n)
	}

	// The look, and the view of a screen.
	self := map[string]any{"accountId": "self"}
	mustRun := func(who, name string, args map[string]any) map[string]any {
		t.Helper()
		row, err := run(who, name, args)
		if err != nil {
			t.Fatalf("%s as %s: %v", name, who, err)
		}
		return row
	}
	object := func(row map[string]any, key string) map[string]any {
		t.Helper()
		m, _ := row[key].(map[string]any)
		return m
	}
	appearance := mustRun("viewer", "interfaceAppearanceRead", self)
	if appearance["look"] != "quiet" || appearance["draw"] != "plain" || appearance["density"] != "normal" || appearance["mayManage"] != false || fmt.Sprint(appearance["looks"]) != "[quiet tidy square grouped paper tonal soft glass bold playful raised swiss terminal editorial blueprint sketch classic]" || fmt.Sprint(appearance["draws"]) != "[plain]" {
		t.Errorf("the viewer's appearance: %v", appearance)
	}
	viewed = ok("viewer", "interfaceViewRead", nil)
	light := object(object(viewed, "colours"), "light")
	vb := object(viewed, "brand")
	if viewed["version"] != b || object(viewed, "look")["id"] != "quiet" || viewed["draw"] != "plain" || vb["name"] != "MemQL" || vb["kit"] != "evergreen" ||
		vb["mark"] == nil || vb["markDark"] == nil || light["background"] != "#F6F8F5" || light["text"] != "#10201B" {
		t.Errorf("the viewer's view: version %v look %v brand %v %v light %v", viewed["version"], object(viewed, "look")["id"], vb["name"], vb["kit"], light)
	}
	t.Logf("the viewer reads the appearance (quiet, plain, normal, mayManage false) and the view: the chosen starter, look quiet, brand %q in the built-in kit %v with its colours and two marks", vb["name"], vb["kit"])
	_, err = run("viewer", "interfaceAppearanceSet", map[string]any{"accountId": "self", "look": "paper", "draw": "plain"})
	refusedRun("viewer", "interfaceAppearanceSet", err)
	refused("outsider", "interfaceViewRead", nil)
	t.Log("the viewer's set of the look and the outsider's read of a view are refused with PermissionDenied capability_not_held")

	set := mustRun("owner", "interfaceAppearanceSet", map[string]any{"accountId": "self", "look": "paper", "draw": "plain"})
	if set["look"] != "paper" || set["mayManage"] != true {
		t.Errorf("the owner's set: %v", set)
	}
	if v := ok("owner", "interfaceViewRead", nil); object(v, "look")["id"] != "paper" || v["version"] != b {
		t.Errorf("after the owner set paper the view is %v, version %v", object(v, "look")["id"], v["version"])
	}
	if v := ok("viewer", "interfaceViewRead", map[string]any{"look": "quiet"}); object(v, "look")["id"] != "quiet" {
		t.Errorf("a view with the look quiet named is %v", object(v, "look")["id"])
	}
	if a := mustRun("viewer", "interfaceAppearanceRead", self); a["look"] != "paper" {
		t.Errorf("a view with another look changed the stored look to %v", a["look"])
	}
	appearances := rows("v1:interface:interfaceAppearance")
	if len(appearances) != 1 || !sameUser(fmt.Sprint(appearances[0]["firstSetBy"]), people["owner"].id) || appearances[0]["look"] != "paper" {
		t.Errorf("the appearance rows: %v", appearances)
	}
	t.Log("the owner set paper: the view of identity/sign-in has the look paper; a view naming quiet is quiet and saves nothing; one appearance row, firstSetBy the owner")

	// A brand kit made with Branding's own operations, chosen as the default.
	starterKit := mustRun("owner", "brandKitResolve", self)
	kit := mustRun("owner", "brandKitCreate", map[string]any{"accountId": "self", "name": "Harbor",
		"light": map[string]any{"background": "#f7f9fc", "text": "#101828", "accent": "#1d4ed8", "onAccent": "#ffffff"},
		"dark":  map[string]any{"background": "#0b1220", "text": "#e6eaf2", "accent": "#7aa2ff", "onAccent": "#0b1220"}})
	symbol := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><path d="M0 0h64v64H0z" fill="#1F6F4A"/></svg>`)
	mustRun("owner", "brandAssetUpload", map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedRevision": kit["revision"],
		"kind": "symbol", "mode": "any", "description": "Mark", "content": base64.StdEncoding.EncodeToString(symbol)})
	mustRun("owner", "brandKitSelectDefault", map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedDefaultId": starterKit["kitId"]})
	// The interface keeps an account's kits for up to ten seconds, so the
	// choice shows within that time.
	branded := ok("viewer", "interfaceViewRead", nil)
	for deadline := time.Now().Add(15 * time.Second); object(branded, "brand")["name"] != "Harbor" && time.Now().Before(deadline); {
		time.Sleep(250 * time.Millisecond)
		branded = ok("viewer", "interfaceViewRead", nil)
	}
	brand := object(branded, "brand")
	mark, _ := brand["mark"].(string)
	if brand["name"] != "Harbor" || !strings.HasPrefix(mark, "data:image/svg+xml;base64,") || mark != "data:image/svg+xml;base64,"+base64.StdEncoding.EncodeToString(symbol) {
		t.Errorf("the brand after the owner chose a kit: name %v, mark %.40q", brand["name"], mark)
	}
	if light := object(object(branded, "colours"), "light"); light["background"] != "#F7F9FC" || light["accent"] != "#1D4ED8" {
		t.Errorf("the kit's colours: %v", light)
	}
	t.Logf("the owner made the kit Harbor with an SVG symbol of mode any and chose it: the view's brand is %q, its mark %.30s…, its light background %v",
		brand["name"], mark, object(object(branded, "colours"), "light")["background"])

	// Each member's own look: saved, read back, and followed by their view of
	// os/home, while the owner's view keeps the account's.
	home := map[string]any{"accountId": "self", "screen": "os/home"}
	homeStarters := versions(mustRun("owner", "interfaceVersionList", home))
	for i, m := range []struct{ who, look, density, mode string }{{"user", "tidy", "roomy", "dark"}, {"viewer", "quiet", "compact", "light"}} {
		mine := mustRun(m.who, "interfaceLookRead", self)
		if mine["has"] != false || mine["card"] != "first" || object(mine, "effective")["look"] != "paper" || object(mine, "effective")["mode"] != "auto" {
			t.Errorf("%s's look before saving: %v", m.who, mine)
		}
		// The kits offered: each id goes back to interfaceLookSet as it came.
		kits, _ := mine["kits"].([]any)
		offered, _ := object(mine, "effective")["kit"].(string)
		if len(kits) == 0 || kits[0].(map[string]any)["id"] != offered || kits[0].(map[string]any)["name"] == "" {
			t.Errorf("%s's kits %v, effective kit %v", m.who, kits, offered)
		}
		for _, k := range kits {
			id := k.(map[string]any)["id"]
			if set := mustRun(m.who, "interfaceLookSet", map[string]any{"accountId": "self", "kit": id}); set["kit"] != id || object(set, "effective")["kit"] != id {
				t.Errorf("%s set kit %v: kit %v effective %v", m.who, id, set["kit"], object(set, "effective")["kit"])
			}
		}
		saved := mustRun(m.who, "interfaceLookSaveWelcome", map[string]any{"accountId": "self", "look": m.look, "kit": offered, "density": m.density, "mode": m.mode,
			"taste": `{ "ways": {"signin": "split"}, "v": 1 }`, "picks": `[{"kind":"signin","step":"layout","shown":["panel","split"],"chosen":"split"}]`})
		const canonical = `map[looks:map[] traits:map[] v:1 ways:map[signin:split]]`
		mine = mustRun(m.who, "interfaceLookRead", self)
		if saved["has"] != true || mine["has"] != true || mine["look"] != m.look || mine["kit"] != offered || mine["density"] != m.density || mine["mode"] != m.mode ||
			fmt.Sprint(mine["taste"]) != canonical || mine["card"] != "none" || mine["pickedAt"] == "" || object(mine, "effective")["signInWay"] != "split" {
			t.Errorf("%s's look read back: %v", m.who, mine)
		}
		pick := homeStarters[len(homeStarters)-1-i]["id"].(string)
		if l := mustRun(m.who, "interfaceOwnChoiceSet", map[string]any{"accountId": "self", "screen": "os/home", "versionId": pick}); l["mine"] != pick {
			t.Errorf("%s's own choice: mine %v", m.who, l["mine"])
		}
		own := mustRun(m.who, "interfaceViewRead", home)
		if object(own, "look")["id"] != m.look || own["density"] != m.density || own["mode"] != m.mode || object(own, "brand")["kit"] != offered || own["version"] != pick {
			t.Errorf("%s's view of os/home: look %v room %v mode %v kit %v version %v", m.who, object(own, "look")["id"], own["density"], own["mode"], object(own, "brand")["kit"], own["version"])
		}
		t.Logf("%s saved %s, kit %s, %s, %s and a taste, read it back in canonical form, set each of the %d kits offered by the id it was given, chose a starter of os/home, and their view of os/home follows it",
			m.who, m.look, offered, m.density, m.mode, len(kits))
	}
	theirs := mustRun("owner", "interfaceViewRead", home)
	if object(theirs, "look")["id"] != "paper" || theirs["mode"] != "auto" || theirs["version"] != homeStarters[0]["id"] {
		t.Errorf("the owner's view of os/home after the members' looks: look %v mode %v version %v", object(theirs, "look")["id"], theirs["mode"], theirs["version"])
	}

	// A person's look and own choices are theirs alone: through the generic
	// record API each member reads their own rows and no other.
	rawAs := func(who, concept string) []client.Row {
		t.Helper()
		res, err := people[who].queries.ExecuteNamed(ctx, "raw", fmt.Sprintf("concept==%s", parser.QuoteString(concept)))
		if err != nil {
			t.Fatalf("%s reads %s: %v", who, concept, err)
		}
		return res.Rows()
	}
	for _, who := range []string{"user", "viewer"} {
		for _, concept := range []string{"v1:interface:interfacePreference", "v1:interface:interfaceOwnChoice"} {
			got := rawAs(who, concept)
			if len(got) != 1 {
				t.Errorf("%s reads %d rows of %s, want only their own: %v", who, len(got), concept, got)
			}
			for _, row := range got {
				if !sameUser(fmt.Sprint(row["personId"]), people[who].id) {
					t.Errorf("%s reads a row of %s that is not theirs: %v", who, concept, row)
				}
			}
		}
	}
	for _, who := range []string{"admin", "developer"} {
		for _, concept := range []string{"v1:interface:interfacePreference", "v1:interface:interfaceOwnChoice"} {
			if got := rawAs(who, concept); len(got) != 0 {
				t.Errorf("%s reads %d rows of others of %s", who, len(got), concept)
			}
		}
	}
	t.Logf("through raw, user and viewer each read only their own preference and own choice rows; admin and developer read none of either; the account's owner reads %d preference rows", len(rows("v1:interface:interfacePreference")))

	// A refusal over HTTP, as the page reads it: the body of a set with a
	// kit the account does not offer. The user signs in again first: placing
	// them in the account revoked the tokens issued before, and the stream
	// they opened then outlives its token, a new call over HTTP does not.
	people["user"].signIn(t, ctx, identity, "user")
	status, body := apiCall(t, ctx, apiHTTP, people["user"].token, call(t, "builtin interfaceLookSet", map[string]any{"accountId": "self", "kit": "nosuch"}))
	if status != http.StatusOK || !strings.Contains(string(body), `"errors"`) {
		t.Errorf("a refused set over HTTP: %d %s", status, body)
	}
	t.Logf("a refused interfaceLookSet over HTTP answers %d %s", status, maskedBody(body))

	// A welcome's result saved over HTTP as the page writes it: the taste and
	// picks as JSON string literals, in which only a quote and a backslash are
	// escaped; the picks as long as the instance takes, 8192 bytes in the form
	// it keeps (eleven picks of eight ids of 80 characters, and a last that
	// takes what is left); and the look and kit empty, "as the account", as a
	// second try after a refusal sends them. It reads back equal.
	pageText := func(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }
	shown := func(lengths ...int) string {
		ids := make([]string, len(lengths))
		for j, n := range lengths {
			ids[j] = `"` + fmt.Sprint(j) + strings.Repeat("i", n-1) + `"`
		}
		return strings.Join(ids, ",")
	}
	var longest []string
	for i := 0; i < 11; i++ {
		longest = append(longest, fmt.Sprintf(`{"kind":"k%02d","step":"layout","shown":[%s],"chosen":null}`, i, shown(80, 80, 80, 80, 80, 80, 80, 80)))
	}
	longest = append(longest, fmt.Sprintf(`{"kind":"k11","step":"style","shown":[%s],"chosen":"0%s"}`, shown(80, 64), strings.Repeat("i", 79)))
	picks := "[" + strings.Join(longest, ",") + "]"
	if len(picks) != 8192 {
		t.Fatalf("the longest picks take %d bytes", len(picks))
	}
	tasteText := `{"v":1,"looks":{"paper":2},"traits":{"frame=split":1},"ways":{"signin":"split"}}`
	status, body = apiCall(t, ctx, apiHTTP, people["user"].token, fmt.Sprintf(
		`builtin interfaceLookSaveWelcome(accountId: "self", look: "", kit: "", density: "compact", mode: "light", taste: %s, picks: %s)`, pageText(tasteText), pageText(picks)))
	if status != http.StatusOK || strings.Contains(string(body), `"errors"`) {
		t.Fatalf("the longest picks saved over HTTP: %d %s", status, maskedBody(body))
	}
	var wantPicks, wantTaste any
	if err := errors.Join(json.Unmarshal([]byte(picks), &wantPicks), json.Unmarshal([]byte(tasteText), &wantTaste)); err != nil {
		t.Fatal(err)
	}
	back := mustRun("user", "interfaceLookRead", self)
	if fmt.Sprint(back["picks"]) != fmt.Sprint(wantPicks) || fmt.Sprint(back["taste"]) != fmt.Sprint(wantTaste) || back["look"] != "" || back["kit"] != "" ||
		back["density"] != "compact" || back["mode"] != "light" || object(back, "effective")["look"] != "paper" || object(back, "effective")["kit"] == "" {
		t.Errorf("the look read back after the longest picks: %v", back)
	}
	t.Logf("a welcome's result with picks of %d bytes, the most the instance takes, and the look and kit as the account, saved over HTTP as the page writes it (%d), reads back equal, its look %v as the account's",
		len(picks), status, object(back, "effective")["look"])

	// Two sessions of one person save two fields at the same moment, 20
	// times. After each round each field holds the value its call saved, or
	// the call answered the conflict: never a silent loss.
	twin := &livePerson{passkey: people["user"].passkey, handle: people["user"].handle}
	twin.signIn(t, ctx, identity, "user")
	modes, densities := []string{"dark", "light", "auto"}, []string{"compact", "normal", "roomy"}
	before := mustRun("user", "interfaceLookRead", self)
	mode, density := fmt.Sprint(before["mode"]), fmt.Sprint(before["density"])
	retriesBefore := store.LookRetries()
	conflicts, roundsCollided := 0, 0
	for round := range 20 {
		retriesRound := store.LookRetries()
		wantMode, wantDensity := modes[round%3], densities[(round+1)%3]
		type answer struct {
			status int
			body   []byte
		}
		start := make(chan struct{})
		answers := make([]answer, 2)
		var wg sync.WaitGroup
		for i, c := range []struct{ token, call string }{
			{people["user"].token, call(t, "builtin interfaceLookSet", map[string]any{"accountId": "self", "mode": wantMode})},
			{twin.token, call(t, "builtin interfaceLookSet", map[string]any{"accountId": "self", "density": wantDensity})},
		} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				answers[i].status, answers[i].body = apiCall(t, ctx, apiHTTP, c.token, c.call)
			}()
		}
		close(start)
		wg.Wait()
		for i, a := range answers {
			if a.status != http.StatusOK {
				t.Fatalf("round %d, call %d: status %d %s", round, i, a.status, a.body)
			}
			if strings.Contains(string(a.body), `"errors"`) {
				if !strings.Contains(string(a.body), "VALIDATION_FAILED") {
					t.Fatalf("round %d, call %d: refused with %s", round, i, maskedBody(a.body))
				}
				conflicts++
				continue
			}
			if i == 0 {
				mode = wantMode
			} else {
				density = wantDensity
			}
		}
		now := mustRun("user", "interfaceLookRead", self)
		if now["mode"] != mode || now["density"] != density {
			t.Fatalf("round %d: mode %v density %v, want %s and %s: a save was lost", round, now["mode"], now["density"], mode, density)
		}
		if store.LookRetries() > retriesRound {
			roundsCollided++
		}
	}
	collided := store.LookRetries() - retriesBefore
	// Whether two saves collide depends on timing: on a quiet or a loaded
	// machine no round may, with the code right. What must hold is the
	// outcome, asserted after every round above: no save that was answered
	// is lost and each field holds its latest saved value. The count is
	// only reported.
	t.Logf("20 rounds of two sessions saving mode and density at once: %d rounds collided, %d saves lost the race and were made again, %d answered the conflict; every field holds its latest saved value", roundsCollided, collided, conflicts)

	// A crowd: each round both sessions set each of look, density and mode
	// to one new value at once, six calls on one row. Some lose twice and
	// answer the conflict; a field holds its new value when either of its
	// calls answered, and its value before when both answered the conflict.
	retriesCrowd, crowdConflicts := store.LookRetries(), 0
	values := map[string][]string{"look": {"quiet", "tidy", "paper"}, "density": {"compact", "normal", "roomy"}, "mode": {"dark", "light", "auto"}}
	held := map[string]string{"look": fmt.Sprint(before["look"]), "density": density, "mode": mode}
	// Whether a call loses twice depends on timing, so the crowd is run again,
	// up to 10 times, until one call answered the conflict; every outcome is
	// checked on every crowd.
	crowds, crowdBody := 0, ""
	for crowds < 10 && crowdConflicts == 0 {
		crowds++
		for round := range 10 {
			type outcome struct {
				field  string
				status int
				body   []byte
			}
			var calls []outcome
			for _, field := range []string{"look", "density", "mode"} {
				calls = append(calls, outcome{field: field}, outcome{field: field})
			}
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range calls {
				token := people["user"].token
				if i%2 == 1 {
					token = twin.token
				}
				want := values[calls[i].field][round%3]
				q := call(t, "builtin interfaceLookSet", map[string]any{"accountId": "self", calls[i].field: want})
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					calls[i].status, calls[i].body = apiCall(t, ctx, apiHTTP, token, q)
				}()
			}
			close(start)
			wg.Wait()
			answered := map[string]bool{}
			for _, c := range calls {
				if c.status != http.StatusOK {
					t.Fatalf("crowd round %d, %s: status %d %s", round, c.field, c.status, c.body)
				}
				if strings.Contains(string(c.body), `"errors"`) {
					if !strings.Contains(string(c.body), `"code":"VALIDATION_FAILED"`) {
						t.Fatalf("crowd round %d, %s: refused with %s", round, c.field, maskedBody(c.body))
					}
					crowdConflicts++
					crowdBody = maskedBody(c.body)
					continue
				}
				answered[c.field] = true
			}
			now := mustRun("user", "interfaceLookRead", self)
			for field := range values {
				if answered[field] {
					held[field] = values[field][round%3]
				}
				if fmt.Sprint(now[field]) != held[field] {
					t.Fatalf("crowd round %d: %s is %v, want %s: a save was lost", round, field, now[field], held[field])
				}
			}
		}
	}
	t.Logf("%d crowd(s) of 10 rounds of six calls at once on one person's look: %d saves lost the race and were made again, %d answered the conflict; every field holds its latest saved value", crowds, store.LookRetries()-retriesCrowd, crowdConflicts)
	if crowdBody == "" {
		t.Errorf("none of %d crowds of 10 rounds of six calls answered the conflict: the shape of a lost race's answer was not seen", crowds)
	} else {
		t.Logf("a conflict over HTTP answers %s", crowdBody)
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

// apiCall sends one call to the API as the page does: POST /memql/query with
// the access token, and answers the status and the body.
func apiCall(t *testing.T, ctx context.Context, address, token, query string) (int, []byte) {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{"query": query, "variables": map[string]any{}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address+"/memql/query", bytes.NewReader(payload))
	if err != nil {
		t.Error(err)
		return 0, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0, nil
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, body
}

// maskedBody is an answer's body with its references and ids masked.
func maskedBody(body []byte) string {
	masked := regexp.MustCompile(`ERR-[0-9a-f]{32}`).ReplaceAllString(string(body), "ERR-<masked>")
	return regexp.MustCompile(`"(errorId|error_id|requestId|traceId)":"[^"]*"`).ReplaceAllString(masked, `"$1":"<masked>"`)
}

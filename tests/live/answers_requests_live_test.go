//go:build live

package live

// answers_requests_live_test.go -- the questions of answers_live_test.go that are not a
// statement: the other messages of a client's connection, two pages of the sign-in node, the
// door for assistants, what a website could try in the name of whoever opens it, and what its
// visitors get who have not signed in.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/MemQL/Engine/component/auth"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/deployables/siteaccess"
	"github.com/MemQL/OS/deployables/sites"
)

// themAndThree are whoever asks, somebody beside them and the two owners, and themAndAClients
// somebody of the open client company as well.
var (
	themAndThree    = []string{theirs, aDevelopers, theOrgOwners, theInstOwners}
	themAndAClients = append(slices.Clone(themAndThree), aClientPersons)
)

// requests are the messages of a client that ask for something, as JSON, and forItself those
// that run the connection.
var (
	requests = []ask{
		{what: "their own access", args: fm{"myAccess": fm{}}},
		{what: "the kinds of record", args: fm{"conceptsList": fm{}}},
		{what: "the language", args: fm{"dslSpec": fm{}}},
		{what: "a badge of their own", args: fm{"createBadge": fm{"badgeId": "{word}", "label": "{word}"}}},
		{what: "a badge for somebody", args: fm{"createBadge": fm{"badgeId": "{word}", "label": "{word}", "ownerUserId": "{person}"}}, about: themAndAClients},
		{what: "a badge's end", args: fm{"revokeBadge": fm{"identityId": "{badge}"}}, about: themAndThree},
		{what: "a token for an account", args: fm{"createAccountToken": fm{"accountId": "{v1:identity:account}", "label": "{word}", "expiresAt": laterOn}}},
		{what: "the end of a token for an account", args: fm{"revokeAccountToken": fm{"identityId": "{token of an account}"}}},
		administers("a person's profile", "updateUserProfile", fm{"userId": "{person}", "firstName": "{word}"}, themAndThree),
		administers("a person's role: a Viewer", "setUserRole", fm{"userId": "{person}", "role": "reader"}, themAndThree),
		administers("a person's role: a Developer", "setUserRole", fm{"userId": "{person}", "role": "developer"}, themAndThree),
		administers("a person's role: an Owner", "setUserRole", fm{"userId": "{person}", "role": "owner"}, themAndThree),
		administers("a person kept out", "setUserSuspended", fm{"userId": "{person}", "suspended": true, "reason": "{word}"}, themAndThree),
		administers("a person let in again", "setUserSuspended", fm{"userId": "keptout", "suspended": false}, nil),
		administers("a person's way to sign in", "resetSignInPolicy", fm{"userId": "{person}"}, themAndAClients),
		administers("a person's mailbox, shared", "setUserSharedMailbox", fm{"userId": "{person}", "shared": true}, themAndThree),
		administers("a link by which a person signs in", "issueEnrolmentLink", fm{"userId": "{person}", "ttlSeconds": 3600}, themAndAClients),
		administers("the end of such a link", "revokeEnrolmentLink", fm{"enrolmentTokenId": "{v1:identity:enrolmentToken}"}, []string{theirs}),
		administers("a new recovery key", "rotateRecoveryKey", fm{"userId": "{person}"}, themAndAClients),
		administers("the end of a person's token", "revokeUserToken", fm{"identityId": "{v1:identity:identity}"}, themAndThree),
		administers("the end of a node's token", "revokeNodeToken", fm{"identityId": "{token of a node}"}, []string{theInstOwners}),
		invites("a Developer", "developer", "developer"),
		invites("an Admin", "admin", "admin"),
		invites("a Member", "writer", "member"),
		invites("a Viewer", "reader", "viewer"),
		invites("a Viewer who is an Admin of the account", "reader", "admin"),
		invites("a Viewer who is a Member of the account", "reader", "member"),
		invites("a Viewer who is to own the account", "reader", "owner"),
		administers("the end of an invitation", "revokeUserInvitation", fm{"invitationId": "{v1:identity:invitation}"}, []string{aClosedClients}),
		administers("yes to a request to join", "reviewAccessRequest", fm{"requestId": "{v1:identity:accessRequest}", "decision": "approve", "role": "reader", "accountId": "self", "accountRole": "viewer", "roleIds": aRole}, nil),
		administers("the settings of the sign-in", "updateClusterSettings", fm{"brandName": "{word}", "registrationMode": "waitlist", "internalDefaultRole": "reader"}, []string{""}),
		administers("the websites that a program signs in from", "setOauthClientCorsOrigins", fm{"clientId": "{v1:identity:oauthClient}", "origins": []any{"https://program.example"}}, nil),
		{what: "the end of a session", args: fm{"revokeSession": fm{"sessionId": "{v1:identity:authSession}"}}},
		{what: "passkeys alone", args: fm{"setSignInPolicy": fm{"policy": "passkey_only"}}},
		{what: "the end of all their sessions", args: fm{"revokeAllSessions": fm{}}},
		{what: "the end of this session", args: fm{"revokeCurrentSession": fm{}}},
		// A node that takes a rest does not come back, so this is the last question of all.
		{what: "a rest for the node", args: fm{"nodeMaintenance": fm{"action": "drain", "reason": "{word}"}}},
	}
	forItself = []string{"client_hello", "execute_query", "cancel_request", "subscribe", "unsubscribe", "ack", "concepts_subscribe", "rotate_auth", "identity_admin"}
)

// administers is one of the requests by which people and the sign-in are looked after.
func administers(what, request string, args fm, about []string) ask {
	return ask{what: what, args: fm{"identityAdmin": fm{request: args}}, about: about}
}

// invites is an invitation with a role on the instance and one in the account.
func invites(what, role, place string) ask {
	return administers("an invitation: "+what, "issueUserInvitation", fm{"email": "{word}@example.test", "role": role, "ttlSeconds": 86400, "accountId": "{account}", "accountRole": place, "roleIds": aRole}, theAccounts)
}

// ofRequests are the questions that are not a statement.
func (w *answering) ofRequests(t *testing.T, p *livePerson) (out []question) {
	t.Helper()
	w.everyRequestIsAsked(t)
	var last []question
	for _, one := range requests {
		is := question{text: "asks for " + one.what, about: w.aboutWhom(one), asks: func(whose string) answered {
			return w.sends(t, p, w.fills(one.args, &held{whose: whose, word: w.newWord()}).(fm))
		}}
		if last != nil || one.args["revokeSession"] != nil {
			is.ends = true
			last = append(last, is)
		} else {
			out = append(out, is)
		}
	}
	return slices.Concat(out, []question{w.theDoor(t, p)}, w.ofPages(t, p), w.ofWebsites(t, p), last)
}

// everyRequestIsAsked holds that each message of a client is in one of the lists.
func (w *answering) everyRequestIsAsked(t *testing.T) {
	t.Helper()
	asked := map[string]bool{}
	for _, one := range requests {
		for name, args := range one.args {
			asked[name] = true
			for inner := range args.(fm) {
				asked[name+"."+inner] = true
			}
		}
	}
	for prefix, of := range map[string]protoreflect.MessageDescriptor{"": (&memqlv1.MemqlClientMessage{}).ProtoReflect().Descriptor(), "identityAdmin.": (&memqlv1.IdentityAdminMsg{}).ProtoReflect().Descriptor()} {
		all := of.Oneofs().Get(0).Fields()
		for i := range all.Len() {
			if one := all.Get(i); !asked[prefix+one.JSONName()] && !slices.Contains(forItself, string(one.Name())) {
				t.Errorf("%s is a message of a client that is asked by nobody: add it to requests", one.FullName())
			}
		}
	}
}

// sends has somebody send one message, and says what its reply comes to.
func (w *answering) sends(t *testing.T, p *livePerson, message fm) answered {
	t.Helper()
	text, _ := json.Marshal(message)
	var out memqlv1.MemqlClientMessage
	if err := protojson.Unmarshal(text, &out); err != nil {
		t.Fatal(err, string(text))
	}
	got := answered{asked: string(text)}
	ctx, cancel := context.WithTimeout(w.ctx, time.Minute)
	defer cancel()
	reply, err := p.conn.Dispatcher().SendAndWait(ctx, &out)
	if ctx.Err() != nil {
		t.Fatalf("no answer within a minute: %s", text)
	}
	if err != nil {
		got.ended, got.raw = true, err.Error()
		return got
	}
	body, err := protojson.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	got.raw = string(body)
	var is map[string]any
	mustJSON(t, body, &is)
	for name := range is {
		if !strings.HasSuffix(name, "Result") && name != "queryError" {
			delete(is, name)
		}
	}
	for _, result := range is {
		result := result.(map[string]any)
		code, _ := result["errorCode"].(string)
		if number, _ := result["errorCode"].(float64); number != 0 {
			code = fmt.Sprint(number)
		}
		if reference, _ := result["errorId"].(string); reference != "" || code != "" {
			reason, _ := result["errorReason"].(string)
			got.refused = whyOf(w.why.of(reference), code, reason)
			return got
		}
		// Whoever gets a way to sign in is told so by name alone.
		for name, value := range result {
			if text, _ := value.(string); text != "" && slices.Contains([]string{"enrolmentUrl", "invitationUrl", "recoveryKey", "plainToken"}, name) {
				got.more = append(got.more, fact{Does: "gets " + name})
				delete(result, name)
			}
		}
		if access := reply.GetMyAccessResult(); access != nil {
			result["actorRole"] = access.Role
			got.more = append(got.more, fact{Does: "is let into every account: " + fmt.Sprint(access.EveryAccount)}, fact{Does: "is of the organization's staff: " + fmt.Sprint(access.PrimaryStaff)},
				fact{Does: "is in the organization: " + fmt.Sprint(slices.ContainsFunc(access.AccountIds, func(id string) bool { return strings.TrimPrefix(id, accountKind+":") == "self" }))})
		}
	}
	body, _ = json.Marshal(is)
	got.body = string(body)
	return got
}

// ofPages are what two pages of the sign-in node ask of it: the one on which an owner hands the
// organization or the instance on, up to where they touch their passkey, and the one that shows
// which passkeys let somebody in.
func (w *answering) ofPages(t *testing.T, p *livePerson) (out []question) {
	t.Helper()
	for _, one := range []struct {
		what string
		body fm
	}{
		{"what they own", fm{"action": "settings"}},
		{"the organization, to somebody else", fm{"action": "invite", "scope": "organization", "email": "{word}@example.test"}},
		{"the instance, to somebody else", fm{"action": "invite", "scope": "instance", "email": "{word}@example.test"}},
	} {
		out = append(out, question{text: "at the owners' page: " + one.what, about: []string{""}, asks: func(string) answered {
			a := pageRequest{method: http.MethodPost, address: w.signIn, host: identityHost, path: "/auth/ownership", origin: shellOrigin, authorization: "Bearer " + p.token,
				body: w.fills(one.body, &held{word: w.newWord()})}.send(t, w.ctx)
			var is struct {
				Instance, Organization bool
				Challenge              string
			}
			got := w.answeredTo(t, a, "")
			if got.refused == "" {
				mustJSON(t, a.body, &is)
			}
			for does, so := range map[string]bool{"owns the instance": is.Instance, "owns the organization": is.Organization, "is asked for a touch": is.Challenge != ""} {
				if so {
					got.more = append(got.more, fact{Does: does})
				}
			}
			return got
		}})
	}
	if p.passkey == nil {
		return out
	}
	touched := func() (is passkeysPage, raw string) {
		body := touchedAt(t, w.ctx, w.signIn, p, fm{"purpose": "passkeys"}).body
		mustJSON(t, body, &is)
		return is, string(body)
	}
	shows := func(is passkeysPage) fact { return fact{Does: "shows passkeys: " + fmt.Sprint(len(is.Passkeys))} }
	about := w.aboutWhom(ask{args: fm{"address": "of {person}"}, about: themAndThree})
	return append(out,
		question{text: "at the passkeys' page: their own", about: []string{""}, asks: func(string) answered {
			is, raw := touched()
			return answered{more: []fact{shows(is)}, raw: raw}
		}},
		question{text: "at the passkeys' page: those of an address", about: about, asks: func(whose string) answered {
			is, _ := touched()
			a := pageRequest{method: http.MethodPost, address: w.signIn, host: identityHost, path: "/passkeys/find", origin: liveOrigin,
				body: fm{"ticket": is.Ticket, "address": w.fills("{address}", &held{whose: whose})}}.send(t, w.ctx)
			got := w.answeredTo(t, a, "")
			if got.refused == "" {
				mustJSON(t, a.body, &is)
				got.more = append(got.more, shows(is))
			}
			return got
		}})
}

// theDoor asks whether the door for assistants opens for them.
func (w *answering) theDoor(t *testing.T, p *livePerson) question {
	message := fm{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": fm{"protocolVersion": "2025-06-18", "capabilities": fm{}, "clientInfo": fm{"name": "Helper", "version": "1"}}}
	return question{text: "the assistants' door", about: []string{""}, asks: func(string) answered {
		return w.answeredTo(t, pageRequest{method: http.MethodPost, address: w.web, host: apiHost, path: "/mcp", authorization: "Bearer " + p.token, body: message,
			header: map[string]string{"Accept": "application/json, text/event-stream"}}.send(t, w.ctx), "")
	}}
}

// aConnection asks whether a person's connection opens with what they have.
func (w *answering) aConnection(p *livePerson) question {
	return question{text: "a connection of a person", about: []string{""}, asks: func(string) answered {
		conn, err := client.Connect(w.ctx, client.ConnectConfig{Endpoint: w.api, Token: p.token})
		for errors.Is(err, io.EOF) { // refused before it had said hello, and then it is not told why
			conn, err = client.Connect(w.ctx, client.ConnectConfig{Endpoint: w.api, Token: p.token})
		}
		if err != nil {
			return answered{refused: status.Code(err).String(), raw: err.Error()}
		}
		conn.Close()
		return answered{}
	}}
}

// ofOneKeptOut are the questions of somebody who was suspended and has still what they had: the
// token of their last session, its cookies and their passkey.
func (w *answering) ofOneKeptOut(t *testing.T, p *livePerson) []question {
	noPasskey := *p
	noPasskey.passkey = nil // the page for passkeys is of whoever signs in
	return slices.Concat([]question{w.aConnection(p), w.theDoor(t, p)}, w.ofPages(t, &noPasskey), w.ofWebsites(t, p))
}

// ofAssistants are the questions of an assistant, which has that door and no other: which
// apps are open to it, what each offers, for one record too, and what it reads there.
func (w *answering) ofAssistants(t *testing.T, p *livePerson) (out []question) {
	t.Helper()
	out = append(out, w.theDoor(t, p), w.aConnection(p))
	door, owners := openDoor(t, w.ctx, p.token), openDoor(t, w.ctx, w.hasAnAssistant(t, w.owner).token)
	tells := func(tool string, inputs fm, value any) answered {
		asked, _ := json.Marshal(inputs)
		got := answered{asked: tool + " " + string(asked)}
		var is json.RawMessage
		for got.refused = door.ask(t, w.ctx, tool, inputs, &is); got.refused == "try_again"; got.refused = door.ask(t, w.ctx, tool, inputs, &is) {
			time.Sleep(time.Second)
		}
		got.raw = string(door.body)
		if w.why.last = string(is); got.refused == "" {
			mustJSON(t, is, value)
		}
		return got
	}
	out = append(out, question{text: "at the assistants' door: the apps", about: []string{""}, asks: func(string) answered {
		var is toldApps
		got := tells("list_apps", fm{}, &is)
		for _, app := range is.Apps {
			got.more = append(got.more, fact{Does: map[bool]string{true: "offers ", false: "names the app "}[app.Offered] + app.App})
		}
		return got
	}})
	describes := func(inputs fm) answered {
		var is struct{ Reads, Actions []offered }
		got := tells("describe_app", inputs, &is)
		for _, read := range is.Reads {
			got.more = append(got.more, fact{Does: "offers " + read.Task})
		}
		for _, action := range is.Actions {
			got.more = append(got.more, fact{Does: "offers " + action.Task + map[bool]string{true: " after a touch"}[action.Touch]})
		}
		return got
	}
	for _, app := range inOrder(w.apps) {
		at := "at the assistants' door: " + app
		out = append(out, question{text: at, about: []string{""}, asks: func(string) answered {
			return describes(fm{"app": app})
		}})
		for _, record := range w.apps[app] {
			of := "{" + inAnApp[app+" "+record] + "}"
			out = append(out, question{text: at + ", for one " + record, about: w.aboutWhom(ask{args: fm{"id": of}}), asks: func(whose string) answered {
				return describes(fm{"app": app, "recordType": record, "record": fmt.Sprint(w.fills(of, &held{whose: whose}))})
			}})
		}
		// Everybody's assistant is asked for whatever the Instance Owner's is offered.
		var is struct{ Reads, Actions []offered }
		if auth.PlacesDecide() && app == "email" { // whose one task no assistant is offered
			continue
		}
		owners.tell(t, w.ctx, "describe_app", fm{"app": app}, &is)
		for _, read := range is.Reads {
			inputs, about := w.inputsOf(app, read)
			out = append(out, question{text: at + " reads " + read.Task, about: about, asks: func(whose string) answered {
				var rows any
				got := tells("read_data", w.fills(inputs, &held{whose: whose, word: w.newWord()}).(fm), &rows)
				if got.refused == "" {
					body, _ := json.Marshal(rows)
					got.body = string(body)
				}
				return got
			}})
		}
		for _, action := range is.Actions {
			inputs, about := w.inputsOf(app, action)
			// The door runs only a few in a minute.
			about = slices.DeleteFunc(slices.Clone(about), func(sort string) bool {
				return slices.Contains([]string{theirsUnplaced, aMembers, theOrgOwners, theInstOwners, nobodys, aClosedPersons, aClosedClients}, sort)
			})
			out = append(out, question{text: at + " runs " + action.Task, about: about, asks: func(whose string) answered {
				inputs := w.fills(inputs, &held{whose: whose, word: w.newWord()}).(fm)
				inputs["request"], inputs["surface"] = "Do it.", "chat"
				if first := checkedFirst[action.Task]; first.page != "" {
					args := inputs["inputs"].(fm)
					args["revision"] = w.revision(t, w.owner, first.page, with(args, first.reads))
				}
				var is struct{ Approval any }
				got := tells("run_action", inputs, &is)
				if is.Approval != nil {
					got.more = append(got.more, fact{Does: "waits for a touch"})
				}
				return got
			}})
		}
	}
	return out
}

// offered is a task that the door describes.
type offered struct {
	Task, RecordType   string
	NeedsRecord, Touch bool
}

// atTheDoor are the inputs of those tasks that need some.
var atTheDoor = map[string]fm{
	"deployableHealth.read":     {"metric": "visitors"},
	"fleetLend.share":           {"capability": "inference", "kind": "person", "who": "somemember"},
	"fleetModelUse.stop":        {"size": "small", "model": aModel},
	"fleetModelUse.use":         {"size": "medium", "model": aModel},
	"fleetRename.rename":        {"name": "{word}"},
	"fleetUnlend.unshare":       {"capability": "inference", "kind": "everyone"},
	"peopleGroupAdd.add":        {"person": "{colleague}"},
	"peopleGroupCreate.create":  {"name": "{word}"},
	"peopleGroupRemove.takeOut": {"person": "{somebodyInIt}"},
	"peopleGroupRename.rename":  {"name": "{word}"},
	"peopleInvite.invite":       {"email": "{word}@example.test", "role": "member"},
	"peopleSetRole.setRole":     {"role": "viewer"},
	"teamInvite.invite":         {"email": "{word}@example.test", "roles": "shipped-marketing"},

	"teamBringBack.bringBack":          {"id": "somemember", "roles": aRole, "revision": "none"},
	"teamKeep.keep":                    {"people": []any{"somemember"}},
	"teamPersonPermissionsCheck.check": {"id": "somemember", "permissions": []any{"campaigns/see"}},
	"teamPersonPermissionsSet.set":     {"id": "somemember", "permissions": []any{"campaigns/see"}},
	"teamPersonRolesCheck.check":       {"id": "somemember", "roles": aRole},
	"teamPersonRolesSet.set":           {"id": "somemember", "roles": aRole},
	"teamRemove.remove":                {"id": "somemember"},
	"teamRemoveCheck.check":            {"id": "somemember"},
	"teamRoleCheck.check":              with(aNewRole, fm{"change": "save"}),
	"teamRoleDelete.delete":            {"id": "{v1:rbac:permissionSet}"},
	"teamRoleReset.reset":              {"id": "shipped-marketing"},
	"teamRoleSave.save":                aNewRole,
}

// checkedFirst are the tasks that go with the revision of a check, each with that check and what
// it is asked besides.
var checkedFirst = map[string]ask{
	"teamPersonPermissionsSet.set": {page: "teamPersonPermissionsCheck"},
	"teamPersonRolesSet.set":       {page: "teamPersonRolesCheck"},
	"teamRemove.remove":            {page: "teamRemoveCheck"},
	"teamRoleDelete.delete":        {page: "teamRoleCheck", reads: fm{"change": "delete"}},
	"teamRoleReset.reset":          {page: "teamRoleCheck", reads: fm{"change": "reset"}},
}

// inputsOf are what an assistant sends to have such a task done, and about whose records.
func (w *answering) inputsOf(app string, is offered) (inputs fm, about []string) {
	inputs = fm{"app": app, "task": is.Task, "inputs": with(atTheDoor[is.Task])}
	if is.NeedsRecord {
		inputs["record"], inputs["recordType"] = "{"+inAnApp[app+" "+is.RecordType]+"}", is.RecordType
	}
	return inputs, w.aboutWhom(ask{args: fm{"record": inputs["record"], "id": atTheDoor[is.Task]["id"]}})
}

// answeredTo is what an answer over HTTP comes to for a page of that origin.
func (w *answering) answeredTo(t *testing.T, a shellAnswer, origin string) (got answered) {
	t.Helper()
	got.raw = fmt.Sprint(a.header, "\n", string(a.body))
	if a.status >= http.StatusBadRequest {
		var says struct {
			Error, Code string
			Reference   string `json:"error_id"`
		}
		_ = json.Unmarshal(a.body, &says)
		reason := ""
		if says.Reference != "" {
			reason = w.why.of(says.Reference)
		}
		code := says.Code
		if code == "" {
			code = says.Error
		}
		got.refused = whyOf(reason, fmt.Sprint(a.status), code)
		return got
	}
	got.body = "{}"
	if json.Valid(a.body) {
		got.body = string(a.body)
	}
	if origin != "" {
		may := a.header.Get("Access-Control-Allow-Origin") == origin && a.header.Get("Access-Control-Allow-Credentials") == "true"
		got.more = append(got.more, fact{Does: map[bool]string{true: "the page can read the answer", false: "the page cannot read the answer"}[may]})
	}
	return got
}

// withCookies are what a page can send with the cookies of whoever has it open.
var withCookies = []struct {
	what, host, path string
	body             fm
}{
	{"a call with the browser's cookies", apiHost, "/memql/query", fm{"query": "query currentUser()", "variables": fm{}}},
	{"a token from the browser's cookies", identityHost, "/auth/refresh", fm{}},
}

// ofWebsites are what a script on a website could try in the name of whoever has the website
// open: the sign-in node is on the same domain, so the browser sends its cookies along. What
// the apps' own page gets for the same is beside it.
func (w *answering) ofWebsites(t *testing.T, p *livePerson) (out []question) {
	t.Helper()
	if p.passkey == nil {
		return nil
	}
	website := "https://" + fmt.Sprint(w.filled(w.records[siteKind][aDevelopers]).fields["hostname"])
	for _, from := range []struct{ who, origin string }{{map[bool]string{true: "a member's website", false: "a Developer's website"}[auth.PlacesDecide()], website}, {"the apps' own page", shellOrigin}} {
		out = append(out, question{text: from.who + ": a passkey touched there", about: []string{""}, asks: func(string) answered { return w.signsInAt(t, p, from.origin) }})
		for _, one := range withCookies {
			address := map[string]string{apiHost: w.web, identityHost: w.signIn}[one.host]
			out = append(out, question{text: from.who + ": " + one.what, about: []string{""}, asks: func(string) answered {
				return w.answeredTo(t, pageRequest{method: http.MethodPost, address: address, host: one.host, path: one.path, origin: from.origin, body: one.body,
					header: map[string]string{"Sec-Fetch-Site": "same-site"}, cookies: []*http.Cookie{{Name: "memql_refresh", Value: p.refresh}, {Name: "memql_admin", Value: p.token}, {Name: "memql_session", Value: "1"}}}.send(t, w.ctx), from.origin)
			}})
		}
	}
	return out
}

// signsInAt is a sign-in with this person's passkey on a page of that origin.
func (w *answering) signsInAt(t *testing.T, p *livePerson, origin string) answered {
	t.Helper()
	verifier := sha256.Sum256([]byte(w.newWord()))
	challenge := sha256.Sum256([]byte(base64.RawURLEncoding.EncodeToString(verifier[:])))
	sends := func(path string, body any) shellAnswer {
		return pageRequest{method: http.MethodPost, address: w.signIn, host: identityHost, path: path, origin: origin, body: body}.send(t, w.ctx)
	}
	began := sends("/auth/webauthn/login/begin", fm{"clientId": liveClient, "redirectUri": liveRedirect, "state": "answers", "codeChallenge": base64.RawURLEncoding.EncodeToString(challenge[:]), "codeChallengeMethod": "S256"})
	if began.status != http.StatusOK {
		return w.answeredTo(t, began, origin)
	}
	var begin struct {
		ChallengeId    string
		RequestOptions struct{ PublicKey struct{ Challenge string } }
	}
	mustJSON(t, began.body, &begin)
	key := *p.passkey // which stays the one of the name that it was made for
	key.origin, key.rp = origin, cmp.Or(key.rp, strings.TrimPrefix(key.origin, "https://"))
	defer func() { p.passkey.signCount = key.signCount }()
	return w.answeredTo(t, sends("/auth/webauthn/login/finish", fm{"challengeId": begin.ChallengeId, "credential": key.assert(t, begin.RequestOptions.PublicKey.Challenge, p.handle)}), origin)
}

// ofVisitors are the questions of somebody who has not signed in.
func (w *answering) ofVisitors(t *testing.T) (out []question) {
	t.Helper()
	w.people[theirs] = &livePerson{id: "nobody"}
	w.people[theirsUnplaced] = w.people[theirs]
	out = append(out,
		question{text: "a call without a sign-in", about: []string{""}, asks: func(string) answered {
			return w.answeredTo(t, pageRequest{method: http.MethodPost, address: w.web, host: apiHost, path: "/memql/query", body: fm{"query": "query currentUser()", "variables": fm{}}}.send(t, w.ctx), "")
		}})
	asks := func(what, method, address string, form url.Values) {
		about := slices.DeleteFunc(w.aboutWhom(ask{args: fm{"form": form, "website": address}}), func(sort string) bool {
			// What a website does for its visitors goes by no right of its owner's, so everybody's is asked about.
			// Of those without an owner, nobody's is enough.
			return sort == theirs || sort == theirsUnplaced || strings.Contains(address, "/_memql/") && slices.Contains([]string{theOrgs, aClients, aClosedClients}, sort)
		})
		out = append(out, question{text: "a website's visitor: " + what, about: about, asks: func(whose string) answered {
			one := &held{whose: whose, word: w.newWord()}
			host, path, _ := strings.Cut(fmt.Sprint(w.fills(address, one)), "/")
			filled := url.Values{}
			for name, values := range form {
				filled.Set(name, fmt.Sprint(w.fills(values[0], one)))
			}
			header := map[string]string{"X-Forwarded-Proto": "https"}
			if method == http.MethodPost {
				header["Origin"], header["Sec-Fetch-Site"], header["Content-Type"] = "https://"+host, "same-origin", "application/x-www-form-urlencoded"
			}
			a := askSite(t, w.ctx, w.sites, host, method, "/"+path, filled.Encode(), header)
			got := w.answeredTo(t, shellAnswer{a.code, a.header, a.body}, "")
			got.asked = "/" + path + " " + filled.Encode()
			if where := a.header.Get("Location"); where != "" {
				to, _ := url.Parse(where)
				got.more = append(got.more, fact{Does: strings.TrimSpace("is sent to " + to.Path + " " + to.Query().Get("reason"))})
			}
			return got
		}})
	}
	const website = "{" + siteKind + ".hostname}"
	asks("its first page", http.MethodGet, website+"/", nil)
	asks("its first page when it is off", http.MethodGet, "{website that is off.hostname}/", nil)
	asks("its sandbox", http.MethodGet, sites.SandboxPrefix+website+"/", nil)
	asks("the reviews of a product", http.MethodGet, website+"/_memql/reads/reviews/published?productHandle=item", nil)
	asks("a newsletter", http.MethodPost, website+"/_memql/forms/campaigns/subscribe", url.Values{"email": {"{word}@example.test"}, "consent": {"yes"}, "consentRevision": {"{v1:campaigns:newsletterBinding.at}"}, "submissionId": {"{word}"}})
	asks("wholesale prices", http.MethodPost, website+"/_memql/forms/wholesale/application", url.Values{"companyName": {"{word}"}, "applicantName": {"{word}"}, "applicantEmail": {"{word}@example.test"}, "submissionId": {"{word}"}})
	asks("a review of what they bought", http.MethodPost, website+"/_memql/forms/reviews/review", url.Values{"requestToken": {"{purchaseLink}"}, "productHandle": {"item"}, "rating": {"5"}, "title": {"{word}"}, "body": {"{word}"}, "authorName": {"{word}"}})
	asks("what they wrote about it", http.MethodGet, website+"/_memql/reads/reviews/draft?productHandle=item&requestToken={purchaseLink}", nil)
	return append(out, w.ofAClosedPart(t)...)
}

// aPass opens the closed part of a website.
var aPass = strings.Repeat("c", 64)

// givesAPass has the Instance Owner give it to somebody, on the website's page, and says how the
// page calls it.
func (w *answering) givesAPass(t *testing.T) string {
	t.Helper()
	given := ask{page: "deployableSection", args: with(aClosedPart, fm{"selection": "gate-reports", "operation": "issueAccess",
		"passDigestKey": siteaccess.Digest(aPass), "passSubjectKey": "visitor", "passLabelKey": "visitor", "passMinutesKey": "600"})}
	w.owner.mustRows(t, w.ctx, "deployableChange", w.statement(t, w.owner, w.callNamed("deployableChange"), given, ""))
	for _, one := range w.does(t, w.owner, "builtin deployableSection", aClosedPart)[0]["records"].([]any) {
		if one := one.(map[string]any); one["label"] == "visitor" {
			return fmt.Sprint(one["id"])
		}
	}
	t.Fatal("the page does not list the pass that was given")
	return ""
}

// ofAClosedPart are the questions about the part of a website that is for whoever has a pass: what
// is read there without one, with a wrong one and with theirs.
func (w *answering) ofAClosedPart(t *testing.T) (out []question) {
	t.Helper()
	sends := func(path string, body fm, cookies ...*http.Cookie) shellAnswer {
		return pageRequest{method: http.MethodPost, address: w.sites, host: deskHost, path: "/_memql/access" + path, origin: "https://" + deskHost, body: body, cookies: cookies}.send(t, w.ctx)
	}
	for _, one := range []struct{ what, pass string }{{"without a pass", ""}, {"with a wrong pass", strings.Repeat("d", 64)}, {"with a pass", aPass}} {
		out = append(out, question{text: "a website's visitor: its closed part, " + one.what, about: []string{""}, asks: func(string) answered {
			var cookies []*http.Cookie
			if one.pass != "" {
				opened := sends("", fm{"code": one.pass})
				if opened.status != http.StatusOK {
					return w.answeredTo(t, opened, "")
				}
				cookies = (&http.Response{Header: opened.header}).Cookies()
			}
			return w.answeredTo(t, sends("/call", fm{"call": "reports", "args": fm{}}, cookies...), "")
		}})
	}
	return out
}

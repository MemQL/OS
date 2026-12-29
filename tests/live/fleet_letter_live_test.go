//go:build live

package live

// fleet_letter_live_test.go -- whoever came in by the link of an invitation adds no
// machine before they have signed in by a letter once, on running nodes. The link can
// have reached somebody else. A machine that they added would stay when the person with
// the address signs in, and be sent what the person writes. So they get no code for one
// and cannot press "Add machine", and their page says what to do. The letter comes to the
// address, and with it the person adds a machine as everybody does. What was opened
// before the letter gets nothing after it either.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"
)

func TestFleetWaitsForTheLetterLive(t *testing.T) { eachWay(t, testFleetWaitsForTheLetterLive) }

func testFleetWaitsForTheLetterLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	const mia = "mia@example.test"
	for setting, value := range map[string]string{"MEMQL_DATABASE_DSN": dbtest.EmptyDatabase(t, "a machine after a letter"), "MEMQL_FILE_STORAGE_DIR": t.TempDir(),
		"MEMQL_FLEET": "on", "MEMQL_FLEET_PREVIEW": "", "MEMQL_ASSISTANT_DOOR_URL": "https://" + apiHost + "/mcp"} {
		t.Setenv(setting, value)
	}
	letters := mailbox(t)
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	_, web, api := startSourceTestNode(t, ctx, "bff")
	_, sites, _ := startSourceTestNode(t, ctx, "sites")
	t.Setenv("LIVE_SIGNIN_HTTP", signIn)
	t.Setenv("LIVE_API_HTTP", web)
	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	pairMachine(t, ctx, owner, sites, "studio") // as before: the owner came in by no link
	// The owner invites somebody, and whoever has the link comes.
	whoever := comesByTheLink(t, ctx, owner, signIn, api, "self", "member", mia)
	if auth.PlacesDecide() {
		mayToo(t, ctx, owner, theId(t, ctx, whoever), "fleet/add")
	}

	// code asks for one that a machine is added with.
	code := func(p *livePerson) (given bool, refused string) {
		t.Helper()
		result, err := p.queries.ExecuteNamed(ctx, "fleetPairCode", call(t, "builtin fleetPairCode", nil))
		var reply *client.QueryError
		if err == nil {
			return len(result.Rows()) > 0, ""
		} else if !errors.As(err, &reply) {
			return false, err.Error()
		}
		return false, reply.ProtocolCode
	}
	if given, refused := code(whoever); given || refused != memql.ErrOwnAddressNotShown.Code {
		t.Errorf("whoever came by a link asks for a code: given %v, refused %q", given, refused)
	}
	access, _ := connectAssistant(t, ctx, whoever)
	theirs := atDoor{openDoor(t, ctx, access), whoever}
	var why struct{ Message string }
	if code := theirs.ask(t, ctx, "run_action", fm{"app": "fleet", "task": "fleetExpect.add", "request": "press Add machine", "surface": "page"}, &why); code != "not_allowed" ||
		why.Message != "Sign in once by email or with your work account first: until then you can't add a machine or share one." {
		t.Errorf("whoever came by a link presses \"Add machine\": %q, %q", code, why.Message)
	}

	// The person whose address it is signs in by the letter that comes to it.
	person := comesByTheLetter(t, ctx, letters, sendsLetters(t, ctx, letters, owner, api), mia)
	person.connect(t, ctx, api)

	if given, refused := code(whoever); given || refused == "" {
		t.Errorf("after the letter the stream from before it asks for a code: given %v, refused %q", given, refused)
	} else {
		t.Logf("after the letter the stream from before it is refused a code with %q", refused)
	}
	added := pairMachine(t, ctx, person, sites, "kitchen")
	machines, _ := person.mustRows(t, ctx, "fleetMachines", call(t, "builtin fleetMachines", nil))[0]["machines"].([]any)
	if len(machines) != 1 || !strings.Contains(fmt.Sprint(machines[0]), added) {
		t.Errorf("after the letter the person has the machines %v, want the one they added", machines)
	}
}

// lettersPage is where the link of a letter opens.
const lettersPage = "https://os.test"

// mailbox gets the letters that the test's nodes send, in the place of the mail service.
func mailbox(t *testing.T) signInMailbox {
	t.Helper()
	master, key := make([]byte, 32), make([]byte, 32)
	rand.Read(master)
	rand.Read(key)
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(master))
	letters := signInMailbox{&fakeACS{key: key, next: http.DefaultTransport}, make(chan string, 1)}
	http.DefaultTransport = letters
	t.Cleanup(func() { http.DefaultTransport = letters.next })
	return letters
}

// comesByTheLink has the owner invite an address into an account, and somebody who takes the
// link of the page, adds a passkey and signs in with it. Nobody knows whether the address is
// theirs.
func comesByTheLink(t *testing.T, ctx context.Context, owner *livePerson, signIn, api, account, role, address string) *livePerson {
	t.Helper()
	at := invitationLink(t, ctx, owner, account, role, address)
	link, err := url.Parse(at)
	if err != nil {
		t.Fatal("the invitation has no link")
	}
	connectionSecret("invitation", link.Query().Get("code"))
	var accepted struct{ EnrolmentCode string }
	fromPage(t, ctx, "/invitation/accept", map[string]string{"code": link.Query().Get("code")}, &accepted)
	connectionSecret("enrolment", accepted.EnrolmentCode)
	whoever := &livePerson{passkey: newPasskey(t, owner.passkey.origin)}
	if status, _ := whoever.register(t, signIn, "Enrolment "+accepted.EnrolmentCode); status != http.StatusOK {
		t.Fatalf("whoever accepted adds their passkey: %d", status)
	}
	whoever.signIn(t, ctx, signIn, "whoever")
	whoever.connect(t, ctx, api)
	return whoever
}

// invitationLink has the owner invite an address, from the People page and with a touch. Where
// places decide the owner invites in their own session.
func invitationLink(t *testing.T, ctx context.Context, owner *livePerson, account, role, address string) string {
	t.Helper()
	if auth.PlacesDecide() {
		reply, err := owner.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
			RequestId: "invite", Request: &memqlv1.IdentityAdminMsg_IssueUserInvitation{IssueUserInvitation: &memqlv1.IssueUserInvitationRequest{
				Email: address, Role: "viewer", TtlSeconds: 3600, AccountId: account, AccountRole: "member", RoleIds: aNewcomersRoles(t, ctx, owner)}}}}})
		if err != nil || !reply.GetIdentityAdminResult().GetOk() {
			t.Fatalf("inviting is refused: %v %s", err, reply.GetIdentityAdminResult().GetErrorMessage())
		}
		return reply.GetIdentityAdminResult().GetInvitationUrl()
	}
	access, _ := connectAssistantIn(t, ctx, owner, account)
	door := atDoor{openDoor(t, ctx, access), owner}
	invite := fm{"app": "people", "task": "peopleInvite.invite", "inputs": fm{"email": address, "role": role}, "request": "press Invite", "surface": "page"}
	var asked struct{ Approval struct{ ID string } }
	if code := door.ask(t, ctx, "run_action", invite, &asked); asked.Approval.ID == "" {
		t.Fatalf("inviting waits for no touch: %q", code)
	}
	connectionSecret("approval", asked.Approval.ID)
	touched := touch(t, ctx, owner, map[string]string{"purpose": "approve", "request": asked.Approval.ID})
	connectionSecret("link key", touched.LinkKey)
	invite["approval"] = asked.Approval.ID
	if code := door.ask(t, ctx, "run_action", invite, new(any)); code != "" {
		t.Fatalf("inviting is refused after the touch: %q", code)
	}
	var left struct{ Link struct{ URL string } }
	fromPage(t, ctx, "/approve/link", map[string]string{"request": asked.Approval.ID, "key": touched.LinkKey}, &left)
	return left.Link.URL
}

// theId is somebody's id, as they read it.
func theId(t *testing.T, ctx context.Context, p *livePerson) string {
	t.Helper()
	return memql.BareShortId(fmt.Sprint(p.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"]))
}

// sendsLetters has the owner connect the instance's mail, and starts a sign-in node that may
// send letters. It takes the place of the one that has passkeys alone.
func sendsLetters(t *testing.T, ctx context.Context, letters signInMailbox, owner *livePerson, api string) string {
	t.Helper()
	connection := exec.CommandContext(ctx, "bin/os-deploy", "email-connection", "--endpoint", "https://"+liveACSHost)
	connection.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + owner.token, "MEMQL_ACS_ACCESS_KEY=" + base64.StdEncoding.EncodeToString(letters.key)}
	if err := connection.Run(); err != nil {
		t.Fatal("the mail is not connected")
	}
	return startsLetters(t, ctx)
}

// startsLetters starts a sign-in node that sends letters over the mail that the instance has.
func startsLetters(t *testing.T, ctx context.Context) string {
	t.Helper()
	for setting, value := range map[string]string{"MEMQL_DEPLOY_PROVIDER": "kubernetes", "MEMQL_IDENTITY_MX_VALIDATION_ENABLED": "false", "MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS": lettersPage,
		"MEMQL_IDENTITY_BROWSER_PROVIDER": "email", "MEMQL_IDENTITY_BROWSER_ORIGIN": lettersPage, "MEMQL_IDENTITY_BROWSER_FROM": "login@example.test", "MEMQL_IDENTITY_BROWSER_ACS_ENDPOINT": "https://" + liveACSHost} {
		t.Setenv(setting, value)
	}
	_, hosted, _ := startSourceTestNode(t, ctx, "identity")
	return hosted
}

// comesByTheLetter signs the person in whose address it is, by the letter that comes to it.
func comesByTheLetter(t *testing.T, ctx context.Context, letters signInMailbox, hosted, address string) *livePerson {
	t.Helper()
	browser := func(path string, cookies []*http.Cookie, body any) shellAnswer {
		t.Helper()
		answer := pageRequest{method: http.MethodPost, address: hosted, host: identityHost, path: path, origin: lettersPage, cookies: cookies, body: body}.send(t, ctx)
		if answer.status != http.StatusOK && answer.status != http.StatusNoContent {
			t.Fatalf("%s: %d", path, answer.status)
		}
		return answer
	}
	cookies := func(answer shellAnswer) []*http.Cookie { return (&http.Response{Header: answer.header}).Cookies() }
	started := browser("/auth/email/request", nil, map[string]string{"email": address, "path": "/"})
	// The invitation of the same person comes by email too, and may be there first.
	var token string
	for wait := time.After(12 * time.Second); token == ""; {
		select {
		case letter := <-letters.mail:
			_, rest, _ := strings.Cut(letter, "#signin=")
			token, _, _ = strings.Cut(rest, "\n")
		case <-wait:
			t.Fatal("no letter to sign in with came")
		}
	}
	connectionSecret("letter's token", token)
	session := cookies(browser("/auth/email/complete", cookies(started), map[string]string{"token": token}))
	var tokens struct {
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(browser("/auth/refresh", session, nil).body, &tokens) != nil || tokens.AccessToken == "" {
		t.Fatal("the letter signs nobody in")
	}
	connectionSecret("person's access token", tokens.AccessToken)
	return &livePerson{token: tokens.AccessToken}
}

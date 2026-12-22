package wholesale

// notices_test.go -- the pass that tells a store's team of its applications:
// whom it tells of what, once, what a notice becomes as the email app answers,
// and what one store's trouble means for the next. The rows are kept by a
// small instance in memory, so a test runs the passes of days in a row.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
	"github.com/MemQL/OS/wholesale/decisions"
)

// shop is an instance as the pass reaches it: its stores and their teams, the
// applications, the sending identities and the notices, and a clock the test
// moves.
type shop struct {
	t       *testing.T
	now     time.Time
	stores  []map[string]any // their settings, which the pass reads nothing of
	teams   []map[string]any
	senders map[string]map[string]any
	apps    []map[string]any // in the order they arrived
	decided map[string]bool
	notices map[string]map[string]any // by application id
	writes  int
	calls   []recordedCall
	fail    func(stmt string) error // refuses a statement; nil: none
	mail    *postman
	log     *bytes.Buffer
	p       *Provider
}

// newShop is an instance with one store that takes applications and tells its
// team at theTeam.
func newShop(t *testing.T) *shop {
	t.Helper()
	s := &shop{t: t, now: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC), senders: map[string]map[string]any{theSender: aSender()},
		decided: map[string]bool{}, notices: map[string]map[string]any{}, log: &bytes.Buffer{}}
	s.stores, s.teams = []map[string]any{openSettings()}, []map[string]any{aTeam()}
	s.mail = &postman{shop: s, receipts: map[string]*receiptKept{}}
	s.p = &Provider{engine: s, mail: s.mail, now: func() time.Time { return s.now },
		logger: slog.New(slog.NewJSONHandler(s.log, nil))}
	// Whatever a test does, no line names a person, a company or an address.
	t.Cleanup(func() {
		for _, told := range []string{"ada", "example co", "@"} {
			if strings.Contains(strings.ToLower(s.log.String()), told) {
				t.Errorf("a line of the log holds %q:\n%s", told, s.log)
			}
		}
	})
	return s
}

// another adds a second store, of another organization with a sender of its
// own, which tells its team too.
func (s *shop) another() {
	settings := openSettings()
	settings["id"], settings["storeId"], settings["siteId"] = settingsConcept+":store-two", "store-two", "site-2"
	settings["ownerUserId"], settings["accountId"] = "v1:identity:user:owner-2", "v1:accounts:account:client-b"
	s.stores = append(s.stores, settings)
	s.teams = append(s.teams, map[string]any{"id": teamConcept + ":store-two", "storeId": "store-two", "ownerUserId": settings["ownerUserId"],
		"accountId": settings["accountId"], "email": "second-team@example.test", "senderId": "sender-2"})
	s.senders["sender-2"] = map[string]any{"id": "v1:campaigns:senderIdentity:sender-2", "accountId": "v1:accounts:account:client-b", "address": "second@example.test"}
}

// applies adds an application to a store, now.
func (s *shop) applies(store, id string) {
	app := map[string]any{"id": applicationConcept + ":" + id, "storeId": store, "companyName": "Example Co", "applicantName": "Ada Example",
		"applicantEmail": "ada@example.test", "submittedAt": stamp(s.now)}
	for _, settings := range s.stores {
		if settings["storeId"] == store {
			app["ownerUserId"], app["accountId"], app["siteId"] = settings["ownerUserId"], settings["accountId"], settings["siteId"]
		}
	}
	s.apps = append(s.apps, app)
	s.now = s.now.Add(time.Second)
}

// cursorIn is the cursor a context carries. The engine exports no reader of
// it, so the context's own description is where it shows.
var cursorIn = regexp.MustCompile(`inboundCursorKey, ([^)]*)\)`)

func (s *shop) Execute(ctx context.Context, stmt string) (*memql.ExecuteResult, error) {
	s.calls = append(s.calls, recordedCall{stmt, ctx})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.fail != nil {
		if err := s.fail(stmt); err != nil {
			return nil, err
		}
	}
	node, err := parser.ParseExpression(stmt)
	if err != nil {
		s.t.Fatalf("the runtime parser refused %q: %v", stmt, err)
	}
	call := node.(*parser.FunctionCallExpr)
	arg := func(name string) string { v, _ := call.Args[name].(string); return v }
	args := func(name string) []string {
		var out []string
		for _, v := range call.Args[name].([]any) {
			out = append(out, v.(string))
		}
		if len(out) > 50 {
			s.t.Errorf("%s asks for %d at once", call.Name, len(out))
		}
		return out
	}
	var rows []map[string]any
	page := 50
	switch call.Name {
	case "wholesaleTeams":
		rows = s.teams
	case "senderIdentityById":
		if row := s.senders[arg("senderIdentityId")]; row != nil {
			rows = []map[string]any{row}
		}
	case "applicationsToAnnounce":
		for _, app := range s.apps {
			if app["storeId"] == arg("storeId") {
				// Who applied is not in the list, only in the read by id.
				row := maps.Clone(app)
				delete(row, "applicantName")
				delete(row, "applicantEmail")
				rows = append(rows, row)
			}
		}
		slices.Reverse(rows)
	case "applicationsToAnnounceByIds":
		for _, app := range s.apps {
			if slices.Contains(args("applicationIds"), app["id"].(string)) {
				rows = append(rows, app)
			}
		}
	case "applicationDecisionsByIds":
		for _, id := range args("decisionIds") {
			for app := range s.decided {
				if id == decisions.Concept+":"+decisions.Key(app, 0) {
					rows = append(rows, map[string]any{"id": id, "applicationId": app})
				}
			}
		}
	case "applicationNoticesByIds":
		for _, notice := range s.notices {
			if slices.Contains(args("noticeIds"), notice["id"].(string)) {
				rows = append(rows, notice)
			}
		}
	case "applicationNoticesDue":
		for _, notice := range s.notices {
			if notice["storeId"] == arg("storeId") && slices.Contains(args("statuses"), notice["status"].(string)) && notice["nextLookAt"].(string) <= arg("dueBefore") {
				rows = append(rows, notice)
			}
		}
		slices.SortFunc(rows, func(a, b map[string]any) int {
			return strings.Compare(a["nextLookAt"].(string), b["nextLookAt"].(string))
		})
		rows = rows[:min(len(rows), page)]
	case "recordApplicationNotice":
		id := arg("noticeId")
		if !memql.HasRowVersionFence(ctx, noticeConcept, id) {
			s.t.Errorf("%s was written with no fence on what the pass read", id)
		}
		// A write names the fields it changes; the row keeps the others.
		row := s.notices[arg("applicationId")]
		if row == nil {
			row = map[string]any{"id": noticeConcept + ":" + id}
			s.notices[arg("applicationId")] = row
		}
		maps.Copy(row, call.Args)
		delete(row, "noticeId")
		s.writes++
		row["createdAt"] = stamp(s.now.Add(time.Duration(s.writes)))
		return memql.NewResultWithOutput([]any{}), nil
	default:
		s.t.Fatalf("the pass ran %q", stmt)
	}
	from := 0
	if found := cursorIn.FindAllStringSubmatch(fmt.Sprint(ctx), -1); len(found) > 0 {
		from, _ = strconv.Atoi(found[len(found)-1][1])
	}
	to := min(len(rows), from+page)
	out := make([]any, 0, page)
	for _, row := range rows[from:to] {
		out = append(out, maps.Clone(row))
	}
	result := memql.NewResultWithOutput(out)
	if to < len(rows) {
		result.SetCursor(strconv.Itoa(to))
	}
	return result, nil
}

// asTheSchedule is the context a scheduled automation runs a builtin under.
func asTheSchedule() context.Context {
	return auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(context.Background(), "wholesale-notices-schedule"))
}

// pass runs one pass, as the schedule does, and answers what it counted.
func (s *shop) pass() map[string]any {
	s.t.Helper()
	kind, counted := receiptOf(s.t)(s.p.notifyTeam(asTheSchedule(), nil, 0))
	if kind != "wholesale:notices:told" {
		s.t.Fatalf("the pass answered %s", kind)
	}
	return counted
}

// passes runs the passes of a while, one a minute, the first a minute from
// now.
func (s *shop) passes(while time.Duration) {
	s.t.Helper()
	for end := s.now.Add(while); s.now.Before(end); {
		s.now = s.now.Add(time.Minute)
		s.pass()
	}
}

// stands fails unless an application's notice has this status and reason.
func (s *shop) stands(id, status, reason string) map[string]any {
	s.t.Helper()
	row := s.notices[id]
	if row == nil {
		s.t.Fatalf("%s has no notice, want %s %q", id, status, reason)
	}
	if row["status"] != status || row["reason"] != reason {
		s.t.Fatalf("the notice of %s is %v %q, want %s %q", id, row["status"], row["reason"], status, reason)
	}
	return row
}

// postman is the email app as the pass reaches it: a hand-over keeps a
// receipt, one that Azure took or may have taken is never posted again, and
// what became of it is answered from the receipt.
type postman struct {
	shop     *shop
	answer   func(msg email.Message) error // what Azure answers a post; nil: it takes it
	posts    []posting                     // every post, taken or not
	receipts map[string]*receiptKept       // by account and intent
	asked    int                           // how often a receipt was read
	unread   string                        // what of a receipt cannot be read; "": all can
}

type posting struct {
	at  time.Time
	msg email.Message
	as  email.SendAs
}

type receiptKept struct {
	msg        email.Message // as posted
	outcome    email.Outcome
	at         time.Time
	report     string
	reportedAt time.Time
}

func (m *postman) receipt(what string, msg email.Message, as email.SendAs) (*receiptKept, error) {
	m.asked++
	if m.unread == what {
		return &receiptKept{}, errors.New("the receipt could not be read")
	}
	if kept := m.receipts[as.AccountID+" "+msg.IntentID]; kept != nil {
		return kept, nil
	}
	return &receiptKept{}, nil
}

func (m *postman) Send(_ context.Context, msg email.Message, as email.SendAs) error {
	key := as.AccountID + " " + msg.IntentID
	if kept := m.receipts[key]; kept != nil && kept.outcome != email.OutcomeNotAccepted {
		if kept.outcome == email.OutcomeAccepted && kept.msg.To == msg.To && kept.msg.TextBody == msg.TextBody {
			return nil
		}
		return inDoubt // that it went, or that another email went under it
	}
	var err error
	if m.answer != nil {
		err = m.answer(msg)
	}
	if errors.Is(err, email.ErrNotConfigured) {
		return err // refused before any receipt
	}
	m.posts = append(m.posts, posting{m.shop.now, msg, as})
	kept := &receiptKept{msg: msg, at: m.shop.now}
	switch {
	case err == nil:
		kept.outcome = email.OutcomeAccepted
	case email.IsNotAccepted(err):
		kept.outcome = email.OutcomeNotAccepted
	}
	m.receipts[key] = kept
	return err
}

func (m *postman) DeliveryOutcome(_ context.Context, msg email.Message, as email.SendAs) (email.Outcome, error) {
	kept, err := m.receipt("outcome", msg, as)
	return kept.outcome, err
}

func (m *postman) AcceptedAt(_ context.Context, msg email.Message, as email.SendAs) (time.Time, error) {
	kept, err := m.receipt("time", msg, as)
	return kept.at, err
}

func (m *postman) DeliveryStatus(_ context.Context, msg email.Message, as email.SendAs) (string, time.Time, error) {
	kept, err := m.receipt("report", msg, as)
	return kept.report, kept.reportedAt, err
}

// of are the posts of one application's notice.
func (m *postman) of(id string) []posting {
	var out []posting
	for _, post := range m.posts {
		if post.msg.IntentID == "wholesale-notice:received:"+id {
			out = append(out, post)
		}
	}
	return out
}

// kept is the receipt of one application's notice.
func (m *postman) kept(id string) *receiptKept {
	m.shop.t.Helper()
	kept := m.receipts["self wholesale-notice:received:"+id]
	if kept == nil {
		m.shop.t.Fatalf("%s's notice was never handed over", id)
	}
	return kept
}

// told are the applications whose notice was posted, in order.
func (m *postman) told() []string {
	out := []string{}
	for _, post := range m.posts {
		out = append(out, strings.TrimPrefix(post.msg.IntentID, "wholesale-notice:received:"))
	}
	return out
}

// What the email app answers a hand-over, as its senders classify it.
var (
	unconnected = &email.SendError{Permanent: true, NotAccepted: true, Detail: "no connection", Cause: email.ErrNotConfigured}
	unreachable = &email.SendError{NotAccepted: true, Unreached: true, Detail: "Azure could not be reached"}
	refusedMail = &email.SendError{StatusCode: 400, Permanent: true, NotAccepted: true, Detail: "ada@example.test is refused"}
	inDoubt     = &email.SendError{Permanent: true, Detail: "Azure has not confirmed"}
)

func throttledFor(wait time.Duration) error {
	return &email.SendError{StatusCode: 429, Throttled: true, RetryAfter: wait, NotAccepted: true}
}

// ---------------------------------------------------------------------------
// One notice for each application
// ---------------------------------------------------------------------------

// The team is told once of each application, the first that came first: one
// plain email to its address, from its sender and in the store's account. The
// row says what became of it and holds nothing a person typed.
func TestATeamIsToldOnceOfEachApplication(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.applies(theStore, "app-2")
	if counted := s.pass(); !reflect.DeepEqual(counted, map[string]any{"sent": 2.0, "failed": 0.0}) {
		t.Errorf("the pass counted %v", counted)
	}
	if told := s.mail.told(); !slices.Equal(told, []string{"app-1", "app-2"}) {
		t.Fatalf("told of %v, want app-1, then app-2", told)
	}
	subject, text := receivedNotice(s.apps[0])
	if want := (posting{s.now, email.Message{IntentID: "wholesale-notice:received:app-1", RetriesUnreached: true, To: theTeam, Subject: subject, TextBody: text},
		email.SendAs{AccountID: "self", Address: "notices@example.test"}}); !reflect.DeepEqual(s.mail.posts[0], want) {
		t.Errorf("posted\n%+v\nwant\n%+v", s.mail.posts[0], want)
	}
	row := maps.Clone(s.stands("app-1", "sent", ""))
	delete(row, "createdAt")
	if want := map[string]any{"id": noticeConcept + ":app-1-received", "ownerUserId": theOwner, "accountId": theAccount, "siteId": theSite,
		"storeId": theStore, "applicationId": "app-1", "appliedAt": s.apps[0]["submittedAt"], "status": "sent", "reason": "",
		"statusAt": stamp(s.now), "sentAt": stamp(s.now), "nextLookAt": stamp(s.now.Add(2 * time.Minute))}; !reflect.DeepEqual(row, want) {
		t.Errorf("the row is\n%v\nwant\n%v", row, want)
	}
	s.passes(3 * time.Hour)
	if len(s.mail.posts) != 2 {
		t.Errorf("told %d times of two applications", len(s.mail.posts))
	}
}

// The first pass after an address is set covers the applications that were
// already waiting, the oldest first and ten a pass, so a crowd of them does
// not use up what the instance may send. One the store's people decided on
// needs no notice, and has a row that says so.
func TestApplicationsThatWereWaitingAreToldOfToo(t *testing.T) {
	s := newShop(t)
	var undecided []string
	for i := range 130 {
		id := fmt.Sprintf("app-%03d", i)
		s.applies(theStore, id)
		if i%7 == 3 {
			s.decided[id] = true
		} else {
			undecided = append(undecided, id)
		}
	}
	for before := -1; before < len(s.mail.posts); {
		before = len(s.mail.posts)
		s.now = s.now.Add(time.Minute)
		s.pass()
		if sent := len(s.mail.posts) - before; sent > 10 {
			t.Fatalf("one pass sent %d emails", sent)
		}
	}
	if told := s.mail.told(); !slices.Equal(told, undecided) {
		t.Fatalf("told of %v,\nwant %v", told, undecided)
	}
	for _, app := range s.apps {
		if id := bareID(app["id"].(string)); s.decided[id] {
			s.stands(id, "notNeeded", "")
		}
	}
	if len(s.notices) != 130 {
		t.Errorf("%d of 130 applications have a row", len(s.notices))
	}
	// Once every application on the newest page has its row, nothing older is
	// read again.
	s.calls = nil
	s.pass()
	pages := 0
	for _, c := range s.calls {
		if strings.HasPrefix(c.stmt, "query applicationsToAnnounce(") {
			pages++
		}
	}
	if pages != 1 {
		t.Errorf("a pass with nothing new read %d pages of applications", pages)
	}
}

// Without an address nobody is told and no row is written. Cleared, it stops
// the notices that were held back too, while what became of an email already
// out is still asked. Set again, it tells of everything that waited.
func TestWithoutAnAddressNobodyIsTold(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.pass()
	s.mail.answer = func(email.Message) error { return unreachable }
	s.applies(theStore, "app-2")
	s.pass()
	s.stands("app-2", "held", "unavailable")
	s.mail.answer = nil

	s.teams[0]["email"], s.teams[0]["senderId"] = "", ""
	s.applies(theStore, "app-3")
	first := s.mail.kept("app-1")
	first.report, first.reportedAt = "delivered", s.now
	posts := len(s.mail.posts)
	s.passes(2 * time.Hour)
	if len(s.mail.posts) != posts || s.notices["app-3"] != nil {
		t.Fatalf("with no address %d emails went and app-3 has the row %v", len(s.mail.posts)-posts, s.notices["app-3"])
	}
	s.stands("app-1", "delivered", "")
	s.stands("app-2", "held", "unavailable")

	s.teams[0]["email"], s.teams[0]["senderId"] = theTeam, theSender
	s.passes(time.Minute)
	if told := s.mail.told()[posts:]; !slices.Equal(told, []string{"app-2", "app-3"}) {
		t.Fatalf("with the address back, told of %v", told)
	}
}

// A team tied to no account is not told: there is no organization to send its
// notice for.
func TestATeamWithNoAccountIsNotTold(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.teams[0]["accountId"] = ""
	s.pass()
	if len(s.mail.posts) != 0 || len(s.notices) != 0 {
		t.Fatalf("%d emails and %d rows for a store with no account", len(s.mail.posts), len(s.notices))
	}
}

// An application decided while its notice was held back needs none any more,
// and one whose application is gone has nobody to tell of.
func TestAHeldNoticeOfADecidedApplicationIsDropped(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.applies(theStore, "app-2")
	s.mail.answer = func(email.Message) error { return unreachable }
	s.pass()
	s.passes(time.Minute)
	s.stands("app-1", "held", "unavailable")
	s.stands("app-2", "held", "unavailable")
	s.mail.answer = nil
	s.decided["app-1"] = true
	s.apps = s.apps[:1]
	posts := len(s.mail.posts)
	s.passes(10 * time.Minute)
	s.stands("app-1", "notNeeded", "")
	s.stands("app-2", "notNeeded", "")
	if len(s.mail.posts) != posts {
		t.Errorf("%d emails went", len(s.mail.posts)-posts)
	}
}

// ---------------------------------------------------------------------------
// What a notice becomes, and what it means for the next
// ---------------------------------------------------------------------------

// An email Azure provably did not take is held and tried again. One that may
// have gone is not. What stops one notice for a reason the others share stops
// those too: the store's own sender or address, the store; the connection,
// Azure or its limits, the pass.
func TestWhatAHandOverMakesOfANotice(t *testing.T) {
	for _, c := range []struct {
		name           string
		answer         error
		status, reason string
		next           time.Duration
		told           []string // the other applications told of in the same pass
	}{
		{"taken", nil, "sent", "", 2 * time.Minute, []string{"app-2", "app-other"}},
		{"no connection stored", unconnected, "held", "connection", 2 * time.Minute, nil},
		{"Azure asks for a wait", throttledFor(17 * time.Minute), "held", "busy", 17 * time.Minute, nil},
		{"Azure is busy and names no wait", throttledFor(0), "held", "busy", 2 * time.Minute, nil},
		{"Azure is not reached", unreachable, "held", "unavailable", 2 * time.Minute, nil},
		{"Azure refuses the email", refusedMail, "held", "refused", 2 * time.Minute, []string{"app-other"}},
		{"nobody knows", inDoubt, "unknown", "", 2 * time.Minute, nil},
		{"an error nobody classified", errors.New("the line went dead"), "unknown", "", 2 * time.Minute, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newShop(t)
			s.another()
			s.applies(theStore, "app-1")
			s.applies(theStore, "app-2")
			s.applies("store-two", "app-other")
			s.mail.answer = func(msg email.Message) error {
				if strings.HasSuffix(msg.IntentID, ":app-1") {
					return c.answer
				}
				return nil
			}
			s.pass()
			row := s.stands("app-1", c.status, c.reason)
			if row["statusAt"] != stamp(s.now) || row["nextLookAt"] != stamp(s.now.Add(c.next)) {
				t.Errorf("since %v and looked at again %v, want %s and %s later", row["statusAt"], row["nextLookAt"], stamp(s.now), c.next)
			}
			if _, sent := row["sentAt"]; sent != (c.answer == nil) {
				t.Errorf("sentAt is %v", row["sentAt"])
			}
			told := slices.DeleteFunc(s.mail.told(), func(id string) bool { return id == "app-1" })
			if !slices.Equal(told, append([]string{}, c.told...)) {
				t.Errorf("the pass went on to tell of %v, want %v", told, c.told)
			}
			// Both stores' other applications are told of by later passes.
			s.mail.answer = nil
			s.passes(2 * time.Hour)
			if len(s.mail.of("app-2")) != 1 || len(s.mail.of("app-other")) != 1 {
				t.Errorf("in the end told of %v", s.mail.told())
			}
		})
	}
}

// A sender that is gone, turned off or another organization's holds back its
// store's notices, sends nothing, and is no other store's trouble. They go
// out once it is one again.
func TestASenderThatMayNotSendHoldsItsStoreAlone(t *testing.T) {
	for name, sender := range map[string]map[string]any{
		"gone":                   nil,
		"turned off":             {"accountId": theAccount, "address": "notices@example.test", "status": "disabled"},
		"another organization's": {"accountId": "v1:accounts:account:client-b", "address": "notices@example.test"},
	} {
		s := newShop(t)
		s.another()
		s.applies(theStore, "app-1")
		s.applies("store-two", "app-other")
		s.senders[theSender] = sender
		s.pass()
		s.stands("app-1", "held", "sender")
		if told := s.mail.told(); !slices.Equal(told, []string{"app-other"}) {
			t.Errorf("%s: told of %v", name, told)
		}
		s.senders[theSender] = aSender()
		s.passes(2 * time.Minute)
		s.stands("app-1", "sent", "")
	}
}

// While Azure cannot be reached a held notice is tried again, soon at first
// and then once an hour, and goes out once when Azure is back: to the address
// the settings hold by then.
func TestAHeldNoticeGoesOutOnceWhenAzureIsBack(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.mail.answer = func(email.Message) error { return unreachable }
	s.pass()
	start := s.now
	s.passes(4 * time.Hour)
	var after []int
	for _, post := range s.mail.of("app-1") {
		after = append(after, int(post.at.Sub(start).Minutes()))
	}
	if want := []int{0, 2, 4, 8, 16, 32, 64, 124, 184}; !slices.Equal(after, want) {
		t.Errorf("tried after %v minutes, want %v", after, want)
	}
	s.mail.answer = func(email.Message) error { return throttledFor(time.Minute) }
	s.passes(time.Hour)
	if held := s.stands("app-1", "held", "busy"); held["statusAt"] != stamp(start) {
		t.Errorf("held since %v, want %s", held["statusAt"], stamp(start))
	}

	s.mail.answer = nil
	s.teams[0]["email"] = "new-team@example.test"
	tried := len(s.mail.posts)
	s.passes(3 * time.Hour)
	if len(s.mail.posts) != tried+1 {
		t.Fatalf("with Azure back, %d emails went", len(s.mail.posts)-tried)
	}
	if last := s.mail.posts[tried]; last.msg.To != "new-team@example.test" || !last.msg.Revised {
		t.Errorf("the email went to %s, revised %v", last.msg.To, last.msg.Revised)
	}
	if first := s.mail.posts[0].msg; first.Revised {
		t.Error("the first hand-over said it was a revised one")
	}
}

// A notice in doubt is asked about and never handed over again. It becomes
// sent when the receipt says Azure took it, at the time it says; it goes out
// again when the receipt says Azure did not.
func TestANoticeInDoubtIsSettledFromItsReceipt(t *testing.T) {
	inDoubtAt := func(t *testing.T) *shop {
		s := newShop(t)
		s.applies(theStore, "app-1")
		s.mail.answer = func(email.Message) error { return inDoubt }
		s.pass()
		s.stands("app-1", "unknown", "")
		s.mail.answer = nil
		return s
	}
	s := inDoubtAt(t)
	posted := s.now
	s.passes(5 * time.Minute)
	s.stands("app-1", "unknown", "")
	s.mail.kept("app-1").outcome = email.OutcomeAccepted
	s.passes(10 * time.Minute)
	if row := s.stands("app-1", "sent", ""); row["sentAt"] != stamp(posted) {
		t.Errorf("sent at %v, want when Azure took it, %s", row["sentAt"], stamp(posted))
	}
	if len(s.mail.posts) != 1 {
		t.Errorf("posted %d times", len(s.mail.posts))
	}

	s = inDoubtAt(t)
	s.mail.kept("app-1").outcome = email.OutcomeNotAccepted
	s.passes(5 * time.Minute)
	s.stands("app-1", "sent", "")
	if posts := s.mail.of("app-1"); len(posts) != 2 || !posts[1].msg.Revised {
		t.Errorf("posted %+v, want a second, revised", posts)
	}
}

// Nobody knowing for a day whether Azure took a notice leaves it to a person:
// it is not asked about again, not sent again, and a line says which
// application it was.
func TestANoticeInDoubtForADayIsLeftToAPerson(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.mail.answer = func(email.Message) error { return inDoubt }
	s.pass()
	s.passes(24 * time.Hour)
	s.stands("app-1", "unknown", "")
	s.log.Reset()
	s.passes(2 * time.Hour)
	s.stands("app-1", "unconfirmed", "")
	if lines := s.log.String(); strings.Count(lines, "\n") != 1 || !strings.Contains(lines, NoticeNotSentLine) ||
		!strings.Contains(lines, `"level":"WARN"`) || !strings.Contains(lines, `"applicationId":"app-1"`) || !strings.Contains(lines, `"storeId":"`+theStore+`"`) || !strings.Contains(lines, `"status":"unconfirmed"`) {
		t.Errorf("the log holds %s", lines)
	}
	asked := s.mail.asked
	s.passes(3 * time.Hour)
	if s.mail.asked != asked || len(s.mail.posts) != 1 {
		t.Errorf("asked %d times more and posted %d times", s.mail.asked-asked, len(s.mail.posts))
	}
}

// The delivery report ends a notice: arrived, or not and why, at the report's
// own time. One that did not arrive leaves a line for a person.
func TestADeliveryReportEndsANotice(t *testing.T) {
	for report, want := range map[string][2]string{
		"delivered": {"delivered", ""}, "expanded": {"delivered", ""},
		"bounced": {"undelivered", "bounced"}, "suppressed": {"undelivered", "suppressed"}, "quarantined": {"undelivered", "quarantined"},
		"filtered-spam": {"undelivered", "filtered-spam"}, "failed": {"undelivered", "failed"},
	} {
		s := newShop(t)
		s.applies(theStore, "app-1")
		s.pass()
		reported := s.now.Add(90 * time.Second)
		kept := s.mail.kept("app-1")
		kept.report, kept.reportedAt = report, reported
		s.passes(5 * time.Minute)
		if row := s.stands("app-1", want[0], want[1]); row["statusAt"] != stamp(reported) {
			t.Errorf("%s: since %v, want the report's time %s", report, row["statusAt"], stamp(reported))
		}
		if warned := strings.Contains(s.log.String(), NoticeNotSentLine); warned != (want[0] == "undelivered") {
			t.Errorf("%s: the log holds %s", report, s.log)
		}
		asked := s.mail.asked
		s.passes(3 * time.Hour)
		if s.mail.asked != asked || len(s.mail.posts) != 1 {
			t.Errorf("%s: asked %d times more and posted %d times", report, s.mail.asked-asked, len(s.mail.posts))
		}
	}
}

// A notice Azure took and no report came for is closed after two days. An
// instance that receives no reports has every notice end so, and no line is
// left for it.
func TestANoticeWithNoReportIsClosedAfterTwoDays(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.pass()
	s.passes(47 * time.Hour)
	s.stands("app-1", "sent", "")
	s.passes(2 * time.Hour)
	s.stands("app-1", "unreported", "")
	if s.log.Len() != 0 {
		t.Errorf("the log holds %s", s.log)
	}
}

// An email Azure took and then could not process went nowhere, and is sent
// again: soon at first, and once an hour in the end if Azure never can.
func TestANoticeAzureCouldNotProcessIsSentAgain(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.pass()
	s.mail.kept("app-1").outcome = email.OutcomeNotAccepted
	s.passes(5 * time.Minute)
	s.stands("app-1", "sent", "")
	if posts := s.mail.of("app-1"); len(posts) != 2 {
		t.Errorf("posted %d times", len(posts))
	}
	for range 24 * 60 {
		s.mail.kept("app-1").outcome = email.OutcomeNotAccepted
		s.passes(time.Minute)
	}
	if posts := s.mail.of("app-1"); len(posts) < 24 || len(posts) > 36 {
		t.Errorf("posted %d times in a day", len(posts))
	}
}

// A notice held back by something that does not pass by itself leaves one line
// for a person, not one for each try. A wait Azure asked for and an outage
// leave none.
func TestAHeldNoticeThatNeedsAPersonLeavesOneLine(t *testing.T) {
	for _, c := range []struct {
		reason string
		answer error
		lines  int
	}{{"connection", unconnected, 1}, {"refused", refusedMail, 1}, {"sender", nil, 1}, {"busy", throttledFor(0), 0}, {"unavailable", unreachable, 0}} {
		s := newShop(t)
		s.applies(theStore, "app-1")
		s.mail.answer = func(email.Message) error { return c.answer }
		if c.reason == "sender" {
			s.senders[theSender] = nil
		}
		s.passes(5 * time.Hour)
		s.stands("app-1", "held", c.reason)
		if lines := s.log.String(); strings.Count(lines, "\n") != c.lines || strings.Count(lines, NoticeNotSentLine) != c.lines ||
			c.lines == 1 && !strings.Contains(lines, `"reason":"`+c.reason+`"`) {
			t.Errorf("%s: the log holds %s", c.reason, lines)
		}
	}
}

// ---------------------------------------------------------------------------
// When something breaks
// ---------------------------------------------------------------------------

// A node that stops between Azure's yes and the row sends nothing twice: the
// next pass hands the notice over again, and its receipt says it went. Until
// then nothing newer of the store is told of, so no application is passed
// over.
func TestAStopBetweenAzuresYesAndTheRowSendsNothingTwice(t *testing.T) {
	s := newShop(t)
	s.another()
	s.applies(theStore, "app-1")
	s.applies(theStore, "app-2")
	s.applies("store-two", "app-other")
	s.fail = func(stmt string) error {
		if strings.HasPrefix(stmt, "mutation ") && strings.Contains(stmt, "app-1") {
			return errors.New("the connection went away")
		}
		return nil
	}
	taken := s.now
	if counted := s.pass(); !reflect.DeepEqual(counted, map[string]any{"sent": 1.0, "failed": 1.0}) {
		t.Errorf("the pass counted %v", counted)
	}
	if told := s.mail.told(); !slices.Equal(told, []string{"app-1", "app-other"}) || s.notices["app-1"] != nil {
		t.Fatalf("told of %v with the row %v", told, s.notices["app-1"])
	}
	s.fail = nil
	s.passes(time.Minute)
	if row := s.stands("app-1", "sent", ""); row["sentAt"] != stamp(taken) {
		t.Errorf("sent at %v, want when Azure took it, %s", row["sentAt"], stamp(taken))
	}
	if told := s.mail.told(); !slices.Equal(told, []string{"app-1", "app-other", "app-2"}) {
		t.Errorf("posted %v", told)
	}
}

// The same stop, and another address in the settings by the next pass: the
// email that went is not sent again to the new one.
func TestAStopAndANewAddressSendNothingTwice(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.fail = func(stmt string) error {
		if strings.HasPrefix(stmt, "mutation ") {
			return errors.New("the connection went away")
		}
		return nil
	}
	taken := s.now
	s.pass()
	s.fail = nil
	s.teams[0]["email"] = "new-team@example.test"
	s.passes(time.Hour)
	if row := s.stands("app-1", "sent", ""); row["sentAt"] != stamp(taken) {
		t.Errorf("sent at %v, want when Azure took it, %s", row["sentAt"], stamp(taken))
	}
	if len(s.mail.posts) != 1 {
		t.Errorf("posted %d times", len(s.mail.posts))
	}
}

// A store whose rows cannot be read is counted and left to the next pass, and
// the other store's team is told all the same.
func TestOneStoresTroubleDoesNotHoldUpAnother(t *testing.T) {
	for _, broken := range []string{"query senderIdentityById(senderIdentityId: \"sender-1\"", "query applicationsToAnnounce(storeId: \"" + theStore + "\"",
		"query applicationNoticesDue(", "query applicationNoticesByIds(noticeIds: [\"" + noticeConcept + ":app-1-"} {
		s := newShop(t)
		s.another()
		s.applies(theStore, "app-1")
		s.applies("store-two", "app-other")
		s.fail = func(stmt string) error {
			if strings.HasPrefix(stmt, broken) && !strings.Contains(stmt, "store-two") {
				return errors.New("the read timed out")
			}
			return nil
		}
		if counted := s.pass(); counted["sent"] != 1.0 || counted["failed"] == 0.0 {
			t.Errorf("%s: the pass counted %v", broken, counted)
		}
		if told := s.mail.told(); !slices.Equal(told, []string{"app-other"}) {
			t.Errorf("%s: told of %v", broken, told)
		}
		if !strings.Contains(s.log.String(), `"level":"WARN"`) || !strings.Contains(s.log.String(), theStore) {
			t.Errorf("%s: the log holds %s", broken, s.log)
		}
		s.fail = nil
		s.passes(time.Minute)
		s.stands("app-1", "sent", "")
	}
}

// A receipt that cannot be read leaves its notice as it is, for the next pass,
// and the others are still asked about.
func TestAReceiptThatCannotBeReadIsAskedAgain(t *testing.T) {
	for _, unread := range []string{"report", "outcome"} {
		s := newShop(t)
		s.applies(theStore, "app-1")
		s.applies(theStore, "app-2")
		s.pass()
		s.mail.unread = unread
		s.now = s.now.Add(2 * time.Minute)
		if counted := s.pass(); counted["failed"] != 2.0 {
			t.Errorf("%s: the pass counted %v", unread, counted)
		}
		s.stands("app-1", "sent", "")
		if lines := s.log.String(); strings.Count(lines, "\n") != 1 || !strings.Contains(lines, NoticesWaitLine) {
			t.Errorf("%s: the log holds %s", unread, lines)
		}
		s.mail.unread = ""
		s.mail.kept("app-1").report = "delivered"
		s.passes(time.Minute)
		if row := s.stands("app-1", "delivered", ""); row["statusAt"] != stamp(s.now) {
			t.Errorf("a report with no time of its own is of %v, want now", row["statusAt"])
		}
	}
}

// While Azure cannot be reached, what became of the emails already out is
// still recorded, for every store.
func TestAnOutageStopsNoSettling(t *testing.T) {
	s := newShop(t)
	s.another()
	s.applies("store-two", "app-other")
	s.pass()
	s.applies(theStore, "app-1")
	s.mail.answer = func(email.Message) error { return unreachable }
	s.mail.receipts["client-b wholesale-notice:received:app-other"].report = "delivered"
	s.passes(3 * time.Minute)
	s.stands("app-1", "held", "unavailable")
	s.stands("app-other", "delivered", "")
}

// Two passes can run at once when the schedule's lease moves. The one whose
// write finds the row changed leaves it to the other, and goes on.
func TestANoticeAnotherPassRecordedIsLeftToIt(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.applies(theStore, "app-2")
	s.fail = func(stmt string) error {
		if strings.HasPrefix(stmt, "mutation ") && strings.Contains(stmt, "app-1") {
			return fmt.Errorf("write: %w", memql.ErrRowVersionChanged)
		}
		return nil
	}
	if counted := s.pass(); counted["failed"] != 0.0 {
		t.Errorf("the pass counted %v", counted)
	}
	s.stands("app-2", "sent", "")
}

// A pass that is ended keeps what it learned of the email that was out, and
// starts no other.
func TestAPassThatIsEndedKeepsWhatItLearned(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.applies(theStore, "app-2")
	ctx, end := context.WithCancel(asTheSchedule())
	s.mail.answer = func(email.Message) error { end(); return nil }
	if _, err := s.p.notifyTeam(ctx, nil, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("an ended pass answered %v", err)
	}
	s.stands("app-1", "sent", "")
	if told := s.mail.told(); !slices.Equal(told, []string{"app-1"}) {
		t.Errorf("told of %v", told)
	}
}

// ---------------------------------------------------------------------------
// Who runs the pass, and as whom
// ---------------------------------------------------------------------------

// Only the schedule runs the pass. Everybody else is refused before anything
// is read, an owner and trusted code acting for a person among them.
func TestOnlyTheScheduleTellsATeam(t *testing.T) {
	person := &auth.AccessContext{UserId: theOwner, Role: auth.RoleOwner}
	for name, ctx := range map[string]context.Context{
		"nobody":                      context.Background(),
		"the owner":                   auth.ContextWithAccess(context.Background(), person),
		"trusted code for the owner":  auth.ContextWithInternalOrigin(auth.ContextWithAccess(context.Background(), person)),
		"internal with no actor":      auth.ContextWithInternalOrigin(context.Background()),
		"a system actor from outside": auth.ContextWithSystemActor(context.Background(), "wholesale-notices-schedule"),
	} {
		s := newShop(t)
		s.applies(theStore, "app-1")
		if _, err := s.p.notifyTeam(ctx, nil, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v, want a capability not held", name, err)
		}
		if len(s.calls) != 0 || len(s.mail.posts) != 0 {
			t.Errorf("%s: ran %d statements and sent %d emails", name, len(s.calls), len(s.mail.posts))
		}
	}
}

// The pass reads and writes as the instance, so it goes on whoever owns the
// store's organization: every read fresh, every write under the app's permit,
// all of it bounded in time.
func TestThePassActsAsTheInstance(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.pass()
	if len(s.calls) == 0 {
		t.Fatal("the pass ran nothing")
	}
	for _, c := range s.calls {
		ac, ok := auth.AccessFromContext(c.ctx)
		if !ok || ac.UserId != "system:wholesale:notices" || !ac.Synthetic {
			t.Errorf("%s ran as %+v", c.stmt, ac)
		}
		if at, bounded := c.ctx.Deadline(); !bounded || time.Until(at) > 5*time.Minute {
			t.Errorf("%s may run until %v (%v)", c.stmt, at, bounded)
		}
		if strings.HasPrefix(c.stmt, "query ") {
			if !memql.FreshReadFromContext(c.ctx) {
				t.Errorf("%s was not read fresh", c.stmt)
			}
			continue
		}
		if got, _ := c.ctx.Value(permitKey{}).(permit); !auth.OriginFromContext(c.ctx).IsInternal() ||
			got != (permit{mutation: "recordApplicationNotice", concept: noticeConcept, id: "app-1-received"}) {
			t.Errorf("written under the permit %+v", got)
		}
	}
}

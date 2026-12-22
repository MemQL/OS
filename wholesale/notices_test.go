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

// another adds a store of another organization, with a sender of its own, which
// tells its team too. It counts as the one that had the last turn, so the first
// pass begins with the first store, not where chance says.
func (s *shop) another(store string) {
	s.p.lastTurn = store
	settings := openSettings()
	settings["id"], settings["storeId"], settings["siteId"] = settingsConcept+":"+store, store, "site-of-"+store
	settings["ownerUserId"], settings["accountId"] = "v1:identity:user:owner-of-"+store, "v1:accounts:account:client-of-"+store
	s.stores = append(s.stores, settings)
	s.teams = append(s.teams, map[string]any{"id": teamConcept + ":" + store, "storeId": store, "ownerUserId": settings["ownerUserId"],
		"accountId": settings["accountId"], "email": "team-of-" + store + "@example.test", "senderId": "sender-of-" + store})
	s.senders["sender-of-"+store] = map[string]any{"id": "v1:campaigns:senderIdentity:sender-of-" + store, "accountId": settings["accountId"],
		"address": store + "@example.test"}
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
	by := func(field string, way int) {
		slices.SortStableFunc(rows, func(a, b map[string]any) int { return way * strings.Compare(a[field].(string), b[field].(string)) })
	}
	switch call.Name {
	case "wholesaleTeams":
		rows = slices.Clone(s.teams)
		by("storeId", 1)
	case "senderIdentityById":
		if row := s.senders[arg("senderIdentityId")]; row != nil {
			rows = []map[string]any{row}
		}
	case "applicationsToAnnounce":
		for _, app := range s.apps {
			if app["storeId"] == arg("storeId") && app["submittedAt"].(string) >= arg("since") {
				// Who applied is not in the list, only in the read by id.
				row := maps.Clone(app)
				delete(row, "applicantName")
				delete(row, "applicantEmail")
				rows = append(rows, row)
			}
		}
		by("submittedAt", 1)
	case "applicationAnnouncementById":
		for _, app := range s.apps {
			if bareID(app["id"].(string)) == arg("applicationId") {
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
			if (notice["status"] == "unknown" || notice["status"] == "sent") && notice["nextLookAt"].(string) <= arg("dueBefore") {
				rows = append(rows, notice)
			}
		}
		by("nextLookAt", 1)
	case "applicationNoticesHeld":
		for _, notice := range s.notices {
			if notice["status"] == "held" {
				rows = append(rows, notice)
			}
		}
		by("appliedAt", 1)
	case "applicationNoticesForStore":
		for _, notice := range s.notices {
			if notice["storeId"] == arg("storeId") {
				rows = append(rows, notice)
			}
		}
		by("appliedAt", -1)
		page = 51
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

// passes runs the passes of a while: one every two minutes by the clock, as the
// schedule does, however long the one before took.
func (s *shop) passes(while time.Duration) {
	s.t.Helper()
	start := s.now.Truncate(noticePace)
	for at := noticePace; at <= while; at += noticePace {
		s.now = start.Add(at)
		s.pass()
	}
}

// cutOff runs a pass whose time is over at the first statement that over names.
func (s *shop) cutOff(over func(stmt string) bool) {
	ctx, end := context.WithCancel(asTheSchedule())
	defer end()
	s.fail = func(stmt string) error {
		if over(stmt) {
			end()
			return context.Canceled
		}
		return nil
	}
	s.now = s.now.Add(noticePace)
	_, _ = s.p.notifyTeam(ctx, nil, 0)
	s.fail = nil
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
	m.shop.now = m.shop.now.Add(time.Second) // Azure takes a moment to answer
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
	brokenAzure = &email.SendError{StatusCode: 500, NotAccepted: true, Detail: "Azure did not accept the message"}
	refusedMail = &email.SendError{StatusCode: 400, Permanent: true, NotAccepted: true, Detail: "ada@example.test is refused"}
	inDoubt     = &email.SendError{Permanent: true, Detail: "Azure has not confirmed"}
)

func throttledFor(wait time.Duration) error {
	return &email.SendError{StatusCode: 429, Throttled: true, RetryAfter: wait, NotAccepted: true}
}

// ---------------------------------------------------------------------------
// One notice for each application
// ---------------------------------------------------------------------------

// The team is told once of each application, one in a pass and the first that
// came first: one plain email to its address, from its sender and in the store's
// account. The row says what became of it and holds nothing a person typed.
func TestATeamIsToldOnceOfEachApplication(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.applies(theStore, "app-2")
	if counted := s.pass(); !reflect.DeepEqual(counted, map[string]any{"sent": 1.0, "failed": 0.0}) {
		t.Errorf("the pass counted %v", counted)
	}
	if told := s.mail.told(); !slices.Equal(told, []string{"app-1"}) {
		t.Fatalf("told of %v, want app-1", told)
	}
	subject, text := receivedNotice(s.apps[0])
	if want := (posting{s.now, email.Message{IntentID: "wholesale-notice:received:app-1", RetriesUnreached: true, To: theTeam, Subject: subject, TextBody: text},
		email.SendAs{AccountID: "self", Address: "notices@example.test", FromName: "Example Shop"}}); !reflect.DeepEqual(s.mail.posts[0], want) {
		t.Errorf("posted\n%+v\nwant\n%+v", s.mail.posts[0], want)
	}
	row := maps.Clone(s.stands("app-1", "sent", ""))
	delete(row, "createdAt")
	if want := map[string]any{"id": noticeConcept + ":app-1-received", "ownerUserId": theOwner, "accountId": theAccount, "siteId": theSite,
		"storeId": theStore, "applicationId": "app-1", "appliedAt": s.apps[0]["submittedAt"], "status": "sent", "reason": "",
		"statusAt": stamp(s.now), "sentAt": stamp(s.now), "nextLookAt": stamp(s.now.Add(time.Minute))}; !reflect.DeepEqual(row, want) {
		t.Errorf("the row is\n%v\nwant\n%v", row, want)
	}
	s.passes(3 * time.Hour)
	if told := s.mail.told(); !slices.Equal(told, []string{"app-1", "app-2"}) {
		t.Errorf("told of %v, want each of two applications once", told)
	}
}

// Once an address is set the team is told of the applications that were already
// waiting too, the oldest first. One the store's people decided on needs no
// notice, and has a row that says so.
func TestApplicationsThatWereWaitingAreToldOfToo(t *testing.T) {
	s := newShop(t)
	var undecided []string
	for i := range 130 {
		id := fmt.Sprintf("app-%03d", i)
		s.applies(theStore, id)
		if i%7 == 3 || i > 60 && i < 75 {
			s.decided[id] = true
		} else {
			undecided = append(undecided, id)
		}
	}
	for i := range undecided {
		s.passes(noticePace)
		if told := s.mail.told(); !slices.Equal(told, undecided[:i+1]) {
			t.Fatalf("after %d passes told of %v,\nwant %v", i+1, told, undecided[:i+1])
		}
	}
	s.passes(time.Hour)
	if len(s.mail.posts) != len(undecided) || len(s.notices) != 130 {
		t.Errorf("%d emails and %d rows, want %d and one for each application", len(s.mail.posts), len(s.notices), len(undecided))
	}
	for id := range s.decided {
		s.stands(id, "notNeeded", "")
	}
	// Those the team was told of long ago are not read again, and a pass that has
	// nothing to do reads six pages.
	s.passes(3 * 24 * time.Hour)
	s.calls = nil
	s.pass()
	var read []string
	for _, c := range s.calls {
		name, _, _ := strings.Cut(c.stmt, "(")
		read = append(read, name)
	}
	if want := []string{"query applicationNoticesDue", "query applicationNoticesHeld", "query wholesaleTeams", "query applicationNoticesForStore",
		"query applicationsToAnnounce", "query applicationNoticesByIds"}; !slices.Equal(read, want) {
		t.Errorf("a pass with nothing to do ran %v, want %v", read, want)
	}
}

// An application whose time lies before that of others already told of, as one
// that waited for its turn to be saved or was stamped by a slow clock, is told of
// all the same. And one stamped by a fast clock hides none that come after it.
func TestAnApplicationOutOfItsOrderIsToldOfToo(t *testing.T) {
	s := newShop(t)
	for i := range 60 {
		s.applies(theStore, fmt.Sprintf("app-%02d", i))
	}
	s.passes(2 * time.Hour)
	before := s.now
	s.now = before.Add(-90 * time.Minute)
	s.applies(theStore, "app-slow")
	s.now = before.Add(3 * time.Hour)
	s.applies(theStore, "app-fast")
	s.now = before
	s.passes(4 * time.Minute)
	s.applies(theStore, "app-after")
	s.passes(2 * time.Minute)
	if told := s.mail.told()[60:]; !slices.Equal(told, []string{"app-slow", "app-fast", "app-after"}) {
		t.Errorf("told of %v", told)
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
	s.passes(4 * time.Minute)
	if told := s.mail.told()[posts:]; !slices.Equal(told, []string{"app-2", "app-3"}) {
		t.Fatalf("with the address back, told of %v", told)
	}
}

// An address that is corrected or cleared while applications wait is the one
// the next email goes to, or the last that went anywhere.
func TestAnAddressAppliesFromTheNextEmailOn(t *testing.T) {
	s := newShop(t)
	for _, id := range []string{"app-1", "app-2", "app-3", "app-4"} {
		s.applies(theStore, id)
	}
	s.pass()
	s.teams[0]["email"] = "new-team@example.test"
	s.passes(4 * time.Minute)
	s.teams[0]["email"], s.teams[0]["senderId"] = "", ""
	s.passes(time.Hour)
	var to []string
	for _, post := range s.mail.posts {
		to = append(to, post.msg.To)
	}
	if want := []string{theTeam, "new-team@example.test", "new-team@example.test"}; !slices.Equal(to, want) {
		t.Errorf("the emails went to %v, want %v", to, want)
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
// and one whose application is gone has nobody to tell of. Neither waits for its
// time, nor keeps those behind it waiting.
func TestAHeldNoticeOfADecidedApplicationIsDropped(t *testing.T) {
	for name, drop := range map[string]func(s *shop){
		"decided": func(s *shop) { s.decided["app-1"] = true },
		"gone":    func(s *shop) { s.apps = s.apps[1:] },
	} {
		s := newShop(t)
		s.applies(theStore, "app-1")
		s.applies(theStore, "app-2")
		s.mail.answer = func(email.Message) error { return unreachable }
		s.pass()
		s.stands("app-1", "held", "unavailable")
		s.mail.answer = nil
		drop(s)
		s.passes(2 * time.Minute)
		s.stands("app-1", "notNeeded", "")
		s.stands("app-2", "sent", "")
		if told := s.mail.told(); !slices.Equal(told, []string{"app-1", "app-2"}) {
			t.Errorf("%s: handed over %v", name, told)
		}
	}
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.mail.answer = func(email.Message) error { return throttledFor(50 * time.Minute) }
	s.applies(theStore, "app-2")
	s.pass()
	s.mail.answer = nil
	s.senders[theSender] = nil
	s.passes(52 * time.Minute)
	s.stands("app-1", "held", "sender")
	s.decided["app-1"] = true
	s.senders[theSender] = aSender()
	s.now = s.now.Add(time.Second)
	s.pass()
	s.stands("app-1", "notNeeded", "")
	s.stands("app-2", "sent", "")
}

// ---------------------------------------------------------------------------
// What a notice becomes, and what it means for the next
// ---------------------------------------------------------------------------

// An email Azure provably did not take is held and tried again. One that may
// have gone is not. An email that went or may have is the pass's one, and what
// stops one for a reason every other shares ends the pass too. The store's own
// sender or address leaves the turn to the next store.
func TestWhatAHandOverMakesOfANotice(t *testing.T) {
	for _, c := range []struct {
		name           string
		answer         error
		status, reason string
		next           time.Duration
		goesOn         bool // the other store's team is told in the same pass
	}{
		{"taken", nil, "sent", "", time.Minute, false},
		{"no connection stored", unconnected, "held", "connection", time.Minute, false},
		{"Azure asks for a wait", throttledFor(17 * time.Minute), "held", "busy", 17 * time.Minute, false},
		{"Azure asks for a day", throttledFor(24 * time.Hour), "held", "busy", time.Hour, false},
		{"Azure is busy and names no wait", throttledFor(0), "held", "busy", time.Minute, false},
		{"Azure is not reached", unreachable, "held", "unavailable", time.Minute, false},
		{"Azure refuses the email", refusedMail, "held", "refused", time.Minute, true},
		{"nobody knows", inDoubt, "unknown", "", time.Minute, false},
		{"an error nobody classified", errors.New("the line went dead"), "unknown", "", time.Minute, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newShop(t)
			s.another("store-two")
			s.applies(theStore, "app-1")
			s.applies(theStore, "app-2")
			s.applies("store-two", "app-other")
			s.mail.answer = func(msg email.Message) error {
				if strings.HasSuffix(msg.IntentID, ":app-1") {
					return c.answer
				}
				return nil
			}
			went := 0.0
			if c.answer == nil || c.goesOn {
				went = 1
			}
			if counted := s.pass(); !reflect.DeepEqual(counted, map[string]any{"sent": went, "failed": 0.0}) {
				t.Errorf("the pass counted %v, want %v sent", counted, went)
			}
			row, at := s.stands("app-1", c.status, c.reason), s.now
			if c.goesOn {
				at = at.Add(-time.Second) // which the other store's email took
			}
			if row["statusAt"] != stamp(at) || row["nextLookAt"] != stamp(at.Add(c.next)) {
				t.Errorf("since %v and looked at again %v, want %s and %s later", row["statusAt"], row["nextLookAt"], stamp(at), c.next)
			}
			if _, sent := row["sentAt"]; sent != (c.answer == nil) {
				t.Errorf("sentAt is %v", row["sentAt"])
			}
			if len(s.mail.of("app-2")) != 0 || (len(s.mail.of("app-other")) == 1) != c.goesOn {
				t.Errorf("the pass handed over %v", s.mail.told())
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

// What holds back a store's next notice holds back those behind it, so a team
// that cannot be told has one row and one line for it, not one for every
// application, and hears of them in their order in the end.
func TestAHeldNoticeHoldsBackThoseBehindIt(t *testing.T) {
	s := newShop(t)
	for _, id := range []string{"app-1", "app-2", "app-3"} {
		s.applies(theStore, id)
	}
	s.mail.answer = func(email.Message) error { return refusedMail }
	s.passes(6 * time.Hour)
	s.stands("app-1", "held", "refused")
	if len(s.notices) != 1 || strings.Count(s.log.String(), "\n") != 1 {
		t.Errorf("%d rows, and the log holds %s", len(s.notices), s.log)
	}
	s.mail.answer = nil
	tried := len(s.mail.posts)
	s.passes(time.Hour)
	if told := s.mail.told()[tried:]; !slices.Equal(told, []string{"app-1", "app-2", "app-3"}) {
		t.Errorf("told of %v", told)
	}
}

// An application whose email alone Azure refuses, or fails on, holds back those
// behind it for a day at most. Then they go on without it, and it is still tried.
// Where it is every email of the store, that is one more row and line a day.
func TestOneApplicationsTroubleDoesNotSilenceItsStore(t *testing.T) {
	for reason, answer := range map[string]error{"refused": refusedMail, "unavailable": brokenAzure} {
		s := newShop(t)
		for i := range 10 {
			s.applies(theStore, fmt.Sprintf("app-%d", i))
		}
		s.mail.answer = func(msg email.Message) error {
			if strings.HasSuffix(msg.IntentID, ":app-0") {
				return answer
			}
			return nil
		}
		s.passes(23 * time.Hour)
		if len(s.notices) != 1 {
			t.Errorf("%s: within a day %d applications have a row", reason, len(s.notices))
		}
		s.passes(2 * time.Hour)
		tried := len(s.mail.of("app-0"))
		s.passes(time.Hour)
		s.stands("app-0", "held", reason)
		for i := 1; i < 10; i++ {
			s.stands(fmt.Sprintf("app-%d", i), "sent", "")
		}
		if again := len(s.mail.of("app-0")) - tried; again < 3 {
			t.Errorf("%s: it was tried %d times in the next hour", reason, again)
		}

		s = newShop(t)
		for i := range 10 {
			s.applies(theStore, fmt.Sprintf("app-%d", i))
		}
		s.mail.answer = func(email.Message) error { return answer }
		s.passes(73 * time.Hour)
		if len(s.notices) != 4 || strings.Count(s.log.String(), "\n") != 4 {
			t.Errorf("%s: after three days %d rows, and the log holds %s", reason, len(s.notices), s.log)
		}
	}
}

// One that Azure fails on does not step aside before it has left its line for a
// person, however long its store's turn was in coming when the day was over.
func TestNoNoticeStepsAsideBeforeItsLine(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.mail.answer = func(msg email.Message) error {
		if strings.HasSuffix(msg.IntentID, ":app-1") {
			return brokenAzure
		}
		return nil
	}
	s.passes(23*time.Hour + 30*time.Minute)
	if s.log.Len() != 0 {
		t.Fatalf("within the day the log holds %s", s.log)
	}
	s.now = s.now.Add(40 * time.Minute)
	for i := range 20 { // and somebody always applies
		s.applies(theStore, fmt.Sprintf("app-new-%02d", i))
		s.passes(noticePace)
	}
	if lines := strings.Count(s.log.String(), NoticeNotSentLine); lines != 1 {
		t.Errorf("%d lines for a person in %s", lines, s.log)
	}
	s.stands("app-new-18", "sent", "")
}

// Those that step aside are looked at to the last: a page of them that were
// decided on in the meantime does not end the pass.
func TestDecidedOnesDoNotHideARefusedOneBehindThem(t *testing.T) {
	s := newShop(t)
	for i := range noticePage + 1 {
		id := fmt.Sprintf("app-%02d", i)
		s.applies(theStore, id)
		s.notices[id] = map[string]any{"id": noticeConcept + ":" + id + "-received", "applicationId": id, "storeId": theStore, "ownerUserId": theOwner,
			"accountId": theAccount, "siteId": theSite, "appliedAt": s.apps[i]["submittedAt"], "status": "held", "reason": "refused",
			"statusAt": stamp(s.now), "nextLookAt": stamp(s.now), "createdAt": stamp(s.now)}
		if i < noticePage {
			s.decided[id] = true
		}
	}
	s.now = s.now.Add(noticeWaitLimit)
	s.pass()
	s.stands("app-00", "notNeeded", "")
	s.stands("app-50", "sent", "")
}

// However many are refused so, a new application goes before them. They are
// tried when there is none, each in its turn.
func TestRefusedApplicationsDoNotCrowdOutANewOne(t *testing.T) {
	s := newShop(t)
	s.mail.answer = func(msg email.Message) error {
		if strings.Contains(msg.IntentID, ":refused-") {
			return refusedMail
		}
		return nil
	}
	const many = 12 // more than there are passes in the longest wait: one is always due
	for i := range many {
		s.applies(theStore, fmt.Sprintf("refused-%d", i))
	}
	for range many {
		s.passes(time.Hour)
		s.now = s.now.Add(noticeWaitLimit)
	}
	for i := range many {
		s.stands(fmt.Sprintf("refused-%d", i), "held", "refused")
	}
	for range 3 {
		s.passes(20 * time.Minute)
		id := fmt.Sprintf("app-%d", len(s.apps))
		s.applies(theStore, id)
		posted := len(s.mail.posts)
		s.passes(2 * time.Minute)
		s.stands(id, "sent", "")
		if posts := s.mail.told()[posted:]; !slices.Equal(posts, []string{id}) {
			t.Errorf("the pass that tells of %s posts %v", id, posts)
		}
	}
	tried := len(s.mail.posts)
	s.passes(time.Hour)
	again := map[string]int{}
	for _, id := range s.mail.told()[tried:] {
		again[id]++
	}
	if len(again) != many || len(s.mail.posts) != tried+30 {
		t.Errorf("in the next hour the refused ones were tried %v", again)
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
		s.another("store-two")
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
// and then every quarter of an hour, and goes out once when Azure is back: to
// the address the team has by then.
func TestAHeldNoticeGoesOutOnceWhenAzureIsBack(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.mail.answer = func(email.Message) error { return unreachable }
	s.pass()
	start := s.now
	s.passes(2 * time.Hour)
	var after []int
	for _, post := range s.mail.of("app-1") {
		after = append(after, int(post.at.Truncate(noticePace).Sub(start.Truncate(noticePace)).Minutes()))
	}
	if want := []int{0, 2, 4, 8, 16, 32, 48, 64, 80, 96, 112}; !slices.Equal(after, want) {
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

// A notice in doubt is asked about and never handed over again, and those
// behind it go on. It becomes sent when the receipt says Azure took it, at the
// time it says; it goes out again when the receipt says Azure did not.
func TestANoticeInDoubtIsSettledFromItsReceipt(t *testing.T) {
	inDoubtAt := func(t *testing.T) *shop {
		s := newShop(t)
		s.applies(theStore, "app-1")
		s.applies(theStore, "app-2")
		s.mail.answer = func(email.Message) error { return inDoubt }
		s.pass()
		s.stands("app-1", "unknown", "")
		s.mail.answer = nil
		return s
	}
	s := inDoubtAt(t)
	posted := s.now
	s.passes(6 * time.Minute)
	s.stands("app-1", "unknown", "")
	s.stands("app-2", "sent", "")
	s.mail.kept("app-1").outcome = email.OutcomeAccepted
	s.passes(10 * time.Minute)
	if row := s.stands("app-1", "sent", ""); row["sentAt"] != stamp(posted) {
		t.Errorf("sent at %v, want when Azure took it, %s", row["sentAt"], stamp(posted))
	}
	if len(s.mail.of("app-1")) != 1 {
		t.Errorf("posted %d times", len(s.mail.of("app-1")))
	}

	s = inDoubtAt(t)
	s.mail.kept("app-1").outcome = email.OutcomeNotAccepted
	s.passes(2 * time.Minute)
	s.stands("app-1", "held", "unavailable")
	s.passes(4 * time.Minute)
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

// A notice Azure took and no report came for is asked about once an hour in the
// end and closed after two days. An instance that receives no reports has every
// notice end so, and no line is left for it.
func TestANoticeWithNoReportIsClosedAfterTwoDays(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.pass()
	s.passes(47 * time.Hour)
	s.stands("app-1", "sent", "")
	if looks := s.writes - 1; looks < 47 || looks > 60 {
		t.Errorf("looked at %d times in 47 hours", looks)
	}
	s.passes(2 * time.Hour)
	s.stands("app-1", "unreported", "")
	if s.log.Len() != 0 {
		t.Errorf("the log holds %s", s.log)
	}
}

// An email Azure took and then could not process went nowhere, and is sent once
// more. When that one ends the same way it is left to a person, with a line: an
// address Azure never sends to does not cost an email every hour. A wait in
// between changes nothing about that.
func TestANoticeAzureCouldNotProcessIsSentOnceMore(t *testing.T) {
	for _, between := range []error{nil, throttledFor(0), unreachable} {
		s := newShop(t)
		s.applies(theStore, "app-1")
		s.pass()
		s.mail.kept("app-1").outcome = email.OutcomeNotAccepted
		s.mail.answer = func(email.Message) error { return between }
		s.passes(2 * time.Minute)
		s.stands("app-1", "held", "unprocessed")
		s.passes(2 * time.Minute)
		s.mail.answer = nil
		s.passes(4 * time.Minute)
		s.stands("app-1", "sent", "unprocessed")
		if s.log.Len() != 0 {
			t.Errorf("after %v: the log holds %s", between, s.log)
		}
		posts := len(s.mail.posts)
		s.mail.kept("app-1").outcome = email.OutcomeNotAccepted
		s.passes(3 * 24 * time.Hour)
		s.stands("app-1", "undelivered", "unprocessed")
		if len(s.mail.posts) != posts {
			t.Errorf("after %v: handed over %d times more", between, len(s.mail.posts)-posts)
		}
		if lines := s.log.String(); strings.Count(lines, "\n") != 1 || !strings.Contains(lines, NoticeNotSentLine) || !strings.Contains(lines, `"reason":"unprocessed"`) {
			t.Errorf("after %v: the log holds %s", between, lines)
		}
	}
	// A second one that arrives is delivered like any other.
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.pass()
	s.mail.kept("app-1").outcome = email.OutcomeNotAccepted
	s.passes(4 * time.Minute)
	s.mail.kept("app-1").report = "delivered"
	s.passes(4 * time.Minute)
	s.stands("app-1", "delivered", "")
}

// A notice held back by something that does not pass by itself leaves one line
// for a person at once, and one held back by anything else once its application
// has waited a day. Neither leaves one for each try, nor one when it goes out.
func TestAHeldNoticeThatNeedsAPersonLeavesOneLine(t *testing.T) {
	for _, c := range []struct {
		reason string
		answer error
		atOnce bool
	}{{"connection", unconnected, true}, {"refused", refusedMail, true}, {"sender", nil, true}, {"busy", throttledFor(0), false}, {"unavailable", unreachable, false}} {
		s := newShop(t)
		s.applies(theStore, "app-1")
		s.applies(theStore, "app-2")
		s.mail.answer = func(email.Message) error { return c.answer }
		if c.reason == "sender" {
			s.senders[theSender] = nil
		}
		lines := func(when string, want, behind int) {
			t.Helper()
			s.stands("app-1", "held", c.reason)
			if held := s.log.String(); strings.Count(held, "\n") != want+behind || strings.Count(held, NoticeNotSentLine) != want+behind ||
				strings.Count(held, `"applicationId":"app-1"`) != want || strings.Count(held, `"reason":"`+c.reason+`"`) != want+behind {
				t.Errorf("%s, %s: the log holds %s", c.reason, when, held)
			}
		}
		atOnce, behind := 0, 0
		if c.atOnce {
			atOnce = 1
		}
		if c.reason == "refused" || c.reason == "unavailable" {
			behind = 1 // tried by itself after a day
		}
		s.passes(23 * time.Hour)
		lines("within a day", atOnce, 0)
		s.passes(3 * 24 * time.Hour)
		lines("after days", 1, behind)
		s.mail.answer = nil
		s.senders[theSender] = aSender()
		s.log.Reset()
		s.passes(time.Hour)
		s.stands("app-1", "sent", "")
		if s.log.Len() != 0 {
			t.Errorf("%s, when it went out: the log holds %s", c.reason, s.log)
		}
	}
}

// The line is left even when nobody learns whether the notice was stored: no
// later pass leaves it, as the row says the trouble already.
func TestALostAnswerDoesNotLoseTheLineForAPerson(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.mail.answer = func(email.Message) error { return unconnected }
	s.fail = func(stmt string) error {
		if !strings.HasPrefix(stmt, "mutation ") {
			return nil
		}
		s.fail = nil
		if _, err := s.Execute(s.calls[len(s.calls)-1].ctx, stmt); err != nil {
			t.Fatal(err)
		}
		return errors.New("the connection went away")
	}
	s.passes(6 * time.Hour)
	s.stands("app-1", "held", "connection")
	if lines := strings.Count(s.log.String(), NoticeNotSentLine); lines != 1 {
		t.Errorf("%d lines for a person in %s", lines, s.log)
	}
}

// ---------------------------------------------------------------------------
// What one store's trouble means for the others, and for the instance
// ---------------------------------------------------------------------------

// The email provider lets the whole instance send a hundred emails an hour. A
// crowd at one store takes its share of what the notices may use, which leaves
// the instance's other emails theirs, and the next store's team hears of its
// applicant at once, whether Azure answers with a wait or not.
func TestACrowdAtOneStoreLeavesTheOthersTheirEmails(t *testing.T) {
	s := newShop(t)
	s.another("store-two")
	var hour []time.Time // what Azure took in the last hour
	take := func() bool {
		hour = slices.DeleteFunc(hour, func(at time.Time) bool { return s.now.Sub(at) >= time.Hour })
		if len(hour) >= 100 {
			return false
		}
		hour = append(hour, s.now)
		return true
	}
	s.mail.answer = func(email.Message) error {
		if !take() {
			return throttledFor(0)
		}
		return nil
	}
	for i := range 300 {
		s.applies(theStore, fmt.Sprintf("waiting-%03d", i))
	}
	applied := map[string]time.Time{}
	for i := range 6 * 30 { // six hours
		s.applies(theStore, fmt.Sprintf("crowd-%03d-a", i))
		s.applies(theStore, fmt.Sprintf("crowd-%03d-b", i))
		if i%25 == 7 {
			id := fmt.Sprintf("other-%03d", i)
			s.applies("store-two", id)
			applied[id] = s.now
		}
		for range 2 { // the newsletters' own emails, sixty an hour
			if !take() {
				t.Fatalf("after %d passes a newsletter's email was refused", i)
			}
		}
		s.passes(noticePace)
	}
	for id, at := range applied {
		if posts := s.mail.of(id); len(posts) != 1 || posts[0].at.Sub(at) > 2*noticePace {
			t.Errorf("%s applied at %s and was told of by %v", id, at, posts)
		}
	}
	if sent := len(s.mail.posts); sent != 6*30 {
		t.Errorf("%d notices went in six hours, want one for each pass", sent)
	}
	if told := s.mail.told(); !slices.Contains(told, "waiting-150") {
		t.Errorf("the crowd's own team heard of too few: %d", len(told))
	}
}

// The stores take turns, wherever they stand among those that have nothing to
// tell of: each busy one gets as many emails as the others, and a store whose
// first applicant comes now waits for one email to each of them at most. So it is
// when a pass outlasts the pace too, and the schedule leaves out every second.
func TestTheStoresTakeTurns(t *testing.T) {
	busy, quiet := []string{"store-b", "store-e", "store-f", "store-h"}, []string{"store-a", "store-c", "store-d", "store-g"}
	for _, pace := range []time.Duration{noticePace, 2 * noticePace} {
		s := newShop(t)
		for _, store := range slices.Concat(quiet, busy) {
			s.another(store)
		}
		for i := range 20 {
			for _, store := range busy {
				s.applies(store, fmt.Sprintf("%s-%02d", store, i))
			}
		}
		start, passes := s.now.Truncate(pace), 0
		pass := func() {
			passes++
			s.now = start.Add(time.Duration(passes) * pace)
			s.pass()
		}
		for range 10 * len(busy) {
			pass()
		}
		emails := map[string]int{}
		for _, id := range s.mail.told() {
			emails[id[:len("store-a")]]++
		}
		if want := map[string]int{"store-b": 10, "store-e": 10, "store-f": 10, "store-h": 10}; !maps.Equal(emails, want) {
			t.Errorf("a pass every %s: the busy stores got %v emails, want %v", pace, emails, want)
		}
		for _, store := range quiet {
			s.applies(store, store+"-first")
			waited := 0
			for ; len(s.mail.of(store+"-first")) == 0 && waited < 20; waited++ {
				pass()
			}
			if waited > len(busy)+1 {
				t.Errorf("a pass every %s: %s heard of its first applicant after %d passes", pace, store, waited)
			}
		}
	}
}

// A store that takes up the whole of a pass, each time, has had its turn: the
// next pass begins behind it. So it is wherever the first pass begins.
func TestAStoreThatTakesUpAPassHasHadItsTurn(t *testing.T) {
	for _, behind := range []string{theStore, "store-a", "store-b"} {
		s := newShop(t)
		s.another("store-a")
		s.another("store-b")
		s.p.lastTurn = behind
		s.applies("store-a", "app-slow")
		s.applies("store-b", "app-other")
		for range 3 {
			s.cutOff(func(stmt string) bool {
				return strings.HasPrefix(stmt, `query applicationNoticesForStore(storeId: "store-a"`)
			})
		}
		if told := s.mail.told(); !slices.Equal(told, []string{"app-other"}) {
			t.Errorf("begun behind %s, three passes told of %v", behind, told)
		}
	}
}

// A store that is cut off behind another has not had its turn: the next pass
// begins with it.
func TestAStoreCutOffBehindAnotherComesNext(t *testing.T) {
	for _, behind := range []string{theStore, "store-a", "store-b", "store-c"} {
		s := newShop(t)
		for _, store := range []string{"store-a", "store-b", "store-c"} {
			s.another(store)
		}
		s.p.lastTurn = behind
		s.applies("store-a", "app-1") // behind one with nothing to tell of
		s.applies("store-c", "app-2") // and so is this one
		for range 4 {
			read := 0
			s.cutOff(func(stmt string) bool { // each has time for one store
				if strings.HasPrefix(stmt, "query applicationNoticesForStore(") {
					read++
				}
				return read > 1
			})
		}
		if told := s.mail.told(); len(told) != 2 {
			t.Errorf("begun behind %s, four passes told of %v", behind, told)
		}
	}
}

// Behind a store that takes up nearly the whole of a pass, one whose email is
// out when the time is over, or may be, has had its turn. One whose hand-over
// was cut off before anything left has not.
func TestOnlyAnEmailThatIsOutIsATurnBehindAnother(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer error // to the hand-over that the end of the pass meets
		want   []string
	}{
		{"it went", nil, []string{"store-b", "store-c", "store-d", "store-b", "store-c", "store-d"}},
		{"nobody knows whether it went", errors.New("the answer was lost"), []string{"store-b", "store-c", "store-d", "store-b", "store-c", "store-d"}},
		{"nothing left the instance", unreachable, []string{"store-b", "store-b", "store-c", "store-d", "store-b", "store-b"}},
	} {
		s := newShop(t)      // its first store has nothing to tell of either
		s.another("store-a") // slow, and it has nothing to tell of
		for _, store := range []string{"store-b", "store-c", "store-d"} {
			s.another(store)
			for i := range 5 {
				s.applies(store, fmt.Sprintf("%s-%d", store, i))
			}
		}
		for range c.want {
			pass, end := context.WithCancel(asTheSchedule())
			late := false
			s.fail = func(stmt string) error {
				late = late || strings.HasPrefix(stmt, `query applicationNoticesForStore(storeId: "store-a"`)
				return nil
			}
			s.mail.answer = func(email.Message) error {
				if !late {
					return nil
				}
				end()
				return c.answer
			}
			s.now = s.now.Add(noticePace)
			_, _ = s.p.notifyTeam(pass, nil, 0)
			end()
		}
		got := []string{}
		for _, id := range s.mail.told() {
			got = append(got, id[:len("store-a")])
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: the hand-overs were for %v, want %v", c.name, got, c.want)
		}
	}
}

// A store that stops telling its team when it was the last to have its turn
// takes no other's with it.
func TestAStoreThatIsGoneTakesNobodysTurn(t *testing.T) {
	s := newShop(t)
	busy := []string{"store-a", "store-b", "store-c", "store-d"}
	for _, store := range busy {
		s.another(store)
		for i := range 5 {
			s.applies(store, fmt.Sprintf("%s-%d", store, i))
		}
	}
	s.passes(noticePace)
	gone := s.mail.told()[0][:len("store-a")]
	for _, team := range s.teams {
		if team["storeId"] == gone {
			team["email"] = ""
		}
	}
	s.passes(6 * noticePace)
	emails := map[string]int{}
	for _, id := range s.mail.told()[1:] {
		emails[id[:len("store-a")]]++
	}
	want := map[string]int{"store-a": 2, "store-b": 2, "store-c": 2, "store-d": 2}
	delete(want, gone)
	if !maps.Equal(emails, want) {
		t.Errorf("six passes after %s was gone the others got %v emails, want %v", gone, emails, want)
	}
}

// A node that starts knows nobody's turn, nor does one when the store that had the
// last tells nobody any more. However often that is, in whatever rhythm, and
// wherever the busy stores stand among those that have nothing to tell of, each
// gets about as many emails as the others. The bounds are more than six standard
// deviations away from what chance gives.
func TestANodeThatStartsAgainLeavesNoStoreOut(t *testing.T) {
	for _, c := range []struct {
		name                       string
		last                       string // the store that had the last turn, as the node knows it then
		quiet, busy                int
		starts, passes, everySlots int // a slot is the time of one pass
	}{
		{"a start every eight minutes", "", 0, 10, 240, 4, 4},
		{"a start every ten minutes, and the first pass is lost", "", 0, 5, 60, 4, 5},
		{"a start every two minutes, and a crowd behind many quiet stores", "", 8, 2, 200, 1, 1},
		{"the last store gone every two minutes, and a crowd behind many quiet ones", "store-gone", 8, 2, 200, 1, 1},
	} {
		s := newShop(t)
		s.teams = nil // these stores alone
		want := c.starts * c.passes / c.busy
		for n := range c.quiet + c.busy {
			store := fmt.Sprintf("store-%d", n)
			s.another(store)
			for i := range 2 * want {
				if n >= c.quiet {
					s.applies(store, fmt.Sprintf("%s-%03d", store, i))
				}
			}
		}
		begin := s.now.Truncate(noticePace)
		for start := range c.starts {
			s.p.lastTurn = c.last
			for pass := range c.passes {
				s.now = begin.Add(time.Duration((start+1)*c.everySlots+pass) * noticePace)
				s.pass()
			}
		}
		emails := map[string]int{}
		for _, id := range s.mail.told() {
			emails[id[:len("store-0")]]++
		}
		for n := range c.busy {
			store := fmt.Sprintf("store-%d", c.quiet+n)
			if got := emails[store]; got < want/2 || got > want*3/2 {
				t.Errorf("%s: %s got %d emails, want about %d; all: %v", c.name, store, got, want, emails)
			}
		}
	}
}

// A wait Azure asks for is everybody's: until it is over no store's team is
// told, since Azure counts every email of the instance.
func TestAWaitAzureAsksForHoldsEveryStore(t *testing.T) {
	s := newShop(t)
	s.another("store-two")
	s.applies(theStore, "app-1")
	s.mail.answer = func(email.Message) error { return throttledFor(20 * time.Minute) }
	s.pass()
	s.stands("app-1", "held", "busy")
	s.mail.answer = nil
	s.applies("store-two", "app-other")
	s.passes(18 * time.Minute)
	if len(s.mail.posts) != 1 {
		t.Fatalf("%d emails were handed over within the wait", len(s.mail.posts)-1)
	}
	s.passes(6 * time.Minute)
	s.stands("app-1", "sent", "")
	s.stands("app-other", "sent", "")
}

// A store whose rows cannot be read is counted and left to the next pass, and
// the other store's team is told all the same.
func TestOneStoresTroubleDoesNotHoldUpAnother(t *testing.T) {
	for _, broken := range []string{"query senderIdentityById(senderIdentityId: \"sender-1\"", "query applicationNoticesForStore(storeId: \"" + theStore + "\"",
		"query applicationsToAnnounce(since: \"0001-01-01T00:00:00.000000000Z\", storeId: \"" + theStore + "\"",
		"query applicationNoticesByIds(noticeIds: [\"" + noticeConcept + ":app-1-", "query applicationDecisionsByIds(decisionIds: [\"" + decisions.Concept + ":app-1-",
		"query applicationAnnouncementById(applicationId: \"app-1\""} {
		s := newShop(t)
		s.another("store-two")
		s.applies(theStore, "app-1")
		s.applies("store-two", "app-other")
		s.fail = func(stmt string) error {
			if strings.HasPrefix(stmt, broken) {
				return errors.New("the read timed out")
			}
			return nil
		}
		if counted := s.pass(); !reflect.DeepEqual(counted, map[string]any{"sent": 1.0, "failed": 1.0}) {
			t.Errorf("%s: the pass counted %v", broken, counted)
		}
		if told := s.mail.told(); !slices.Equal(told, []string{"app-other"}) {
			t.Errorf("%s: told of %v", broken, told)
		}
		if !strings.Contains(s.log.String(), `"level":"WARN"`) || !strings.Contains(s.log.String(), NoticesWaitLine) || !strings.Contains(s.log.String(), theStore) {
			t.Errorf("%s: the log holds %s", broken, s.log)
		}
		s.fail = nil
		s.passes(2 * time.Minute)
		s.stands("app-1", "sent", "")
	}
}

// ---------------------------------------------------------------------------
// When something breaks
// ---------------------------------------------------------------------------

// A node that stops between Azure's yes and the row sends nothing twice: a
// later pass hands the notice over again, and its receipt says it went. The
// email that went was the pass's one, and until its row is there nothing newer
// of the store is told of, so no application is passed over.
func TestAStopBetweenAzuresYesAndTheRowSendsNothingTwice(t *testing.T) {
	s := newShop(t)
	s.another("store-two")
	s.applies(theStore, "app-1")
	s.applies(theStore, "app-2")
	s.applies("store-two", "app-other")
	s.fail = func(stmt string) error {
		if strings.HasPrefix(stmt, "mutation ") && strings.Contains(stmt, "app-1") {
			return errors.New("the connection went away")
		}
		return nil
	}
	if counted := s.pass(); !reflect.DeepEqual(counted, map[string]any{"sent": 1.0, "failed": 1.0}) {
		t.Errorf("the pass counted %v", counted)
	}
	taken := s.now
	if told := s.mail.told(); !slices.Equal(told, []string{"app-1"}) || s.notices["app-1"] != nil {
		t.Fatalf("told of %v with the row %v", told, s.notices["app-1"])
	}
	s.fail = nil
	s.passes(4 * time.Minute)
	if row := s.stands("app-1", "sent", ""); row["sentAt"] != stamp(taken) {
		t.Errorf("sent at %v, want when Azure took it, %s", row["sentAt"], stamp(taken))
	}
	s.passes(4 * time.Minute)
	if told := s.mail.told(); !slices.Equal(told, []string{"app-1", "app-other", "app-2"}) {
		t.Errorf("posted %v", told)
	}
}

// The same stop, and another address for the team by the next pass: the email
// that went is not sent again to the new one.
func TestAStopAndANewAddressSendNothingTwice(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.fail = func(stmt string) error {
		if strings.HasPrefix(stmt, "mutation ") {
			return errors.New("the connection went away")
		}
		return nil
	}
	s.pass()
	taken := s.now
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

// A receipt that cannot be read leaves its notice as it is, for the next pass.
// The others are still asked about, and the next application is told of.
func TestAReceiptThatCannotBeReadIsAskedAgain(t *testing.T) {
	for _, unread := range []string{"report", "outcome"} {
		s := newShop(t)
		s.applies(theStore, "app-1")
		s.applies(theStore, "app-2")
		s.passes(4 * time.Minute)
		s.now = s.now.Add(8 * time.Minute)
		s.mail.unread = unread
		s.applies(theStore, "app-3")
		if counted := s.pass(); !reflect.DeepEqual(counted, map[string]any{"sent": 1.0, "failed": 2.0}) {
			t.Errorf("%s: the pass counted %v", unread, counted)
		}
		s.stands("app-1", "sent", "")
		s.stands("app-3", "sent", "")
		if lines := s.log.String(); strings.Count(lines, "\n") != 1 || !strings.Contains(lines, NoticesWaitLine) || !strings.Contains(lines, `"notices":2`) {
			t.Errorf("%s: the log holds %s", unread, lines)
		}
		s.mail.unread = ""
		s.mail.kept("app-1").report = "delivered"
		s.passes(2 * time.Minute)
		if row := s.stands("app-1", "delivered", ""); row["statusAt"] != stamp(s.now) {
			t.Errorf("a report with no time of its own is of %v, want now", row["statusAt"])
		}
	}
	// Nor does it matter when the notices to ask about cannot be read at all.
	s := newShop(t)
	s.applies(theStore, "app-1")
	s.fail = func(stmt string) error {
		if strings.HasPrefix(stmt, "query applicationNoticesDue(") {
			return errors.New("the read timed out")
		}
		return nil
	}
	if counted := s.pass(); !reflect.DeepEqual(counted, map[string]any{"sent": 1.0, "failed": 1.0}) {
		t.Errorf("the pass counted %v", counted)
	}
}

// While Azure cannot be reached, what became of the emails already out is
// still recorded, for every store.
func TestAnOutageStopsNoSettling(t *testing.T) {
	s := newShop(t)
	s.another("store-two")
	s.applies("store-two", "app-other")
	s.pass()
	s.applies(theStore, "app-1")
	s.mail.answer = func(email.Message) error { return unreachable }
	s.mail.receipts["client-of-store-two wholesale-notice:received:app-other"].report = "delivered"
	s.passes(4 * time.Minute)
	s.stands("app-1", "held", "unavailable")
	s.stands("app-other", "delivered", "")
}

// Two passes can run at once when the schedule's lease moves. The one whose
// write finds the row changed leaves it to the other, with any line for a person,
// and goes on.
func TestANoticeAnotherPassRecordedIsLeftToIt(t *testing.T) {
	for _, answer := range []error{nil, refusedMail} {
		s := newShop(t)
		s.applies(theStore, "app-1")
		s.applies(theStore, "app-2")
		s.mail.answer = func(msg email.Message) error {
			if strings.HasSuffix(msg.IntentID, ":app-1") {
				return answer
			}
			return nil
		}
		s.fail = func(stmt string) error {
			if strings.HasPrefix(stmt, "mutation ") && strings.Contains(stmt, "app-1") {
				s.notices["app-1"] = map[string]any{"id": noticeConcept + ":app-1-received", "applicationId": "app-1", "storeId": theStore, "appliedAt": s.apps[0]["submittedAt"],
					"status": "delivered", "reason": "", "createdAt": stamp(s.now)}
				return fmt.Errorf("write: %w", memql.ErrRowVersionChanged)
			}
			return nil
		}
		if counted := s.pass(); counted["failed"] != 0.0 {
			t.Errorf("the pass counted %v", counted)
		}
		s.passes(2 * time.Minute)
		s.stands("app-1", "delivered", "")
		s.stands("app-2", "sent", "")
		if s.log.Len() != 0 {
			t.Errorf("when Azure answered %v the log holds %s", answer, s.log)
		}
	}
}

// A pass that is ended keeps what it learned of the email that was out, and
// answers that it was ended.
func TestAPassThatIsEndedKeepsWhatItLearned(t *testing.T) {
	s := newShop(t)
	s.applies(theStore, "app-1")
	ctx, end := context.WithCancel(asTheSchedule())
	s.mail.answer = func(email.Message) error { end(); return nil }
	if _, err := s.p.notifyTeam(ctx, nil, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("an ended pass answered %v", err)
	}
	s.stands("app-1", "sent", "")
}

// ---------------------------------------------------------------------------
// Who runs the pass, and as whom
// ---------------------------------------------------------------------------

// The pace the pass counts on is the schedule's.
func TestTheScheduleKeepsThePace(t *testing.T) {
	declared, err := tree.ReadFile("automations.memql")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf(`schedule="0 */%d * * * *"`, int(noticePace.Minutes())); !strings.Contains(string(declared), want) {
		t.Errorf("no schedule of the app says %s", want)
	}
}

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

package pipelines

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/email"
)

// technicalPeople is an engine that knows some sources, everybody on the instance, and the senders of
// its organization.
type technicalPeople struct {
	trackedSource
	sources, people, senders []map[string]any
	closed                   bool              // the organization of the sources is archived
	denied                   string            // a right that no Developer holds
	away                     string            // the source that cannot be read the next time somebody is asked about it
	names                    map[string]string // of the organizations
}

func (e *technicalPeople) Execute(ctx context.Context, call string) (*memql.ExecuteResult, error) {
	asked, with := runCall.FindStringSubmatch(call), map[string]string{}
	for _, argument := range textArgument.FindAllStringSubmatch(call, -1) {
		with[argument[1]] = argument[2]
	}
	ac, _ := auth.AccessFromContext(ctx)
	if ac == nil || !ac.Synthetic && asked[2] != "packageById" {
		return nil, errors.New("asked in the name of a person: " + call)
	}
	if asked[2] == e.unread {
		return nil, errors.New("the database does not answer")
	}
	answer := func(all []map[string]any, keep func(map[string]any) bool) (*memql.ExecuteResult, error) {
		var rows []map[string]any
		for _, row := range all {
			if keep(row) {
				rows = append(rows, maps.Clone(row))
			}
		}
		return memql.NewResultWithOutput(rows), nil
	}
	switch asked[2] {
	case "packagesTrackingRepos":
		return answer(e.sources, func(map[string]any) bool { return true })
	case "packageById": // as whoever asks is shown it
		if same(with["packageId"], e.away) {
			e.away = ""
			return nil, errors.New("the database does not answer")
		}
		return answer(e.sources, func(row map[string]any) bool {
			return same(value(row, "id"), with["packageId"]) && !slices.Contains(strings.Fields(value(row, "hiddenFrom")), memql.BareShortId(ac.UserId))
		})
	case "activeUsers":
		return answer(e.people, func(row map[string]any) bool { return row["active"] != false && value(row, "role") == with["role"] })
	case "userByIdSystem":
		return answer(e.people, func(row map[string]any) bool { return row["active"] != false && same(value(row, "id"), with["userId"]) })
	case "clientAccountById":
		return answer([]map[string]any{{"id": with["accountId"], "name": e.names[with["accountId"]], "status": map[bool]string{true: "archived", false: "active"}[e.closed]}}, func(map[string]any) bool { return true })
	case "senderIdentitiesForAccount":
		return answer(e.senders, func(row map[string]any) bool { return same(value(row, "accountId"), with["accountId"]) })
	case "recordSourceConnectionTold":
		at := slices.IndexFunc(e.sources, func(row map[string]any) bool { return same(value(row, "id"), with["packageId"]) })
		if at < 0 || !memql.HasRowVersionFence(ctx, packageConcept, value(e.sources[at], "id")) {
			return nil, memql.ErrRowVersionChanged
		}
		e.sources[at]["connectionToldAt"] = with["connectionToldAt"]
		return nil, nil
	}
	return nil, errors.New("not a call of a letter: " + call)
}

// post keeps the letters that it takes, by their delivery, as the email app does: one that it has
// taken is not taken again, whatever it says by now.
type post struct {
	taken   map[string]email.Message
	from    map[string]email.SendAs
	fails   func(to string) error
	handed  int
	unsure  bool // what became of a letter is not known
	nowhere bool // there is no record to ask
}

func (p *post) Send(ctx context.Context, msg email.Message, as email.SendAs) error {
	if _, limited := ctx.Deadline(); !limited {
		return errors.New("a letter without a limit of time")
	}
	p.handed++
	if before, ok := p.taken[msg.IntentID]; ok {
		if before.TextBody == msg.TextBody {
			return nil
		}
		return &email.SendError{Permanent: true, HeldEarlier: true, Detail: "another letter went under this delivery"}
	}
	if p.fails != nil {
		if err := p.fails(msg.To); err != nil {
			return err
		}
	}
	p.taken[msg.IntentID], p.from[msg.IntentID] = msg, as
	return nil
}

func (p *post) DeliveryOutcome(_ context.Context, msg email.Message, _ email.SendAs) (email.Outcome, error) {
	if _, ok := p.taken[msg.IntentID]; ok && !p.unsure {
		return email.OutcomeAccepted, nil
	}
	return email.OutcomeUnknown, nil
}

func (p *post) to() []string {
	var to []string
	for _, msg := range p.taken {
		to = append(to, msg.To)
	}
	slices.Sort(to)
	return to
}

// endedSources are an instance on which the connections of two sources have ended at one check, and
// of one at an earlier one that everybody was told of. A fourth works.
func endedSources(t *testing.T) (*technicalPeople, *Sources, *post, context.Context) {
	t.Helper()
	t.Setenv("MEMQL_IDENTITY_BROWSER_FROM", "")
	const at, before, account = "2026-01-02T03:00:00Z", "2026-01-01T03:00:00Z", "v1:accounts:account:self"
	source := func(id, why, since, told string) map[string]any {
		row := map[string]any{"id": packageConcept + ":" + id, "accountId": account, "sourceKind": "repo", "status": "active", "repoUrl": "https://github.com/example/" + id,
			"credentialId": credentialConcept + ":" + id, "createdAt": "2026-01-02T03:04:05Z", "ownerUserId": userConcept + ":adder", "connectedBy": userConcept + ":reader"}
		if why != "" {
			row["connectionEnded"], row["connectionEndedAt"], row["connectionToldAt"] = why, since, told
		}
		return row
	}
	person := func(id, role string) map[string]any {
		return map[string]any{"id": userConcept + ":" + id, "role": role, "active": true, "primaryEmail": id + "@example.test"}
	}
	e := &technicalPeople{
		sources: []map[string]any{source("shop", EndedPerson, at, ""), source("blog", EndedRefused, at, ""), source("told", EndedRevoked, before, before), source("works", "", "", "")},
		people:  []map[string]any{person("owner", "owner"), person("dev", "developer"), person("member", "member"), person("viewer", "viewer")},
		senders: []map[string]any{
			{"accountId": account, "address": "off@example.test", "status": "disabled"}, {"accountId": account, "address": "hello@example.test", "fromName": "Example", "status": "active"},
			{"accountId": account, "address": "older@example.test", "status": "active"}, {"accountId": "v1:accounts:account:client", "address": "client@example.test", "status": "active"}},
	}
	p := &post{taken: map[string]email.Message{}, from: map[string]email.SendAs{}}
	s := &Sources{engine: e, mailer: p, capable: func(ctx context.Context, _, verb, part string) bool {
		ac, _ := auth.AccessFromContext(ctx)
		return ac != nil && !ac.Synthetic && (ac.Role == auth.RoleOwner || technical(ac.Role) && verb+" "+part != e.denied) &&
			slices.Contains([]string{"execute app:pipelines/repositories", "execute app:deployables/deploy", "read app:deployables", "read data"}, verb+" "+part)
	}}
	instance, err := memql.ContextAsInstance(t.Context(), pollActor)
	if err != nil {
		t.Fatal(err)
	}
	return e, s, p, instance
}

// StandingOf and HoldersOf are asked where places decide.
func (e *technicalPeople) StandingOf(ctx context.Context, id string) (auth.Standing, error) {
	if err := e.placeUnread(ctx); err != nil {
		return auth.Standing{}, err
	}
	for _, person := range e.people {
		if same(value(person, "id"), id) {
			return auth.Standing{Place: placeFor(person)}, nil
		}
	}
	return auth.Standing{}, nil
}

func (e *technicalPeople) HoldersOf(_ context.Context, app, permission string) ([]string, error) {
	if e.unread == "activeUsers" {
		return nil, errors.New("the people cannot be read")
	}
	var holders []string
	for _, person := range e.people {
		if (auth.Standing{Place: placeFor(person)}).HoldsPermission(app, permission) {
			holders = append(holders, memql.BareShortId(value(person, "id")))
		}
	}
	return holders, nil
}

func (e *technicalPeople) told(id string) bool {
	at := slices.IndexFunc(e.sources, func(row map[string]any) bool { return same(value(row, "id"), id) })
	return value(e.sources[at], "connectionToldAt") != ""
}

// Whoever can connect a source again is told once that its connection has ended: the Instance Owner
// and Developers, each in one letter about everything that the same check found. The letter says what
// it is about, why, that the websites stay as they are, and what to do. It names nobody.
func TestTheTechnicalSideIsToldOnceOfEndedConnections(t *testing.T) {
	discoverytest.BothWays(t, testTheTechnicalSideIsToldOnceOfEndedConnections)
}

func testTheTechnicalSideIsToldOnceOfEndedConnections(t *testing.T) {
	e, s, p, instance := endedSources(t)
	if err := s.tellOfEnded(instance); err != nil {
		t.Fatal(err)
	}
	if to := p.to(); !slices.Equal(to, []string{"dev@example.test", "owner@example.test"}) {
		t.Errorf("the letters went to %q", to)
	}
	why := "whoever connected it no longer has a technical role in its organization."
	if auth.PlacesDecide() {
		why = "whoever connected it may no longer connect repositories in its organization."
	}
	opens := "Repository connection"
	if auth.PlacesDecide() {
		opens = "open Deployables"
	}
	for id, msg := range p.taken {
		if as := p.from[id]; as.Address != "hello@example.test" || as.AccountID != "self" {
			t.Errorf("a letter comes from %+v", as)
		}
		for _, says := range []string{"example/shop: " + why, "example/blog: GitHub no longer accepts its connection",
			"stay as they are", opens, "Package placements", "a GitHub connection of your own"} {
			if !strings.Contains(msg.TextBody, says) {
				t.Errorf("the letter does not say %q: %s", says, msg.TextBody)
			}
		}
		if strings.Contains(msg.TextBody, "example/told") || strings.Contains(msg.TextBody, "example/works") || strings.Contains(msg.TextBody, "@") || strings.Contains(msg.TextBody, "adder") || strings.Contains(msg.TextBody, "reader") {
			t.Errorf("the letter says too much: %s", msg.TextBody)
		}
		if msg.Subject != "2 repositories need another GitHub connection" || !msg.Revised || !msg.RetriesUnreached || msg.Tracked {
			t.Errorf("the letter %q, revised %v, tried again %v, tracked %v", msg.Subject, msg.Revised, msg.RetriesUnreached, msg.Tracked)
		}
	}
	if !e.told("shop") || !e.told("blog") {
		t.Error("the sources do not say that everybody was told")
	}
	handed := p.handed
	if err := s.tellOfEnded(instance); err != nil || p.handed != handed {
		t.Errorf("another check: %v, and %d letters more", err, p.handed-handed)
	}
	// It worked again, and has ended once more.
	e.sources[0]["connectionEndedAt"], e.sources[0]["connectionToldAt"] = "2026-01-05T03:00:00Z", ""
	if err := s.tellOfEnded(instance); err != nil || p.handed != handed+2 || len(p.taken) != 4 {
		t.Errorf("a new ending: %v, and %d letters more", err, p.handed-handed)
	}
	for id, msg := range p.taken {
		if strings.Contains(id, "2026-01-05") && (msg.Subject != "example/shop needs another GitHub connection" || strings.Contains(msg.TextBody, "example/blog")) {
			t.Errorf("the letter about one source: %q %s", msg.Subject, msg.TextBody)
		}
	}
}

// A letter that did not go out is written again at the next check, to whoever did not get it. The
// sources say that everybody was told only once that is so. What cannot be read is no reason to leave
// anybody out.
func TestALetterAboutAnEndedConnectionIsTriedUntilItIsTaken(t *testing.T) {
	discoverytest.BothWays(t, testALetterAboutAnEndedConnectionIsTriedUntilItIsTaken)
}

func testALetterAboutAnEndedConnectionIsTriedUntilItIsTaken(t *testing.T) {
	busy, refused := &email.SendError{Throttled: true, NotAccepted: true, RetryAfter: time.Minute}, &email.SendError{Permanent: true, NotAccepted: true, StatusCode: 400}
	unconfigured := &email.SendError{Permanent: true, NotAccepted: true, Cause: email.ErrNotConfigured}
	for what, c := range map[string]struct {
		happens, over func(e *technicalPeople, s *Sources, p *post)
		first         []string // who has a letter after the first check
		told          bool     // that check has told everybody
	}{
		"no email connection": {func(_ *technicalPeople, _ *Sources, p *post) {
			p.fails = func(string) error { return unconfigured }
		}, func(_ *technicalPeople, _ *Sources, p *post) { p.fails = nil }, nil, false},
		"the key is refused": {func(_ *technicalPeople, _ *Sources, p *post) {
			p.fails = func(string) error { return &email.SendError{Permanent: true, NotAccepted: true, StatusCode: 401} }
		}, func(_ *technicalPeople, _ *Sources, p *post) { p.fails = nil }, nil, false},
		"no email app": {func(_ *technicalPeople, s *Sources, _ *post) { s.mailer = nil }, func(_ *technicalPeople, s *Sources, p *post) { s.mailer = p }, nil, false},
		"no sender": {func(e *technicalPeople, _ *Sources, _ *post) { e.senders = e.senders[:1] },
			func(e *technicalPeople, _ *Sources, _ *post) {
				e.senders = append(e.senders, map[string]any{"accountId": "v1:accounts:account:self", "address": "hello@example.test", "status": "active"})
			}, nil, false},
		"busy for one": {func(_ *technicalPeople, _ *Sources, p *post) {
			p.fails = func(to string) error {
				if to == "dev@example.test" {
					return busy
				}
				return nil
			}
		}, func(_ *technicalPeople, _ *Sources, p *post) { p.fails = nil }, []string{"owner@example.test"}, false},
		"the email connection is gone for one": {func(_ *technicalPeople, _ *Sources, p *post) {
			p.fails = func(to string) error {
				if to == "dev@example.test" {
					return unconfigured
				}
				return nil
			}
		}, func(_ *technicalPeople, _ *Sources, p *post) { p.fails = nil }, []string{"owner@example.test"}, false},
		"the key is refused for one": {func(_ *technicalPeople, _ *Sources, p *post) {
			p.fails = func(to string) error {
				if to == "dev@example.test" {
					return &email.SendError{Permanent: true, NotAccepted: true, StatusCode: 401}
				}
				return nil
			}
		}, func(_ *technicalPeople, _ *Sources, p *post) { p.fails = nil }, []string{"owner@example.test"}, false},
		"refused for one for good": {func(_ *technicalPeople, _ *Sources, p *post) {
			p.fails = func(to string) error {
				if to == "dev@example.test" {
					return refused
				}
				return nil
			}
		}, nil, []string{"owner@example.test"}, true},
		"refused for everybody":           {func(_ *technicalPeople, _ *Sources, p *post) { p.fails = func(string) error { return refused } }, func(_ *technicalPeople, _ *Sources, p *post) { p.fails = nil }, nil, false},
		"the people cannot be read":       {func(e *technicalPeople, _ *Sources, _ *post) { e.unread = "activeUsers" }, func(e *technicalPeople, _ *Sources, _ *post) { e.unread = "" }, nil, false},
		"the organization cannot be read": {func(e *technicalPeople, _ *Sources, _ *post) { e.unread = "clientAccountById" }, func(e *technicalPeople, _ *Sources, _ *post) { e.unread = "" }, nil, false},
		"what they see cannot be read":    {func(e *technicalPeople, _ *Sources, _ *post) { e.unread = "packageById" }, func(e *technicalPeople, _ *Sources, _ *post) { e.unread = "" }, nil, false},
		"what they may cannot be read":    {func(e *technicalPeople, _ *Sources, _ *post) { e.unread = "userByIdSystem" }, func(e *technicalPeople, _ *Sources, _ *post) { e.unread = "" }, nil, false},
		"it cannot be written down": {func(e *technicalPeople, _ *Sources, _ *post) { e.unread = "recordSourceConnectionTold" }, func(e *technicalPeople, _ *Sources, _ *post) { e.unread = "" },
			[]string{"dev@example.test", "owner@example.test"}, false},
	} {
		if auth.PlacesDecide() && what == "what they see cannot be read" {
			continue // whoever may connect one sees them all
		}
		e, s, p, instance := endedSources(t)
		c.happens(e, s, p)
		err := s.tellOfEnded(instance)
		if err == nil || !slices.Equal(p.to(), c.first) || e.told("shop") != c.told {
			t.Errorf("%s: %v, letters to %q, told %v", what, err, p.to(), e.told("shop"))
		}
		if c.over == nil {
			continue
		}
		c.over(e, s, p)
		// Meanwhile one of them was connected again, so that the letter is about the other alone.
		delete(e.sources[1], "connectionEnded")
		if err := s.tellOfEnded(instance); err != nil || !slices.Equal(p.to(), []string{"dev@example.test", "owner@example.test"}) || !e.told("shop") {
			t.Errorf("%s, and it is over: %v, letters to %q, told %v", what, err, p.to(), e.told("shop"))
		}
	}
}

// severalSources is an instance whose sources are checked, and that knows whom to tell of them.
type severalSources struct {
	*technicalPeople
	checked []*trackedSource
}

func (e *severalSources) Execute(ctx context.Context, call string) (*memql.ExecuteResult, error) {
	for _, one := range e.checked {
		if strings.Contains(call, value(one.source, "id")) {
			return one.Execute(ctx, call)
		}
	}
	return e.technicalPeople.Execute(ctx, call)
}

// What one check finds ended has ended at one moment, and is one letter to each reader. A letter that
// did not go out goes with a later check, which finds nothing new.
func TestACheckWritesOneLetterAboutAllThatItFound(t *testing.T) {
	discoverytest.BothWays(t, testACheckWritesOneLetterAboutAllThatItFound)
}

func testACheckWritesOneLetterAboutAllThatItFound(t *testing.T) {
	people, letters, p, instance := endedSources(t)
	first, s, _ := sourceOf(t)
	second, _, _ := sourceOf(t)
	second.source["id"] = packageConcept + ":p2"
	second.source["repoUrl"] = "https://github.com/example/second"
	people.sources = []map[string]any{first.source, second.source}
	people.people = append(people.people, map[string]any{"id": "v1:identity:user:u1", "role": "viewer", "active": true})
	for _, source := range people.sources {
		source["credentialId"] = credentialConcept + ":one"
	}
	s.engine, s.mailer, s.capable = &severalSources{people, []*trackedSource{first, second}}, p, letters.capable
	p.fails = func(to string) error {
		if to == "dev@example.test" {
			return &email.SendError{Throttled: true, NotAccepted: true, RetryAfter: time.Minute}
		}
		return nil
	}
	look := func() {
		t.Helper()
		if _, err := s.poll(auth.ContextWithInternalOrigin(instance), nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	look()
	if at := value(first.source, "connectionEndedAt"); at == "" || at != value(second.source, "connectionEndedAt") {
		t.Errorf("one check finds one source ended at %q and the other at %q", at, value(second.source, "connectionEndedAt"))
	}
	if value(first.source, "connectionToldAt") != "" || !slices.Equal(p.to(), []string{"owner@example.test"}) {
		t.Errorf("letters went to %q, and the source says that everybody was told at %q", p.to(), value(first.source, "connectionToldAt"))
	}
	p.fails = nil
	look()
	if value(first.source, "connectionToldAt") == "" || value(second.source, "connectionToldAt") == "" || !slices.Equal(p.to(), []string{"dev@example.test", "owner@example.test"}) {
		t.Errorf("after the next check letters went to %q, and the sources say that everybody was told at %q and %q", p.to(), value(first.source, "connectionToldAt"), value(second.source, "connectionToldAt"))
	}
	for _, msg := range p.taken {
		if !strings.Contains(msg.TextBody, "example/sample") || !strings.Contains(msg.TextBody, "example/second") {
			t.Errorf("the letter to %s is not about both: %s", msg.To, msg.TextBody)
		}
	}
}

// What somebody can connect may be known of one source and not of another at that moment. They get no
// letter about the first alone: it would be their only one, because none is sent a second time.
func TestALetterIsNotAboutHalfOfWhatEnded(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, away := range []string{"shop", "blog"} {
		e, s, p, instance := endedSources(t)
		e.away = packageConcept + ":" + away
		if err := s.tellOfEnded(instance); err == nil || len(p.taken) != 1 || e.told("shop") || e.told("blog") {
			t.Errorf("without %s: %v, %d letters, everybody was told of shop %v, of blog %v", away, err, len(p.taken), e.told("shop"), e.told("blog"))
		}
		if err := s.tellOfEnded(instance); err != nil || len(p.taken) != 2 || !e.told("shop") || !e.told("blog") {
			t.Errorf("after %s could not be read: %v, %d letters, everybody was told of shop %v, of blog %v", away, err, len(p.taken), e.told("shop"), e.told("blog"))
		}
		for _, msg := range p.taken {
			if !strings.Contains(msg.TextBody, "example/shop") || !strings.Contains(msg.TextBody, "example/blog") {
				t.Errorf("after %s could not be read the letter to %s is about %s", away, msg.To, msg.TextBody)
			}
		}
	}
}

// While it is not known whether a letter went out, nobody is said to have been told, and none goes out
// again.
func TestALetterInDoubtIsNotSentAgain(t *testing.T) {
	discoverytest.BothWays(t, testALetterInDoubtIsNotSentAgain)
}

func testALetterInDoubtIsNotSentAgain(t *testing.T) {
	e, s, p, instance := endedSources(t)
	p.fails = func(string) error { return nil }
	if err := s.tellOfEnded(instance); err != nil {
		t.Fatal(err)
	}
	e.sources[0]["connectionToldAt"], e.sources[1]["connectionEnded"], p.unsure = "", "", true
	if err := s.tellOfEnded(instance); err == nil || e.told("shop") || len(p.taken) != 2 {
		t.Errorf("%v, told %v, %d letters", err, e.told("shop"), len(p.taken))
	}
}

// Only people who are there and can connect a source again get a letter: with a role on the technical
// side, not suspended, with an address. Where nobody can, that is said, and the source goes on saying
// that nobody was told.
func TestNobodyElseIsToldOfAnEndedConnection(t *testing.T) {
	discoverytest.BothWays(t, testNobodyElseIsToldOfAnEndedConnection)
}

func testNobodyElseIsToldOfAnEndedConnection(t *testing.T) {
	for what, c := range map[string]struct {
		happens func(e *technicalPeople)
		to      []string
	}{
		"a developer is suspended":         {func(e *technicalPeople) { e.people[1]["suspendedAt"] = "2026-01-01T00:00:00Z" }, []string{"owner@example.test"}},
		"a developer is gone":              {func(e *technicalPeople) { e.people[1]["active"] = false }, []string{"owner@example.test"}},
		"a developer has no address":       {func(e *technicalPeople) { e.people[1]["primaryEmail"] = "" }, []string{"owner@example.test"}},
		"a developer has a broken address": {func(e *technicalPeople) { e.people[1]["primaryEmail"] = "dev@example.test\r\nBcc: other@example.test" }, []string{"owner@example.test"}},
		"a developer adds no repositories": {func(e *technicalPeople) { e.denied = "execute app:pipelines/repositories" }, []string{"owner@example.test"}},
		"a developer deploys nothing":      {func(e *technicalPeople) { e.denied = "execute app:deployables/deploy" }, []string{"owner@example.test"}},
		"nobody is there":                  {func(e *technicalPeople) { e.people = e.people[2:] }, nil},
	} {
		if auth.PlacesDecide() && (what == "a developer adds no repositories" || what == "a developer deploys nothing") {
			continue // they are a Manager, and hold every permission
		}
		e, s, p, instance := endedSources(t)
		c.happens(e)
		err := s.tellOfEnded(instance)
		if (err != nil) != (c.to == nil) || !slices.Equal(p.to(), c.to) || e.told("shop") != (c.to != nil) {
			t.Errorf("%s: %v, letters to %q, told %v", what, err, p.to(), e.told("shop"))
		}
	}
}

// A letter is about what its reader is shown: a Developer is not shown what another one added, so they
// are not told of it, and could not connect it. Whoever added it is told, and so is the Instance Owner.
func TestALetterIsAboutWhatItsReaderIsShown(t *testing.T) {
	discoverytest.RolesDecide(t)
	e, s, p, instance := endedSources(t)
	e.people = append(e.people, map[string]any{"id": userConcept + ":adder", "role": "developer", "active": true, "primaryEmail": "adder@example.test"})
	e.sources[0]["hiddenFrom"] = "dev"
	if err := s.tellOfEnded(instance); err != nil || !e.told("shop") || !e.told("blog") {
		t.Fatalf("%v, told %v and %v", err, e.told("shop"), e.told("blog"))
	}
	about := map[string]string{}
	for _, msg := range p.taken {
		for _, one := range []string{"shop", "blog"} {
			if strings.Contains(msg.TextBody, "example/"+one) {
				about[msg.To] += one
			}
		}
	}
	if want := map[string]string{"owner@example.test": "shopblog", "adder@example.test": "shopblog", "dev@example.test": "blog"}; !maps.Equal(about, want) {
		t.Errorf("the letters are about %v, want %v", about, want)
	}
}

// The Instance Owner is told of every source. One in an organization where they have no technical role
// they cannot connect, and are not shown. Of that one the letter says how many there are, in which
// organization, and that somebody there has to do it. It does not name the repository.
func TestTheInstanceOwnerIsToldOfWhatTheyCannotConnect(t *testing.T) {
	discoverytest.RolesDecide(t)
	const client, how = "v1:accounts:account:client", "a GitHub connection of your own"
	for what, c := range map[string]struct {
		theirs       int // so many of the two sources are the client's
		name         string
		subject      string
		says, silent []string
		developer    bool // has a letter too
	}{
		"one of two":          {1, "Example Client", "2 repositories need another GitHub connection", []string{"example/blog", "1 repository of Example Client. You have no technical role there, so somebody who has one needs to connect it again.", "every repository named here", how}, []string{"example/shop"}, true},
		"both":                {2, "Example Client", "2 repositories need another GitHub connection", []string{"2 repositories of Example Client. You have no technical role there, so somebody who has one needs to connect them again."}, []string{"example/", "Package placements", how}, false},
		"a name that is none": {1, "Example\r\nBcc: other@example.test", "2 repositories need another GitHub connection", []string{"1 repository of another organization"}, []string{"Bcc"}, true},
	} {
		e, s, p, instance := endedSources(t)
		e.names = map[string]string{client: c.name}
		for _, source := range e.sources[:c.theirs] {
			source["accountId"], source["hiddenFrom"] = client, "owner dev"
		}
		if err := s.tellOfEnded(instance); err != nil || !e.told("shop") || !e.told("blog") {
			t.Errorf("%s: %v, told %v and %v", what, err, e.told("shop"), e.told("blog"))
		}
		to := []string{"owner@example.test"}
		if c.developer {
			to = []string{"dev@example.test", "owner@example.test"}
		}
		if !slices.Equal(p.to(), to) {
			t.Errorf("%s: letters to %q", what, p.to())
		}
		for _, msg := range p.taken {
			if msg.To != "owner@example.test" {
				if strings.Contains(msg.TextBody, "example/shop") || strings.Contains(msg.TextBody, "Client") {
					t.Errorf("%s: a Developer reads %s", what, msg.TextBody)
				}
				continue
			}
			for _, part := range append(slices.Clone(c.says), "stay as they are") {
				if !strings.Contains(msg.TextBody, part) {
					t.Errorf("%s: the letter does not say %q: %s", what, part, msg.TextBody)
				}
			}
			for _, part := range c.silent {
				if strings.Contains(msg.TextBody+msg.Subject, part) {
					t.Errorf("%s: the letter says %q: %s", what, part, msg.TextBody)
				}
			}
			if msg.Subject != c.subject {
				t.Errorf("%s: the letter is called %q", what, msg.Subject)
			}
		}
	}
	// One alone: the letter is called by its organization.
	e, s, p, instance := endedSources(t)
	e.names, e.sources = map[string]string{client: "Example Client"}, e.sources[:1]
	e.sources[0]["accountId"], e.sources[0]["hiddenFrom"] = client, "owner dev"
	if err := s.tellOfEnded(instance); err != nil || len(p.taken) != 1 {
		t.Fatal(err, len(p.taken))
	}
	for _, msg := range p.taken {
		if msg.Subject != "A repository of Example Client needs another GitHub connection" {
			t.Errorf("the letter is called %q", msg.Subject)
		}
	}
}

// Nobody hears of the sources of an organization that is archived. It is left alone.
func TestNobodyIsToldOfTheSourcesOfAClosedOrganization(t *testing.T) {
	e, s, p, instance := endedSources(t)
	e.closed = true
	if err := s.tellOfEnded(instance); err != nil || p.handed != 0 || e.told("shop") {
		t.Errorf("%v, %d letters, told %v", err, p.handed, e.told("shop"))
	}
}

// The letters come from the address of the sign-in letters where the node knows it, and are no less
// the instance's own.
func TestTheLettersComeFromTheInstancesOwnAddress(t *testing.T) {
	discoverytest.BothWays(t, testTheLettersComeFromTheInstancesOwnAddress)
}

func testTheLettersComeFromTheInstancesOwnAddress(t *testing.T) {
	_, s, p, instance := endedSources(t)
	t.Setenv("MEMQL_IDENTITY_BROWSER_FROM", "login@example.test")
	if err := s.tellOfEnded(instance); err != nil || len(p.from) != 2 {
		t.Fatal(err, len(p.from))
	}
	for _, as := range p.from {
		if as.Address != "login@example.test" || as.AccountID != "self" {
			t.Errorf("a letter comes from %+v", as)
		}
	}
}

package pipelines

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// connected gives the source a GitHub connection of the person who registered it.
func (e *trackedSource) connected(t *testing.T) {
	t.Helper()
	t.Setenv(secret.EnvMasterKey, strings.Repeat("12", 32))
	sealed, _, err := secret.Encrypt("fixture")
	if err != nil {
		t.Fatal(err)
	}
	e.connection = map[string]any{"id": credentialConcept + ":one", "ownerUserId": "v1:identity:user:u1", "host": "github.com", "status": "active", "encryptedValue": sealed}
	e.source["credentialId"] = credentialConcept + ":one"
}

// answers has GitHub answer every request with this.
func (s *Sources) answers(status int, body string, header http.Header) {
	s.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: header, Request: r}, nil
	})
}

// A source is read with the connection of whoever connected it, and of whoever registered it as long
// as nobody else has. It is read and its use is noted by the instance, in nobody's name.
func TestASourceIsReadWithTheConnectionItWasGiven(t *testing.T) {
	discoverytest.BothWays(t, testASourceIsReadWithTheConnectionItWasGiven)
}

func testASourceIsReadWithTheConnectionItWasGiven(t *testing.T) {
	const registered, other = "v1:identity:user:u1", "v1:identity:user:u2"
	for connectedBy, want := range map[string]string{"": registered, registered: registered, other: other} {
		e, s, asked := sourceOf(t)
		e.connected(t)
		e.source["connectedBy"] = connectedBy
		if got := ReadBy(e.source); got != want {
			t.Errorf("connected by %q it is read by %q, want %q", connectedBy, got, want)
		}
		e.connection["ownerUserId"], e.person["id"] = want, want
		var tokens []string
		github := s.client.Transport
		s.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			tokens = append(tokens, r.Header.Get("Authorization"))
			return github.RoundTrip(r)
		})
		wrote := 0
		e.before = func(string) error { return nil }
		s.SetPublisher(e.publishes(t, s, &wrote))
		if err := e.check(t, s); err != nil || wrote != 1 || *asked == 0 {
			t.Errorf("connected by %q: %v, wrote %d", connectedBy, err, wrote)
		}
		if slices.ContainsFunc(tokens, func(token string) bool { return token != "Bearer fixture" }) {
			t.Errorf("connected by %q GitHub is asked with %q", connectedBy, tokens)
		}
		if e.written["touchSourceCredential"] == 0 || len(e.inTheNameOf) != 0 {
			t.Errorf("connected by %q its use is noted %d times, in the name of %v", connectedBy, e.written["touchSourceCredential"], e.inTheNameOf)
		}
	}
}

// A connection ends when its person has no role on the technical side any more, when it was taken
// back, and when GitHub does not let it see the repository any more. The first check that finds it so
// writes down why and since when. The website stays as it is, and nothing is begun. A later check
// knows of it, and changes nothing until the source can be read again. What GitHub or the database
// did not answer is no ending, and neither is a branch that is gone or a repository that moved.
func TestAConnectionEndsOnceAndIsBackOnceItWorks(t *testing.T) {
	discoverytest.BothWays(t, testAConnectionEndsOnceAndIsBackOnceItWorks)
}

func testAConnectionEndsOnceAndIsBackOnceItWorks(t *testing.T) {
	for what, c := range map[string]struct {
		public  bool // the source is read without a connection
		happens func(e *trackedSource, s *Sources)
		why     string // "" for no ending
	}{
		"they only look":                 {happens: func(e *trackedSource, _ *Sources) { e.person["role"] = "viewer" }, why: "person"},
		"they are gone":                  {happens: func(e *trackedSource, _ *Sources) { e.person["active"] = false }, why: "person"},
		"it was taken back":              {happens: func(e *trackedSource, _ *Sources) { e.connection["status"] = "revoked" }, why: "revoked"},
		"it is not there":                {happens: func(e *trackedSource, _ *Sources) { e.connection = nil }, why: "revoked"},
		"GitHub does not know the token": {happens: func(_ *trackedSource, s *Sources) { s.answers(401, `{"message":"Bad credentials"}`, nil) }, why: "refused"},
		"GitHub forbids it": {happens: func(_ *trackedSource, s *Sources) {
			s.answers(403, `{"message":"Resource not accessible by personal access token"}`, http.Header{"X-Ratelimit-Remaining": {"41"}})
		}, why: "refused"},
		"GitHub does not show the repository":               {happens: func(_ *trackedSource, s *Sources) { s.answers(404, "", nil) }, why: "refused"},
		"GitHub does not show a public repository any more": {public: true, happens: func(_ *trackedSource, s *Sources) { s.answers(404, "", nil) }, why: "refused"},
		"GitHub fails":            {happens: func(_ *trackedSource, s *Sources) { s.answers(502, "", nil) }},
		"GitHub asks to wait":     {happens: func(_ *trackedSource, s *Sources) { s.answers(429, "", nil) }},
		"GitHub has a limit":      {happens: func(_ *trackedSource, s *Sources) { s.answers(403, "", http.Header{"X-Ratelimit-Remaining": {"0"}}) }},
		"the branch is gone":      {happens: func(_ *trackedSource, s *Sources) { s.answers(422, `{"message":"No commit found for SHA: main"}`, nil) }},
		"the repository is empty": {happens: func(_ *trackedSource, s *Sources) { s.answers(409, "", nil) }},
		"the repository moved":    {happens: func(_ *trackedSource, s *Sources) { s.answers(301, "", nil) }},
		"GitHub is not there": {happens: func(_ *trackedSource, s *Sources) {
			s.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("no route") })
		}},
		"their role is not read":                                         {happens: func(e *trackedSource, _ *Sources) { e.unread = "userByIdSystem" }},
		"the connection is not read":                                     {happens: func(e *trackedSource, _ *Sources) { e.unread = "sourceCredentialSealedById" }},
		"their role is not read, and that is said beside the answer":     {happens: func(e *trackedSource, _ *Sources) { e.partly = "userByIdSystem" }},
		"the connection is not read, and that is said beside the answer": {happens: func(e *trackedSource, _ *Sources) { e.partly = "sourceCredentialSealedById" }},
		"the token cannot be opened":                                     {happens: func(e *trackedSource, _ *Sources) { e.connection["encryptedValue"] = "damaged" }},
	} {
		e, s, _ := sourceOf(t)
		if !c.public {
			e.connected(t)
		}
		e.before = func(string) error { return nil }
		wrote := 0
		s.SetPublisher(e.publishes(t, s, &wrote))
		github, person, connection := s.client.Transport, e.person["role"], e.connection
		c.happens(e, s)
		err := e.check(t, s)
		over, ended := errors.AsType[endedConnection](err)
		if err == nil || ended != (c.why != "") || over.why != c.why || over.known {
			t.Errorf("%s: %v, an ending %q, known %v", what, err, over.why, over.known)
		}
		if got := value(e.source, "connectionEnded"); got != c.why || (value(e.source, "connectionEndedAt") != "") != ended {
			t.Errorf("%s: the source says %q since %q", what, got, value(e.source, "connectionEndedAt"))
		}
		if len(e.runs) != 1 || wrote != 0 || e.source["latestKnownVersion"] != nil {
			t.Errorf("%s: %d runs, wrote %d, and the version %v is noted", what, len(e.runs)-1, wrote, e.source["latestKnownVersion"])
		}
		if ended {
			since, writes := e.source["connectionEndedAt"], e.written["recordSourceConnectionEnded"]
			if over, again := errors.AsType[endedConnection](e.check(t, s)); !again || !over.known || e.written["recordSourceConnectionEnded"] != writes || e.source["connectionEndedAt"] != since {
				t.Errorf("%s: a later check answers known %v, and has written it %d times, since %v", what, over.known, e.written["recordSourceConnectionEnded"], e.source["connectionEndedAt"])
			}
		}
		e.unread, e.partly, s.client.Transport, e.person["role"], e.connection = "", "", github, person, connection
		delete(e.person, "active")
		if !c.public {
			e.connected(t)
		}
		if err := e.check(t, s); err != nil || value(e.source, "connectionEnded") != "" || value(e.source, "connectionEndedAt") != "" || wrote != 1 {
			t.Errorf("%s, and it works again: %v, the source says %q, wrote %d", what, err, value(e.source, "connectionEnded"), wrote)
		}
	}
}

// A build can take long. So whether the person of its connection may still add repositories is asked
// again wherever the connection is used after it: before the websites are written from a repository of
// the platform, and for each file of a release. Without that right GitHub is not asked at all.
func TestTheRightOfAConnectionsPersonIsAskedAgainAfterABuild(t *testing.T) {
	discoverytest.BothWays(t, testTheRightOfAConnectionsPersonIsAskedAgainAfterABuild)
}

func testTheRightOfAConnectionsPersonIsAskedAgainAfterABuild(t *testing.T) {
	instance, err := memql.ContextAsInstance(context.Background(), pollActor)
	if err != nil {
		t.Fatal(err)
	}
	asset := packages.ManifestAsset{Path: "icon", Source: "https://github.com/example/sample/releases/download/v1/icon", Size: 1, SHA256: strings.Repeat("0", 64)}
	for what, c := range map[string]struct {
		repository string
		use        func(s *Sources, source map[string]any) error
	}{
		"the platform's": {"https://github.com/MemQL/OS", func(s *Sources, source map[string]any) error { return s.deployAccess(instance, source) }},
		"a release's file": {"https://github.com/example/sample", func(s *Sources, source map[string]any) error {
			_, err := s.ReadReleaseAsset(instance, value(source, "id"), asset)
			return err
		}},
	} {
		for _, may := range []bool{true, false} {
			e, s, _ := sourceOf(t)
			e.connected(t)
			e.source["repoUrl"] = c.repository
			asked := 0
			s.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				asked++
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":42,"full_name":"MemQL/OS","permissions":{"push":true}}`)), Request: r}, nil
			})
			s.capable = func(ctx context.Context, account, verb, resource string) bool {
				ac, _ := auth.AccessFromContext(ctx)
				return may && ac.UserId == value(e.person, "id") && account == value(e.source, "accountId") && verb == "execute" && resource == "app:pipelines/repositories"
			}
			err := c.use(s, e.source)
			if over, ended := errors.AsType[endedConnection](err); ended == may || !may && over.why != EndedPerson || (asked != 0) != may {
				t.Errorf("%s, they may %v: %v, after %d requests", what, may, err, asked)
			}
		}
	}
}

// What somebody may do is asked as they would ask it themself, by the role that they have now and with
// no more trust than their own call gets. Somebody who is gone may do nothing, and is not asked about.
func TestWhatSomebodyMayDoIsAskedAsTheyAreNow(t *testing.T) {
	discoverytest.BothWays(t, testWhatSomebodyMayDoIsAskedAsTheyAreNow)
}

func testWhatSomebodyMayDoIsAskedAsTheyAreNow(t *testing.T) {
	instance, err := memql.ContextAsInstance(t.Context(), pollActor)
	if err != nil {
		t.Fatal(err)
	}
	for role, asks := range map[string]bool{"developer": true, "viewer": true, "": false} {
		e, s, _ := sourceOf(t)
		who, asked := value(e.person, "id"), false
		e.person["role"], e.person["active"] = role, role != ""
		allowed, err := s.asPerson(auth.ContextWithInternalOrigin(instance), who, func(ctx context.Context) (bool, error) {
			asked = true
			ac, _ := auth.AccessFromContext(ctx)
			as := auth.Role(role)
			if auth.PlacesDecide() {
				as = placeFor(e.person).Role()
			}
			if ac == nil || ac.UserId != who || ac.Role != as || ac.Synthetic || auth.OriginFromContext(ctx).IsInternal() || !memql.FreshReadFromContext(ctx) {
				t.Errorf("a %s is asked about as %+v, inside the server %v, from what is stored now %v", role, ac, auth.OriginFromContext(ctx).IsInternal(), memql.FreshReadFromContext(ctx))
			}
			return true, nil
		})
		if err != nil || asked != asks || allowed != asks {
			t.Errorf("role %q: asked %v, allowed %v, %v", role, asked, allowed, err)
		}
	}
}

// What somebody may do, and whether an organization is active, can rest on a read that failed on the
// way. That says neither yes nor no.
func TestAReadThatFailedOnTheWayIsNoAnswer(t *testing.T) {
	instance, err := memql.ContextAsInstance(t.Context(), pollActor)
	if err != nil {
		t.Fatal(err)
	}
	e, s, _ := sourceOf(t)
	for _, answer := range []bool{true, false} {
		allowed, err := s.asPerson(instance, value(e.person, "id"), func(ctx context.Context) (bool, error) {
			auth.NoteReadFailure(ctx, errors.New("the database does not answer"))
			return answer, nil
		})
		if allowed || err == nil {
			t.Errorf("a check that answers %v after such a read: %v, %v", answer, allowed, err)
		}
	}
	e.partly = "clientAccountById"
	if err := s.OrganizationActive(instance, value(e.source, "accountId")); err == nil || errors.Is(err, errOrganizationClosed) {
		t.Errorf("the organization: %v", err)
	}
}

// A run whose node is gone keeps its source from everybody. So a check closes it before anything can
// stop the check: a closed organization, a connection that has ended, a GitHub that is away.
func TestACheckFirstClosesWhatAGoneNodeLeftOpen(t *testing.T) {
	for what, stops := range map[string]func(e *trackedSource, s *Sources){
		"the organization is closed": func(e *trackedSource, _ *Sources) { e.organization["status"] = "archived" },
		"the connection has ended":   func(e *trackedSource, _ *Sources) { e.person["active"] = false },
		"GitHub is away":             func(_ *trackedSource, s *Sources) { s.answers(502, "", nil) },
	} {
		e, s, _ := sourceOf(t)
		e.connected(t)
		e.runs = append([]map[string]any{{"id": deploymentConcept + ":left", "packageId": value(e.source, "id"), "status": "building", "createdAt": "2026-01-02T03:04:05Z"}}, e.runs...)
		stops(e, s)
		if err := e.check(t, s); len(e.runs) != 2 || e.runs[0]["status"] != "abandoned" {
			t.Errorf("%s: %v, %d runs, the newest is %v", what, err, len(e.runs), e.runs[0]["status"])
		}
	}
}

// A source that has nothing new still loses its mark once it can be read again.
func TestTheMarkOfAnEndingIsTakenBackWithoutANewVersion(t *testing.T) {
	e, s, _ := sourceOf(t)
	e.source["deployedVersion"], e.source["latestKnownVersion"], e.source["updateAvailable"] = versionNow, versionNow, false
	e.source["connectionEnded"], e.source["connectionEndedAt"], e.source["connectionToldAt"] = "refused", now(), now()
	if err := e.check(t, s); err != nil || value(e.source, "connectionEnded") != "" || value(e.source, "connectionToldAt") != "" {
		t.Errorf("%v, the source says %q", err, value(e.source, "connectionEnded"))
	}
	if err := e.check(t, s); err != nil || e.written["recordPackageUpstreamVersion"] != 1 {
		t.Errorf("%v, noted %d times", err, e.written["recordPackageUpstreamVersion"])
	}
}

// Whoever builds a source by hand builds it with the connection that it has, whosever that is. Once
// that has ended nothing is built with it, for whoever has it either, and GitHub is not asked.
func TestNobodyBuildsWithAConnectionThatHasEnded(t *testing.T) {
	discoverytest.BothWays(t, testNobodyBuildsWithAConnectionThatHasEnded)
}

func testNobodyBuildsWithAConnectionThatHasEnded(t *testing.T) {
	for _, who := range []string{"v1:identity:user:u1", "v1:identity:user:u2"} {
		for role, builds := range map[string]bool{"developer": true, "viewer": false} {
			e, s, asked := sourceOf(t)
			e.connected(t)
			e.person["role"] = role
			ctx := auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: who, Role: auth.RoleDeveloper})
			_, err := s.Deploy(ctx, map[string]any{"packageId": value(e.source, "id")}, nil)
			if (err == nil) != builds || (*asked != 0) != builds || !builds && !strings.Contains(fmt.Sprint(err), "credential_not_found") {
				t.Errorf("%s builds with the connection of a %s: %v, after %d requests", who, role, err, *asked)
			}
			if _, over := errors.AsType[endedConnection](err); over == builds {
				t.Errorf("%s with the connection of a %s: it has ended: %v", who, role, over)
			}
		}
	}
}

// A repository of the platform goes by what GitHub lets the connection do. The instance checks and
// builds it with the connection of whoever connected it, and once GitHub no longer lets them write
// there, that has ended. A person does it with a connection of their own alone.
func TestAPlatformRepositoryGoesByWhoeverConnectedIt(t *testing.T) {
	instance, err := memql.ContextAsInstance(context.Background(), pollActor)
	if err != nil {
		t.Fatal(err)
	}
	other, err := memql.ContextAsInstance(context.Background(), "system:pipelines:other")
	if err != nil {
		t.Fatal(err)
	}
	as := func(person string) context.Context {
		return auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: person, Role: auth.RoleOwner})
	}
	for what, c := range map[string]struct {
		ctx    context.Context
		grant  string
		allows bool
		why    string
	}{
		"the instance":                           {instance, "push", true, ""},
		"the instance, and they only read there": {instance, "pull", false, "refused"},
		"the instance under another name":        {other, "push", false, ""},
		"whoever connected it":                   {as("v1:identity:user:u2"), "push", true, ""},
		"whoever connected it only reads there":  {as("v1:identity:user:u2"), "pull", false, "refused"},
		"whoever registered it and has no other": {as("v1:identity:user:u1"), "push", false, ""},
	} {
		e, s, _ := sourceOf(t)
		e.connected(t)
		e.connection["ownerUserId"], e.source["connectedBy"], e.source["repoUrl"] = "v1:identity:user:u2", "v1:identity:user:u2", "https://github.com/MemQL/OS"
		s.answers(200, `{"id":42,"full_name":"MemQL/OS","permissions":{"`+c.grant+`":true}}`, nil)
		err := authorizePlatformSource(c.ctx, e, s.client, e.source)
		over, ended := errors.AsType[endedConnection](err)
		if (err == nil) != c.allows || !c.allows && !errors.Is(err, memql.ErrCapabilityNotHeld) || ended != (c.why != "") || over.why != c.why {
			t.Errorf("%s: %v, an ending %q", what, err, over.why)
		}
	}
}

// A build in nobody's name does its one thing. What it writes is listed, and nothing else is written
// in its name, whoever asks.
func TestABuildInNobodysNameWritesNothingElse(t *testing.T) {
	discoverytest.BothWays(t, testABuildInNobodysNameWritesNothingElse)
}

func testABuildInNobodysNameWritesNothingElse(t *testing.T) {
	person := auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: "u1", Role: auth.RoleDeveloper})
	for _, actor := range []string{pollActor, runActor} {
		instance, err := memql.ContextAsInstance(t.Context(), actor)
		if err != nil {
			t.Fatal(err)
		}
		for mutation, writes := range map[string]bool{
			"recordPackageUpstreamVersion": true, "openPackageDeployment": true, "closePackageDeployment": true, "setSiteCandidate": true, "touchSourceCredential": true,
			"createPackage": false, "setPackageAutoDeploy": false, "setSourceConnection": false, "promoteSiteCandidate": false, "revokeSourceCredential": false, "updateSiteStatus": false,
		} {
			err := WritesUnattended(instance, mutation)
			if (err == nil) != writes || !writes && !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("%s writes %s: %v", actor, mutation, err)
			}
			if err := WritesUnattended(person, mutation); err != nil {
				t.Errorf("a person's %s: %v", mutation, err)
			}
			e, s, _ := sourceOf(t)
			fenced, err := sourceFence(instance, e.source)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.write(fenced, mutation, map[string]any{"packageId": "p1"}); (err == nil) != writes || (e.written[mutation] != 0) != writes {
				t.Errorf("%s has written %s %d times: %v", actor, mutation, e.written[mutation], err)
			}
		}
	}
}

package ownersfile

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/internal/licensetest"
	"github.com/MemQL/OS/internal/nodedb"
)

// asked answers as it is told, and keeps what was logged.
type asked struct {
	mu                       sync.Mutex
	standsNow, fresh, logged error
	looks                    int
	entries                  []string
}

func (a *asked) stands(context.Context, *verifier.VerifiedClaims) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.looks++
	return a.standsNow
}
func (a *asked) touched(context.Context, *verifier.VerifiedClaims, time.Time) error { return a.fresh }
func (a *asked) log(_ context.Context, person, bundle string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.logged == nil {
		a.entries = append(a.entries, person+" "+bundle)
	}
	return a.logged
}
func (a *asked) set(err error) { a.mu.Lock(); a.standsNow = err; a.mu.Unlock() }

// slow is a database that keeps each read waiting.
type slow struct {
	nodedb.DB
	begun chan struct{}
	wait  time.Duration
}

func (s slow) BeginTx(ctx context.Context, options *sql.TxOptions) (*sql.Tx, error) {
	if s.begun != nil {
		close(s.begun)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(s.wait):
		return s.DB.BeginTx(ctx, options)
	}
}

var own = verifier.VerifiedClaims{UserId: "olive", SessionId: "s1", Source: verifier.SourceJWT, Class: verifier.ClassUser, Role: "owner"}

// served serves the route with a node's short times, to whoever this is.
func served(t *testing.T, h *route, who *verifier.VerifiedClaims) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle("POST "+Path+"{bundle}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if who != nil {
			r = r.WithContext(verifier.AttachToContext(r.Context(), who))
		}
		h.ServeHTTP(w, r)
	}))
	server := httptest.NewUnstartedServer(mux)
	server.Config.ReadTimeout, server.Config.WriteTimeout = 100*time.Millisecond, 100*time.Millisecond
	server.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	server.Start()
	t.Cleanup(server.Close)
	return server.URL + Path
}

func asks(t *testing.T, address string) (status int, code string, body []byte, err error) {
	t.Helper()
	answer, err := http.Post(address, "", nil)
	if err != nil {
		return 0, "", nil, err
	}
	defer answer.Body.Close()
	body, err = io.ReadAll(answer.Body)
	var said struct{ Code string }
	_ = json.Unmarshal(body, &said)
	return answer.StatusCode, said.Code, body, err
}

func campaigns() *stored { return &stored{rows: map[string][][2]string{}} }

func quiet(a *asked, db nodedb.DB) *route {
	return &route{ask: a, db: db, logger: slog.New(slog.DiscardHandler), look: 10 * time.Millisecond}
}

func TestTheOwnerGetsTheFileAlsoWhileTheAppIsOff(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	licensetest.Names(t)
	a := &asked{}
	// It takes longer than the node gives any other answer.
	at := served(t, quiet(a, slow{DB: sql.OpenDB(campaigns()), wait: 300 * time.Millisecond}), &own)
	status, _, body, err := asks(t, at+"deployables")
	if err != nil || status != http.StatusOK || !strings.Contains(opened(t, body)["contents.json"], `"at"`) {
		t.Errorf("%d, %v", status, err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !slices.Equal(a.entries, []string{"olive deployables"}) || a.looks < 2 {
		t.Errorf("logged %q, looked %d times", a.entries, a.looks)
	}
}

func TestNobodyElseGetsTheFileAndNothingIsLoggedOfThem(t *testing.T) {
	assistant, token := own, own
	assistant.Class, token.Source = verifier.ClassAssistant, verifier.SourcePAT
	for what, tc := range map[string]struct {
		who    *verifier.VerifiedClaims
		ask    *asked
		bundle string
		code   string
		status int
	}{
		"nobody":                       {nil, &asked{}, "deployables", auth.PersonSessionRequired, 403},
		"an agent provider":            {&assistant, &asked{}, "deployables", auth.PersonSessionRequired, 403},
		"a personal token":             {&token, &asked{}, "deployables", auth.PersonSessionRequired, 403},
		"a Manager":                    {&own, &asked{standsNow: notTheOwner}, "deployables", "capability_not_held", 403},
		"whoever has no place":         {&own, &asked{standsNow: hasNoPlace}, "nothing", "no_place", 403},
		"a sign-in of an hour ago":     {&own, &asked{fresh: notFresh}, "deployables", identity.FreshSignInRequiredCode, 403},
		"no such app":                  {&own, &asked{}, "people", "not_found", 404},
		"who asks could not be read":   {&own, &asked{standsNow: fmt.Errorf("%w: away", cannotTell)}, "deployables", "unavailable", 503},
		"the log could not be written": {&own, &asked{logged: errors.New("away")}, "deployables", "unavailable", 503},
	} {
		a := tc.ask
		status, code, body, err := asks(t, served(t, quiet(a, sql.OpenDB(campaigns())), tc.who)+tc.bundle)
		if err != nil || status != tc.status || code != tc.code || len(a.entries) > 0 || bytes.HasPrefix(body, []byte("PK")) {
			t.Errorf("%s: %d %q, %v, logged %q", what, status, code, err, a.entries)
		}
	}
}

func TestADownloadEndsWithTheSessionAndOnlyOneRunsAtATime(t *testing.T) {
	a, begun := &asked{}, make(chan struct{})
	h := quiet(a, slow{sql.OpenDB(campaigns()), begun, time.Minute})
	at := served(t, h, &own)
	done := make(chan error)
	go func() {
		_, _, _, err := asks(t, at+"deployables")
		done <- err
	}()
	<-begun
	if status, code, _, _ := asks(t, at+"deployables"); status != 503 || code != "unavailable" {
		t.Errorf("a second one gets %d %q", status, code)
	}
	a.set(notSignedIn)
	select {
	case err := <-done:
		if err == nil {
			t.Error("the download that was cut looks whole")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the download went on without a session")
	}
	for range 100 {
		if !h.busy.Load() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the node stays busy")
}

// One look that failed says nothing of the Owner. The second one ends it.
func TestALookThatFailedIsMadeAgain(t *testing.T) {
	a := &asked{standsNow: cannotTell}
	ctx, end := context.WithCancelCause(t.Context())
	quiet(a, nil).watch(ctx, &own, end)
	if a.looks != 2 || !errors.Is(context.Cause(ctx), cannotTell) {
		t.Errorf("%d looks, and then %v", a.looks, context.Cause(ctx))
	}
}

func TestTheInstanceKnowsTheOwnerByPlaceAndTouch(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	now := time.Now()
	row := func(kind, id string, fields map[string]any) discoverytest.Row {
		return discoverytest.Row{Kind: "v1:identity:" + kind, ID: id, Fields: fields}
	}
	session := func(id, by string, began time.Time) discoverytest.Row {
		return row("authSession", id, map[string]any{"userId": discoverytest.Person, "identityId": by, "expiresAt": now.Add(time.Hour), "firstAuthenticatedAt": began.UTC().Format(time.RFC3339Nano)})
	}
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "",
		row("identity", "key", map[string]any{"userId": "v1:identity:user:" + discoverytest.Person, "identityType": "passkey", "active": true}),
		row("identity", "letter", map[string]any{"userId": "v1:identity:user:" + discoverytest.Person, "identityType": "magic_link", "active": true}),
		session("fresh", "key", now), session("old", "key", now.Add(-time.Hour)), session("byLetter", "letter", now))
	i := instance{engine, &identity.Store{Engine: engine, Logger: engine.Logger}, engine.Logger, engine.StandingOf}
	for id, want := range map[string]error{"fresh": nil, "old": notFresh, "byLetter": notFresh, "none": notFresh} {
		who := own
		who.UserId, who.SessionId = discoverytest.Person, id
		if err := i.touched(t.Context(), &who, now); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", id, err, want)
		}
	}
	who := own
	who.UserId, who.SessionId = discoverytest.Person, "fresh"
	if err := i.stands(t.Context(), &who); err != nil {
		t.Errorf("the Owner: %v", err)
	}
	for place, want := range map[auth.Place]error{auth.PlaceManager: notTheOwner, auth.PlaceMember: notTheOwner, auth.PlaceNone: hasNoPlace} {
		i.standing = func(context.Context, string) (auth.Standing, error) { return auth.Standing{Place: place}, nil }
		if err := i.stands(t.Context(), &who); !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", place, err, want)
		}
	}
	i.standing = func(context.Context, string) (auth.Standing, error) { return auth.Standing{}, errors.New("away") }
	if err := i.stands(t.Context(), &who); !errors.Is(err, cannotTell) {
		t.Errorf("a place that could not be read: %v", err)
	}
	who.SessionId = "none"
	if err := i.stands(t.Context(), &who); !errors.Is(err, notSignedIn) {
		t.Errorf("without a session: %v", err)
	}
}

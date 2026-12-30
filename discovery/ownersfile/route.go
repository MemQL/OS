package ownersfile

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/internal/exporting"
)

// Path is where the file is asked for, with POST and the name of a bundle after it.
const Path = "/settings/records/"

// What the log calls a download when it begins, and how it ended (people/team_log.go).
const (
	LoggedAs = "app_records_downloaded"
	Whole    = "app_records_download_whole"
	Broken   = "app_records_download_broken"
)

const (
	longest    = 10 * time.Minute
	looksEvery = 20 * time.Second // at whether the Owner is still signed in, and still the Owner
	writesFor  = time.Minute      // one part of the file, to whoever downloads it, and never past longest
	logsFor    = 10 * time.Second // the entry of how it ended
)

// refused is why somebody gets no file, by its code and the status of the answer.
type refused struct {
	status     int
	code, says string
}

func (r *refused) Error() string { return r.says }

var (
	notSignedIn = &refused{http.StatusForbidden, auth.PersonSessionRequired, "the file is for the Owner in a session of their own"}
	notTheOwner = &refused{http.StatusForbidden, "capability_not_held", "the file is for the Owner alone"}
	hasNoPlace  = &refused{http.StatusForbidden, memql.ErrNoPlace.Code, memql.ErrNoPlace.Sentence}
	notFresh    = &refused{http.StatusForbidden, identity.FreshSignInRequiredCode, "sign in again with a passkey, and ask for the file within five minutes"}
	noSuchApp   = &refused{http.StatusNotFound, "not_found", "no app by license is called that"}
	isBusy      = &refused{http.StatusServiceUnavailable, "unavailable", "another such file is being written"}
	cannotTell  = &refused{http.StatusServiceUnavailable, "unavailable", "who asks could not be checked"}
	notLogged   = &refused{http.StatusServiceUnavailable, "unavailable", "the log could not be written, so there is no file"}
	noDatabase  = &refused{http.StatusServiceUnavailable, "unavailable", "this node has no database"}
)

// asking is what the route asks of the instance.
type asking interface {
	// stands is nil while the session is there and its person is the Owner.
	stands(ctx context.Context, who *verifier.VerifiedClaims) error
	// touched is nil when the session began with a passkey, a few minutes ago at most.
	touched(ctx context.Context, who *verifier.VerifiedClaims, now time.Time) error
	// log writes an entry of a download.
	log(ctx context.Context, action, person, bundle string) error
}

type route struct {
	ask asking
	// open gives a session of the database for one file. The node's own connections end a read
	// after seconds, and a file can take minutes. There is one at a time on a node (busy).
	open   func(context.Context) (*sql.Conn, func(), error)
	logger *slog.Logger
	look   time.Duration
	most   time.Duration
	busy   atomic.Bool
}

func init() {
	app.RegisterWiring("owners-file", func(w *app.Wiring) error {
		if w.NodeType() != "bff" {
			return nil
		}
		with := w.PluginContext()
		engine, ok := with.Engine.(*memql.MemQLEngine)
		if !ok {
			return errors.New("the file of an app's records requires the instance engine")
		}
		return w.Handle(app.Route{Pattern: "POST " + Path + "{bundle}", Surface: app.SignedIn, Handler: &route{
			ask:  instance{engine, &identity.Store{Engine: engine, Logger: w.Logger()}, w.Logger(), engine.StandingOf},
			open: with.OpenMaintenanceSession, logger: w.Logger(), look: looksEvery, most: longest,
		}})
	})
}

func (h *route) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	who, bundle, err := h.admit(r)
	if err != nil {
		h.refuse(w, r, err)
		return
	}
	if !h.busy.CompareAndSwap(false, true) {
		h.refuse(w, r, isBusy)
		return
	}
	defer h.busy.Store(false)
	// The entry comes first: no record leaves without one.
	if err := h.ask.log(r.Context(), LoggedAs, who.UserId, bundle); err != nil {
		h.logger.ErrorContext(r.Context(), "a download of an app's records was not logged", "app", bundle, "error", err)
		h.refuse(w, r, notLogged)
		return
	}
	ended := Broken
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), logsFor)
		defer cancel()
		if err := h.ask.log(ctx, ended, who.UserId, bundle); err != nil {
			h.logger.ErrorContext(ctx, "how a download of an app's records ended was not logged", "app", bundle, "ended", ended, "error", err)
		}
	}()
	now := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), h.most)
	defer cancel()
	watched, end := context.WithCancelCause(ctx)
	defer end(nil)
	go h.watch(watched, who, end)
	db, done, err := h.open(watched)
	if err != nil {
		h.refuse(w, r, fmt.Errorf("%w: %w", noDatabase, err))
		return
	}
	defer done()
	head := w.Header()
	head.Set("Content-Type", "application/zip")
	head.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.zip"`, bundle, now.UTC().Format(time.DateOnly)))
	head.Set("Cache-Control", "no-store")
	head.Set("X-Content-Type-Options", "nosniff")
	to := &patient{w, http.NewResponseController(w), watched}
	err = write(watched, to, db, appsOf(bundle), exporting.Answers(), now)
	if err == nil {
		err = to.sent()
	}
	if err != nil {
		if cause := context.Cause(watched); cause != nil {
			err = cause
		}
		h.logger.WarnContext(r.Context(), "a download of an app's records was cut", "app", bundle, "error", err)
		panic(http.ErrAbortHandler) // whoever downloads sees that it broke off
	}
	ended = Whole
}

// admit is who asks, and for which bundle.
func (h *route) admit(r *http.Request) (*verifier.VerifiedClaims, string, error) {
	// A cookie comes along with whatever a page asks for, and an address is kept in logs. So the
	// session has to be in the header, which only a program of the person's own puts there.
	if bearer := r.Header.Values("Authorization"); len(bearer) != 1 || len(strings.Fields(bearer[0])) != 2 || !strings.EqualFold(strings.Fields(bearer[0])[0], "Bearer") {
		return nil, "", notSignedIn
	}
	who, ok := verifier.VerifiedFromContext(r.Context())
	if !ok || who == nil || who.Source != verifier.SourceJWT || who.Class != verifier.ClassUser || who.SessionId == "" || who.UserId == "" {
		return nil, "", notSignedIn
	}
	if err := h.ask.stands(r.Context(), who); err != nil {
		return nil, "", err
	}
	bundle := r.PathValue("bundle")
	if len(appsOf(bundle)) == 0 {
		return nil, "", noSuchApp
	}
	if err := h.ask.touched(r.Context(), who, time.Now()); err != nil {
		return nil, "", err
	}
	if h.open == nil {
		return nil, "", noDatabase
	}
	return who, bundle, nil
}

// watch ends the download when the session or the place of the Owner ends. One look that failed
// is made again: it says nothing of them. A second one after it ends the download.
func (h *route) watch(ctx context.Context, who *verifier.VerifiedClaims, end context.CancelCauseFunc) {
	next := time.NewTicker(h.look)
	defer next.Stop()
	failed := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-next.C:
		}
		err := h.ask.stands(ctx, who)
		if ctx.Err() != nil {
			return
		}
		if err != nil && (failed || !errors.Is(err, cannotTell)) {
			end(err)
			return
		}
		failed = err != nil
	}
}

func (h *route) refuse(w http.ResponseWriter, r *http.Request, err error) {
	var why *refused
	if !errors.As(err, &why) {
		why = cannotTell
	}
	if why.status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "30")
	}
	identity.WriteHTTPError(w, r, h.logger, why.status, why.code, err.Error())
}

// patient gives each part of the file its own time, within that of the whole. The node would end the
// answer after seconds.
type patient struct {
	http.ResponseWriter
	control *http.ResponseController
	whole   context.Context
}

func (p *patient) Write(part []byte) (int, error) {
	if err := p.inTime(); err != nil {
		return 0, err
	}
	return p.ResponseWriter.Write(part)
}

// sent is nil once all that was written is on its way.
func (p *patient) sent() error {
	if err := p.inTime(); err != nil {
		return err
	}
	return p.control.Flush()
}

func (p *patient) inTime() error {
	if err := p.whole.Err(); err != nil {
		return err
	}
	until := time.Now().Add(writesFor)
	if end, has := p.whole.Deadline(); has && end.Before(until) {
		until = end
	}
	if err := p.control.SetWriteDeadline(until); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// instance asks the instance itself.
type instance struct {
	engine *memql.MemQLEngine
	store  *identity.Store
	logger *slog.Logger
	// standing is somebody's place.
	standing func(ctx context.Context, person string) (auth.Standing, error)
}

func (i instance) stands(ctx context.Context, who *verifier.VerifiedClaims) error {
	if err := (verifier.SessionStanding{Source: i.store}).CheckStanding(ctx, who); err != nil {
		if verifier.StandingRefused(err) {
			return notSignedIn
		}
		return fmt.Errorf("%w: %w", cannotTell, err)
	}
	var err error
	discovery.ByPlace(func() bool {
		if who.Role != string(auth.RoleOwner) {
			err = notTheOwner
		}
		return true
	}, func() bool {
		standing, unread := i.standing(ctx, memql.BareShortId(who.UserId))
		switch {
		case unread != nil:
			err = fmt.Errorf("%w: %w", cannotTell, unread)
		case standing.Place == auth.PlaceNone:
			err = hasNoPlace
		case standing.Place != auth.PlaceOwner || standing.Badge:
			err = notTheOwner
		}
		return true
	})
	return err
}

func (i instance) touched(ctx context.Context, who *verifier.VerifiedClaims, now time.Time) error {
	// The Engine's own rule for adding a passkey: theirs, not ended, and begun just now.
	if err := i.store.MayAddAnotherPasskey(ctx, who.UserId, who.SessionId, now, 0); errors.Is(err, identity.ErrFreshSignInRequired) {
		return notFresh
	} else if err != nil {
		return fmt.Errorf("%w: %w", cannotTell, err)
	}
	// A letter is enough there, and so is having no passkey. Here it takes one.
	session, err := i.store.LookupAuthSessionById(ctx, who.SessionId)
	if err != nil {
		return fmt.Errorf("%w: %w", cannotTell, err)
	}
	if session == nil || session.IdentityId == "" {
		return notFresh
	}
	call, err := parser.RenderCall("query signInIdentitiesForUser", map[string]any{"userId": who.UserId})
	if err != nil {
		return err
	}
	result, err := i.engine.Execute(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(ctx)), call)
	if err != nil || result == nil {
		return fmt.Errorf("%w: %w", cannotTell, errors.Join(err, errors.New("their ways to sign in")))
	}
	for _, row := range memql.MaterializeRows(result.OutputPayload()) {
		id, _ := row["id"].(string)
		if row["identityType"] == "passkey" && id != "" && memql.BareShortId(id) == memql.BareShortId(session.IdentityId) {
			return nil
		}
	}
	return notFresh
}

func (i instance) log(ctx context.Context, action, person, bundle string) error {
	return (&identity.EngineAuditSink{Engine: i.engine, Logger: i.logger}).WriteAuditEvent(ctx, identity.AuditEvent{
		Category: identity.AuditCategoryData, Action: action, ActorUserId: person, Outcome: outcomeOf(action),
		Detail: map[string]any{"app": strings.Join(namesOf(bundle), ", ")},
	})
}

func outcomeOf(action string) identity.AuditOutcome {
	if action == Broken {
		return identity.AuditOutcomeFailure
	}
	return identity.AuditOutcomeSuccess
}

// namesOf are the apps of a bundle as people know them.
func namesOf(bundle string) (names []string) {
	for _, app := range appsOf(bundle) {
		name, _ := discovery.AppName(app)
		names = append(names, name)
	}
	return names
}

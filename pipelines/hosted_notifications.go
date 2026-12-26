package pipelines

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

type noticeScope struct{ Account, Package, Owner string }

func (s noticeScope) valid() bool {
	return hostedQualified(accountConcept, s.Account) && hostedQualified(packageConcept, s.Package) && hostedQualified("v1:identity:user", s.Owner)
}

type noticeBindings struct{ Email, Discord string }

type HostedNotice struct {
	Version, Attempt int64
	State, Revision  string
	Steps, Completed int
	Occurred         time.Time
	Unread           bool
}

// The browser sees only generated facts and actions. Preference witnesses,
// routes and the exact inbox rows to acknowledge remain on the server.
type NotificationReview struct {
	Mode, Fence        string
	Inbox              [3]HostedNotice
	scope              noticeScope
	source             SourceTracking
	generation         int64
	approved, selected noticeBindings
}

func (r NotificationReview) Allows(action string) bool { _, ok := r.next(action); return ok }
func (r NotificationReview) next(action string) (NotificationReview, bool) {
	if r.Fence == "" || r.Mode != "all" && r.Mode != "issues" && r.Mode != "off" {
		return r, false
	}
	if action == "notifyRead" {
		return r, r.Inbox[0].Unread
	}
	if r.Mode == "off" && action != "notifyAll" && action != "notifyIssues" {
		return r, false
	}
	before := r
	switch action {
	case "notifyOff":
		r.Mode = "off"
		r.selected = noticeBindings{}
	case "notifyAll":
		r.Mode = "all"
	case "notifyIssues":
		r.Mode = "issues"
	case "notifyEmail":
		if r.selected.Email != "" {
			return r, false
		}
		r.selected.Email = r.approved.Email
	case "notifyDiscord":
		if r.selected.Discord != "" {
			return r, false
		}
		r.selected.Discord = r.approved.Discord
	case "notifyStopEmail":
		r.selected.Email = ""
	case "notifyStopDiscord":
		r.selected.Discord = ""
	}
	return r, r != before
}

func noticesEnabled() bool { return os.Getenv("MEMQL_HOSTED_PIPELINE_NOTIFICATIONS") == "on" }
func deliveryEnabled() bool {
	return noticesEnabled() && os.Getenv("MEMQL_HOSTED_PIPELINE_DELIVERY") == "on"
}

// Review independently of the latest deployment. A later attempt must never
// erase the owner's ability to read earlier outcomes or withdraw consent.
// The notices are for whoever added the repository. Anybody else has none.
func (s *Sources) ReviewNotifications(ctx context.Context, source SourceTracking) (NotificationReview, error) {
	if !noticesEnabled() || source.archived {
		return NotificationReview{}, nil
	}
	person, err := auth.RequirePersonSession(ctx)
	if err == nil && !source.AddedBy(person) {
		return NotificationReview{}, nil
	}
	scope := noticeScope{source.registration.accountID, source.registration.packageID, sourceID("v1:identity:user", person)}
	db := s.hostedQueue().DB
	if err != nil || !scope.valid() || db == nil {
		return NotificationReview{}, memql.ErrCapabilityNotHeld
	}
	r := NotificationReview{source: source, scope: scope, Mode: "off"}
	if deliveryEnabled() {
		// Broken or absent routes never prevent opting out or reading the inbox.
		if index, err := loadNoticeRoutes(os.Getenv("MEMQL_HOSTED_PIPELINE_CHANNELS_FILE"), false); err == nil {
			route := index[scope]
			r.approved = noticeBindings{route.Email, route.Discord}
		}
	}
	err = db.QueryRowContext(ctx, "SELECT generation,mode,email,discord FROM public.hosted_pipeline_subscriptions WHERE account_id=$1 AND package_id=$2 AND owner_id=$3", scope.Account, scope.Package, scope.Owner).Scan(&r.generation, &r.Mode, &r.selected.Email, &r.selected.Discord)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return NotificationReview{}, err
	}
	rows, err := db.QueryContext(ctx, "SELECT version,attempt,revision,state,steps,completed,occurred_at,seen_at IS NULL FROM public.hosted_pipeline_notices WHERE account_id=$1 AND package_id=$2 AND owner_id=$3 ORDER BY (seen_at IS NULL) DESC,version DESC LIMIT 3", scope.Account, scope.Package, scope.Owner)
	if err != nil {
		return NotificationReview{}, err
	}
	defer rows.Close()
	for i := 0; rows.Next(); i++ {
		n := &r.Inbox[i]
		if err = rows.Scan(&n.Version, &n.Attempt, &n.Revision, &n.State, &n.Steps, &n.Completed, &n.Occurred, &n.Unread); err != nil {
			return NotificationReview{}, err
		}
		n.Occurred = n.Occurred.UTC()
	}
	if err = rows.Err(); err != nil {
		return NotificationReview{}, err
	}
	r.Fence = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%#v", r))))
	return r, nil
}

func (s *Sources) ChangeNotifications(ctx context.Context, r NotificationReview, action, siteID string, at time.Time) error {
	person, err := auth.RequirePersonSession(ctx)
	scope := r.scope
	next, ok := r.next(action)
	if err != nil || !noticesEnabled() || !ok || !scope.valid() || sourceID("v1:identity:user", person) != scope.Owner || os.Getenv("MEMQL_GENERATED_CHANGES") != "on" {
		return memql.ErrCapabilityNotHeld
	}
	unlock, err := s.gate(ctx, scope.Package)
	if err != nil {
		return err
	}
	defer unlock()
	fresh, err := s.ReviewNotifications(ctx, r.source)
	if err != nil || fresh != r {
		return memql.ErrRowVersionChanged
	}
	if err = s.recheckTracking(ctx, r.source, HostedTarget{Package: scope.Package, Account: scope.Account}, person, siteID, at); err != nil {
		return err
	}
	db := s.hostedQueue().DB
	if db == nil {
		return memql.ErrRowVersionChanged
	}
	var result sql.Result
	switch {
	case action == "notifyRead":
		// A concurrently posted notice was never displayed. Never acknowledge it.
		result, err = db.ExecContext(ctx, "UPDATE public.hosted_pipeline_notices SET seen_at=now() WHERE account_id=$1 AND package_id=$2 AND owner_id=$3 AND seen_at IS NULL AND version IN ($4,$5,$6)", scope.Account, scope.Package, scope.Owner, r.Inbox[0].Version, r.Inbox[1].Version, r.Inbox[2].Version)
	case r.generation == 0:
		result, err = db.ExecContext(ctx, "INSERT INTO public.hosted_pipeline_subscriptions(account_id,package_id,owner_id,mode) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING", scope.Account, scope.Package, scope.Owner, next.Mode)
	default:
		result, err = db.ExecContext(ctx, "UPDATE public.hosted_pipeline_subscriptions SET mode=$4,email=$5,discord=$6,generation=DEFAULT WHERE account_id=$1 AND package_id=$2 AND owner_id=$3 AND generation=$7", scope.Account, scope.Package, scope.Owner, next.Mode, next.selected.Email, next.selected.Discord, r.generation)
	}
	if err != nil {
		return memql.ErrRowVersionChanged
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return memql.ErrRowVersionChanged
	}
	return nil
}

// ChannelReady reports configuration availability without revealing a
// destination, fingerprint or provider credential.
func (r NotificationReview) ChannelReady(channel string) bool {
	switch channel {
	case "Email":
		return r.selected.Email != "" && r.selected.Email == r.approved.Email
	case "Discord":
		return r.selected.Discord != "" && r.selected.Discord == r.approved.Discord
	}
	return false
}

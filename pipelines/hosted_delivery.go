package pipelines

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

var errNotice = errors.New("pipeline notification unavailable")
var discordEndpoint = regexp.MustCompile(`^https://discord\.com/api/webhooks/[0-9]{16,22}/[a-zA-Z0-9_-]{32,160}$`)
var noticeDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

// API nodes receive an index of destination fingerprints. Only the operator's
// workbench can open the corresponding private routes. Rotation invalidates
// the previous selection instead of silently redirecting notifications.
type noticeRoute struct {
	Scope                noticeScope
	Email, From, Discord string
}

func (r noticeRoute) bindings() noticeBindings {
	var out noticeBindings
	if r.Email != "" {
		out.Email = fmt.Sprintf("%x", sha256.Sum256([]byte(r.From+"\n"+r.Email)))
	}
	if r.Discord != "" {
		out.Discord = fmt.Sprintf("%x", sha256.Sum256([]byte(r.Discord)))
	}
	return out
}
func noticeAddress(text string) bool {
	a, err := mail.ParseAddress(text)
	return err == nil && a.Name == "" && a.Address == text && !strings.ContainsAny(text, "\r\n")
}
func loadNoticeRoutes(path string, private bool) (map[noticeScope]noticeRoute, error) {
	if !filepath.IsAbs(path) {
		return nil, errNotice
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errNotice
	}
	defer f.Close()
	info, err := f.Stat()
	const limit = 128 << 10
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > limit {
		return nil, errNotice
	}
	var entries []noticeRoute
	d := json.NewDecoder(io.LimitReader(f, limit+1))
	d.DisallowUnknownFields()
	if d.Decode(&entries) != nil || d.Decode(new(any)) != io.EOF || len(entries) > 256 {
		return nil, errNotice
	}
	routes := make(map[noticeScope]noticeRoute)
	for _, entry := range entries {
		if _, found := routes[entry.Scope]; found || !entry.Scope.valid() || entry.Email == "" && entry.Discord == "" {
			return nil, errNotice
		}
		if private {
			if (entry.Email != "" || entry.From != "") && (!noticeAddress(entry.Email) || !noticeAddress(entry.From)) || entry.Discord != "" && !discordEndpoint.MatchString(entry.Discord) {
				return nil, errNotice
			}
		} else if entry.From != "" || entry.Email != "" && !noticeDigest.MatchString(entry.Email) || entry.Discord != "" && !noticeDigest.MatchString(entry.Discord) {
			return nil, errNotice
		}
		routes[entry.Scope] = entry
	}
	return routes, nil
}

type noticeTransport struct {
	mail email.Sender
	http http.RoundTripper
}

func (t noticeTransport) send(ctx context.Context, r noticeRoute, channel string, n HostedNotice) error {
	state := n.Label()
	if state == "" || n.Attempt < 1 || n.Version < 1 {
		return errNotice
	}
	body := fmt.Sprintf("Pipeline attempt %d · %s. Open Pipelines and repository tracking in MemQL for details.", n.Attempt, state)
	switch channel {
	case "email":
		if t.mail == nil || !noticeAddress(r.Email) || !noticeAddress(r.From) {
			return errNotice
		}
		msg := email.Message{IntentID: fmt.Sprintf("hosted-pipeline:%d", n.Version), To: r.Email, Subject: "MemQL pipeline update", TextBody: body}
		if t.mail.Send(ctx, msg, email.SendAs{AccountID: r.Scope.Account, Address: r.From}) == nil {
			return nil
		}
	case "discord":
		if !discordEndpoint.MatchString(r.Discord) {
			return errNotice
		}
		payload, _ := json.Marshal(map[string]any{"content": body, "allowed_mentions": map[string]any{"parse": []string{}}})
		req, err := http.NewRequestWithContext(ctx, "POST", r.Discord, bytes.NewReader(payload))
		if err != nil {
			return errNotice
		}
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Transport: t.http, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Do(req)
		if err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusNoContent || res.StatusCode == http.StatusOK {
				return nil
			}
		}
	}
	return errNotice
}

func (n HostedNotice) Label() string {
	return map[string]string{"succeeded": "Succeeded", "cancelled": "Cancelled", "failed": "Failed", "cleanup": "Cleanup pending"}[n.State]
}

// noticeOwner is whether a notice may go to the original owner of a source, asked with their
// current identity and permissions, never with the schedule's own synthetic authority.
//
// An error means that this could not be read now, and says neither yes nor no.
func (s *Sources) noticeOwner(ctx context.Context, scope noticeScope) (bool, error) {
	if !scope.valid() {
		return false, nil
	}
	e, ok := s.engine.(*memql.MemQLEngine)
	if !ok {
		return false, errors.New("the owner of a source cannot be read here")
	}
	return s.asPerson(ctx, scope.Owner, func(ctx context.Context) (bool, error) { return s.noticeAccess(ctx, e, scope) })
}

// noticeAccess is whether the person that ctx is about still owns and may deploy the
// source, in an account that they are in.
func (s *Sources) noticeAccess(ctx context.Context, e *memql.MemQLEngine, scope noticeScope) (bool, error) {
	accounts, err := e.PersonAccounts(ctx, scope.Owner)
	if err != nil {
		return false, err
	}
	in := func(m memql.PersonAccount) bool { return accountConcept+":"+m.AccountID == scope.Account }
	if !e.MayAccessAccountContent(ctx, scope.Account) || !slices.ContainsFunc(accounts, in) {
		return false, nil
	}
	reading, err := asInstanceByPlace(ctx)
	if err != nil {
		return false, err
	}
	rows, err := s.query(reading, "packageById", map[string]any{"packageId": scope.Package})
	if err != nil {
		return false, err
	}
	if len(rows) != 1 || value(rows[0], "id") != scope.Package || value(rows[0], "accountId") != scope.Account || value(rows[0], "status") != "active" {
		return false, nil
	}
	if source, ok := ReviewSourceTracking(ctx, rows[0], scope.Owner); !ok || !source.AddedBy(scope.Owner) {
		return false, nil
	}
	if err = s.trackingAccess(ctx, rows[0]); err != nil {
		return false, err
	}
	return true, nil
}

// DeliverNotifications is for the internal operator pass only. A channel is
// durably claimed before the one submission. A lost reply is never retried.
func (s *Sources) DeliverNotifications(ctx context.Context, limit int) (int, error) {
	file := os.Getenv("MEMQL_HOSTED_PIPELINE_ROUTES_FILE")
	if !deliveryEnabled() || file == "" || appEnded() {
		return 0, nil
	}
	ac, ok := auth.AccessFromContext(ctx)
	if !ok || ac == nil || !ac.Synthetic || !auth.OriginFromContext(ctx).IsInternal() || limit < 1 || limit > 50 {
		return 0, errNotice
	}
	routes, err := loadNoticeRoutes(file, true)
	if err != nil {
		return 0, errNotice
	}
	index, err := loadNoticeRoutes(os.Getenv("MEMQL_HOSTED_PIPELINE_CHANNELS_FILE"), false)
	if err != nil {
		return 0, errNotice
	}
	return s.hostedQueue().deliver(ctx, limit, routes, index, s.noticeOwner, noticeTransport{mail: s.mailer})
}

// deliver answers for up to limit channels. Where it could not be read whether a notice may
// go out, the notice waits for the next pass, and with it the later ones of its scope. It
// does not count, so that the others get their turn.
func (q HostedQueue) deliver(ctx context.Context, limit int, routes, index map[noticeScope]noticeRoute, allowed func(context.Context, noticeScope) (bool, error), sender noticeTransport) (int, error) {
	if q.DB == nil {
		return 0, errNotice
	}
	sent := 0
	var failure error
	var waiting []string // the scopes whose notices wait, each in one word: no id has a blank or a comma
	for answered := 0; answered < limit; {
		if !deliveryEnabled() || appEnded() {
			break
		}
		var scope noticeScope
		var n HostedNotice
		var channel string
		err := q.DB.QueryRowContext(ctx, `SELECT account_id,package_id,owner_id,version,attempt,state,
   CASE WHEN email_state='pending' THEN 'email' ELSE 'discord' END
   FROM public.hosted_pipeline_notices WHERE (email_state='pending' OR discord_state='pending')
   AND account_id||' '||package_id||' '||owner_id <> ALL(string_to_array($1,',')) ORDER BY version LIMIT 1`, strings.Join(waiting, ",")).
			Scan(&scope.Account, &scope.Package, &scope.Owner, &n.Version, &n.Attempt, &n.State, &channel)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return sent, errNotice
		}
		route := routes[scope]
		key, expected, column := route.bindings().Email, index[scope].Email, "email"
		if channel == "discord" {
			key, expected, column = route.bindings().Discord, index[scope].Discord, "discord"
		}
		if key == "" || key != expected || !scope.valid() {
			key = ""
		} else if may, err := allowed(ctx, scope); err != nil {
			waiting = append(waiting, scope.Account+" "+scope.Package+" "+scope.Owner)
			failure = errNotice
			continue
		} else if !may {
			key = ""
		}
		answered++
		// Read the current generation and selected fingerprint in the same
		// statement as the claim. Any intervening preference change suppresses
		// pending events, including a later resubscription to the same channel.
		// One that has waited for more than a week is no news any more.
		var state string
		err = q.DB.QueryRowContext(ctx, `UPDATE public.hosted_pipeline_notices n SET `+column+`_state=
   CASE WHEN n.occurred_at > now()-interval '7 days' AND EXISTS (SELECT 1 FROM public.hosted_pipeline_subscriptions p
    WHERE p.account_id=n.account_id AND p.package_id=n.package_id AND p.owner_id=n.owner_id
    AND p.generation=n.generation AND p.mode<>'off' AND p.`+column+`=$2 AND p.`+column+`<>'')
   THEN 'sending' ELSE 'skipped' END
   WHERE version=$1 AND `+column+`_state='pending' RETURNING `+column+`_state`, n.Version, key).Scan(&state)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return sent, errNotice
		}
		if state != "sending" {
			continue
		}
		send, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = sender.send(send, route, channel, n)
		cancel()
		if err != nil {
			state = "unknown"
			failure = errNotice
		} else {
			state = "accepted"
			sent++
		}
		if _, err = q.DB.ExecContext(ctx, "UPDATE public.hosted_pipeline_notices SET "+column+"_state=$2 WHERE version=$1 AND "+column+"_state='sending'", n.Version, state); err != nil {
			return sent, errNotice
		}
	}
	return sent, failure
}

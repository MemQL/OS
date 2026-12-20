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

// Use the original owner's current identity and permissions, never the
// schedule's own synthetic authority, to qualify any external dispatch.
func (s *Sources) noticeOwner(ctx context.Context, scope noticeScope) bool {
	e, ok := s.engine.(*memql.MemQLEngine)
	if !ok || !scope.valid() {
		return false
	}
	user, err := s.one(auth.ContextWithInternalOrigin(ctx), "userByIdSystem", map[string]any{"userId": scope.Owner})
	role := value(user, "role")
	if err != nil || role == "" || user["active"] == false || !same(value(user, "id"), scope.Owner) {
		return false
	}
	actor := auth.ContextWithUserActor(auth.ContextWithClientOrigin(ctx), scope.Owner)
	actor, failures := e.OrganizationReadContext(e.ContextForPerson(memql.ContextWithFreshRead(actor), scope.Owner, auth.Role(role)))
	accounts, err := e.PersonAccounts(actor, scope.Owner)
	if err != nil || !e.MayAccessAccountContent(actor, scope.Account) {
		return false
	}
	for _, m := range accounts {
		if accountConcept+":"+m.AccountID != scope.Account {
			continue
		}
		row, err := s.packageRow(actor, scope.Package)
		if err != nil || value(row, "id") != scope.Package || value(row, "accountId") != scope.Account {
			return false
		}
		_, owns := ReviewSourceTracking(row, scope.Owner)
		return owns && s.trackingAccess(actor, row) == nil && failures.Err() == nil
	}
	return false
}

// DeliverNotifications is for the internal operator pass only. A channel is
// durably claimed before the one submission. A lost reply is never retried.
func (s *Sources) DeliverNotifications(ctx context.Context, limit int) (int, error) {
	file := os.Getenv("MEMQL_HOSTED_PIPELINE_ROUTES_FILE")
	if !deliveryEnabled() || file == "" {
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

func (q HostedQueue) deliver(ctx context.Context, limit int, routes, index map[noticeScope]noticeRoute, allowed func(context.Context, noticeScope) bool, sender noticeTransport) (int, error) {
	if q.DB == nil {
		return 0, errNotice
	}
	sent := 0
	var failure error
	for range limit {
		if !deliveryEnabled() {
			break
		}
		var scope noticeScope
		var n HostedNotice
		var channel string
		err := q.DB.QueryRowContext(ctx, `SELECT account_id,package_id,owner_id,version,attempt,state,
   CASE WHEN email_state='pending' THEN 'email' ELSE 'discord' END
   FROM public.hosted_pipeline_notices WHERE email_state='pending' OR discord_state='pending' ORDER BY version LIMIT 1`).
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
		if key == "" || key != expected || !scope.valid() || !allowed(ctx, scope) {
			key = ""
		}
		// Read the current generation and selected fingerprint in the same
		// statement as the claim. Any intervening preference change suppresses
		// pending events, including a later resubscription to the same channel.
		var state string
		err = q.DB.QueryRowContext(ctx, `UPDATE public.hosted_pipeline_notices n SET `+column+`_state=
   CASE WHEN EXISTS (SELECT 1 FROM public.hosted_pipeline_subscriptions p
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

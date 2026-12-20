package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MemQL/OS/email"
)

func TestHostedNotificationConsent(t *testing.T) {
	t.Setenv("MEMQL_HOSTED_PIPELINE_NOTIFICATIONS", "")
	s := new(Sources)
	if n, err := s.ReviewNotifications(context.Background(), SourceTracking{}); err != nil || n.Fence != "" {
		t.Fatal("disabled inbox read storage")
	}
	if count, err := s.DeliverNotifications(context.Background(), 10); err != nil || count != 0 {
		t.Fatal("disabled notifications attempted delivery")
	}
	n := NotificationReview{Mode: "off", Fence: "review"}
	if n.Allows("notifyEmail") || n.Allows("notifyRead") || n.Allows("notifyOff") || !n.Allows("notifyIssues") {
		t.Fatal("wrong initial choices")
	}
	n.Mode = "issues"
	if n.Allows("notifyEmail") || n.Allows("notifyDiscord") || n.Allows("notifyIssues") || !n.Allows("notifyAll") {
		t.Fatal("unconfigured channel")
	}
	n.approved = noticeBindings{Email: strings.Repeat("e", 64), Discord: strings.Repeat("d", 64)}
	if !n.Allows("notifyEmail") || !n.Allows("notifyDiscord") || n.Allows("notifyStopEmail") {
		t.Fatal("approved choice")
	}
	n.selected = n.approved
	next, ok := n.next("notifyOff")
	if !ok || next.Mode != "off" || next.selected != (noticeBindings{}) {
		t.Fatal("off retained external consent")
	}
	n.Inbox[0] = HostedNotice{Version: 1, State: "failed", Unread: true}
	if !n.Allows("notifyRead") || n.Allows("notifyEmail") || !n.Allows("notifyStopEmail") {
		t.Fatal("wrong selected actions")
	}
	n.approved = noticeBindings{}
	if n.Allows("notifyEmail") || !n.Allows("notifyStopEmail") {
		t.Fatal("cannot stop unavailable channel")
	}
	n.Fence = ""
	if n.Allows("notifyRead") || n.Allows("notifyOff") {
		t.Fatal("missing review")
	}
}

type noticeMail struct{ sent int }

func (m *noticeMail) Send(_ context.Context, msg email.Message, as email.SendAs) error {
	if msg.To != "inbox@example.test" || as.Address != "sender@example.test" || as.AccountID != "v1:accounts:account:self" || msg.IntentID == "" || !strings.Contains(msg.TextBody, "Failed") || strings.Contains(msg.TextBody, "v1:") {
		return errors.New("private-sender-error")
	}
	m.sent++
	return nil
}

type noticeHTTP func(*http.Request) (*http.Response, error)

func (f noticeHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHostedNotificationRoutes(t *testing.T) {
	target := queueTestTarget()
	scope := noticeScope{Account: target.Account, Package: target.Package, Owner: target.Owner}
	route := noticeRoute{Scope: scope, Email: "inbox@example.test", From: "sender@example.test", Discord: "https://discord.com/api/webhooks/123456789012345678/" + strings.Repeat("x", 64)}
	dir := t.TempDir()
	file := filepath.Join(dir, "routes")
	write := func(entries ...noticeRoute) {
		data, _ := json.Marshal(entries)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(route)
	routes, err := loadNoticeRoutes(file, true)
	if err != nil || len(routes) != 1 || routes[scope] != route {
		t.Fatal("approved route missing")
	}
	index := route
	index.Email = route.bindings().Email
	index.Discord = route.bindings().Discord
	index.From = ""
	write(index)
	if _, err := loadNoticeRoutes(file, false); err != nil {
		t.Fatal("opaque index rejected")
	}
	for _, test := range []noticeRoute{
		{Scope: scope, Discord: "http://discord.com/api/webhooks/123/no"},
		{Scope: scope, Discord: route.Discord + "?wait=true"},
		{Scope: scope, Discord: strings.Replace(route.Discord, "discord.com", "discord.com.invalid", 1)},
		{Scope: scope, Email: route.Email + "\r\nCc: other@example.test", From: route.From},
		{Scope: scope, Email: route.Email},
		{Scope: noticeScope{}, Discord: route.Discord},
	} {
		write(test)
		if _, err := loadNoticeRoutes(file, true); err == nil || strings.Contains(err.Error(), "example.test") {
			t.Fatal("unsafe route or leaked configuration")
		}
	}
	write(route, route)
	if _, err := loadNoticeRoutes(file, true); err == nil {
		t.Fatal("ambiguous owner")
	}
	write(route)
	if _, err := loadNoticeRoutes(file, false); err == nil {
		t.Fatal("credentials admitted in public index")
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadNoticeRoutes(file, true); err == nil {
		t.Fatal("permissive secret file")
	}
	mailer := new(noticeMail)
	calls := 0
	send := noticeTransport{mail: mailer, http: noticeHTTP(func(r *http.Request) (*http.Response, error) {
		calls++
		body, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.String() != route.Discord || !strings.Contains(string(body), "Failed") || !strings.Contains(string(body), "\"parse\":[]") || strings.Contains(string(body), "v1:") || strings.Contains(string(body), route.Email) {
			t.Fatal("unsafe webhook")
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://other.invalid/"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	notice := HostedNotice{Version: 2, Attempt: 3, State: "failed", Steps: 2}
	if err := send.send(context.Background(), route, "email", notice); err != nil || mailer.sent != 1 {
		t.Fatal("approved email refused")
	}
	if err := send.send(context.Background(), route, "discord", notice); err == nil || calls != 1 || strings.Contains(err.Error(), route.Discord) {
		t.Fatal("redirect followed or secret leaked")
	}
	if err := send.send(context.Background(), route, "unknown", notice); err == nil || calls != 1 || mailer.sent != 1 {
		t.Fatal("unknown route accepted")
	}
}

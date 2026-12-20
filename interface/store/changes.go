package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync/atomic"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/interface/events"
)

// Only unfiltered provider pages with a reviewed projection can be
// observed. A change is a wake-up hint, never proof of visibility.
var observedLists = map[string]string{
	"audiences":                  "v1:campaigns:audience",
	"templatesForAccount":        "v1:campaigns:template",
	"journeys":                   "v1:campaigns:journey",
	"senderIdentitiesForAccount": "v1:campaigns:senderIdentity",
}

// Node subscriptions live with the wiring. The last waiting request releases
// the coalescer. No caller, row, result or version is kept on the feed.
type changeFeed struct {
	notify  atomic.Pointer[func()]
	changes *events.Invalidations
}

func newChangeFeed() *changeFeed {
	f := &changeFeed{}
	f.changes = events.NewInvalidations(func(push func()) func() {
		f.notify.Store(&push)
		return func() { f.notify.CompareAndSwap(&push, nil) }
	})
	return f
}

func (f *changeFeed) signal() {
	if p := f.notify.Load(); p != nil {
		(*p)()
	}
}

func (s *service) observe(w *app.Wiring) error {
	s.feeds = make(map[string]*changeFeed)
	for op, name := range observedLists {
		f := newChangeFeed()
		if err := w.OnChange(name, func(context.Context, app.Change) { f.signal() }); err != nil {
			return err
		}
		s.feeds[op] = f
	}
	return nil
}

// Register before the comparison so even a change during the read is seen.
// A write in another account must not end the wait. Reconcile on the
// deadline too, including after node restarts and lost notifications.
func (f *changeFeed) wait(ctx context.Context, after string, limit time.Duration, read func() (string, error)) (string, error) {
	if after == "" {
		return read()
	}
	wake := make(chan struct{}, 1)
	stop := f.changes.Subscribe(func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	defer stop()
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	for {
		revision, err := read()
		if err != nil || revision != after {
			return revision, err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			return read()
		case <-wake:
		}
	}
}

type watermark struct {
	Scope    string `json:"scope"`
	Revision string `json:"revision"`
}

func (s *service) changes(ctx context.Context, args map[string]any) (string, any, error) {
	scope, op, after := text(args, "scope"), text(args, "operation"), text(args, "after")
	page := text(args, "page")
	if len(page) > 4096 {
		return "", nil, memql.ErrInvalidArgument
	}
	f := s.feeds[op]
	if s.engine == nil || f == nil || len(scope) != 64 || (after != "" && len(after) != 64) {
		return "", nil, memql.ErrCapabilityNotHeld
	}
	revision, err := f.wait(ctx, after, 10*time.Second, func() (string, error) {
		return s.listRevision(memql.ContextWithFreshRead(ctx), scope, op, page)
	})
	if err != nil {
		return "", nil, err
	}
	return "interfaceChanges", watermark{scope, revision}, nil
}

func (s *service) listRevision(ctx context.Context, scope, op, page string) (string, error) {
	answer, err := discovery.Read(ctx, s.engine, "appForMe", map[string]any{"app": "campaigns"})
	if err != nil || answer.Scope != scope || answer.App == nil {
		return "", memql.ErrCapabilityNotHeld
	}
	for _, t := range answer.App.Tasks {
		if t.Intent != "list" || t.Channel != "query" || t.Operation != op {
			continue
		}
		session, err := s.engine.DiscoverySession(ctx)
		if err != nil {
			return "", err
		}
		// Same actor and account as the actual list. Never read as the instance.
		rows, _, err := s.rows.read(ctx, op, map[string]any{"accountId": session.Account.AccountID}, page)
		if err != nil {
			return "", err
		}
		label := "name"
		if op == "senderIdentitiesForAccount" {
			label = "fromName"
		}
		h := sha256.New()
		encode := json.NewEncoder(h)
		if err := encode.Encode([]string{scope, answer.Revision, op, page}); err != nil {
			return "", err
		}
		for _, row := range rows {
			if err := encode.Encode([]string{text(row, "id"), text(row, label), text(row, "status")}); err != nil {
				return "", err
			}
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	return "", memql.ErrCapabilityNotHeld
}

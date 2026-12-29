package reviewdue

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/secret"
)

// Binding comes from the trusted merchant adapter. Identity binds the
// merchant, serving host, sender and reviewed template versions together.
type Binding struct {
	Policy
	Identity                 Digest
	Merchant, Live, Approved bool
}

type Buyer struct {
	Order                     Order
	Recipient                 Digest
	ProductHandle, Permission string
}

// Message is handed directly to the trusted provider. It is never a
// response, a logged value, a generic job argument or a stored plaintext.
type Message struct {
	Candidate
	Key, Identity, Recipient Digest
	ProductHandle, Token     string
	Expires                  time.Time
}

type retryEnvelope Message

func (Message) MarshalJSON() ([]byte, error) { return []byte(`"[private invitation]"`), nil }
func (Message) String() string               { return "[private invitation]" }
func (Message) GoString() string             { return "[private invitation]" }

// Mail is one invitation as the organization's email app sends it: the
// organization's published template to one address, from one of its senders, on
// the authority of the person who turned the invitations on. Request names the
// message, which is sent at most once under it.
type Mail struct {
	Owner, Account, Template, Sender, Request, Address string
	Fields                                             map[string]string
}

// Mailer is that email app. Its two answers about a message are a Receipt's
// states, and anything else is still in doubt.
type Mailer interface {
	// InvitationAllowed says why the caller may not turn invitations on in the
	// organization.
	InvitationAllowed(ctx context.Context, account string) error
	// InvitationReady says why no invitation could be sent as m names it, or
	// which revision of the template and which mailbox would send it.
	InvitationReady(ctx context.Context, m Mail) (string, error)
	// InvitationSuppressed asks the organization's opt-outs and the instance's.
	InvitationSuppressed(ctx context.Context, m Mail) (bool, error)
	SendInvitation(ctx context.Context, m Mail) (string, error)
	// InvitationOutcome sends nothing.
	InvitationOutcome(ctx context.Context, m Mail) (string, error)
}

type Receipt struct {
	Key   Digest
	State string
}
type Result struct{ Sent, Suppressed, Held, Settled, Failed, Pending int }

// Service is a server dependency, which the deployables app's schedule
// supplies (review_invitations.go there). Orders supplies scoped, opaque buyer digests. Dispatch
// must resolve the same recipient, recheck suppression, include opt-out and
// commit a receipt under Key exactly once. Reconcile can only read receipts.
// "failed" must mean definitely not accepted, and so does "throttled", which
// also ends the pass. "refused" is never sent again. Any uncertainty stays
// pending.
type Service interface {
	Binding(context.Context, Scope) (Binding, error)
	Orders(context.Context, Scope, time.Time, time.Time) ([]Order, error)
	Resolve(context.Context, Candidate) (Buyer, error)
	Dispatch(context.Context, Message) (Receipt, error)
	Reconcile(context.Context, Scope, Digest) (Receipt, error)
}

var (
	scopePart     = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")
	productHandle = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,159}$")
	unavailable   = errors.New("review invitation processing unavailable")
)

func enabled(ctx context.Context) bool {
	return auth.OriginFromContext(ctx).IsInternal() && os.Getenv("MEMQL_PRODUCT_REVIEWS") == "on" && os.Getenv("MEMQL_REVIEW_LINKS") == "on" && os.Getenv("MEMQL_REVIEW_INVITATIONS") == "on"
}
func validBinding(b Binding, s Scope) bool {
	return b.Scope == s && b.Enabled && b.Merchant && b.Live && b.Approved && b.Identity != (Digest{}) && b.Delay > 0
}
func validBuyer(c Candidate, b Binding, a Buyer, now time.Time) bool {
	to := now.Add(-b.Delay)
	if c.Scope != b.Scope || a.Order.Scope != c.Scope || a.Order.Key != c.Order || a.Recipient == (Digest{}) || a.Order.Recipient != a.Recipient ||
		!a.Order.eligible(to.Add(-72*time.Hour), to) || !productHandle.MatchString(a.ProductHandle) ||
		sha256.Sum256([]byte(a.ProductHandle)) != c.Product || a.Permission != "allowed" && a.Permission != "suppressed" {
		return false
	}
	for _, l := range a.Order.Lines {
		if l.Product == c.Product && l.Amount > 0 && !l.GiftCard && !l.Deleted && l.Subscription == (c.Subscriber != (Digest{})) && (!l.Subscription || a.Order.Subscriber == c.Subscriber) {
			return true
		}
	}
	return false
}

// LineKey names the one invitation a candidate can ever have: a message's Key.
func (c Candidate) LineKey() Digest { return identity(c.Scope, c.Order, c.Product) }

func digest(scope Scope, id, product Digest) string {
	return fmt.Sprintf("%x", identity(scope, id, product))
}
func identity(scope Scope, id, product Digest) Digest {
	data, _ := json.Marshal(struct {
		Scope
		ID, Product Digest
	}{scope, id, product})
	return sha256.Sum256(data)
}
func issue(b Binding, c Candidate, a Buyer, now time.Time) (Message, string, error) {
	var raw [32]byte
	if _, e := rand.Read(raw[:]); e != nil {
		return Message{}, "", unavailable
	}
	m := Message{Candidate: c, Key: c.LineKey(), Identity: b.Identity, Recipient: a.Recipient, ProductHandle: a.ProductHandle, Token: base64.RawURLEncoding.EncodeToString(raw[:]), Expires: now.Add(720 * time.Hour)}
	data, e := json.Marshal(retryEnvelope(m))
	if e != nil {
		return Message{}, "", unavailable
	}
	sealed, _, e := secret.Encrypt(string(data))
	if e != nil {
		return Message{}, "", unavailable
	}
	return m, sealed, nil
}
func restore(envelope string, b Binding, c Candidate, a Buyer, now, expires time.Time) (Message, bool) {
	if envelope == "" || !now.Before(expires) {
		return Message{}, false
	}
	data, e := secret.Decrypt(envelope)
	var m Message
	if e != nil || json.Unmarshal([]byte(data), (*retryEnvelope)(&m)) != nil || m.Candidate != c || m.Key != c.LineKey() || m.Identity != b.Identity || m.Recipient != a.Recipient || m.ProductHandle != a.ProductHandle || !m.Expires.Equal(expires) || len(m.Token) != 43 {
		return Message{}, false
	}
	return m, true
}

func validScope(scope Scope) bool {
	account, ok := strings.CutPrefix(scope.Account, "v1:accounts:account:")
	return ok && scopePart.MatchString(account) && scopePart.MatchString(scope.Site) && scopePart.MatchString(scope.Store)
}

// Expire allows internal retention work without enabling orders, sending,
// or shopper routes. Keep evidence for duplicate suppression.
func Expire(ctx context.Context, db *sql.DB, scope Scope) error {
	if !auth.OriginFromContext(ctx).IsInternal() || db == nil || !validScope(scope) {
		return unavailable
	}
	if _, err := db.ExecContext(ctx, `UPDATE deployables_review_invitations SET envelope='',version=version+1 WHERE `+bound+` AND envelope<>'' AND issued_at + interval '720 hours' <= clock_timestamp()`, scope.Account, scope.Site, scope.Store); err != nil {
		return unavailable
	}
	return nil
}

// Run performs a bounded due scan. Neither a browser nor a preview result
// can supply the site policy, an order, a recipient, a link or a timestamp.
func Run(ctx context.Context, db *sql.DB, scope Scope, svc Service) (Result, error) {
	var out Result
	if !enabled(ctx) || db == nil || svc == nil || !validScope(scope) {
		return out, unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	b, err := svc.Binding(ctx, scope)
	if err != nil || !validBinding(b, scope) {
		return out, unavailable
	}
	var now time.Time
	if db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now) != nil {
		return out, unavailable
	}
	now = now.UTC()
	if err := Expire(ctx, db, scope); err != nil {
		return out, err
	}
	to := now.Add(-b.Delay)
	from := to.Add(-72 * time.Hour)
	rows, err := svc.Orders(ctx, scope, from, to)
	if err != nil || len(rows) > 5000 {
		return out, unavailable
	}
	lines := 0
	for _, row := range rows {
		lines += len(row.Lines)
	}
	if lines > 20000 {
		return out, unavailable
	}
	targets, held, err := eligibleCandidates(ctx, scope, from, to, rows)
	if err != nil {
		return out, unavailable
	}
	out.Held = held
	for _, target := range targets {
		if ctx.Err() != nil {
			return out, unavailable
		}
		state, err := deliver(ctx, db, svc, b, target, now)
		if err != nil {
			return out, unavailable
		}
		switch state {
		case "sent":
			out.Sent++
		case "skipped":
			out.Suppressed++
		case "settled":
			out.Settled++
		case "failed", "refused":
			out.Failed++
		case "pending":
			out.Pending++
		case "throttled":
			// Asking on for the next buyer can lengthen the block. The next pass
			// is rest enough.
			out.Failed++
			return out, nil
		default:
			out.Held++
		}
	}
	return out, nil
}

package campaigns

// linkkey.go -- campaignLinkKey: the instance's link key, the secret the links
// an email carries are signed with. It is made inside the instance, for its
// signed-in owner, or where places decide whoever has the permission for it, as
// 32 random bytes sealed under the master key. A rotation keeps the key that it
// replaces, so a link sent before still opens. No key leaves the instance: an
// answer names one by its fingerprint. Each node
// reads the key through the app's wiring. New, on the pattern of
// deployables/storefront/token.go and email/connection.go; its two secrets
// take the place of the source's unsubscribe secret and the one before it,
// which were the node's environment.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/email"
)

// The link key's two secrets: the key links are signed with, and the key it
// replaced, which a link signed before the rotation is still checked against.
const linkKeySecret, previousLinkKeySecret = "EMAIL_LINK_KEY", "EMAIL_LINK_KEY_PREVIOUS"

// linkKeyGate is the lock of a change to the link key: one at a time, across
// the instance.
const linkKeyGate = "campaign-link-key"

// linkKeyBytes is the size of a link key: 32 random bytes, written as 43
// characters of base64url.
const linkKeyBytes = 32

// The link key's sentences: a refusal of campaignLinkKey, which the owner reads
// as os-deploy prints it, or a reason readiness gives.
const (
	linkKeyExists     = "This instance already has a link key (%s). Use --rotate to replace it; the current key is kept as the previous one."
	noLinkKeyToRotate = "This instance has no link key to rotate. Run os-deploy email-link-key without --rotate to make one."
	ambiguousLinkKey  = "The instance holds more than one EMAIL_LINK_KEY or EMAIL_LINK_KEY_PREVIOUS secret, so it cannot tell which one links use."
	linkKeyNotMade    = "Make this instance's link key with os-deploy email-link-key."
	linkKeyUnreadable = "This node cannot read the link key. Every node needs the same MEMQL_MASTER_KEY."
)

var (
	// errNotLinkKeyOwner refuses anyone but a signed-in instance owner, where
	// places don't decide.
	errNotLinkKeyOwner = forbidden("the link key requires a signed-in instance owner")
	// errLinkKeyBusy is a change of the link key that found another one under
	// way.
	errLinkKeyBusy = refusal("Someone else is changing this instance's link key. Try again in a moment.")
)

func init() { app.RegisterWiring("campaigns", wireCampaigns) }

// wireCampaigns gives the node's plug-in the instance's link key: the secrets
// named EMAIL_LINK_*, read as the instance, and no other. It runs on the API
// node and on every app node, so each one that renders or checks a link reads
// the same key. It also gives the plug-in the instance's email app, which a
// journey's step hands its message to.
func wireCampaigns(w *app.Wiring) error {
	worker, ok := w.Plugin("campaigns").(*Worker)
	if !ok {
		return errors.New("campaigns provider unavailable")
	}
	secrets, err := w.Secrets("EMAIL_LINK_*")
	if err != nil {
		return err
	}
	worker.secret = secrets.Resolve
	mail, ok := w.Plugin("email").(*email.Service)
	if !ok {
		return errors.New("campaigns: email provider unavailable")
	}
	worker.mail = mail
	mail.Waits = func(asked time.Duration) { worker.restNewsletters(asked) }
	// The delivery reports of the instance's ACS resource, which the email
	// app matches with their receipts and this app's outcomes record.
	routes, why := deliveryReportRoutes(w.NodeType(), os.Getenv("MEMQL_IDENTITY_BASE_URL"), mail.FeedbackHandler(worker))
	if why != "" {
		w.Logger().Warn("campaigns: this node does not receive the email provider's delivery reports", "reason", why)
		return nil
	}
	for _, route := range routes {
		if err := w.Handle(route); err != nil {
			return err
		}
	}
	return nil
}

// linkKeys are the link key a node signs with and the one before it, which it
// still checks: "" for a key the node does not have.
type linkKeys struct{ Current, Previous string }

// linkKeys reads the instance's link keys, each fresh, through the wiring. A
// node not wired has none. A secret nobody stored, one the master key cannot
// open and a name outside the app's are no key, as for the email connection
// (email's unconnected), and so is a value of blanks, which seals no link and
// opens none (ring). Any other failure is the node's, and is returned.
func (w *Worker) linkKeys(ctx context.Context) (linkKeys, error) {
	if w.secret == nil {
		return linkKeys{}, nil
	}
	ctx = memql.ContextWithFreshRead(ctx)
	var keys linkKeys
	for _, key := range []struct {
		name  string
		value *string
	}{{linkKeySecret, &keys.Current}, {previousLinkKeySecret, &keys.Previous}} {
		value, err := w.secret(ctx, key.name)
		switch {
		case err == nil:
			if strings.TrimSpace(value) != "" {
				*key.value = value
			}
		case memql.IsVariableNotFound(err), memql.IsSecretUndecryptable(err), errors.Is(err, app.ErrSecretOutOfScope):
		default:
			return linkKeys{}, fmt.Errorf("campaigns: the secret %s: %w", key.name, err)
		}
	}
	return keys, nil
}

// linkKeyOwner is the signed-in instance owner who may make the link key:
// storefrontOwner's check. The instance's own work, a synthetic owner, is
// refused with everyone else. A badge at a shared terminal and a program that
// runs for a person are refused first, whatever role they act with, because the
// key lasts longer than either.
//
// Where places decide it is whoever has the permission campaigns/link-key, in a
// session of their own: no token of theirs either. Only the Owner may write the
// instance's secrets, so writer is the instance then, for this key alone. This is
// the one check before those writes.
func (w *Worker) linkKeyOwner(ctx context.Context) (person string, writer context.Context, err error) {
	if err := auth.MayChangeAuthority(ctx); err != nil {
		return "", nil, err
	}
	ac, ok := auth.AccessFromContext(ctx)
	if !ok || ac == nil || ac.Synthetic || strings.TrimSpace(ac.UserId) == "" {
		return "", nil, discovery.Refusal(errNotLinkKeyOwner, "campaigns/link-key")
	}
	err = errNotLinkKeyOwner
	if !discovery.ByPlace(ac.IsClusterOwner, func() bool {
		if _, err = auth.RequirePersonSession(ctx); err == nil {
			err = w.requirePart(ctx, "self", linkKeyPart)
		}
		return err == nil
	}) {
		return "", nil, err
	}
	writer, err = asInstanceByPlace(ctx, "link-key")
	return ac.UserId, writer, err
}

// handleLinkKey is campaignLinkKey: rotate replaces the key, keeping it as the
// previous one; without it the instance makes its first.
func (w *Worker) handleLinkKey(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	rotate, _ := args["rotate"].(bool)
	reply, err := w.makeLinkKey(ctx, rotate)
	if err != nil {
		return nil, err
	}
	return resultNode("campaignLinkKey", reply)
}

// makeLinkKey makes the instance's link key, or rotates it, under the lock
// campaign-link-key, for whom linkKeyOwner lets through. Both names are read fresh
// under the lock; either held twice is ambiguous. Without rotate, a key held
// is refused; with it, a key missing is. The new key is 32 bytes from
// crypto/rand, sealed before anything is written, so a node that cannot seal
// writes nothing. A rotation first copies the current row's sealed value, as
// it is, over the previous row (under a fresh id when there is none): the
// seal binds no name, so the copy opens to the same key, and no key is read
// to make it. It then writes the new key over the current row. A rotation cut
// between its two writes leaves both names on the current key, and the next
// one finishes it.
//
// The answer is {reason: "ok", status, fingerprint, previous, dropped}:
// status is made or rotated, fingerprint the new key's, previous the kept
// key's and dropped the replaced previous key's, "" when there was none or
// when the previous row held the current key's own seal, as a cut rotation
// leaves it: that key is the one kept. A refusal is an answer, {reason,
// message}, so its sentence reaches the owner; a caller who may not make it,
// a lock somebody else holds, a lock lost before a write and a failure are
// errors.
func (w *Worker) makeLinkKey(ctx context.Context, rotate bool) (map[string]any, error) {
	person, writer, err := w.linkKeyOwner(ctx)
	if err != nil {
		return nil, err
	}
	hold, err := w.takeGate(ctx, linkKeyGate, errLinkKeyBusy)
	if err != nil {
		return nil, err
	}
	defer hold.Release()
	fresh := memql.ContextWithFreshRead(ctx)
	current, err := w.store.secretRows(fresh, "link-key", linkKeySecret)
	if err != nil {
		return nil, err
	}
	previous, err := w.store.secretRows(fresh, "link-key", previousLinkKeySecret)
	if err != nil {
		return nil, err
	}
	switch {
	case len(current) > 1 || len(previous) > 1:
		return linkKeyRefusal("secret_name_ambiguous", ambiguousLinkKey), nil
	case !rotate && len(current) == 1:
		return linkKeyRefusal("link_key_exists", fmt.Sprintf(linkKeyExists, current[0].Fingerprint)), nil
	case rotate && len(current) == 0:
		return linkKeyRefusal("link_key_missing", noLinkKeyToRotate), nil
	}
	key := make([]byte, linkKeyBytes)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	made := secretRow{ID: rand.Text()}
	if made.EncryptedValue, made.Fingerprint, err = secret.Encrypt(base64.RawURLEncoding.EncodeToString(key)); err != nil {
		return nil, fmt.Errorf("campaigns: the link key could not be sealed: %w", err)
	}
	reply := map[string]any{"reason": "ok", "status": "made", "previous": "", "dropped": ""}
	if rotate {
		kept := secretRow{ID: rand.Text(), EncryptedValue: current[0].EncryptedValue, Fingerprint: current[0].Fingerprint}
		if len(previous) == 1 {
			kept.ID = previous[0].ID
			// A rotation cut between its writes left the current key's very
			// seal in the previous row: that key is kept, not dropped.
			if previous[0].EncryptedValue != current[0].EncryptedValue {
				reply["dropped"] = previous[0].Fingerprint
			}
		}
		if err := w.writeLinkKeyRow(writer, hold, kept, previousLinkKeySecret, person); err != nil {
			return nil, err
		}
		made.ID = current[0].ID
		reply["status"], reply["previous"] = "rotated", kept.Fingerprint
	}
	if err := w.writeLinkKeyRow(writer, hold, made, linkKeySecret, person); err != nil {
		return nil, err
	}
	reply["fingerprint"] = made.Fingerprint
	return reply, nil
}

// writeLinkKeyRow writes one row of the link key while its lock is held: it
// asks first whether the lock is still held, then writes on a context the
// call's deadline does not reach (detachedWrite), which keeps the access of ctx,
// linkKeyOwner's writer.
func (w *Worker) writeLinkKeyRow(ctx context.Context, hold gateHold, row secretRow, name, addedBy string) error {
	if err := hold.Verify(ctx); err != nil {
		return err
	}
	return detachedWrite(ctx, func(write context.Context) error {
		return w.store.writeLinkKey(write, row, name, addedBy)
	})
}

// linkKeyRefusal is campaignLinkKey's answer that turns the owner down: the
// reason, and the sentence os-deploy prints.
func linkKeyRefusal(reason, message string) map[string]any {
	return map[string]any{"reason": reason, "message": message}
}

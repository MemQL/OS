package campaigns

// readiness.go -- campaignSendingReadiness: whether an organization can send
// now, with the sender it names, answered without sending or writing. Whoever
// may send in the organization may ask. From the source's sending_readiness.go,
// trimmed to an organization and an optional sender: the campaign it also took,
// the unsubscribe link it required and the capture it reported are not here.
// The instance's link key, which the links of an email are signed with, is
// asked of here as the connection is, and so is the host the organization's
// links open on, which takes the place of the unsubscribe link's origin.

import (
	"context"
	"fmt"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

// notConnected is the reason of an instance that holds no email connection.
const notConnected = "Connect this instance to ACS with os-deploy email-connection."

// ambiguousConnection is the reason of an instance that holds more than one
// secret under one of the connection's names: connecting again is refused for
// the same cause, so it is not the sentence that says to connect.
const ambiguousConnection = "The instance holds more than one secret under one of the connection's names, so it cannot tell which one sends."

// connection reports whether the instance holds its email connection: one row
// of each of its two secrets, read as the instance. The fingerprint is the
// access key row's, the last characters of the key; no value is read. A
// connection that is not one gives its reason: not connected when a name has no
// row, then that a name has more than one.
func (w *Worker) connection(ctx context.Context) (connected bool, fingerprint, reason string, err error) {
	ctx = memql.ContextWithFreshRead(ctx)
	endpoint, err := w.store.secretRows(ctx, "connection", email.EndpointSecret)
	if err != nil {
		return false, "", "", err
	}
	key, err := w.store.secretRows(ctx, "connection", email.AccessKeySecret)
	if err != nil {
		return false, "", "", err
	}
	switch {
	case len(endpoint) == 0 || len(key) == 0:
		return false, "", notConnected, nil
	case len(endpoint) > 1 || len(key) > 1:
		return false, "", ambiguousConnection, nil
	}
	return true, key[0].Fingerprint, "", nil
}

// linkKeyState reports the instance's link key as readiness answers it: made
// when EMAIL_LINK_KEY has its one row, read as the instance, beside at most
// one row of the key before it; the fingerprints of the two; and readable,
// whether this node reads the key. A key that is not ready gives its reason:
// either name held twice, as campaignLinkKey refuses it, and then nothing is
// made; then no key row; then a key this node cannot read. No sealed value
// goes in the answer, and no key.
func (w *Worker) linkKeyState(ctx context.Context) (state map[string]any, reason string, err error) {
	ctx = memql.ContextWithFreshRead(ctx)
	current, err := w.store.secretRows(ctx, "link-key", linkKeySecret)
	if err != nil {
		return nil, "", err
	}
	previous, err := w.store.secretRows(ctx, "link-key", previousLinkKeySecret)
	if err != nil {
		return nil, "", err
	}
	keys, err := w.linkKeys(ctx)
	if err != nil {
		return nil, "", err
	}
	readable := keys.Current != ""
	state = map[string]any{"made": false, "fingerprint": "", "previous": "", "readable": readable}
	switch {
	case len(current) > 1 || len(previous) > 1:
		return state, ambiguousLinkKey, nil
	case len(current) == 0:
		return state, linkKeyNotMade, nil
	}
	state["made"], state["fingerprint"] = true, current[0].Fingerprint
	if len(previous) == 1 {
		state["previous"] = previous[0].Fingerprint
	}
	if !readable {
		return state, linkKeyUnreadable, nil
	}
	return state, "", nil
}

// handleSendingReadiness is campaignSendingReadiness. It needs the caller's
// right to send in the organization. The reason is the first thing that keeps
// the organization from sending: no connection, then the link key, then the
// organization's link host, then, when a sender is named, what a send would
// refuse of it; ready is true when nothing does. links names the host as
// stored, its site, and whether the host still serves the site.
// senderRefusal is the sentence an automation holding its sends shows of the
// sender, "" when there is none, whatever the reason: a page flags the sender
// with it without reading the reason.
func (w *Worker) handleSendingReadiness(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ctx = memql.ContextWithFreshRead(ctx)
	accountID := bare(argString(args, "accountId"))
	if accountID == "" {
		return nil, refusal("choose an organization")
	}
	if err := w.requireSendAuthority(ctx, accountID); err != nil {
		return nil, err
	}
	connected, fingerprint, reason, err := w.connection(ctx)
	if err != nil {
		return nil, err
	}
	linkKey, keyReason, err := w.linkKeyState(ctx)
	if err != nil {
		return nil, err
	}
	if reason == "" {
		reason = keyReason
	}
	links, hostReason, err := w.linkHost(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if reason == "" {
		reason = hostReason
	}
	senderRefusal := ""
	if senderID := bare(argString(args, "senderIdentityId")); senderID != "" {
		if _, refused := w.resolveSendIdentityFor(ctx, accountID, senderID); refused.refused() {
			// A refusal that is neither a sender's authoring nor a sender to
			// hold for is a read that failed: its words are the engine's, so
			// the caller is told a code and a reference, not a reason.
			if !refused.Terminal && refused.Held == "" {
				return nil, fmt.Errorf("campaigns: the sender could not be read: %s", refused.Reason)
			}
			senderRefusal = refused.Held
			if reason == "" {
				reason = refused.Reason
			}
		}
	}
	return resultNode("campaignSendingReadiness", map[string]any{
		"accountId": accountID, "ready": reason == "", "reason": reason, "senderRefusal": senderRefusal,
		"connection": map[string]any{"connected": connected, "fingerprint": fingerprint},
		"linkKey":    linkKey,
		"links":      map[string]any{"hostname": links.Hostname, "siteId": links.SiteID, "serving": hostReason == ""},
	})
}

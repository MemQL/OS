package campaigns

// readiness.go -- campaignSendingReadiness: whether an organization can send
// now, with the sender it names, answered without sending or writing. Whoever
// may send in the organization may ask. From the source's sending_readiness.go,
// trimmed to an organization and an optional sender: the campaign it also took,
// the unsubscribe link it required and the capture it reported are not here.

import (
	"context"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

// notConnected is the reason of an instance that holds no email connection.
const notConnected = "Connect this instance to ACS with os-deploy email-connection."

// connection reports whether the instance holds its email connection: one row
// of each of its two secrets, read as the instance. The fingerprint is the
// access key row's, the last characters of the key; no value is read.
func (w *Worker) connection(ctx context.Context) (connected bool, fingerprint string, err error) {
	ctx = memql.ContextWithFreshRead(ctx)
	endpoint, err := w.store.secretRows(ctx, "connection", email.EndpointSecret)
	if err != nil {
		return false, "", err
	}
	key, err := w.store.secretRows(ctx, "connection", email.AccessKeySecret)
	if err != nil {
		return false, "", err
	}
	if len(endpoint) != 1 || len(key) != 1 {
		return false, "", nil
	}
	return true, key[0].Fingerprint, nil
}

// handleSendingReadiness is campaignSendingReadiness. It needs the caller's
// right to send in the organization. The reason is the first thing that keeps
// the organization from sending: no connection, then, when a sender is named,
// what a send would refuse of it; ready is true when nothing does.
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
	connected, fingerprint, err := w.connection(ctx)
	if err != nil {
		return nil, err
	}
	reason, senderRefusal := "", ""
	if !connected {
		reason = notConnected
	}
	if senderID := bare(argString(args, "senderIdentityId")); senderID != "" {
		if _, refused := w.resolveSendIdentityFor(ctx, accountID, senderID); refused.refused() {
			senderRefusal = refused.Held
			if reason == "" {
				reason = refused.Reason
			}
		}
	}
	return resultNode("campaignSendingReadiness", map[string]any{
		"accountId": accountID, "ready": reason == "", "reason": reason, "senderRefusal": senderRefusal,
		"connection": map[string]any{"connected": connected, "fingerprint": fingerprint},
	})
}

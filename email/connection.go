package email

// connection.go -- the owner's builtin, which checks the instance's one ACS
// connection and seals it as two instance secrets. Only a signed-in cluster
// owner connects, or where places decide whoever has the permission for it. The
// connection is checked with one signed POST to emails:send, of an empty object,
// which sends no mail: only the resource's refusal of it, 400 BadRequest, which it
// gives only to a request signed with its key, passes. Then the endpoint and the key are sealed under the master
// key and written over the rows that hold them now, under one hold, which keeps
// two connections' writes from interleaving. A send that reads between the two
// writes, or after a failed write of the key, pairs the new endpoint with the
// old key: that send fails with a 401 and is never sent twice, and running the
// command again repairs the pair.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/core/id"
	"github.com/MemQL/OS/discovery"
)

// connectionHold is the gate a connection is checked and written under.
const connectionHold = "email:connection"

var errNotConnectionOwner = fmt.Errorf("%w: the email connection requires a signed-in instance owner", memql.ErrCapabilityNotHeld)

// connectionOwner is the signed-in cluster owner a connection is made as. A
// synthetic actor, the instance's own included, and an owner with no user are
// refused: the secrets are written as, and added by, the person connecting. A
// badge at a shared terminal and a program that runs for a person are refused
// first, whatever role they act with, because what is sealed here lasts longer
// than either.
//
// Where places decide it is whoever has the permission email/connection, in a
// session of their own: no token of theirs either. Only the Owner is shown and may
// write the instance's secrets, so writer, which finds and writes these rows, is the
// instance then. This is the one check before those writes. While a way back for the Owner waits
// for its letters, the Engine refuses the write of anybody else.
func (s *Service) connectionOwner(ctx context.Context) (person string, writer context.Context, err error) {
	if err := auth.MayChangeAuthority(ctx); err != nil {
		return "", nil, err
	}
	ac, ok := auth.AccessFromContext(ctx)
	if !ok || ac == nil || ac.Synthetic || strings.TrimSpace(ac.UserId) == "" {
		return "", nil, discovery.Refusal(errNotConnectionOwner, "email/connection")
	}
	err = errNotConnectionOwner
	if !discovery.ByPlace(ac.IsClusterOwner, func() bool {
		if _, err = auth.RequirePersonSession(ctx); err == nil && !discovery.Permitted(ctx, s.rights, "self", "email/connection") {
			err = discovery.NotPermitted("email/connection")
		}
		return err == nil
	}) {
		return "", nil, err
	}
	err = nil
	discovery.ByPlace(func() bool { writer = ctx; return true }, func() bool {
		writer, err = discovery.InstanceFor(ctx, "system:email:connection")
		return err == nil
	})
	return ac.UserId, writer, err
}

var errReportsAreTheOwners = fmt.Errorf("%w: only the Owner changes who hears what became of a letter", memql.ErrCapabilityNotHeld)

// reportsOwner is whoever sets or clears the receiver of delivery reports. By them the instance
// knows that a letter to the Owner came back, so where places decide it is the Owner alone.
func (s *Service) reportsOwner(ctx context.Context) (person string, writer context.Context, err error) {
	if person, writer, err = s.connectionOwner(ctx); err != nil {
		return "", nil, err
	}
	if ac, _ := auth.AccessFromContext(ctx); !ac.IsClusterOwner() {
		return "", nil, errReportsAreTheOwners
	}
	return person, writer, nil
}

// connect is the builtin's handler, the capability setConnection: its one node
// carries setConnection's reply.
func (s *Service) connect(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	endpoint, _ := args["endpoint"].(string)
	accessKey, _ := args["accessKey"].(string)
	reply, err := s.setConnection(ctx, endpoint, accessKey)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(reply)
	if err != nil {
		return nil, err
	}
	return []memorynodes.MemoryNode{{ID: "email:" + id.NewShortId(), Concept: "integration:email:result", Type: memorynodes.NodeTypeObject, CreatedAt: time.Now().UTC(), Payload: payload}}, nil
}

// setConnection checks a connection and stores it as the instance's: the
// endpoint, without its slash, as EMAIL_ACS_ENDPOINT and then the key as
// EMAIL_ACS_ACCESS_KEY, each sealed under the master key. It answers {reason,
// endpoint, fingerprint}: "ok" with the endpoint stored and the key's
// fingerprint, or a refusal's reason alone, with nothing stored. An error is a
// caller who may not connect, or a hold, lookup, seal or write that failed;
// none carries the key.
func (s *Service) setConnection(ctx context.Context, endpoint, accessKey string) (map[string]any, error) {
	person, writer, err := s.connectionOwner(ctx)
	if err != nil {
		return nil, err
	}
	// Every lookup reads fresh: a connection another node wrote a moment ago is
	// written over, never beside.
	writer = memql.ContextWithFreshRead(writer)
	sender, err := NewACSSender(ACSConfig{Endpoint: endpoint, AccessKey: accessKey})
	switch {
	case errors.Is(err, errEndpointInvalid):
		return connectionRefusal("endpoint_invalid"), nil
	case errors.Is(err, errAccessKeyInvalid):
		return connectionRefusal("access_key_invalid"), nil
	case err != nil:
		return nil, err
	}
	sender.client.Transport = s.transport
	hold, err := s.hold(ctx, connectionHold)
	if err != nil {
		return nil, err
	}
	defer hold.Release()
	// The key is checked with a send ACS must refuse (checkKey): a signed POST of
	// an empty object, which names no sender, recipient or content and so sends
	// nothing, is answered at once with 400 BadRequest when it is signed with the
	// resource's key, and with 401 when it is not. Only that 400 passes. Any other
	// answer, or none within 20 s, stores nothing. Asking about an operation the
	// resource does not hold is no check: with the right key, ACS answers that GET
	// with 504 after about 30 s, never with 404.
	probe, cancel := context.WithTimeout(ctx, 20*time.Second)
	err = sender.checkKey(probe)
	cancel()
	if err != nil {
		return connectionRefusal("connection_refused"), nil
	}
	if err := hold.Verify(ctx); err != nil {
		return nil, err
	}
	// The instance secrets are a table other apps write too, and a reader takes
	// whichever row of a name it meets first. A name with one row is written
	// over it, one with none gets a fresh id, and one with more is refused.
	type stored struct{ name, value, id, sealed, fingerprint string }
	keyRow := &stored{name: AccessKeySecret, value: accessKey}
	rows := []*stored{{name: EndpointSecret, value: sender.cfg.Endpoint}, keyRow}
	for _, row := range rows {
		ids, err := s.find(writer, row.name)
		if err != nil {
			return nil, err
		}
		if len(ids) > 1 {
			return connectionRefusal("secret_name_ambiguous"), nil
		}
		row.id = rand.Text()
		if len(ids) == 1 {
			row.id = ids[0]
		}
	}
	for _, row := range rows {
		if row.sealed, row.fingerprint, err = secret.Encrypt(row.value); err != nil {
			return nil, err
		}
	}
	if err := hold.Verify(ctx); err != nil {
		return nil, err
	}
	for _, row := range rows {
		if _, err := s.call(writer, "mutation setGlobalSecret", map[string]any{
			"id": row.id, "name": row.name, "encryptedValue": row.sealed, "fingerprint": row.fingerprint,
			"kind": "vendor_api_key", "addedBy": person,
		}); err != nil {
			return nil, err
		}
	}
	return map[string]any{"reason": "ok", "endpoint": sender.cfg.Endpoint, "fingerprint": keyRow.fingerprint}, nil
}

// connectionRefusal is setConnection's answer for a connection it refused: the
// reason alone.
func connectionRefusal(reason string) map[string]any { return map[string]any{"reason": reason} }

// secretIDs are the bare ids of the instance secrets named name among rows,
// each once: a raw Engine query may include related nodes alongside the match,
// and a deleted row holds nothing. A copy of deployables/storefront's, as one
// app does not import another's package.
func secretIDs(rows []map[string]any, name string) []string {
	const prefix = "v1:platform:globalSecret:"
	matches := make(map[string]bool)
	var ids []string
	for _, row := range rows {
		rowID, _ := row["id"].(string)
		bare, ok := strings.CutPrefix(strings.TrimSpace(rowID), prefix)
		if !ok || bare == "" || matches[bare] || row["deleted"] == true {
			continue
		}
		payload, _ := row["payload"].(map[string]any)
		if payload == nil {
			payload = row
		}
		if rowName, _ := payload["name"].(string); strings.TrimSpace(rowName) != name || payload["deleted"] == true {
			continue
		}
		matches[bare] = true
		ids = append(ids, bare)
	}
	return ids
}

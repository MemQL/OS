package machine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"strings"
	"time"

	ws "github.com/MemQL/OS/fleet/machine/workstation"
)

// NewWorkstationKey is generated once on the new computer and placed in its
// protected vault before the claim. If the response is lost the authenticated
// context call can recover the result without repeating the approval.
func NewWorkstationKey() string {
	var b [32]byte
	rand.Read(b[:])
	return "flm_" + base64.RawURLEncoding.EncodeToString(b[:])
}

func workstationPublic(path string) bool {
	switch path {
	case "workstation/check", "workstation/begin", "workstation/continuation", "workstation/request", "workstation/claim":
		return true
	}
	return false
}

func (c *Client) WorkstationCheck(ctx context.Context, target ws.Target) (ws.Preview, error) {
	var v ws.Preview
	if err := c.post(ctx, "workstation/check", "", target, &v); err != nil {
		return ws.Preview{}, err
	}
	if v.Hostname != target.Hostname || v.Tools == nil {
		return ws.Preview{}, errProtocol
	}
	return v, nil
}

func (c *Client) WorkstationRequest(ctx context.Context, target ws.Target, key string) (ws.Challenge, error) {
	if !validKey.MatchString(key) {
		return ws.Challenge{}, ErrRefused
	}
	proof := sha256.Sum256([]byte(key))
	var v ws.Challenge
	if err := c.post(ctx, "workstation/request", "", ws.Ask{Target: target, Proof: hex.EncodeToString(proof[:])}, &v); err != nil {
		return ws.Challenge{}, err
	}
	page, err := url.Parse(v.URL)
	if err != nil || page.Scheme != "https" || page.Hostname() == "" || page.User != nil || len(v.URL) > 2000 || strings.ContainsFunc(v.URL, func(r rune) bool { return r <= ' ' || r > '~' }) || !validNumber.MatchString(v.Number) || !validRequest.MatchString(v.Request) || v.Asked.IsZero() || !v.Expires.After(v.Asked) || v.Expires.Sub(v.Asked) > 30*time.Minute {
		return ws.Challenge{}, errProtocol
	}
	return v, nil
}

func (c *Client) WorkstationClaim(ctx context.Context, target ws.Target, key string, challenge ws.Challenge) (ws.Added, error) {
	if !validKey.MatchString(key) || !validRequest.MatchString(challenge.Request) || challenge.Asked.IsZero() {
		return ws.Added{}, ErrRefused
	}
	var v ws.Added
	if err := c.post(ctx, "workstation/claim", "", ws.Claim{Target: target, Key: key, Request: challenge.Request, Asked: challenge.Asked}, &v); err != nil {
		return ws.Added{}, err
	}
	switch v.State {
	case Waiting, Declined, Ended, NotExpected, NotAllowed:
		if v.ID == "" && v.Hostname == "" {
			return v, nil
		}
	case Added:
		if validID.MatchString(v.ID) && v.Hostname == target.Hostname {
			return v, nil
		}
	}
	return ws.Added{}, errProtocol
}

func (c *Client) WorkstationContext(ctx context.Context, key string) (ws.Device, error) {
	var v ws.Device
	if err := c.post(ctx, "workstation/context", key, struct{}{}, &v); err != nil {
		return ws.Device{}, err
	}
	if !validID.MatchString(v.Machine) || !validID.MatchString(v.ID) || v.Generation < 1 || v.Epoch < 0 || !v.Profile.Valid() {
		return ws.Device{}, errProtocol
	}
	return v, nil
}

// WorkstationBegin records a first installation or replacement handoff.
// This does not grant a credential or authorize a disk operation.
func (c *Client) WorkstationBegin(ctx context.Context, target ws.Target) error {
	return c.workstationReport(ctx, "", "begin", target)
}

// WorkstationContinuation checks whether the owner has reopened enrollment
// of an installed system. It grants no right to boot or reinstall.
func (c *Client) WorkstationContinuation(ctx context.Context, target ws.Target) error {
	return c.workstationReport(ctx, "", "continuation", target)
}

func (c *Client) WorkstationBackup(ctx context.Context, key string, proof ws.Proof) error {
	return c.workstationReport(ctx, key, "backup", proof)
}

func (c *Client) WorkstationProgress(ctx context.Context, key string, v ws.Progress) error {
	if !v.Valid() {
		return ErrRefused
	}
	return c.workstationReport(ctx, key, "progress", v)
}

func (c *Client) workstationReport(ctx context.Context, key, kind string, v any) error {
	var reply struct {
		OK bool `json:"ok"`
	}
	if err := c.post(ctx, "workstation/"+kind, key, v, &reply); err != nil {
		return err
	}
	if !reply.OK {
		return errProtocol
	}
	return nil
}

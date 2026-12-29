package campaigns

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// audience.go -- saving one of an organization's audiences, as the owner's
// files describe it (the campaignSaveAudience builtin).
//
// A save states the audience's name and description whole, so a description
// left out is cleared. Whether new members must confirm their address, and
// whether the audience is active or archived, are kept unless the save names
// them; a new audience asks no confirmation and is active. Only what differs
// from the stored audience is written, each through its own mutation, so the
// same save again writes nothing. Saving needs the right to send in the
// organization, since an audience decides who is mailed. While a series is on
// for the audience, its confirmation and its status also ask for sendPart.

const (
	maxAudienceNameChars        = 200
	maxAudienceDescriptionChars = 1000
)

var (
	errChooseAudience       = refusal("choose an organization and an audience id (up to 160 letters, digits, - and _)")
	errAudienceName         = refusal("Name the audience (up to 200 characters).")
	errAudienceDescription  = refusal("Keep the description under 1000 characters.")
	errAudienceConfirmation = refusal("choose the audience's confirmation: none or required")
	errAudienceStatus       = refusal("choose the audience's status: active or archived")
	errAudienceOrgMoved     = refusal("an audience cannot move between organizations; create another instead")
	errAudienceRunning      = forbidden("a series that is on writes to this list, so changing its confirmation or its status also needs the campaign send permission in this organization")
	errAudienceLocked       = refusal("Someone else is saving this audience. Try again in a moment.")
)

// Compare the state of the editable fields under the audience gate. The
// version is an optimistic concurrency check, never a grant.
func audienceVersion(a Audience) string {
	data, _ := json.Marshal(a)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// handleSaveAudience implements integration.campaigns.saveAudience.
func (w *Worker) handleSaveAudience(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ctx = memql.ContextWithFreshRead(ctx)
	id, account := bare(argString(args, "audienceId")), bare(argString(args, "accountId"))
	if !templateIDPattern.MatchString(id) || account == "" || callerUserID(ctx) == "" {
		return nil, errChooseAudience
	}
	name := strings.TrimSpace(argString(args, "name"))
	description := strings.TrimSpace(argString(args, "description"))
	confirmation, status := argString(args, "confirmation"), argString(args, "status")
	switch {
	case name == "" || utf8.RuneCountInString(name) > maxAudienceNameChars || strings.IndexFunc(name, unicode.IsControl) >= 0:
		return nil, errAudienceName
	case utf8.RuneCountInString(description) > maxAudienceDescriptionChars:
		return nil, errAudienceDescription
	case confirmation != "" && confirmation != "none" && confirmation != "required":
		return nil, errAudienceConfirmation
	case status != "" && status != "active" && status != "archived":
		return nil, errAudienceStatus
	}

	if err := w.requireOrganization(ctx, account); err != nil {
		return nil, err
	}
	if err := w.requireSendAuthority(ctx, account); err != nil {
		return nil, err
	}
	if err := w.requirePart(ctx, account, writePart); err != nil {
		return nil, err
	}
	hold, err := w.takeGate(ctx, audienceLock(id), errAudienceLocked)
	if err != nil {
		return nil, err
	}
	defer hold.Release()
	stored, found, err := w.store.AudienceByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, guarded := args["expectedVersion"]; guarded {
		current := "new"
		if found {
			current = audienceVersion(stored)
		}
		if current != argString(args, "expectedVersion") {
			return nil, refusal("The audience changed. Review the current audience and try again.")
		}
	}
	write := func(mutation string, values map[string]any) error {
		return w.lockedWrite(ctx, hold, mutation, id, account, values)
	}

	if !found {
		if err := w.requireNew(ctx, account, "audienceById", "audienceId", id); err != nil {
			return nil, err
		}
		values := map[string]any{"audienceId": id, "name": name, "accountId": accountRef(account)}
		if description != "" {
			values["description"] = description
		}
		if confirmation != "" {
			values["confirmation"] = confirmation
		}
		if err := write("createAudience", values); err != nil {
			return nil, err
		}
		if status == "archived" {
			if err := write("archiveAudience", map[string]any{"audienceId": id}); err != nil {
				return nil, err
			}
			return audienceReceipt(id, status, true)
		}
		return audienceReceipt(id, "active", true)
	}

	if !sameOrganization(account, stored.AccountID) {
		return nil, errAudienceOrgMoved
	}
	// An audience with no confirmation stored asks none, and one with no status
	// is active.
	storedConfirmation, target := cmp.Or(stored.Confirmation, "none"), cmp.Or(stored.Status, "active")
	confirms := confirmation != "" && confirmation != storedConfirmation
	moves := status != "" && status != target
	// Asked before the first write, so a refused save changes nothing.
	if confirms || moves {
		if err := w.requireAudienceChange(ctx, account, id); err != nil {
			return nil, err
		}
	}
	saved := false
	if stored.Name != name || stored.Description != description {
		if err := write("updateAudience", map[string]any{"audienceId": id, "name": name, "description": description}); err != nil {
			return nil, err
		}
		saved = true
	}
	if confirms {
		if err := write("setAudienceConfirmation", map[string]any{"audienceId": id, "confirmation": confirmation}); err != nil {
			return nil, err
		}
		saved = true
	}
	if moves {
		mutation := map[string]string{"archived": "archiveAudience", "active": "restoreAudience"}[status]
		if err := write(mutation, map[string]any{"audienceId": id}); err != nil {
			return nil, err
		}
		target, saved = status, true
	}
	return audienceReceipt(id, target, saved)
}

// requireAudienceChange asks for sendPart too when a series that is on writes to
// the people of the audience, a newsletter that is still going out included.
// Whether the audience asks for confirmation decides whom such a series writes
// to next, and archiving or restoring it whether anyone can join.
//
// A series is turned on under the list's lock too (switchLocks), so one that is
// not on here is not turned on before the change is written.
func (w *Worker) requireAudienceChange(ctx context.Context, account, audienceID string) error {
	return w.requireRunningChange(ctx, account, errAudienceRunning, func(j journeyRow) bool {
		return bare(j.Trigger.AudienceID) == audienceID
	})
}

// audienceReceipt is the answer to an audience's save: the audience, its
// status, and whether anything was written.
func audienceReceipt(id, status string, saved bool) ([]memorynodes.MemoryNode, error) {
	return resultNode("campaignAudienceSaved", map[string]any{"audienceId": id, "status": status, "saved": saved})
}

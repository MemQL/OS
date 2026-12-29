package deployables

// archive.go -- a website is archived and brought back. Nothing of it is deleted: an archived
// website isn't served, and that is all.

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery"
)

// siteStaysOff is told to whoever brings a website back that was live, and may put none live.
const (
	siteStaysOff = "It is off. " + whoTurnsItOn
	whoTurnsItOn = `Somebody with the permission "Put live" turns it on.`
)

// archive is siteArchive, and restore siteRestore. Each asks for the permission to archive in
// the website's account and writes as the caller, whom the guard of a website asks as well.
// Going live takes the permission for that too, so without it a website that was live comes
// back switched off. One that is already as asked is left alone.
//
// An assistant may do neither, as it may not publish a version (publishVersionCall).
func (p *publisher) archive(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	return p.shelve(ctx, siteText(args, "siteId"), false)
}

func (p *publisher) restore(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	return p.shelve(ctx, siteText(args, "siteId"), true)
}

func (p *publisher) shelve(called context.Context, id string, back bool) ([]memorynodes.MemoryNode, error) {
	if _, viaAssistant := auth.AssistantSession(called); viaAssistant {
		return nil, memql.ErrCapabilityNotHeld
	}
	ctx, failures := auth.ContextHearingReadFailures(called)
	// A right that could not be read is not one that is missing.
	unread := func() error {
		err := discovery.Unread(ctx, failures)
		if err == nil {
			return nil
		}
		discovery.PassOn(called, err)
		return discovery.NotRead(err)
	}
	rows, err := p.rows(ctx, "siteById", map[string]any{"siteId": id})
	if err != nil {
		return nil, err
	}
	if err := unread(); err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, fmt.Errorf("%w: site unavailable", memql.ErrCapabilityNotHeld)
	}
	row := rows[0]
	account, full, status := siteText(row, "accountId"), siteText(row, "id"), siteText(row, "status")
	allowed := p.capable(ctx, account, auth.VerbExecute, partPrefix+"retire")
	publishes := allowed && back && p.capable(ctx, account, auth.VerbExecute, partPrefix+"publish")
	if err := unread(); err != nil {
		return nil, err
	}
	if !allowed {
		return nil, discovery.NotPermitted("deployables/archive")
	}
	if back != (status == "archived") {
		return packageResult(map[string]any{"siteId": full, "status": status})
	}
	name, fields := "archiveSite", map[string]any{"siteId": full, "archivedFrom": status}
	answer := map[string]any{"siteId": full, "status": "archived"}
	if back {
		was, err := p.rows(auth.ContextWithInternalOrigin(ctx), "siteArchivedFrom", map[string]any{"siteId": full})
		if err != nil {
			return nil, err
		}
		if err := unread(); err != nil {
			return nil, err
		}
		if len(was) != 1 {
			return nil, fmt.Errorf("%w: site unavailable", memql.ErrCapabilityNotHeld)
		}
		// Of one that was archived before that was kept, nobody knows. It comes back off.
		status = "disabled"
		switch from := siteText(was[0], "archivedFrom"); {
		case from == "draft", from == "live" && publishes:
			status = from
		case from == "live":
			answer["message"] = siteStaysOff
		}
		name, fields = "restoreSite", map[string]any{"siteId": full, "status": status}
		answer["status"] = status
	}
	at := rowTime(row, "createdAt")
	if at.IsZero() {
		return nil, fmt.Errorf("site version unavailable")
	}
	err = p.write(memql.ContextWithRowVersionFence(ctx, sites.SiteConcept, full, at), name, fields)
	if memql.IsRowVersionChanged(err) {
		return nil, fmt.Errorf("%w: site changed meanwhile", memql.ErrInvalidArgument)
	}
	if err != nil {
		if again := unread(); again != nil {
			return nil, again
		}
		return nil, err
	}
	return packageResult(answer)
}

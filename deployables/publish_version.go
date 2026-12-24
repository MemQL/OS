package deployables

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
)

// Keep both sides of the promotion/activation boundary recoverable. The checked
// version is carried to the existing mutation without changing its caller.
//
// An assistant may not publish, whatever its person may do. Nothing more is
// asked of the credential, as for a deploy.
func (p *publisher) publishVersionCall(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	if _, viaAssistant := auth.AssistantSession(ctx); viaAssistant {
		return nil, memql.ErrCapabilityNotHeld
	}
	rows, err := p.rows(ctx, "siteById", map[string]any{"siteId": args["siteId"]})
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, fmt.Errorf("%w: site unavailable", memql.ErrCapabilityNotHeld)
	}
	row := rows[0]
	allowed := p.capable(ctx, siteText(row, "accountId"), "execute", partPrefix+"publish")
	err = publishVersion(ctx, args, row, allowed, func(ctx context.Context, name string, fields map[string]any) error {
		statement, err := parser.RenderCall("mutation "+name, fields)
		if err != nil {
			return err
		}
		_, err = p.engine.Execute(ctx, statement)
		return err
	})
	if memql.IsRowVersionChanged(err) {
		return nil, fmt.Errorf("%w: site changed before publication", memql.ErrInvalidArgument)
	}
	if err != nil {
		return nil, err
	}
	return packageResult(map[string]any{"siteId": row["id"]})
}
func publishVersion(ctx context.Context, args, row map[string]any, allowed bool, write func(context.Context, string, map[string]any) error) error {
	if !allowed {
		return fmt.Errorf("%w: site publication requires the publish part", memql.ErrCapabilityNotHeld)
	}
	id, ref := siteText(row, "id"), siteText(args, "candidateRef")
	if !sameSiteID(id, siteText(args, "siteId")) || !sameSiteID(siteText(row, "packageId"), siteText(args, "packageId")) || siteText(args, "deployable") == "" || siteText(args, "deployable") != siteText(row, "packageDeployableName") {
		return fmt.Errorf("%w: site no longer belongs to that placement", memql.ErrInvalidArgument)
	}
	if _, ok := sites.BundlePrefix(id, ref); !ok {
		return fmt.Errorf("%w: invalid site version", memql.ErrInvalidArgument)
	}
	if siteText(row, "status") == "archived" {
		return fmt.Errorf("%w: site is archived", memql.ErrInvalidArgument)
	}
	at := rowTime(row, "createdAt")
	if at.Equal(time.Time{}) {
		return errors.New("site version unavailable")
	}
	ctx = memql.ContextWithRowVersionFence(ctx, sites.SiteConcept, id, at)
	switch siteText(args, "action") {
	case "promote":
		if siteText(row, "bundleRef") == ref {
			return nil
		}
		if siteText(row, "candidateRef") != ref {
			return fmt.Errorf("%w: candidate has changed", memql.ErrInvalidArgument)
		}
		return write(ctx, "promoteSiteCandidate", map[string]any{"siteId": id, "candidateRef": ref})
	case "activate":
		if siteText(row, "bundleRef") != ref {
			return fmt.Errorf("%w: serving version has changed", memql.ErrInvalidArgument)
		}
		if siteText(row, "status") == "live" {
			return nil
		}
		return write(ctx, "updateSiteStatus", map[string]any{"siteId": id, "status": "live"})
	default:
		return fmt.Errorf("%w: unknown publication action", memql.ErrInvalidArgument)
	}
}

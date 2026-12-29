package deployables

// direct_calls.go -- the calls that change a website's settings and forms and remove a web
// address, for os-deploy and whoever calls the API. The page makes the same changes itself.
//
// Where places decide each asks once for the permission, in the account of the record, and the
// instance writes. That takes a session of the person's own: a badge, a program that runs for
// somebody and an access token are refused. Elsewhere each is the mutation that it stands for,
// made as the caller.

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery"
)

// setSettings is siteSettingsSet, and setShopperForms siteShopperFormsSet. An assistant may do
// neither, as it may not publish a version (publishVersionCall).
func (p *publisher) setSettings(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	settings, ok := args["settings"].(map[string]any)
	if _, viaAssistant := auth.AssistantSession(ctx); viaAssistant {
		return nil, memql.ErrCapabilityNotHeld
	}
	if !ok {
		return nil, fmt.Errorf("%w: settings must be an object", memql.ErrInvalidArgument)
	}
	return p.setOnSite(ctx, "updateSiteSettings", siteText(args, "siteId"), "settings", settings)
}

func (p *publisher) setShopperForms(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	on, ok := args["shopperForms"].(bool)
	if _, viaAssistant := auth.AssistantSession(ctx); viaAssistant {
		return nil, memql.ErrCapabilityNotHeld
	}
	if !ok {
		return nil, fmt.Errorf("%w: shopperForms must be true or false", memql.ErrInvalidArgument)
	}
	return p.setOnSite(ctx, "updateSiteShopperForms", siteText(args, "siteId"), "shopperForms", on)
}

func (p *publisher) setOnSite(ctx context.Context, name, id, field string, value any) ([]memorynodes.MemoryNode, error) {
	if discovery.NeedsDataRight() {
		call, err := parser.RenderCall("mutation "+name, map[string]any{"siteId": id, field: value})
		if err != nil {
			return nil, err
		}
		if _, err := p.engine.Execute(ctx, call); err != nil {
			return nil, err
		}
		return packageResult(map[string]any{"siteId": id})
	}
	writer, site, err := asked(ctx, asks(p.capable), sites.SiteConcept, ownersWrites["mutation "+name], func(ctx context.Context) ([]map[string]any, error) {
		return p.rows(ctx, "siteById", map[string]any{"siteId": id})
	})
	if err != nil {
		return nil, err
	}
	id = siteText(site, "id")
	if err := changedMeanwhile(p.write(writer, name, map[string]any{"siteId": id, field: value})); err != nil {
		return nil, err
	}
	return packageResult(map[string]any{"siteId": id})
}

// remove is customDomainRemove.
func (c *customDomains) remove(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	const name = "mutation removeCustomDomain"
	fields := map[string]any{"domainId": siteText(args, "domainId")}
	if !discovery.NeedsDataRight() {
		writer, domain, err := asked(ctx, c.asker, CustomDomainConcept, ownersWrites[name], func(ctx context.Context) ([]map[string]any, error) {
			return c.call(ctx, "query customDomainById", fields)
		})
		if err != nil {
			return nil, err
		}
		ctx, fields = writer, map[string]any{"domainId": siteText(domain, "id")}
	}
	rows, err := c.call(ctx, name, fields)
	if err := changedMeanwhile(err); err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, fmt.Errorf("%w: no custom domain %q that you can read", memql.ErrInvalidArgument, siteText(args, "domainId"))
	}
	stored, ok := rows[0]["payload"].(map[string]any)
	if !ok {
		stored = rows[0]
	}
	return domainResult(map[string]any{"domainId": siteText(rows[0], "id"), "hostname": siteText(stored, "hostname"), "status": siteText(stored, "status")})
}

// asked is the one check before the instance changes a record for somebody. The record is read
// as they are, the permission asked in its account, and the write held to the version that was
// read, so also to that account.
func asked(ctx context.Context, asker discovery.Asker, concept, permission string, read func(context.Context) ([]map[string]any, error)) (writer context.Context, row map[string]any, err error) {
	if _, err := auth.RequirePersonSession(ctx); err != nil {
		return nil, nil, err
	}
	if err := discovery.Reads(ctx, func(ctx context.Context) error {
		rows, err := read(ctx)
		if err != nil {
			return err
		}
		if len(rows) != 1 || siteText(rows[0], "id") == "" || rowTime(rows[0], "createdAt").IsZero() {
			return fmt.Errorf("%w: there is no such record that you can read", memql.ErrInvalidArgument)
		}
		row = rows[0]
		if !discovery.Permitted(ctx, asker, siteText(row, "accountId"), "deployables/"+permission) {
			return discovery.NotPermitted("deployables/" + permission)
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	writer, err = asInstanceByPlace(ctx, permission)
	if err != nil {
		return nil, nil, err
	}
	return memql.ContextWithRowVersionFence(writer, concept, siteText(row, "id"), rowTime(row, "createdAt")), row, nil
}

func changedMeanwhile(err error) error {
	if memql.IsRowVersionChanged(err) {
		return fmt.Errorf("%w: it was changed meanwhile, so try again", memql.ErrInvalidArgument)
	}
	return err
}

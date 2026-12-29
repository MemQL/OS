package deployables

// domains_plugin.go -- the custom-domain calls: binding a hostname to a site,
// reading the DNS records it needs, and the scheduled sweep that walks each
// binding from its DNS checks to a certificate and a route.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/id"
	"github.com/MemQL/OS/deployables/domains"
	"github.com/MemQL/OS/discovery"
)

type customDomains struct {
	// call runs one query or mutation as ctx says: the caller's actor for what
	// a person asks, the instance's for the sweep.
	call func(context.Context, string, map[string]any) ([]map[string]any, error)
	// asker answers what somebody holds, where places decide.
	asker discovery.Asker
	// free gives a removed binding's hostname up in the instance's register.
	free        func(ctx context.Context, hostname, holder string) error
	cfg         domains.Config
	resolver    domains.Resolver
	provisioner domains.Provisioner
	logger      *slog.Logger
	newID       func() string
	newToken    func() (string, error)
}

func init() {
	memql.RegisterPlugin("customDomain", func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		e, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("custom domains require the instance engine")
		}
		names := e.Hostnames()
		return &customDomains{
			asker: e,
			call: func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
				q, err := parser.RenderCall(op, args)
				if err != nil {
					return nil, err
				}
				if strings.HasPrefix(op, "query ") {
					ctx = memql.ContextWithFreshRead(ctx)
				}
				res, err := e.Execute(ctx, q)
				if err != nil {
					return nil, err
				}
				return memql.MaterializeRows(res), nil
			},
			free:        names.Free,
			cfg:         domains.ConfigFromEnv(),
			resolver:    domains.NewSystemResolver(),
			provisioner: domains.NewLazyProvisioner(domains.NewAPIProvisioner),
			logger:      p.Logger,
			newID:       id.NewShortId,
			newToken:    domains.NewToken,
		}, nil
	})
}

func (*customDomains) IntegrationName() string { return "customDomain" }

func (c *customDomains) Capabilities() []memql.IntegrationCapability {
	return []memql.IntegrationCapability{
		{Name: "add", Handler: c.add},
		{Name: "dnsGuidance", Handler: c.guidance},
		{Name: "remove", Handler: c.remove},
		{Name: "reconcile", Handler: c.reconcile},
	}
}

// writer is who reads and writes the bindings of an account's sites: the caller, whom the
// guard of a binding asks. Where places decide it is the instance, for whoever has the
// permission for that, and this is the one check before what it writes.
func (c *customDomains) writer(ctx context.Context, account string) (context.Context, error) {
	if !discovery.ByPlace(func() bool { return true }, func() bool {
		return discovery.Permitted(ctx, c.asker, account, "deployables/domains")
	}) {
		return nil, discovery.NotPermitted("deployables/domains")
	}
	return asInstanceByPlace(ctx, "domains")
}

// add binds a hostname to a site the caller can read. The site is read and
// the binding written as the caller, or as writer says; the write carries
// internal origin only because its token is minted here.
func (c *customDomains) add(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	siteID := strings.TrimSpace(siteText(args, "siteId"))
	host, err := memql.CanonicalHostname(strings.TrimSpace(siteText(args, "hostname")))
	if err != nil {
		return nil, fmt.Errorf("%w: a custom domain requires a hostname such as www.example.com", memql.ErrInvalidArgument)
	}
	if err := validateCustomHost(host, siteDomain()); err != nil {
		return nil, fmt.Errorf("%w: %v", memql.ErrInvalidArgument, err)
	}
	var site string
	var bound []map[string]any
	reads := func(ctx context.Context) error {
		sites, err := c.call(ctx, "query siteById", map[string]any{"siteId": siteID})
		if err != nil {
			return err
		}
		if len(sites) != 1 || siteText(sites[0], "id") == "" {
			return fmt.Errorf("%w: no site %q that you can read", memql.ErrInvalidArgument, siteID)
		}
		site = siteText(sites[0], "id")
		reader, err := c.writer(ctx, siteText(sites[0], "accountId"))
		if err != nil {
			return err
		}
		bound, err = c.call(reader, "query customDomainsForSite", map[string]any{"siteId": site})
		return err
	}
	discovery.ByPlace(func() bool { err = reads(ctx); return err == nil }, func() bool { err = discovery.Reads(ctx, reads); return err == nil })
	if err != nil {
		return nil, err
	}
	writer, err := asInstanceByPlace(ctx, "domains") // c.writer has asked
	if err != nil {
		return nil, err
	}
	held := 0
	for _, b := range bound {
		if siteText(b, "status") != domains.StatusRemoved {
			held++
		}
	}
	if c.cfg.MaxPerSite > 0 && held >= c.cfg.MaxPerSite {
		return nil, fmt.Errorf("%w: the site already has %d custom domains, the most it may have", memql.ErrInvalidArgument, held)
	}
	token, err := c.newToken()
	if err != nil {
		return nil, err
	}
	domainID := c.newID()
	store := domains.NewStore(func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
		return c.call(auth.ContextWithInternalOrigin(ctx), op, args)
	})
	if err := store.Create(writer, domainID, site, host, token); err != nil {
		return nil, err
	}
	return domainResult(map[string]any{
		"domainId": CustomDomainConcept + ":" + domainID,
		"siteId":   site,
		"hostname": host,
		"status":   domains.StatusPendingDNS,
		"records":  domains.Guidance(ctx, c.resolver, host, token, c.cfg.EdgeHost),
	})
}

// guidance states a binding the caller can read and the records it needs. Where places decide
// they can read those of the accounts they have the permission in.
func (c *customDomains) guidance(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	reader, err := asInstanceByPlace(ctx, "domains")
	if err != nil {
		return nil, err
	}
	rows, err := c.call(reader, "query customDomainById", map[string]any{"domainId": strings.TrimSpace(siteText(args, "domainId"))})
	if err != nil {
		return nil, err
	}
	if len(rows) == 1 {
		asked, failures := auth.ContextHearingReadFailures(ctx)
		if _, err := c.writer(asked, siteText(rows[0], "accountId")); err != nil {
			if unread := discovery.Unread(asked, failures); unread != nil {
				discovery.PassOn(ctx, unread)
				return nil, discovery.NotRead(unread)
			}
			rows = nil // it is as one that is not there
		}
	}
	if len(rows) != 1 {
		return nil, fmt.Errorf("%w: no custom domain %q that you can read", memql.ErrInvalidArgument, siteText(args, "domainId"))
	}
	row := rows[0]
	return domainResult(map[string]any{
		"domainId":      siteText(row, "id"),
		"hostname":      siteText(row, "hostname"),
		"status":        siteText(row, "status"),
		"failureReason": siteText(row, "failureReason"),
		"failureDetail": siteText(row, "failureDetail"),
		"records":       domains.Guidance(ctx, c.resolver, siteText(row, "hostname"), siteText(row, "token"), c.cfg.EdgeHost),
	})
}

// reconcile runs one sweep, for the schedule alone.
func (c *customDomains) reconcile(ctx context.Context, _ map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ac, ok := auth.AccessFromContext(ctx)
	if !auth.OriginFromContext(ctx).IsInternal() || !ok || !ac.Synthetic {
		return nil, fmt.Errorf("%w: custom-domain reconciliation requires the schedule", memql.ErrCapabilityNotHeld)
	}
	instance, err := memql.ContextAsInstance(ctx, "system:deployables:domains")
	if err != nil {
		return nil, err
	}
	store := domains.NewStore(func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
		return c.call(auth.ContextWithInternalOrigin(ctx), op, args)
	})
	release := func(ctx context.Context, hostname, domainID string) error {
		holder := domainID
		if !strings.HasPrefix(holder, CustomDomainConcept+":") {
			holder = CustomDomainConcept + ":" + memql.BareShortId(domainID)
		}
		return c.free(ctx, hostname, holder)
	}
	pass, err := domains.NewReconciler(store, c.cfg, c.resolver, c.provisioner, c.logger, release).Run(instance)
	if err != nil {
		return nil, err
	}
	return domainResult(pass)
}

func domainResult(data any) ([]memorynodes.MemoryNode, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return []memorynodes.MemoryNode{{ID: "customDomain:" + id.NewShortId(), Concept: "integration:customDomain:result", Type: memorynodes.NodeTypeObject, CreatedAt: time.Now().UTC(), Payload: b}}, nil
}

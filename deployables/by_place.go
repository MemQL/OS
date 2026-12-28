package deployables

// by_place.go -- what Deployables does otherwise where a person's place and what is ticked
// for them decide (discovery.ByPlace).

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// asInstanceByPlace is the instance's own context where places decide, for a record that a
// permission covers and its own rule keeps for the Instance Owner. Whoever uses it has asked
// for that permission. Elsewhere the caller goes on as they are.
func asInstanceByPlace(ctx context.Context, part string) (acting context.Context, err error) {
	discovery.ByPlace(func() bool { acting = ctx; return true }, func() bool {
		acting, err = memql.ContextAsInstance(ctx, "system:deployables:"+part)
		return err == nil
	})
	return acting, err
}

// asks is the Engine's answer about one right, as discovery.Permitted asks for it.
type asks func(ctx context.Context, account, verb, resource string) bool

func (a asks) OrganizationCapable(ctx context.Context, account, verb, resource string) bool {
	return a != nil && a(ctx, account, verb, resource)
}

// ownersWrites are the mutations that state no right, or write a record whose rule keeps it
// for the Instance Owner, each with the permission of the page's action that makes them. Where
// places decide the page asks for it and the instance writes. Called directly they stay the
// Owner's.
var ownersWrites = map[string]string{
	"mutation updateSiteSettings":     "publish",
	"mutation updateSiteShopperForms": "publish",
	"mutation updateSiteBundle":       "publish",
	"mutation removeCustomDomain":     "domains",
}

// writer is who makes the page's change. This is the one check before the instance writes
// one of ownersWrites, in the account that the page is of. The row version, which the caller
// fences, holds the website to that account.
func (v *operationPage) writer(ctx context.Context, p *publisher, name string) (context.Context, error) {
	permission := ownersWrites[name]
	if permission == "" || discovery.NeedsDataRight() {
		return ctx, nil
	}
	if !discovery.Permitted(ctx, asks(p.capable), v.account, "deployables/"+permission) {
		return nil, missing("deployables", permission)
	}
	return asInstanceByPlace(ctx, permission)
}

// missing refuses with the permission that somebody lacks, by the name it has where it is given.
func missing(app, id string) error {
	for _, a := range auth.Permissions() {
		for _, p := range a.Permissions {
			if a.App == app && p.ID == id {
				return fmt.Errorf("%w: this takes the permission %q", memql.ErrCapabilityNotHeld, p.Says)
			}
		}
	}
	return memql.ErrCapabilityNotHeld
}

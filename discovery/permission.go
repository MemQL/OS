package discovery

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// Asker answers whether whoever acts holds a right in an account. The Engine does
// (memql.MemQLEngine.OrganizationCapable).
type Asker interface {
	OrganizationCapable(ctx context.Context, account, verb, resource string) bool
}

// Asks is the Engine's answer about one right as an Asker, for an app that keeps no more of
// the Engine than that.
type Asks func(ctx context.Context, account, verb, resource string) bool

func (a Asks) OrganizationCapable(ctx context.Context, account, verb, resource string) bool {
	return a != nil && a(ctx, account, verb, resource)
}

// Permitted says whether whoever acts has a permission in this account, by its name:
// "campaigns/send" is the permission send of the app campaigns. They have it when they hold
// every right that it opens. Nobody has one that no app declares.
//
// A right that could not be read isn't held. Whoever listens hears that (NoteReadFailure),
// and tells the person to try again.
func Permitted(ctx context.Context, e Asker, account, permission string) bool {
	if e == nil {
		return false
	}
	for _, app := range auth.Permissions() {
		for _, p := range app.Permissions {
			if app.App+"/"+p.ID != permission {
				continue
			}
			for _, right := range p.Opens {
				if !e.OrganizationCapable(ctx, account, right.Verb, right.Resource) {
					return false
				}
			}
			return len(p.Opens) > 0
		}
	}
	return false
}

// notThere is whether an app is by license and this instance has not got it. Then it is no
// question of permissions, and nobody there has it.
func notThere(app string) bool {
	return auth.LicensorNamed() && auth.Bundles()[app] != "" && !auth.InstanceHas(app)
}

// NotThere is the refusal of an app that this instance has not got, and nil of any other. Whoever
// refuses for a right of an app, in words of their own, asks this first.
func NotThere(app string) error {
	if notThere(app) {
		return memql.NotLicensed(app)
	}
	return nil
}

// NotPermitted refuses with the permission that somebody lacks, by the name it has where it is
// given, or because the instance does not have the app.
func NotPermitted(permission string) error {
	for _, a := range auth.Permissions() {
		for _, p := range a.Permissions {
			if a.App+"/"+p.ID == permission {
				if err := NotThere(a.App); err != nil {
					return err
				}
				return fmt.Errorf("%w: this takes the permission %q", memql.ErrCapabilityNotHeld, p.Says)
			}
		}
	}
	return memql.ErrCapabilityNotHeld
}

// Refusal is how somebody is refused who may not at all: with the permission that it takes where
// places decide, and with old elsewhere.
func Refusal(old error, permission string) (says error) {
	ByPlace(func() bool { says = old; return true }, func() bool { says = NotPermitted(permission); return true })
	return says
}

// ByPlace answers with now where a person's place and what is ticked for them decide, and with
// old elsewhere. The other of the two isn't asked. No other code of the apps reads which it is.
func ByPlace(old, now func() bool) bool {
	if auth.PlacesDecide() {
		return now()
	}
	return old()
}

// NeedsDataRight says whether an app asks for the right to create or update data beside its
// own permission. Where places decide it doesn't: the action has said who may, and lends its
// person that right for as long as it runs.
func NeedsDataRight() bool {
	return ByPlace(func() bool { return true }, func() bool { return false })
}

// InstanceFor is the instance's own context for a change that somebody may make by a
// permission, where the record's rule keeps it for the Instance Owner. Whoever uses it has
// asked for that permission. The rights are the instance's. The record says who made the
// change, which is whoever asked.
func InstanceFor(ctx context.Context, actor string) (context.Context, error) {
	instance, err := memql.ContextAsInstance(ctx, actor)
	if err != nil {
		return nil, err
	}
	return auth.ContextWithToken(instance, auth.TokenInfoFromContext(ctx)), nil
}

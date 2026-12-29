package discovery

import (
	"context"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// Caller says who is calling: a signed-in person, or a person through an
// assistant's connection. It refuses every other call. Through an assistant,
// too, the person has to be the one acting. The cluster at work is not, and
// neither is server code that borrows a person's authority.
func Caller(ctx context.Context) (person string, viaAssistant bool, err error) {
	// The assistant comes first. A call it brought stays its own, even one that
	// would pass for the person's session as well.
	if a, ok := auth.AssistantSession(ctx); ok {
		ac, acting := auth.AccessFromContext(ctx)
		if !acting {
			return a.UserID, true, nil
		}
		if ac.Synthetic || ac.Unranked || ac.RoleStandIn {
			return "", false, memql.ErrCapabilityNotHeld
		}
		return ac.UserId, true, nil
	}
	person, err = auth.RequirePersonSession(ctx)
	if err != nil {
		return "", false, err
	}
	// AssistantSession is silent while somebody other than its person acts.
	// Asked without an actor it answers what was set, and a call that an
	// assistant brought for one person is not another person's own.
	if _, brought := auth.AssistantSession(context.WithValue(ctx, auth.AccessContextKey, nil)); brought {
		return "", false, memql.ErrCapabilityNotHeld
	}
	return person, false, nil
}

// ownOrganization is the instance's own account: the Engine names it "self".
const ownOrganization = "self"

// HelpsRunInstance says that a role on the instance gives no say in what this account decides for
// itself. An owner's gives it in the instance's own organization, and in no other account. Where
// places decide nobody's role takes a say away in that organization: their permissions say it.
func HelpsRunInstance(role auth.Role, account string) bool {
	own := memql.BareShortId(account) == ownOrganization
	return auth.IsClusterOperator(role) && !(own && ByPlace(func() bool { return role == auth.RoleOwner }, func() bool { return true }))
}

// InstanceOwnerIn says that person, who calls, owns the instance, and that this account is its own
// organization. There they do whatever anybody else may.
func InstanceOwnerIn(ctx context.Context, account, person string) bool {
	ac, _ := auth.AccessFromContext(ctx)
	return ac.IsClusterOwner() && !ac.Synthetic && person != "" && memql.BareShortId(ac.UserId) == memql.BareShortId(person) &&
		!HelpsRunInstance(ac.Role, account)
}

// Admit is what a provider's handler calls first, with the names of its
// provider and its method. It answers whom the call is for, or
// memql.ErrCapabilityNotHeld.
//
// A signed-in person passes. A person acting through an assistant passes only
// when a registered app of that provider offers a binding whose function runs
// integration.<provider>.<method>, or whose touch has its words from there. For
// the change of a binding with a touch the call also has to run with an approval
// (app.Approvals.With). This is the check that counts, whatever the program that
// sent the call had checked. That the approval was for this very change is that
// program's to hold: the call says that there is one, and not what for.
// The handler's own checks follow for both.
func Admit(ctx context.Context, e *memql.MemQLEngine, provider, method string) (person string, err error) {
	person, viaAssistant, err := Caller(ctx)
	if err != nil {
		return "", memql.ErrCapabilityNotHeld
	}
	if viaAssistant {
		assistant, _ := auth.AssistantSession(ctx)
		if offered, touch := offers(e, provider, method); !offered || touch && assistant.Approval == "" {
			return "", memql.ErrCapabilityNotHeld
		}
	}
	return person, nil
}

// offers answers whether the one app of that provider offers what runs this
// method, and whether a change that needs a touch is among that. A handler knows
// its method and not the task that was called, so one task that runs it and is not
// offered keeps the method closed, and one with a touch asks for it always.
func offers(e *memql.MemQLEngine, provider, method string) (offered, touch bool) {
	if e == nil || e.Functions() == nil {
		return false, false
	}
	var app *App
	for _, a := range apps {
		if a.Provider != provider {
			continue
		}
		if app != nil {
			return false, false
		}
		app = &a
	}
	if app == nil {
		return false, false
	}
	runs := func(operation string) (theirs, ok bool) {
		f, ok := e.Functions().Lookup(operation)
		if !ok || f.Executor != "integration."+provider+"."+method {
			return false, false
		}
		return strings.HasPrefix(f.Origin, "unified:"+app.Domain+"/"), true
	}
	for _, b := range app.Tasks {
		if b.OnTeam && NeedsDataRight() {
			continue
		}
		if theirs, ok := runs(b.Operation); ok {
			if b.Offered == nil || !theirs {
				return false, false
			}
			offered, touch = true, touch || b.Offered.touch() != ""
		}
		// The words of a touch are no task. They are open with the action whose
		// words they are.
		if b.Offered != nil && b.Offered.touch() != "" {
			if theirs, ok := runs(b.Offered.touch()); ok {
				if !theirs {
					return false, false
				}
				offered = true
			}
		}
	}
	return offered, touch
}

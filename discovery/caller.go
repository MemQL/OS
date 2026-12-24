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

// Admit is what a provider's handler calls first, with the names of its
// provider and its method. It answers whom the call is for, or
// memql.ErrCapabilityNotHeld.
//
// A signed-in person passes. A person acting through an assistant passes only
// when a registered app of that provider offers a binding whose function runs
// integration.<provider>.<method>. This is the check that counts, whatever the
// program that sent the call had checked. The handler's own checks follow for
// both.
func Admit(ctx context.Context, e *memql.MemQLEngine, provider, method string) (person string, err error) {
	person, viaAssistant, err := Caller(ctx)
	if err != nil || viaAssistant && !offers(e, provider, method) {
		return "", memql.ErrCapabilityNotHeld
	}
	return person, nil
}

// offers answers whether the one app of that provider offers what runs this
// method. A handler knows its method and not the task that was called, so one
// task that runs it and is not offered keeps the method closed.
func offers(e *memql.MemQLEngine, provider, method string) bool {
	if e == nil || e.Functions() == nil {
		return false
	}
	var app *App
	for _, a := range apps {
		if a.Provider != provider {
			continue
		}
		if app != nil {
			return false
		}
		app = &a
	}
	if app == nil {
		return false
	}
	offered := false
	for _, b := range app.Tasks {
		f, ok := e.Functions().Lookup(b.Operation)
		if !ok || f.Executor != "integration."+provider+"."+method {
			continue
		}
		if b.Offered == nil || !strings.HasPrefix(f.Origin, "unified:"+app.Domain+"/") {
			return false
		}
		offered = true
	}
	return offered
}

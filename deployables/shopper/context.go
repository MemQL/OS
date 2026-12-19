package shopper

import "context"

// Evidence is what a visitor's request says about where it came from: the
// address the sites node saw it come from and the browser's User-Agent, cut to
// 512 bytes by the handler.
//
// It is a context value, never an argument. Nothing a request posts and nothing
// a DSL caller writes can set it, so a construct that reads it knows the value
// came from the shopper handler; a direct call of the construct carries none.
type Evidence struct {
	ClientAddress, UserAgent string
}

type evidenceKey struct{}

// ContextWithEvidence is ctx carrying ev. The shopper handler is its one
// caller, for a form that declares Evidence.
func ContextWithEvidence(ctx context.Context, ev Evidence) context.Context {
	return context.WithValue(ctx, evidenceKey{}, ev)
}

// EvidenceFrom is the evidence ctx carries, and false when it carries none.
func EvidenceFrom(ctx context.Context) (Evidence, bool) {
	ev, ok := ctx.Value(evidenceKey{}).(Evidence)
	return ev, ok
}

type readSiteKey struct{}

// ReadSite identifies the binding selected by the sites node. Direct
// calls, including a call with coincidentally matching arguments, lack it.
func ReadSite(ctx context.Context) (Site, bool) {
	s, ok := ctx.Value(readSiteKey{}).(Site)
	return s, ok
}

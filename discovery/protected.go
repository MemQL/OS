package discovery

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

// Protected is a provider-owned entry to an existing handler. Operations
// are dependencies for eligibility and review, never generic form targets.
// Check must only inspect current policy. Final admission, subject ownership,
// validation, confirmation and any secret exchange belong to the handler.
//
// A step that no operation takes names the Page of the sign-in node instead,
// where a person takes it. There is no operation to ask the Engine about then,
// so Check alone says whom the step is for.
type Protected struct {
	ID, Title, Operations string
	Page                  string // its path, such as "/master-key"
	Check                 Check
}

// signInPage is a path of the sign-in node, and no address of another host.
var signInPage = regexp.MustCompile(`^(/[a-z0-9-]+)+$`)

// Workflow intentionally has no operation, fields, credential or payload.
type Workflow struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func workflows(ctx context.Context, a App, r Request) []Workflow {
	var out []Workflow
	for _, w := range a.Protected {
		if w.Check == nil {
			continue
		}
		eligible := true
		for _, name := range strings.Fields(w.Operations) {
			f, ok := r.Engine.Functions().Lookup(name)
			if !ok || !checkedHandler(a, name, f) || !f.Enabled || !strings.HasPrefix(f.Origin, "unified:"+a.Domain+"/") {
				eligible = false
				break
			}
			// Self-service identity ceremonies run through authenticated RPCs.
			// The backing mutation may be unavailable to the caller on purpose,
			// or be the server's alone.
			if a.ID == "identity" && identityCeremonies[name] == w.ID && !f.IsBuiltin() && f.FunctionKind == "mutation" && f.RequiresCapability.Resource == "" && f.RequiresCapability.Verb == "" {
				continue
			}
			// Nobody can call an operation of the server's alone, so any other
			// step with one is nobody's to take. The Engine refuses it as well.
			if _, ok := r.Engine.DiscoverableFunction(ctx, name); !ok || f.ServerOnly {
				eligible = false
				break
			}
		}
		if eligible && w.Check(ctx, r) {
			out = append(out, Workflow{a.ID + "." + w.ID, w.Title})
		}
	}
	return out
}

func validateProtected(a App) {
	ids := map[string]bool{}
	seen := map[string]bool{}
	for _, w := range a.Protected {
		if !identifier.MatchString(w.ID) || ids[w.ID] || w.Check == nil || strings.TrimSpace(w.Title) == "" ||
			(len(strings.Fields(w.Operations)) == 0) == (w.Page == "") || w.Page != "" && !signInPage.MatchString(w.Page) {
			panic("invalid protected workflow " + w.ID)
		}
		ids[w.ID] = true
		for _, op := range strings.Fields(w.Operations) {
			r, ok := routes[a.Domain+"/"+op]
			if !ok || contextual[a.Domain+"/"+op] != "" || (r.reason != "dedicated handler required" && r.reason != "restricted workflow") || seen[op] || slices.ContainsFunc(a.Tasks, func(b Binding) bool { return b.Operation == op }) {
				panic("invalid protected dependency " + op)
			}
			seen[op] = true
		}
	}
}

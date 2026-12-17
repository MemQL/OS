package shopper

// pages.go -- an app's own pages on a site's host, beside the forms and reads:
// /_memql/<App>/<Name>, such as the pages an email links to. A page's one
// authority is the token it carries, so the surface checks nothing a form or
// a read needs: it admits a registered page path, binds the page's server
// once per node, and hands it the site the sites node found and two budgets
// of its own, which the page spends once it has checked its token.

import (
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/MemQL/Engine/app"
)

// PageServer serves one request to a page of a registered set, for the site
// the sites node found for the request's host, spending from limit once it
// has checked the request's token.
type PageServer func(w http.ResponseWriter, r *http.Request, site Site, limit PageLimit)

// PageLimit is a page request's two budgets. Each spends one and reports
// whether there was one; on false the surface's 429 is already written, and
// the page writes nothing more.
type PageLimit interface {
	// Unverified spends one of the site and the client address's page
	// budget: a request with no token, or one that does not verify.
	Unverified() bool
	// Verified spends one of key's budget, the same on every site and from
	// every address: a request whose token verified, keyed by the link.
	Verified(key string) bool
}

// Pages is a set of pages an app serves on every site's own host.
type Pages struct {
	App   string                                  // the segment after /_memql/; never forms, reads or sandbox
	Names []string                                // the pages under it, each a registry name
	Bind  func(w *app.Wiring) (PageServer, error) // on the sites node, once per node
}

// pagePrefix is the marker the sites node reserves, under which a page set
// has a segment of its own.
const pagePrefix = "/_memql/"

// reservedPageApps are the segments under the marker that the sites node
// already answers: the forms, the reads and the sandbox's door.
var reservedPageApps = map[string]bool{"forms": true, "reads": true, "sandbox": true}

// pageSets are the registered page sets, by App, under mu.
var pageSets = map[string]Pages{}

// RegisterPages declares a set of pages. It panics on a set it cannot serve,
// as RegisterForm does: see the package comment on why every refusal is loud.
func RegisterPages(p Pages) {
	p.Names = slices.Clone(p.Names)
	if err := validatePages(p); err != nil {
		panic("shopper.RegisterPages: " + err.Error())
	}
	mu.Lock()
	defer mu.Unlock()
	if _, taken := pageSets[p.App]; taken {
		panic(fmt.Sprintf("shopper.RegisterPages: %q is already declared. A second set under one app is refused "+
			"rather than merged or last-wins, so which pages answer never depends on init order", p.App))
	}
	pageSets[p.App] = p
}

// validatePages holds a set to what the surface can serve: a segment of its
// own, at least one page, each a segment named once, and a way to bind them.
func validatePages(p Pages) error {
	if reservedPageApps[p.App] || !namePattern.MatchString(p.App) {
		return fmt.Errorf("App %q is not a segment a page set may take: a single lowerCamelCase path segment (%s), "+
			"and none of forms, reads and sandbox, which the sites node already answers", p.App, namePattern)
	}
	if len(p.Names) == 0 {
		return fmt.Errorf("%s declares no pages", p.App)
	}
	for i, name := range p.Names {
		if !namePattern.MatchString(name) {
			return fmt.Errorf("%s declares the page %q, which is not a single lowerCamelCase path segment (%s)", p.App, name, namePattern)
		}
		if slices.Contains(p.Names[:i], name) {
			return fmt.Errorf("%s declares the page %q twice", p.App, name)
		}
	}
	if p.Bind == nil {
		return fmt.Errorf("%s has no Bind, so no node could serve its pages", p.App)
	}
	return nil
}

// pageApp is the App of the registered page a cleaned path names, and false
// for any other path.
func pageApp(p string) (string, bool) {
	rest, ok := strings.CutPrefix(p, pagePrefix)
	if !ok {
		return "", false
	}
	set, name, ok := strings.Cut(rest, "/")
	if !ok {
		return "", false
	}
	mu.RLock()
	defer mu.RUnlock()
	return set, slices.Contains(pageSets[set].Names, name)
}

// IsPagePath reports whether a cleaned path is exactly /_memql/<App>/<Name>
// of a registered set.
func IsPagePath(p string) bool {
	_, ok := pageApp(p)
	return ok
}

// BindPages binds every registered page set on the node w wires, by App: on
// the sites node, once. The first Bind that fails, in the order of the apps'
// names, is returned.
func BindPages(w *app.Wiring) (map[string]PageServer, error) {
	mu.RLock()
	sets := maps.Clone(pageSets)
	mu.RUnlock()
	servers := make(map[string]PageServer, len(sets))
	for _, name := range slices.Sorted(maps.Keys(sets)) {
		serve, err := sets[name].Bind(w)
		if err != nil {
			return nil, fmt.Errorf("shopper: binding the %s pages: %w", name, err)
		}
		servers[name] = serve
	}
	return servers, nil
}

// pageGuard is the PageLimit the surface hands a page: the site and client
// address's page budget and the links' budget, each spent at the handler's
// clock, each writing the surface's 429 when it has none to spend.
type pageGuard struct {
	h      Handler
	w      http.ResponseWriter
	siteID string
	client netip.Addr
}

func (g pageGuard) Unverified() bool {
	return g.allowed(g.h.Limits.AllowPage(g.siteID, g.client, g.h.now()))
}

func (g pageGuard) Verified(key string) bool {
	return g.allowed(g.h.Limits.AllowPageToken(key, g.h.now()))
}

// allowed writes the surface's 429 unless ok, and reports ok.
func (g pageGuard) allowed(ok bool) bool {
	if !ok {
		refuse(g.w, rateLimited)
	}
	return ok
}

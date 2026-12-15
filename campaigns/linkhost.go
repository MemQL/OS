package campaigns

// linkhost.go -- campaignSetLinkHost: the host an organization's email links
// open on. It is taken only where the sites node serves one of the
// organization's live sites: at the site's production hostname, or at one of
// the site's live custom domains, never at a site's sandbox host. A host is
// judged by what the sites node reads (deployables/sites_wiring.go): the
// instance's hostname register and the rows that hold it. The row is checked
// again whenever it is read, so a host that stops serving stops being the
// organization's link host, with a sentence that says why. New: it takes the
// place of the source's MEMQL_CAMPAIGNS_UNSUBSCRIBE_BASE_URL, one origin for
// every organization, which the node's environment named, and of the checks
// made of it, RequireUnsubscribe and validateUnsubscribeBaseURL. None of
// them moves.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables"
	"github.com/MemQL/OS/deployables/sites"
)

// emailLinksConcept is the row of an organization's link host.
const emailLinksConcept = "v1:campaigns:emailLinks"

// The link host's sentences: those an owner reads as os-deploy prints them,
// and those readiness gives as its reason.
const (
	notAHostname   = "%q is not a hostname."
	sandboxHost    = "%s is a site's private sandbox. Email links open on the site's production hostname or one of its live custom domains."
	noSuchSite     = "This organization has no site %s."
	siteNotLive    = "The site %s is not live, so its email links would not open."
	hostNotServing = "%s does not serve the site %s. Use the site's production hostname or one of its live custom domains."
	chooseLinkHost = "Choose where this organization's email links open with os-deploy email-links."
	chooseAgain    = " Choose the link host again with os-deploy email-links."
)

// errLinkHostBusy is a change of the link host that found another one under
// way for the same organization.
var errLinkHostBusy = refusal("Someone else is setting this organization's link host. Try again in a moment.")

// EmailLinks is the host an organization's email links open on, as stored:
// the row's id, which is the organization's, the organization and the site,
// bare, and the host.
type EmailLinks struct{ ID, AccountID, SiteID, Hostname string }

// hostRefusal says why a host does not serve a site: its reason and its
// sentence. Reason is "" when the host serves the site.
type hostRefusal struct{ Reason, Message string }

// reply is campaignSetLinkHost's answer that turns the owner down: the reason,
// and the sentence os-deploy prints.
func (r hostRefusal) reply() map[string]any {
	return map[string]any{"reason": r.Reason, "message": r.Message}
}

// linkHostGate is the lock of a change to an organization's link host.
func linkHostGate(account string) string { return "campaign-links:" + bare(account) }

// servesSite says whether the sites node serves the organization's site at
// host, a canonical hostname, as it decides it for a request: a site's
// sandbox host is refused first; then the site, read as the instance, must be
// the organization's and live; then the register must hold the host for the
// site itself, whose production hostname it must be, or for a custom domain
// of the site that is live at that hostname. Anything else, a name nobody
// holds included, does not serve the site. A failed read is an error, never a
// refusal.
func (w *Worker) servesSite(ctx context.Context, account, siteID, host string) (hostRefusal, error) {
	if strings.HasPrefix(host, sites.SandboxPrefix) {
		return hostRefusal{"sandbox_host", fmt.Sprintf(sandboxHost, host)}, nil
	}
	site := bare(siteID)
	instance, err := asInstance(ctx, "links")
	if err != nil {
		return hostRefusal{}, err
	}
	rows, err := w.store.serverRows(instance, "siteById", map[string]any{"siteId": sites.SiteConcept + ":" + site})
	if err != nil {
		return hostRefusal{}, err
	}
	if len(rows) != 1 || !sameOrganization(account, str(rows[0], "accountId")) {
		return hostRefusal{"site_unavailable", fmt.Sprintf(noSuchSite, site)}, nil
	}
	siteHost := str(rows[0], "hostname")
	if str(rows[0], "status") != "live" {
		return hostRefusal{"site_not_live", fmt.Sprintf(siteNotLive, siteHost)}, nil
	}
	if w.holder == nil {
		return hostRefusal{}, errors.New("campaigns: the hostname register is unavailable")
	}
	holder, held, err := w.holder(ctx, host)
	if err != nil {
		return hostRefusal{}, err
	}
	switch {
	case !held:
	case holder == sites.SiteConcept+":"+site:
		if siteHost == host {
			return hostRefusal{}, nil
		}
	case strings.HasPrefix(holder, deployables.CustomDomainConcept+":"):
		// A binding is deleted only once it is removed, which is not live,
		// so its status alone says whether it serves.
		domains, err := w.store.serverRows(instance, "customDomainById", map[string]any{"domainId": holder})
		if err != nil {
			return hostRefusal{}, err
		}
		if len(domains) == 1 && str(domains[0], "status") == "live" && str(domains[0], "hostname") == host &&
			bare(str(domains[0], "siteId")) == site {
			return hostRefusal{}, nil
		}
	}
	return hostRefusal{"host_not_serving", fmt.Sprintf(hostNotServing, host, siteHost)}, nil
}

// linkHost is the host the organization's email links open on, read fresh as
// the instance and checked again. With no row, refused says to choose one; a
// host that no longer serves its site gives the stored row and its sentence,
// which says to choose it again. A failed read is an error, never a refusal.
func (w *Worker) linkHost(ctx context.Context, account string) (links EmailLinks, refused string, err error) {
	if strings.TrimSpace(bare(account)) == "" {
		return EmailLinks{}, "", errors.New("campaigns: the link host of no organization")
	}
	links, found, err := w.store.EmailLinksFor(ctx, account)
	if err != nil {
		return EmailLinks{}, "", err
	}
	if !found {
		return EmailLinks{}, chooseLinkHost, nil
	}
	serving, err := w.servesSite(ctx, account, links.SiteID, links.Hostname)
	if err != nil {
		return EmailLinks{}, "", err
	}
	if serving.Reason != "" {
		return links, serving.Message + chooseAgain, nil
	}
	return links, "", nil
}

// handleSetLinkHost is campaignSetLinkHost.
func (w *Worker) handleSetLinkHost(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	reply, err := w.setLinkHost(memql.ContextWithFreshRead(ctx), argString(args, "accountId"), argString(args, "siteId"), argString(args, "hostname"))
	if err != nil {
		return nil, err
	}
	return resultNode("campaignLinkHostSet", reply)
}

// setLinkHost sets the host the organization's email links open on. It asks
// first, before any lock, for an organization the caller may use, the right
// to send there and the campaigns manage part. A name that is not a hostname
// is refused before the lock; the rest is judged under campaign-links:<the
// organization>: the host must serve the organization's live site
// (servesSite), and the same site and host as stored write nothing. The row
// is written with its id, the organization's, the organization and the site
// canonical, and the host canonical, by the caller, who then holds it.
//
// The answer is {reason: "ok", accountId, siteId, hostname, saved}, the ids
// bare and saved whether anything was written. A refusal is an answer,
// {reason, message}, so its sentence reaches the owner; a caller who may not
// set it, a lock somebody else holds, a lock lost before the write and a
// failure are errors.
func (w *Worker) setLinkHost(ctx context.Context, account, siteID, hostname string) (map[string]any, error) {
	account, site := bare(account), bare(siteID)
	if err := w.requireOrganization(ctx, account); err != nil {
		return nil, err
	}
	if err := w.requireSendAuthority(ctx, account); err != nil {
		return nil, err
	}
	if err := w.requireManagePart(ctx, account); err != nil {
		return nil, err
	}
	host, err := memql.CanonicalHostname(hostname)
	if err != nil {
		return hostRefusal{"not_a_hostname", fmt.Sprintf(notAHostname, hostname)}.reply(), nil
	}
	hold, err := w.takeGate(ctx, linkHostGate(account), errLinkHostBusy)
	if err != nil {
		return nil, err
	}
	defer hold.Release()
	serving, err := w.servesSite(ctx, account, site, host)
	if err != nil {
		return nil, err
	}
	if serving.Reason != "" {
		return serving.reply(), nil
	}
	reply := map[string]any{"reason": "ok", "accountId": account, "siteId": site, "hostname": host, "saved": false}
	stored, found, err := w.store.EmailLinksFor(ctx, account)
	if err != nil {
		return nil, err
	}
	if found && stored.SiteID == site && stored.Hostname == host {
		return reply, nil
	}
	if err := w.lockedWrite(ctx, hold, "setEmailLinks", account, account, map[string]any{
		"emailLinksId": account, "accountId": accountRef(account), "siteId": sites.SiteConcept + ":" + site, "hostname": host,
	}); err != nil {
		return nil, err
	}
	reply["saved"] = true
	return reply, nil
}

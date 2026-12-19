package deployables

import (
	"context"
	"errors"
	"path"
	"regexp"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
)

type inventoryReader struct {
	read   func(context.Context, string, map[string]any) ([]map[string]any, error)
	health func(context.Context, string, string, string) (map[string]any, error)
}
type inventoryRecord struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Note  string `json:"note"`
}
type inventoryPage struct {
	Records []inventoryRecord `json:"records"`
	Next    string            `json:"next,omitempty"`
}

var inventoryID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
var inventoryDenied = memql.ErrCapabilityNotHeld

func (p *publisher) inventoryCall(op string) func(context.Context, map[string]any, int) ([]memorynodes.MemoryNode, error) {
	return func(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
		e, ok := p.engine.(*memql.MemQLEngine)
		if !ok {
			return nil, inventoryDenied
		}
		ctx, failures := e.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
		user, err := auth.RequirePersonSession(ctx)
		if err != nil {
			return nil, inventoryDenied
		}
		account, err := memql.BareAccountID(siteText(args, "accountId"))
		if err != nil {
			return nil, inventoryDenied
		}
		if current, bound := auth.SessionAccountFromContext(ctx); bound && current.Account != account {
			return nil, inventoryDenied
		}
		memberships, err := e.PersonAccounts(ctx, user)
		if err != nil {
			return nil, err
		}
		member := false
		for _, m := range memberships {
			if m.AccountID == account {
				member = true
			}
		}
		account = "v1:accounts:account:" + account
		if !member || !e.MayAccessAccountContent(ctx, account) || !e.OrganizationCapable(ctx, account, "read", "app:deployables") {
			return nil, inventoryDenied
		}
		if err := failures.Err(); err != nil {
			return nil, err
		}
		r := inventoryReader{read: func(ctx context.Context, name string, args map[string]any) ([]map[string]any, error) {
			// A page is bounded by the named query. Never follow a cursor for a list.
			q, err := parser.RenderCall("query "+name, args)
			if err != nil {
				return nil, err
			}
			result, err := p.engine.Execute(ctx, q)
			if err != nil || result == nil {
				return nil, err
			}
			return memql.MaterializeRows(result.OutputPayload()), nil
		}, health: p.health}
		var data any
		switch op {
		case "inventory":
			data, err = r.list(ctx, account, siteText(args, "after"))
		case "details":
			data, err = r.one(ctx, account, siteText(args, "siteId"), "")
		case "health":
			metric := siteText(args, "metric")
			if metric == "" {
				return nil, memql.ErrInvalidArgument
			}
			data, err = r.one(ctx, account, siteText(args, "siteId"), metric)
		default:
			return nil, inventoryDenied
		}
		if err != nil {
			return nil, err
		}
		if err := failures.Err(); err != nil {
			return nil, err
		}
		return packageResult(data)
	}
}

func (r inventoryReader) list(ctx context.Context, account, after string) (inventoryPage, error) {
	var out = inventoryPage{Records: []inventoryRecord{}}
	if after != "" {
		if host, err := memql.CanonicalHostname(after); err != nil || host != after {
			return out, memql.ErrInvalidArgument
		}
	}
	if after == "" {
		after = "!"
	}
	rows, err := r.read(ctx, "sitesInAccount", map[string]any{"accountId": account, "after": after})
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		id := strings.TrimPrefix(siteText(row, "id"), sites.SiteConcept+":")
		host := siteText(row, "hostname")
		if !inventoryID.MatchString(id) || siteText(row, "accountId") != account || host <= after {
			return inventoryPage{}, inventoryDenied
		}
		if len(out.Records) == 50 {
			out.Next = after
			break
		}
		label := siteText(row, "packageDeployableName")
		if label == "" {
			label = host
		}
		out.Records = append(out.Records, inventoryRecord{id, label, host + " · " + siteText(row, "status")})
		after = host
	}
	return out, nil
}

func (r inventoryReader) one(ctx context.Context, account, id, metric string) (map[string]any, error) {
	if !inventoryID.MatchString(id) {
		return nil, inventoryDenied
	}
	full := sites.SiteConcept + ":" + id
	rows, err := r.read(ctx, "siteById", map[string]any{"siteId": full})
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 || siteText(rows[0], "id") != full || siteText(rows[0], "accountId") != account {
		return nil, inventoryDenied
	}
	s := rows[0]
	out := map[string]any{"id": id, "hostname": siteText(s, "hostname")}
	if metric != "" {
		if r.health == nil {
			return nil, errors.New("health reader unavailable")
		}
		data, err := r.health(ctx, account, id, metric)
		if err != nil {
			return nil, err
		}
		for _, key := range []string{"summary", "coverage", "updated"} {
			out[key] = data[key]
		}
		return out, nil
	}
	for _, k := range []string{"status", "kind"} {
		out[k] = siteText(s, k)
	}
	for k, field := range map[string]string{"production": "bundleRef", "sandbox": "candidateRef"} {
		if prefix, ok := sites.BundlePrefix(full, siteText(s, field)); ok {
			out[k] = path.Base(prefix)
		} else {
			out[k] = "Unavailable"
		}
	}
	domains, err := r.read(ctx, "customDomainsForSite", map[string]any{"siteId": full})
	if err != nil {
		return nil, err
	}
	var hosts []string
	for _, d := range domains {
		owner, err := memql.BareAccountID(siteText(d, "accountId"))
		if err == nil && "v1:accounts:account:"+owner == account && siteText(d, "siteId") == full && siteText(d, "status") == "live" {
			hosts = append(hosts, siteText(d, "hostname"))
		}
	}
	out["domains"] = strings.Join(hosts, ", ")
	if pkg := siteText(s, "packageId"); pkg != "" {
		source, err := r.read(ctx, "packageById", map[string]any{"packageId": pkg})
		if err != nil {
			return nil, err
		}
		if len(source) == 1 && siteText(source[0], "id") == pkg && siteText(source[0], "accountId") == account {
			out["source"] = siteText(source[0], "repoRef")
			runs, err := r.read(ctx, "packageDeployments", map[string]any{"packageId": pkg})
			if err != nil {
				return nil, err
			}
			if len(runs) > 0 && siteText(runs[0], "packageId") == pkg && siteText(runs[0], "accountId") == account {
				out["latest"] = siteText(runs[0], "status") + " · " + siteText(runs[0], "sourceVersion")
			}
		}
	}
	return out, nil
}

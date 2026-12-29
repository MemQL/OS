package storefront

import (
	"context"
	"fmt"
	"strings"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

func (s *tokenSetter) handleEnsure(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	return tokenResult(s.ensureStore(ctx, field(args, "siteId"), field(args, "domain"), field(args, "apiVersion")))
}

// Registration and token rotation take the same per-store lock. In particular
// a second registration cannot run a create that resets the first token link.
func (s *tokenSetter) ensureStore(ctx context.Context, siteID, domain, version string) (map[string]any, error) {
	return s.ensureFor(ctx, siteID, domain, version, "")
}
func (s *tokenSetter) ensureFor(ctx context.Context, siteID, domain, version, candidate string) (map[string]any, error) {
	by, refused, err := s.writer(memql.ContextWithFreshRead(ctx), siteID)
	if err != nil || refused != "" {
		return tokenReply(refused, "", ""), err
	}
	id := strings.TrimSuffix(domain, ".myshopify.com")
	if !validStoreID(id) || storeDomain(domain) != domain || (version != "" && !apiVersionForm.MatchString(version)) {
		return nil, fmt.Errorf("%w: invalid store domain or API version", memql.ErrInvalidArgument)
	}
	ctx = memql.ContextWithFreshRead(ctx)
	hold, err := s.gate(ctx, tokenName(id))
	if err != nil {
		return nil, err
	}
	defer hold.Release()
	lookup := func(begun bool) (tokenTarget, string, error) {
		target, reason, err := s.target(ctx, by, siteID, candidate, begun)
		if err == nil && reason == "" {
			switch {
			case target.domain != domain:
				reason = "store_domain_mismatch"
			case target.registered && version != "" && target.version != version:
				reason = "store_version_mismatch"
			}
		}
		return target, reason, err
	}
	target, reason, err := lookup(false)
	if err != nil || reason != "" {
		return tokenReply(reason, "", ""), err
	}
	if !target.registered {
		if err := hold.Verify(ctx); err != nil {
			return nil, err
		}
		args := map[string]any{"domain": domain, "storeId": target.id}
		if version != "" {
			args["apiVersion"] = version
		}
		if _, err := s.call(context.WithValue(by.stores(ctx), registerOnly{}, true), "mutation createStore", args); err != nil {
			return nil, err
		}
		target, reason, err = lookup(true)
		if err != nil || reason != "" {
			return tokenReply(reason, "", ""), err
		}
		if !target.registered {
			return tokenReply("store_not_connected", "", ""), nil
		}
	}
	return tokenReply("ok", target.id, domain), nil
}

type registerOnly struct{}

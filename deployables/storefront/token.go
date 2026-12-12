package storefront

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
)

// tokenSetter implements the one Shopify operation the deployment path uses.
type tokenSetter struct {
	call  func(context.Context, string, map[string]any) ([]map[string]any, error)
	find  func(context.Context, string) ([]string, error)
	probe func(context.Context, string, string, string) bool
}

func init() {
	memql.RegisterPlugin("shopify", func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		return &tokenSetter{
			call: func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
				call, err := parser.RenderCall(op, args)
				if err != nil {
					return nil, err
				}
				res, err := p.Engine.Execute(ctx, call)
				if err != nil {
					return nil, err
				}
				return memql.MaterializeRows(res), nil
			},
			find: func(ctx context.Context, name string) ([]string, error) {
				res, err := p.Engine.Execute(ctx, "concept==v1:platform:globalSecret&&payload.name=="+parser.QuoteString(name))
				if err != nil {
					return nil, err
				}
				var ids []string
				for _, row := range memql.MaterializeRows(res) {
					if id := field(row, "id"); id != "" {
						ids = append(ids, memql.BareShortId(id))
					}
				}
				return ids, nil
			},
			probe: func(ctx context.Context, domain, version, token string) bool {
				return probeToken(ctx, http.DefaultTransport, domain, version, token)
			},
		}, nil
	})
}

func (s *tokenSetter) IntegrationName() string { return "shopify" }
func (s *tokenSetter) Capabilities() []memql.IntegrationCapability {
	return []memql.IntegrationCapability{{Name: "storefrontTokenSet", Handler: s.handle}}
}
func (s *tokenSetter) handle(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	reply, err := s.set(memql.ContextWithFreshRead(ctx), field(args, "siteId"), field(args, "token"))
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(reply)
	if err != nil {
		return nil, err
	}
	return []memorynodes.MemoryNode{{ID: "integration:shopify:result", Concept: "integration:shopify:result", Type: memorynodes.NodeTypeObject, CreatedAt: time.Now().UTC(), Payload: payload}}, nil
}

func tokenReply(reason, id, domain string) map[string]any {
	return map[string]any{"reason": reason, "storeId": id, "shopDomain": domain}
}

func (s *tokenSetter) set(ctx context.Context, siteID, token string) (map[string]any, error) {
	ac, ok := auth.AccessFromContext(ctx)
	if !ok || ac == nil || !ac.IsClusterOwner() || ac.Synthetic || strings.TrimSpace(ac.UserId) == "" {
		return nil, fmt.Errorf("%w: only the signed-in instance owner can set a Storefront token", memql.ErrCapabilityNotHeld)
	}
	sites, err := s.call(ctx, "query siteById", map[string]any{"siteId": siteID})
	if err != nil {
		return nil, err
	}
	if len(sites) != 1 {
		return tokenReply("site_not_writable", "", ""), nil
	}
	site := sites[0]
	if field(site, "kind") != storefrontKind {
		return tokenReply("not_a_storefront", "", ""), nil
	}
	pkg, deployable := field(site, "packageId"), field(site, "packageDeployableName")
	if pkg == "" || deployable == "" {
		return tokenReply("store_not_named", "", ""), nil
	}
	runs, err := s.call(ctx, "query packageDeployments", map[string]any{"packageId": pkg})
	if err != nil {
		return nil, err
	}
	domain := publishedDomain(runs, siteID, deployable)
	if domain == "" {
		return tokenReply("store_not_named", "", ""), nil
	}
	stores, err := s.call(ctx, "query storeByDomain", map[string]any{"domain": domain})
	if err != nil {
		return nil, err
	}
	if len(stores) != 1 || storeDomain(field(stores[0], "domain")) != domain {
		return tokenReply("store_not_connected", "", ""), nil
	}
	store := stores[0]
	id := bareID(field(store, "id"))
	name := tokenName(id)
	if name == "" {
		return tokenReply("store_not_connected", "", ""), nil
	}
	ref := ""
	if token == "" {
		bound, err := s.call(ctx, "query sitesBoundToStore", map[string]any{"storeIds": []string{id, storeConcept + ":" + id}})
		if err != nil {
			return nil, err
		}
		for _, site := range bound {
			if field(site, "status") == "live" && bareID(field(object(site, "binding"), "storeId")) == id {
				return tokenReply("storefront_token_required", "", ""), nil
			}
		}
	} else {
		version := field(store, "apiVersion")
		if version == "" {
			version = "2026-07"
		}
		if !s.probe(ctx, domain, version, token) {
			return tokenReply("storefront_token_invalid", "", ""), nil
		}
		ids, err := s.find(ctx, name)
		if err != nil {
			return nil, err
		}
		if len(ids) > 1 {
			return tokenReply("secret_name_ambiguous", "", ""), nil
		}
		secretID := "storefront-" + id
		if len(ids) == 1 {
			secretID = ids[0]
		}
		cipher, fingerprint, err := secret.Encrypt(token)
		if err != nil {
			return nil, err
		}
		_, err = s.call(ctx, "mutation setGlobalSecret", map[string]any{"id": secretID, "name": name, "encryptedValue": cipher, "fingerprint": fingerprint, "kind": "vendor_api_key", "addedBy": ac.UserId})
		if err != nil {
			return nil, err
		}
		ref = name
	}
	_, err = s.call(ctx, "mutation updateStore", map[string]any{"storeId": id, "storefrontTokenRef": ref})
	if err != nil {
		return nil, err
	}
	return tokenReply("ok", id, domain), nil
}

// Choose the newest deployment whose published outcomes identify this site.
// A site cannot borrow a different package's store by naming its package.
func publishedDomain(runs []map[string]any, siteID, deployable string) string {
	for _, run := range runs {
		outcomes, _ := run["deployables"].([]any)
		published := false
		for _, value := range outcomes {
			o, _ := value.(map[string]any)
			if id := field(o, "siteId"); id != "" && memql.BareShortId(id) == memql.BareShortId(siteID) {
				published = true
				break
			}
		}
		if !published {
			continue
		}
		entries, _ := object(run, "report")["deployables"].([]any)
		for _, value := range entries {
			entry, _ := value.(map[string]any)
			if field(entry, "name") == deployable {
				return storeDomain(field(object(entry, "binding"), "store"))
			}
		}
		return ""
	}
	return ""
}

var apiVersionForm = regexp.MustCompile(`^([0-9]{4}-(0[1-9]|1[0-2])|unstable)$`)

func probeToken(ctx context.Context, transport http.RoundTripper, domain, version, token string) bool {
	host := storeDomain(domain)
	if host == "" || !apiVersionForm.MatchString(version) || token == "" {
		return false
	}
	endpoint := "https://" + host + "/api/" + version + "/graphql.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(`{"query":"{ shop { name } }"}`))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Shopify-Storefront-Access-Token", token)
	client := http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var envelope struct {
		Data   struct{ Shop struct{ Name string } }
		Errors []json.RawMessage
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&envelope)
	return err == nil && len(envelope.Errors) == 0 && strings.TrimSpace(envelope.Data.Shop.Name) != ""
}

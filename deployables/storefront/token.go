package storefront

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/discovery"
)

type tokenGate interface {
	Verify(context.Context) error
	Release()
}

// tokenSetter implements the one Shopify operation the deployment path uses.
type tokenSetter struct {
	gate  func(context.Context, string) (tokenGate, error)
	call  func(context.Context, string, map[string]any) ([]map[string]any, error)
	find  func(context.Context, string) ([]string, error)
	probe func(context.Context, string, string, string) bool
	asker discovery.Asker // what somebody holds, where places decide
}

func init() {
	memql.RegisterPlugin("shopify", func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		if p.GateDB == nil {
			return nil, fmt.Errorf("storefront token writes require the Engine write gate")
		}
		asker, _ := p.Engine.(discovery.Asker) // without one nobody holds anything
		return &tokenSetter{
			asker: asker,
			gate: func(ctx context.Context, name string) (tokenGate, error) {
				db, err := memql.ResolveWriteGatePool(p.GateDB, "storefront token", "PluginContext.GateDB")
				if err != nil {
					return nil, err
				}
				return memql.AcquireGateHold(ctx, db, 0, "deployables:storefront-token:"+name)
			},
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
				return secretIDs(memql.MaterializeRows(res), name), nil
			},
			probe: func(ctx context.Context, domain, version, token string) bool {
				return probeToken(ctx, http.DefaultTransport, domain, version, token)
			},
		}, nil
	})
}

// A raw Engine query may include related nodes alongside the match.
func secretIDs(rows []map[string]any, name string) []string {
	const prefix = "v1:platform:globalSecret:"
	matches := make(map[string]bool)
	var ids []string
	for _, row := range rows {
		id, ok := strings.CutPrefix(field(row, "id"), prefix)
		if !ok || id == "" || matches[id] || row["deleted"] == true {
			continue
		}
		payload := object(row, "payload")
		if payload == nil {
			payload = row
		}
		if field(payload, "name") != name || payload["deleted"] == true {
			continue
		}
		matches[id] = true
		ids = append(ids, id)
	}
	return ids
}

func (s *tokenSetter) IntegrationName() string { return "shopify" }
func (s *tokenSetter) Capabilities() []memql.IntegrationCapability {
	return []memql.IntegrationCapability{
		{Name: "storefrontTokenSet", Handler: s.handle},
		{Name: "sandboxTokenSet", Handler: s.sandboxSet},
		{Name: "sandboxStoreEnsure", Handler: s.sandboxEnsure},
		{Name: "storefrontStoreEnsure", Handler: s.handleEnsure},
		{Name: "storeSettingsSet", Handler: s.handleSettings},
		{Name: "storeDetailsSet", Handler: s.handleDetails},
	}
}
func (s *tokenSetter) handle(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	return tokenResult(s.setExpected(ctx, field(args, "siteId"), field(args, "token"), field(args, "expectedDomain")))
}

func tokenResult(reply map[string]any, err error) ([]memorynodes.MemoryNode, error) {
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

type tokenTarget struct {
	id, domain, version, ref string
	registered, bound        bool
	siteVersion              time.Time
}

// target finds the store that a site names. by reads the stores. Where
// places decide the site has to be in the account that was asked about still.
// begun says that something was written already.
func (s *tokenSetter) target(ctx context.Context, by storeWriter, siteID, candidate string, begun bool) (target tokenTarget, reason string, err error) {
	err = by.reads(ctx, begun, func(ctx context.Context) (err error) {
		target, reason, err = s.findTarget(ctx, by, siteID, candidate)
		return err
	})
	if err != nil {
		return tokenTarget{}, "", err
	}
	return target, reason, nil
}

func (s *tokenSetter) findTarget(ctx context.Context, by storeWriter, siteID, candidate string) (tokenTarget, string, error) {
	sites, err := s.call(ctx, "query siteById", map[string]any{"siteId": siteID})
	if err != nil {
		return tokenTarget{}, "", err
	}
	if len(sites) != 1 {
		return tokenTarget{}, "site_not_writable", nil
	}
	site := sites[0]
	if by.account != "" && !sameAccount(field(site, "accountId"), by.account) {
		return tokenTarget{}, "site_not_writable", nil
	}
	if field(site, "kind") != storefrontKind {
		return tokenTarget{}, "not_a_storefront", nil
	}
	pkg, deployable := field(site, "packageId"), field(site, "packageDeployableName")
	if pkg == "" || deployable == "" {
		return tokenTarget{}, "store_not_named", nil
	}
	runs, err := s.call(ctx, "query packageDeployments", map[string]any{"packageId": pkg})
	if err != nil {
		return tokenTarget{}, "", err
	}
	var domain string
	if candidate != "" {
		domain = sandboxDomain(site, runs, siteID, candidate)
	} else {
		domain = publishedDomain(runs, siteID, deployable)
	}
	if domain == "" {
		return tokenTarget{}, "store_not_named", nil
	}
	id := strings.TrimSuffix(domain, ".myshopify.com")
	if !validStoreID(id) {
		return tokenTarget{}, "store_not_connected", nil
	}
	stores, err := s.call(by.stores(ctx), "query storeById", map[string]any{"storeId": id})
	if err != nil {
		return tokenTarget{}, "", err
	}
	if len(stores) == 0 {
		unregistered := tokenTarget{id: id, domain: domain}
		if candidate != "" {
			return s.sandboxTarget(ctx, by, site, unregistered)
		}
		return unregistered, "", nil
	}
	if len(stores) != 1 || storeDomain(field(stores[0], "domain")) != domain {
		return tokenTarget{}, "store_not_connected", nil
	}
	row := stores[0]
	if bareID(field(row, "id")) != id {
		return tokenTarget{}, "store_not_connected", nil
	}
	version := field(row, "apiVersion")
	if version == "" {
		version = "2026-07"
	}
	store := tokenTarget{id: id, domain: domain, version: version, ref: field(row, "storefrontTokenRef"), registered: true}
	// The instance reads every account's stores, and the site has only those of its own.
	if (candidate != "" || by.account != "") && !sameAccount(field(site, "accountId"), field(row, "accountId")) {
		return tokenTarget{}, "store_not_connected", nil
	}
	if candidate != "" {
		return s.sandboxTarget(ctx, by, site, store)
	}
	return store, "", nil
}

func storefrontOwner(ctx context.Context) (*auth.AccessContext, error) {
	ac, ok := auth.AccessFromContext(ctx)
	if !ok || ac == nil || !ac.IsClusterOwner() || ac.Synthetic || strings.TrimSpace(ac.UserId) == "" {
		return nil, fmt.Errorf("%w: storefront credentials require a signed-in instance owner", memql.ErrCapabilityNotHeld)
	}
	return ac, nil
}

// storeWriter is who changes a store and its token. person is on record for it. Where places
// decide account is the one that the permission was asked in, and "" elsewhere.
type storeWriter struct{ person, account string }

// stores is ctx for a read or a write of a store or of its token: the caller's own, and the
// instance's where places decide, since those records are the Instance Owner's.
func (w storeWriter) stores(ctx context.Context) context.Context {
	if w.account == "" {
		return ctx
	}
	instance, err := discovery.InstanceFor(ctx, "system:deployables:store")
	if err != nil {
		return ctx // which the records refuse
	}
	return auth.ContextWithCallAccount(instance, w.account) // a new store is the site's account's
}

// reads runs reads that decide what is written. Where places decide, one that failed is not
// taken for a record that is not there. Whoever asked tries again, and once something was
// written the call has failed.
func (w storeWriter) reads(ctx context.Context, begun bool, read func(context.Context) error) error {
	if w.account == "" {
		return read(ctx)
	}
	err := discovery.Reads(ctx, read)
	var unread *verifier.StandingUnavailableError
	if begun && errors.As(err, &unread) {
		return fmt.Errorf("the change is not finished: %v", err)
	}
	return err
}

// writer is the one check before what the instance writes here. Without places it is the
// signed-in Instance Owner. With them it is whoever has the permission for stores in the
// account of the site, in a session of their own.
func (s *tokenSetter) writer(ctx context.Context, siteID string) (by storeWriter, reason string, err error) {
	discovery.ByPlace(func() bool {
		var ac *auth.AccessContext
		if ac, err = storefrontOwner(ctx); err == nil {
			by.person = ac.UserId
		}
		return err == nil
	}, func() bool {
		ac, ok := auth.AccessFromContext(ctx)
		if !ok || ac == nil || ac.Synthetic || strings.TrimSpace(ac.UserId) == "" {
			err = errNoStores()
			return false
		}
		if by.person, err = auth.RequirePersonSession(ctx); err != nil {
			return false
		}
		err = discovery.Reads(ctx, func(ctx context.Context) error {
			sites, err := s.call(ctx, "query siteById", map[string]any{"siteId": siteID})
			if err != nil {
				return err
			}
			if len(sites) != 1 {
				reason = "site_not_writable"
				return nil
			}
			if by.account = field(sites[0], "accountId"); by.account == "" || !discovery.Permitted(ctx, s.asker, by.account, "deployables/store") {
				return errNoStores()
			}
			return nil
		})
		return err == nil
	})
	if err != nil {
		return storeWriter{}, "", err
	}
	return by, reason, nil
}

// still asks for the permission again, where places decide: the store was asked about the token
// meanwhile, and that takes a while.
func (s *tokenSetter) still(ctx context.Context, by storeWriter) error {
	if by.account == "" {
		return nil
	}
	return by.reads(ctx, false, func(ctx context.Context) error {
		if !discovery.Permitted(ctx, s.asker, by.account, "deployables/store") {
			return errNoStores()
		}
		return nil
	})
}

func (s *tokenSetter) set(ctx context.Context, siteID, token string) (map[string]any, error) {
	return s.setExpected(ctx, siteID, token, "")
}

func (s *tokenSetter) setExpected(ctx context.Context, siteID, token, expectedDomain string) (map[string]any, error) {
	return s.setFor(ctx, siteID, token, expectedDomain, "")
}
func (s *tokenSetter) setFor(ctx context.Context, siteID, token, expectedDomain, candidate string) (map[string]any, error) {
	// The token lasts longer than a badge at a shared terminal or a program that runs
	// for a person, so neither sets or clears one.
	if err := auth.MayChangeAuthority(ctx); err != nil {
		return nil, err
	}
	ctx = memql.ContextWithFreshRead(ctx)
	by, reason, err := s.writer(ctx, siteID)
	if err != nil || reason != "" {
		return tokenReply(reason, "", ""), err
	}
	target, reason, err := s.target(ctx, by, siteID, candidate, false)
	if err != nil || reason != "" {
		return tokenReply(reason, "", ""), err
	}
	if expectedDomain != "" && expectedDomain != target.domain {
		return tokenReply("store_domain_mismatch", "", ""), nil
	}
	if !target.registered {
		return tokenReply("store_not_connected", "", ""), nil
	}
	name := tokenName(target.id)
	hold, err := s.gate(ctx, name)
	if err != nil {
		return nil, err
	}
	defer hold.Release()

	// Probe only the originally selected shop. Re-read the actor's target
	// after the wait or vendor call and again before linking a new secret.
	begun := false
	recheck := func() (string, error) {
		if err := hold.Verify(ctx); err != nil {
			return "", err
		}
		now, reason, err := s.target(ctx, by, siteID, candidate, begun)
		if err != nil || reason != "" {
			return reason, err
		}
		if !now.registered || now.id != target.id || now.domain != target.domain || now.version != target.version {
			return "store_not_connected", nil
		}
		target = now
		return "", nil
	}
	if reason, err := recheck(); err != nil || reason != "" {
		return tokenReply(reason, "", ""), err
	}
	ref := ""
	if token == "" {
		var bound []map[string]any
		err := by.reads(ctx, false, func(ctx context.Context) (err error) {
			bound, err = s.call(by.stores(ctx), "query sitesBoundToStore", map[string]any{"storeIds": []string{target.id, storeConcept + ":" + target.id}})
			return err
		})
		if err != nil {
			return nil, err
		}
		for _, site := range bound {
			if field(site, "status") == "live" && bareID(field(object(site, "binding"), "storeId")) == target.id {
				return tokenReply("storefront_token_required", "", ""), nil
			}
		}
	} else {
		if !s.probe(ctx, target.domain, target.version, token) {
			return tokenReply("storefront_token_invalid", "", ""), nil
		}
		if reason, err := recheck(); err != nil || reason != "" {
			return tokenReply(reason, "", ""), err
		}
		var ids []string
		err := by.reads(ctx, false, func(ctx context.Context) (err error) {
			ids, err = s.find(by.stores(ctx), name)
			return err
		})
		if err != nil {
			return nil, err
		}
		if len(ids) > 1 {
			return tokenReply("secret_name_ambiguous", "", ""), nil
		}
		// The global secret table is shared with other integrations. A free
		// name says nothing about any pre-existing, independently chosen ID.
		secretID := rand.Text()
		if len(ids) == 1 {
			secretID = ids[0]
		}
		cipher, fingerprint, err := secret.Encrypt(token)
		if err != nil {
			return nil, err
		}
		if err := hold.Verify(ctx); err != nil {
			return nil, err
		}
		if err := s.still(ctx, by); err != nil {
			return nil, err
		}
		_, err = s.call(by.stores(ctx), "mutation setGlobalSecret", map[string]any{"id": secretID, "name": name, "encryptedValue": cipher, "fingerprint": fingerprint, "kind": "vendor_api_key", "addedBy": by.person})
		if err != nil {
			return nil, err
		}
		begun = true
		if reason, err := recheck(); err != nil || reason != "" {
			return tokenReply(reason, "", ""), err
		}
		ref = name
	}
	if err := hold.Verify(ctx); err != nil {
		return nil, err
	}
	if target.ref != ref {
		if !begun {
			if err := s.still(ctx, by); err != nil {
				return nil, err
			}
		}
		_, err = s.call(by.stores(ctx), "mutation updateStore", map[string]any{"storeId": target.id, "storefrontTokenRef": ref})
		if err != nil {
			return nil, err
		}
		begun = true
	}
	if candidate != "" {
		if reason, err := recheck(); err != nil || reason != "" {
			return tokenReply(reason, "", ""), err
		}
		if !target.bound {
			guarded := memql.ContextWithRowVersionFence(ctx, "v1:deployables:site", siteID, target.siteVersion)
			if _, err := s.call(guarded, "mutation bindSitePreviewStoreIfUnbound", map[string]any{"siteId": siteID, "storeId": target.id}); err != nil {
				return nil, err
			}
		}
	}
	return tokenReply("ok", target.id, target.domain), nil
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

// Package storefront provides the public configuration of a served site.
package storefront

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/config"
	"github.com/MemQL/OS/deployables/sites"
)

const (
	storeConcept   = "v1:deployables:store"
	storefrontKind = "shopify_storefront"
)

// Runtime resolves the store row for a public or sandbox site. Only a config request
// for a bound storefront needs to open a secret.
type Runtime struct {
	get     func(context.Context, string, string) (app.Row, bool, error)
	resolve func(context.Context, string) (string, error)
}

func New(w *app.Wiring) (*Runtime, error) {
	reader, err := w.Reader(storeConcept)
	if err != nil {
		return nil, err
	}
	secrets, err := w.Secrets("SHOPIFY_*_STOREFRONT_TOKEN")
	if err != nil {
		return nil, err
	}
	return &Runtime{get: reader.Get, resolve: secrets.Resolve}, nil
}

type connection struct {
	Kind            string `json:"kind"`
	ConnectionState string `json:"connectionState"`
	StoreDomain     string `json:"storeDomain"`
	StorefrontToken string `json:"storefrontToken"`
}

type document struct {
	IdentityURL        string            `json:"identityUrl"`
	IdentityAPIBaseURL string            `json:"identityApiBaseUrl"`
	OAuthClientID      string            `json:"oauthClientId"`
	AuthEnabled        bool              `json:"authEnabled"`
	Domain             string            `json:"domain"`
	Storefront         *connection       `json:"storefront,omitempty"`
	Settings           map[string]string `json:"settings"`
}

func field(row map[string]any, key string) string {
	s, _ := row[key].(string)
	return strings.TrimSpace(s)
}

func object(row map[string]any, key string) map[string]any {
	m, _ := row[key].(map[string]any)
	return m
}

var shopDomain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.myshopify\.com$`)

func storeDomain(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if shopDomain.MatchString(s) {
		return s
	}
	return ""
}

// StoreInAccount is checked on binding and again on read. A store can move
// after it was bound, and the serving reader can see the whole instance.
func StoreInAccount(site, store map[string]any) bool {
	return store["deleted"] != true && sameAccount(field(site, "accountId"), field(store, "accountId"))
}

// Serve adds the bound store to the page's security policy. It handles the
// runtime document itself and returns false for paths served by the bundle.
func (rt *Runtime) Serve(w http.ResponseWriter, r *http.Request, site app.Row) bool {
	ctx := r.Context()
	fields := site.Fields
	var store app.Row
	binding := field(object(fields, "binding"), "storeId")
	bare := bareID(binding)
	var domain string
	isStorefront := field(fields, "kind") == storefrontKind
	if isStorefront {
		if validStoreID(bare) {
			id := storeConcept + ":" + bare
			row, ok, err := rt.get(ctx, storeConcept, id)
			if err == nil && ok && bareID(row.ID) == bare && StoreInAccount(fields, row.Fields) {
				store = row
				domain = storeDomain(field(row.Fields, "domain"))
			}
		}
		addStorePolicy(w.Header(), domain)
	}
	if r.URL.Path != "/runtime-config.json" {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return true
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method == http.MethodHead {
		return true
	}

	doc := document{
		IdentityURL:   strings.TrimSpace(os.Getenv("MEMQL_IDENTITY_VERIFIER_EXPECTED_ISSUER")),
		OAuthClientID: clientID(field(fields, "hostname")),
		AuthEnabled:   config.IdentityAuthEnabled(),
		Domain:        strings.TrimSpace(os.Getenv("MEMQL_DOMAIN")),
		Settings:      map[string]string{},
	}
	if doc.IdentityURL == "" {
		doc.IdentityURL = strings.TrimSpace(os.Getenv("MEMQL_IDENTITY_BASE_URL"))
	}
	copySettings(doc.Settings, object(fields, "settings"))
	if isStorefront {
		conn := &connection{Kind: storefrontKind, ConnectionState: "unbound", StoreDomain: domain}
		doc.Storefront = conn
		if binding != "" {
			conn.ConnectionState = "unavailable"
		}
		if bare != "" && (store.ID != "" || !strings.HasPrefix(field(fields, "hostname"), sites.SandboxPrefix)) {
			copySettings(doc.Settings, object(object(fields, "storeSettings"), bare))
		}
		if version := field(store.Fields, "apiVersion"); version != "" && strings.TrimSpace(doc.Settings["storefrontApiVersion"]) == "" {
			doc.Settings["storefrontApiVersion"] = version
		}
		ref := field(store.Fields, "storefrontTokenRef")
		if domain != "" && ref != "" && ref == tokenName(bare) {
			if value, err := rt.resolve(ctx, ref); err == nil && strings.TrimSpace(value) != "" {
				conn.ConnectionState = "connected"
				conn.StorefrontToken = strings.TrimSpace(value)
			}
		}
	}
	_ = json.NewEncoder(w).Encode(doc)
	return true
}

const (
	MaxSettings           = 64
	MaxSettingValueLength = 2048
)

var settingKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

// ValidSettingKey is the name allowed on both sides of the public document.
func ValidSettingKey(key string) bool {
	return settingKey.MatchString(key) && !strings.HasSuffix(key, "Ref")
}

func copySettings(to map[string]string, from map[string]any) {
	for k, v := range from {
		if s, ok := v.(string); ok && ValidSettingKey(k) && utf8.RuneCountInString(s) <= MaxSettingValueLength {
			to[k] = s
		}
	}
}

func clientID(host string) string {
	var clients []struct {
		ClientID     string
		RedirectURIs []string
	}
	if host == "" || json.Unmarshal([]byte(os.Getenv("MEMQL_IDENTITY_REGISTERED_CLIENTS")), &clients) != nil {
		return ""
	}
	for _, c := range clients {
		for _, u := range c.RedirectURIs {
			if u == "https://"+host+"/auth/callback" {
				return c.ClientID
			}
		}
	}
	return ""
}

// addStorePolicy widens only the three directives a storefront needs. An
// unset directive inherits default-src before adding the store's sources.
func addStorePolicy(h http.Header, domain string) {
	policy := h.Get("Content-Security-Policy")
	if policy == "" {
		return
	}
	directives := strings.Split(policy, ";")
	fallback := "'self'"
	for _, d := range directives {
		words := strings.Fields(d)
		if len(words) > 1 && words[0] == "default-src" {
			fallback = strings.Join(words[1:], " ")
			break
		}
	}
	for _, name := range []string{"connect-src", "img-src", "media-src"} {
		sources := " https://cdn.shopify.com"
		if name == "connect-src" {
			sources += " https://shopify.com https://monorail-edge.shopifysvc.com"
		}
		if domain != "" {
			sources += " https://" + domain
		}
		found := false
		for i, d := range directives {
			words := strings.Fields(d)
			if len(words) > 0 && words[0] == name {
				directives[i] = strings.TrimSpace(d) + sources
				found = true
				break
			}
		}
		if !found {
			directives = append(directives, name+" "+fallback+sources)
		}
	}
	for i, d := range directives {
		directives[i] = strings.TrimSpace(d)
	}
	h.Set("Content-Security-Policy", strings.Join(directives, "; "))
}

package domains

import (
	"os"
	"strconv"
	"strings"
)

// Config is the environment-derived half of custom domains. Every field is a
// value an operator may set; none branches on which kind of installation this
// is.
type Config struct {
	// EdgeHost is the hostname a client CNAMEs a subdomain to, and whose
	// addresses an apex record must match. It defaults to the instance's own
	// domain, a host this instance already serves, so it cannot drift from
	// where traffic actually lands.
	EdgeHost string
	// ACMEIssuer is the cert-manager ClusterIssuer certificates are requested
	// from. Empty means none is declared, and every bind is refused with
	// no_acme_issuer.
	ACMEIssuer string
	// Namespace is where the Ingress and Certificate objects live.
	Namespace string
	// IngressClass is the controller that serves them.
	IngressClass string
	// Service and Port name the backend every custom-domain Ingress routes to.
	Service string
	Port    int
	// MaxPerSite caps how many domains one site may bind.
	MaxPerSite int
}

// The defaults.
const (
	defaultIngressClass = "nginx"
	defaultService      = "sites"
	defaultPort         = 8080
	// defaultMaxPerSite is about certificates rather than storage: a
	// certificate authority's per-domain issuance limits are real and shared
	// by everyone under that domain. A site needs its apex and its www, so five
	// leaves room for two more names while keeping a mistake from becoming a
	// rate-limit incident.
	defaultMaxPerSite = 5
)

// ConfigFromEnv derives the configuration from the environment and, for the
// namespace, from the pod's own ServiceAccount.
//
//	MEMQL_CUSTOM_DOMAIN_EDGE_HOST      default MEMQL_DOMAIN
//	MEMQL_CUSTOM_DOMAIN_ACME_ISSUER    default none
//	MEMQL_CUSTOM_DOMAIN_NAMESPACE      default the pod's own namespace
//	MEMQL_CUSTOM_DOMAIN_INGRESS_CLASS  default nginx
//	MEMQL_CUSTOM_DOMAIN_SITES_SERVICE  default sites
//	MEMQL_CUSTOM_DOMAIN_SITES_PORT     default 8080
//	MEMQL_CUSTOM_DOMAIN_MAX_PER_SITE   default 5
func ConfigFromEnv() Config {
	return configFromEnv(serviceAccountNamespacePath)
}

// configFromEnv is ConfigFromEnv with the namespace file as a parameter.
func configFromEnv(namespacePath string) Config {
	edgeHost := strings.TrimSpace(os.Getenv("MEMQL_CUSTOM_DOMAIN_EDGE_HOST"))
	if edgeHost == "" {
		edgeHost = os.Getenv("MEMQL_DOMAIN")
	}
	namespace := strings.TrimSpace(os.Getenv("MEMQL_CUSTOM_DOMAIN_NAMESPACE"))
	if namespace == "" {
		if b, err := os.ReadFile(namespacePath); err == nil {
			namespace = strings.TrimSpace(string(b))
		}
	}
	return Config{
		EdgeHost:     NormalizeHostname(edgeHost),
		ACMEIssuer:   strings.TrimSpace(os.Getenv("MEMQL_CUSTOM_DOMAIN_ACME_ISSUER")),
		Namespace:    namespace,
		IngressClass: envOr("MEMQL_CUSTOM_DOMAIN_INGRESS_CLASS", defaultIngressClass),
		Service:      envOr("MEMQL_CUSTOM_DOMAIN_SITES_SERVICE", defaultService),
		Port:         envInt("MEMQL_CUSTOM_DOMAIN_SITES_PORT", defaultPort),
		MaxPerSite:   envInt("MEMQL_CUSTOM_DOMAIN_MAX_PER_SITE", defaultMaxPerSite),
	}
}

func envOr(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

// envInt parses a positive integer, falling back on anything else. Zero or a
// negative value falls back rather than meaning "unlimited": reading an
// operator's typo as no limit would remove the protection a cap exists for.
func envInt(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

package domains

import (
	"os"
	"path/filepath"
	"testing"
)

// clearConfigEnv unsets every variable the configuration reads, for the test.
func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"MEMQL_DOMAIN",
		"MEMQL_CUSTOM_DOMAIN_EDGE_HOST",
		"MEMQL_CUSTOM_DOMAIN_ACME_ISSUER",
		"MEMQL_CUSTOM_DOMAIN_NAMESPACE",
		"MEMQL_CUSTOM_DOMAIN_INGRESS_CLASS",
		"MEMQL_CUSTOM_DOMAIN_SITES_SERVICE",
		"MEMQL_CUSTOM_DOMAIN_SITES_PORT",
		"MEMQL_CUSTOM_DOMAIN_MAX_PER_SITE",
	} {
		t.Setenv(name, "")
	}
}

// namespaceFile writes the ServiceAccount namespace file a pod carries.
func namespaceFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "namespace")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// With nothing set, the edge host is the instance's own domain, the namespace
// is the pod's own, no issuer is declared, and the route reaches the sites
// Service's HTTP port.
func TestConfigFromEnvDefaults(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("MEMQL_DOMAIN", " Memql.Example.NET ")
	got := configFromEnv(namespaceFile(t, "tenant-ns\n"))
	want := Config{
		EdgeHost:     "memql.example.net",
		ACMEIssuer:   "",
		Namespace:    "tenant-ns",
		IngressClass: "nginx",
		Service:      "sites",
		Port:         8080,
		MaxPerSite:   5,
	}
	if got != want {
		t.Errorf("configFromEnv = %+v, want %+v", got, want)
	}
}

// Every value is one an operator may set, and each setting wins over its
// default.
func TestConfigFromEnvOverrides(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("MEMQL_DOMAIN", "memql.example.net")
	t.Setenv("MEMQL_CUSTOM_DOMAIN_EDGE_HOST", " Edge.Example.NET. ")
	t.Setenv("MEMQL_CUSTOM_DOMAIN_ACME_ISSUER", " example-issuer ")
	t.Setenv("MEMQL_CUSTOM_DOMAIN_NAMESPACE", " other-ns ")
	t.Setenv("MEMQL_CUSTOM_DOMAIN_INGRESS_CLASS", " internal ")
	t.Setenv("MEMQL_CUSTOM_DOMAIN_SITES_SERVICE", " sites-canary ")
	t.Setenv("MEMQL_CUSTOM_DOMAIN_SITES_PORT", " 8081 ")
	t.Setenv("MEMQL_CUSTOM_DOMAIN_MAX_PER_SITE", "3")
	got := configFromEnv(namespaceFile(t, "tenant-ns"))
	want := Config{
		EdgeHost:     "edge.example.net",
		ACMEIssuer:   "example-issuer",
		Namespace:    "other-ns",
		IngressClass: "internal",
		Service:      "sites-canary",
		Port:         8081,
		MaxPerSite:   3,
	}
	if got != want {
		t.Errorf("configFromEnv = %+v, want %+v", got, want)
	}
}

// Off a pod there is no namespace file and, with no domain, no edge host:
// both are empty rather than guessed.
func TestConfigWithoutAPodOrADomainGuessesNothing(t *testing.T) {
	clearConfigEnv(t)
	got := configFromEnv(filepath.Join(t.TempDir(), "absent"))
	if got.Namespace != "" || got.EdgeHost != "" {
		t.Errorf("configFromEnv = %+v, want no namespace and no edge host", got)
	}
}

// A number that is not a positive integer falls back rather than meaning
// "unlimited": the cap per site guards the certificate authority's rate limits,
// and reading a typo as no limit would remove exactly that protection.
func TestConfigNumbersFallBackOnAnythingButAPositiveInteger(t *testing.T) {
	for _, raw := range []string{"0", "-1", "abc", "8080x"} {
		clearConfigEnv(t)
		t.Setenv("MEMQL_CUSTOM_DOMAIN_SITES_PORT", raw)
		t.Setenv("MEMQL_CUSTOM_DOMAIN_MAX_PER_SITE", raw)
		got := configFromEnv(filepath.Join(t.TempDir(), "absent"))
		if got.Port != 8080 || got.MaxPerSite != 5 {
			t.Errorf("%q: port %d, max per site %d; want the defaults 8080 and 5", raw, got.Port, got.MaxPerSite)
		}
	}
}

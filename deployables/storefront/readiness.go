package storefront

import "strings"

// ConnectionSetup checks only fields already present on a visible store.
// No secret is resolved or probed. Return only a recognized API version.
func ConnectionSetup(row map[string]any) (status, version string) {
	version = field(row, "apiVersion")
	if version != "" && !apiVersionForm.MatchString(version) {
		version = "Check the stored API version"
	}
	if domain := field(row, "domain"); domain == "" || storeDomain(domain) != domain {
		return "Check the store domain before setup.", version
	}
	if !HasTokenReference(row) {
		return "Private setup required. Ask the owner to verify the storefront connection.", version
	}
	return "Configured locally. Provider access has not been tested.", version
}

// SandboxRegistrationDomain uses the same testing declaration as private
// setup. A production binding cannot substitute for an absent testing store.
func SandboxRegistrationDomain(site, run map[string]any) string {
	domain := sandboxDomain(site, []map[string]any{run}, field(site, "id"), field(site, "candidateRef"))
	if !validStoreID(strings.TrimSuffix(domain, ".myshopify.com")) {
		return ""
	}
	return domain
}

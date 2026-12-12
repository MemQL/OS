package packages

import (
	"fmt"
	"regexp"
	"strings"
)

type ManifestDeployment struct {
	Slug    string   `yaml:"slug,omitempty" json:"slug,omitempty"`
	Domains []string `yaml:"domains,omitempty" json:"domains,omitempty"`
}

var manifestSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$`)
var manifestDNSLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func validateDeployment(d *ManifestDeployment) error {
	if d == nil {
		return nil
	}
	d.Slug = strings.TrimSpace(d.Slug)
	if d.Slug != "" && !manifestSlug.MatchString(d.Slug) {
		return fmt.Errorf("deployment.slug must be a lowercase DNS label of 3–40 characters")
	}
	seen := map[string]bool{}
	for i, raw := range d.Domains {
		host := strings.ToLower(strings.TrimSpace(raw))
		if len(host) > 253 || !strings.Contains(host, ".") {
			return fmt.Errorf("invalid deployment domain %q", raw)
		}
		for _, label := range strings.Split(host, ".") {
			if !manifestDNSLabel.MatchString(label) {
				return fmt.Errorf("invalid deployment domain %q; use a hostname without a scheme, path or wildcard", raw)
			}
		}
		if seen[host] {
			return fmt.Errorf("duplicate deployment domain %q", host)
		}
		seen[host] = true
		d.Domains[i] = host
	}
	return nil
}

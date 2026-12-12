package packages

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"strings"

	"github.com/MemQL/OS/deployables/packages/internal/pipelines"
	"gopkg.in/yaml.v3"
)

const (
	ManifestName           = "memql-package.yaml"
	ManifestFormatVersion  = 1
	KindSPA                = "spa"
	KindStatic             = "static"
	KindStorefront         = "shopify_storefront"
	DefaultBuildCommand    = "npm ci && npm run build"
	DefaultBuildOutput     = "dist"
	ResolutionTailFallback = "fallback"
	ResolutionTailNotFound = "not_found"
)

// Manifest describes the web deployables at a repository root.
type Manifest struct {
	FormatVersion int                  `yaml:"formatVersion" json:"formatVersion"`
	Name          string               `yaml:"name"          json:"name"`
	Deployables   []ManifestDeployable `yaml:"deployables"   json:"deployables"`

	Pipeline *pipelines.Spec `yaml:"pipeline,omitempty" json:"pipeline,omitempty"`
}

type ManifestDeployable struct {
	Name           string              `yaml:"name"    json:"name"`
	DisplayName    string              `yaml:"displayName,omitempty" json:"displayName,omitempty"`
	Deployment     *ManifestDeployment `yaml:"deployment,omitempty" json:"deployment,omitempty"`
	Path           string              `yaml:"path"    json:"path"`
	Kind           string              `yaml:"kind"    json:"kind"`
	Build          *ManifestBuild      `yaml:"build,omitempty"   json:"build,omitempty"`
	Binding        *ManifestBinding    `yaml:"binding,omitempty" json:"binding,omitempty"`
	Testing        *ManifestTesting    `yaml:"testing,omitempty" json:"testing,omitempty"`
	Assets         []ManifestAsset     `yaml:"assets,omitempty" json:"assets,omitempty"`
	ResolutionTail string              `yaml:"resolutionTail,omitempty" json:"resolutionTail,omitempty"`
}

type ManifestBuild struct {
	Command string `yaml:"command,omitempty" json:"command,omitempty"`
	Output  string `yaml:"output,omitempty"  json:"output,omitempty"`
}

type ManifestBinding struct {
	Store string `yaml:"store,omitempty" json:"store,omitempty"`
}

type ManifestTesting struct {
	Binding *ManifestBinding `yaml:"binding,omitempty" json:"binding,omitempty"`
}

// ReadManifest reads the manifest at the root of the supplied repository tree.
func ReadManifest(tree fs.FS) (*Manifest, error) {
	raw, err := fs.ReadFile(tree, ManifestName)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, refuse(CodeManifestMissing,
				"no %s at the root of this source. A MemQL package is a tree with a manifest at its root describing what to deploy; add one and try again.",
				ManifestName)
		}
		return nil, refuse(CodeManifestInvalid, "%s could not be read: %v", ManifestName, err)
	}

	return ParseManifest(raw)
}

func ParseManifest(raw []byte) (*Manifest, error) {
	var m Manifest
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return nil, refuse(CodeManifestInvalid, "%s is not valid: %v", ManifestName, err)
	}

	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, refuse(CodeManifestInvalid, "%s must contain one YAML document", ManifestName)
	}

	if m.FormatVersion != ManifestFormatVersion {
		if m.FormatVersion == 0 {
			return nil, refuse(CodeManifestInvalid,
				"%s does not declare a formatVersion. Add `formatVersion: %d`.",
				ManifestName, ManifestFormatVersion)
		}
		return nil, refuse(CodeManifestInvalid,
			"%s declares formatVersion %d, which this cluster does not read (it reads %d). Upgrade the cluster, or write the manifest in the format it knows.",
			ManifestName, m.FormatVersion, ManifestFormatVersion)
	}

	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		return nil, refuse(CodeManifestInvalid,
			"%s does not declare a name. The name is how this package is listed and found after it is deployed.",
			ManifestName)
	}

	// Only the independent review process can publish a check under this name.
	if m.Pipeline != nil && strings.EqualFold(m.Name, "review") {
		return nil, refuse(CodeManifestInvalid,
			"%s uses a pipeline name reserved for independent review evidence. Choose a different package name.", ManifestName)
	}

	seen := make(map[string]struct{}, len(m.Deployables))
	for i := range m.Deployables {
		d := &m.Deployables[i]
		d.Name = strings.TrimSpace(d.Name)
		d.DisplayName = strings.TrimSpace(d.DisplayName)
		if err := validateDeployment(d.Deployment); err != nil {
			return nil, refuse(CodeManifestInvalid, "deployable %q: %v", d.Name, err)
		}
		d.Path = strings.TrimSpace(d.Path)
		d.Kind = strings.TrimSpace(d.Kind)
		if d.Testing != nil && d.Kind != KindStorefront {
			return nil, refuse(CodeManifestInvalid, "deployable %q: testing is only available for shopify_storefront", d.Name)
		}
		d.ResolutionTail = strings.TrimSpace(d.ResolutionTail)
		if d.Name == "" {
			return nil, refuse(CodeManifestInvalid,
				"deployable #%d in %s has no name. Names identify a deployable across deploys -- they are how a redeploy finds the site it published last time.",
				i+1, ManifestName)
		}
		if _, dup := seen[d.Name]; dup {
			return nil, refuse(CodeManifestInvalid,
				"%s declares two deployables named %q. A name identifies the site a redeploy republishes, so two deployables cannot share one.",
				ManifestName, d.Name)
		}
		seen[d.Name] = struct{}{}
		if err := validateAssets(d.Assets); err != nil {
			return nil, refuse(CodeManifestInvalid, "deployable %q: %v", d.Name, err)
		}
		if !ValidResolutionTail(d.ResolutionTail) {
			return nil, refuse(CodeManifestInvalid,
				"deployable %q in %s declares resolutionTail %q. It is %q (serve index.html), %q (answer 404), or omitted, which lets the deployable's kind decide.",
				d.Name, ManifestName, d.ResolutionTail, ResolutionTailFallback, ResolutionTailNotFound)
		}
	}

	if m.Deployables == nil {
		m.Deployables = []ManifestDeployable{}
	}
	return &m, nil
}

func (d ManifestDeployable) BuildPlanFor() (command, output string) {
	command, output = DefaultBuildCommand, DefaultBuildOutput
	if d.Build != nil {
		if c := strings.TrimSpace(d.Build.Command); c != "" {
			command = c
		}
		if o := strings.TrimSpace(d.Build.Output); o != "" {
			output = o
		}
	}
	return command, output
}

func ValidKind(kind string) bool {
	switch kind {
	case KindSPA, KindStatic, KindStorefront:
		return true
	}
	return false
}

func ValidResolutionTail(tail string) bool {
	switch tail {
	case "", ResolutionTailFallback, ResolutionTailNotFound:
		return true
	}
	return false
}

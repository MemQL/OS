package packages

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
)

const manifestHeader = "formatVersion: 1\nname: sample\n"

func TestUnknownManifestFieldsKeepTheirRefusals(t *testing.T) {
	for _, tc := range []struct {
		field, section, target string
		line                   int
	}{
		{"deployabels", "deployabels: []", "packages.Manifest", 3},
		{"commmand", "deployables:\n  - name: docs\n    build: {commmand: ignored}", "packages.ManifestBuild", 5},
		{"timout", "pipeline:\n  stages:\n    - steps:\n        - timout: 1m", "pipelines.StepSpec", 6},
	} {
		t.Run(tc.field, func(t *testing.T) {
			_, err := ParseManifest([]byte(manifestHeader + tc.section))
			var r *Refusal
			want := fmt.Sprintf("memql-package.yaml is not valid: yaml: unmarshal errors:\n  line %d: field %s not found in type %s", tc.line, tc.field, tc.target)
			if !errors.As(err, &r) || r.Code != "package_manifest_invalid" || r.Detail != want {
				t.Fatalf("got %v, want package_manifest_invalid with detail %q", err, want)
			}
		})
	}
}

func TestManifestRejectsInvalidInput(t *testing.T) {
	for _, tc := range []struct{ name, raw, detail string }{
		{"malformed", "name: [", "not valid"},
		{"two documents", manifestHeader + "---\n" + manifestHeader, "one YAML document"},
		{"missing version", "name: sample", "does not declare a formatVersion"},
		{"unknown version", "formatVersion: 2\nname: sample", "declares formatVersion 2"},
		{"empty name", "formatVersion: 1\nname: ' '", "does not declare a name"},
		{"missing deployable name", manifestHeader + "deployables: [{path: .}]", "has no name"},
		{"duplicate deployable", manifestHeader + "deployables: [{name: web}, {name: ' web '}]", "two deployables named"},
		{"static testing", manifestHeader + "deployables: [{name: web, kind: static, testing: {}}]", "testing is only available"},
		{"bad tail", manifestHeader + "deployables: [{name: web, resolutionTail: 404}]", "declares resolutionTail"},
		{"reserved pipeline name", "formatVersion: 1\nname: ' ReVIEw '\npipeline: {}", "reserved for independent review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseManifest([]byte(tc.raw))
			var r *Refusal
			if !errors.As(err, &r) || r.Code != "package_manifest_invalid" || !strings.Contains(r.Detail, tc.detail) {
				t.Fatalf("got %v, want refusal containing %q", err, tc.detail)
			}
		})
	}
}

func TestReadManifestRequiresRootFile(t *testing.T) {
	_, err := ReadManifest(fstest.MapFS{"subdir/memql-package.yaml": {Data: []byte(manifestHeader)}})
	var r *Refusal
	if !errors.As(err, &r) || r.Code != "package_manifest_missing" {
		t.Fatalf("got %v, want missing root manifest", err)
	}
}

func TestManifestPipelineShapeIsReadWithoutCompiling(t *testing.T) {
	raw := manifestHeader + `pipeline:
  workflow: standard
  services: {sidecar: {image: example.test/build, ready: check}}
  select: {testInputs: [data], buckets: {docs: [notes]}}
  stages:
    - steps:
        - name: step
          timeout: invalid-duration
          when: {bucket: undefined}
          needs: {unknown: true}
          repositoryChange: {rule: sample, path: output, step: previous}
          imageBuild: {context: directory, dockerfile: sourcefile}
          caches: []
`
	got, err := ParseManifest([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	step := got.Pipeline.Stages[0].Steps[0]
	if got.Pipeline.Services["sidecar"].Ready != "check" || step.Timeout != "invalid-duration" ||
		step.When.Bucket != "undefined" || !step.Needs["unknown"] || step.RepositoryChange.Path != "output" ||
		step.ImageBuild.Dockerfile != "sourcefile" || step.Caches == nil || len(*step.Caches) != 0 {
		t.Fatalf("lost pipeline fields: %+v", step)
	}
	if _, err := ParseManifest([]byte("formatVersion: 1\nname: review")); err != nil {
		t.Fatalf("package without a pipeline refused its own name: %v", err)
	}
}

func TestManifestDefaultsAndPortablePlacement(t *testing.T) {
	m, err := ParseManifest([]byte(manifestHeader + `deployables:
  - name: ' shop '
    displayName: ' Sample storefront '
    path: ' web '
    kind: ' shopify_storefront '
    resolutionTail: ' not_found '
    deployment: {slug: ' example-site ', domains: [Demo.Example.test]}
    build: {output: ' public '}
    binding: {store: serving.example.test}
    testing: {binding: {store: test.example.test}}
`))
	if err != nil {
		t.Fatal(err)
	}
	d := m.Deployables[0]
	command, output := d.BuildPlanFor()
	if d.Name != "shop" || d.DisplayName != "Sample storefront" || d.Path != "web" || d.Kind != KindStorefront ||
		d.ResolutionTail != "not_found" || d.Deployment.Slug != "example-site" || d.Deployment.Domains[0] != "demo.example.test" ||
		d.Binding.Store != "serving.example.test" || d.Testing.Binding.Store != "test.example.test" ||
		command != "npm ci && npm run build" || output != "public" {
		t.Fatalf("manifest %+v, command %q, output %q", d, command, output)
	}
	d.Build = &ManifestBuild{Command: " compile "}
	if command, output := d.BuildPlanFor(); command != "compile" || output != "dist" {
		t.Fatalf("got command %q, output %q", command, output)
	}
}

func TestManifestRejectsInvalidPlacementBeforeDeploy(t *testing.T) {
	for _, d := range []*ManifestDeployment{
		{Slug: "Capital"}, {Slug: "two.labels"}, {Domains: []string{"https://shop.example.test"}},
		{Domains: []string{"*.example.test"}}, {Domains: []string{"shop.example.test", "SHOP.EXAMPLE.TEST"}},
	} {
		if validateDeployment(d) == nil {
			t.Errorf("accepted %+v", d)
		}
	}
}

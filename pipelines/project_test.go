package pipelines

import (
	"errors"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

// A project can use prebuilt output or provide its own source and build command.
// A strict manifest at the root alone is not a project.
func TestFetchedProjectMustContainItsDeclaredLayout(t *testing.T) {
	const root = "repo-sha/"
	const manifest = "formatVersion: 1\nname: sample\n"
	const declared = manifest + "deployables: [{name: web, path: web, kind: static}]\n"
	tests := []struct {
		name    string
		files   map[string]string
		refusal string
	}{
		{"missing root manifest", map[string]string{root + "web/memql-package.yaml": manifest, root + "Makefile": "all:"}, "package_manifest_missing"},
		{"invalid manifest", map[string]string{root + "memql-package.yaml": manifest + "unknownPrivateField: value\n"}, "package_manifest_invalid"},
		{"missing declared directory", map[string]string{root + "memql-package.yaml": declared, root + "elsewhere/dist/index.html": "sample"}, "deployable_path_missing"},
		{"only manifest", map[string]string{root + "memql-package.yaml": manifest}, "project_layout_invalid"},
		{"default build without sources", map[string]string{root + "memql-package.yaml": declared, root + "web/README.md": "only notes"}, "project_layout_invalid"},
		{"prebuilt", map[string]string{root + "memql-package.yaml": declared, root + "web/dist/index.html": "sample"}, ""},
		{"custom build", map[string]string{root + "memql-package.yaml": manifest + "deployables: [{name: web, path: client, kind: spa, build: {command: sh compile}}]", root + "client/compile": "some source"}, ""},
		{"build from package", map[string]string{root + "memql-package.yaml": declared, root + "web/package.json": "{}"}, ""},
		{"project without web", map[string]string{root + "memql-package.yaml": manifest, root + "deploy/k8s/base/kustomization.yaml": "resources: []"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := repositoryArchive(t, tt.files)
			s, err := analyzeSnapshot(raw, "a", strings.Repeat("a", 40), false)
			if s != nil {
				defer s.Close()
			}
			if tt.refusal == "" {
				if err != nil || s == nil {
					t.Fatalf("qualified project: %v", err)
				}
			} else if s != nil || !errors.Is(err, memql.ErrInvalidArgument) || !strings.Contains(err.Error(), tt.refusal) || strings.Contains(err.Error(), "unknownPrivateField") {
				t.Fatalf("expected typed %s refusal without source contents, got snapshot=%t err=%v", tt.refusal, s != nil, err)
			}
		})
	}
}

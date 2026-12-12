//go:build live && e7

package scripts

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestI1RenderIntoEachNamespace(t *testing.T) {
	state := t.TempDir()
	t.Setenv("I1_STATE_DIR", state)
	t.Setenv("I1_NODE_IMAGE", "memql-isolation:test")
	if os.Getenv("I1_ENGINE_DIR") == "" {
		t.Fatal("I1_ENGINE_DIR must name the pinned Engine module")
	}
	for side, namespace := range map[string]string{"a": "blue-lab", "b": "gold-lab"} {
		if err := os.WriteFile(filepath.Join(state, side+".dsn"), []byte("postgres://fixture/database"), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "i1-instance.sh", side, namespace, "--render-only")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("render %s: %v: %s", namespace, err, out)
		}
		file, err := os.Open(filepath.Join(state, side+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		wantNodes := map[string]bool{"api": true, "identity": true, "sites": true, "workbench": true}
		dec := yaml.NewDecoder(file)
		for {
			var obj struct {
				Kind     string
				Metadata struct{ Name, Namespace string }
				Data     map[string]string
				Spec     struct {
					Template struct {
						Spec struct {
							Containers []struct {
								Name, Image string
								Command     []string
								Env         []struct{ Name, Value string }
							}
						}
					}
				}
			}
			err := dec.Decode(&obj)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if obj.Metadata.Namespace != namespace {
				t.Fatalf("%s/%s rendered into %q, want %q", obj.Kind, obj.Metadata.Name, obj.Metadata.Namespace, namespace)
			}
			switch obj.Kind {
			case "Service", "PersistentVolumeClaim", "Secret":
			case "ConfigMap":
				if obj.Metadata.Name == "instance-config" && obj.Data["MEMQL_IDENTITY_BASE_URL"] != "https://identity."+side+".example.test" {
					t.Fatal("wrong issuer in instance")
				}
			case "Deployment":
				if obj.Metadata.Name == "source" {
					continue
				}
				if !wantNodes[obj.Metadata.Name] {
					t.Fatalf("unexpected node %s", obj.Metadata.Name)
				}
				delete(wantNodes, obj.Metadata.Name)
				containers := obj.Spec.Template.Spec.Containers
				if len(containers) != 1 || containers[0].Image != "memql-isolation:test" || len(containers[0].Command) != 1 || containers[0].Command[0] != "/node" {
					t.Fatalf("deployment %s must start the app-linked node", obj.Metadata.Name)
				}
			default:
				t.Fatalf("unexpected kind %q rendered by a shared-profile instance", obj.Kind)
			}
		}
		file.Close()
		if len(wantNodes) != 0 {
			t.Fatalf("missing nodes: %v", wantNodes)
		}
	}
}

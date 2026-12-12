// releasecheck verifies digest-only releases against the running k3d node's
// container runtime. OCI indexes, platform manifests and image configurations
// can legitimately identify the same running container.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var registryRepo = regexp.MustCompile(`^((localhost|[a-z0-9-]+([.][a-z0-9-]+)+)(:[0-9]+)?|[a-z0-9-]+:[0-9]+)(/[a-z0-9]+([._-]+[a-z0-9]+)*)+$`)

func checkPins(product string, data []byte) error {
	keys := []string{"identity", "api"}
	switch product {
	case "engine":
		keys = append(keys, "database")
	case "os":
		keys = append(keys, "sites", "workbench")
	default:
		return fmt.Errorf("unknown pin set %q", product)
	}
	var pins map[string]string
	if err := json.Unmarshal(data, &pins); err != nil {
		return err
	}
	if len(pins) != len(keys) {
		return fmt.Errorf("expected %s pins for %v", product, keys)
	}
	seen := make(map[string]bool)
	for _, key := range keys {
		name, digest, ok := strings.Cut(pins[key], "@")
		if !ok || !registryRepo.MatchString(name) || !digestPattern.MatchString(digest) || seen[digest] {
			return fmt.Errorf("expected a distinct, fully qualified digest pin for %s/%s", product, key)
		}
		seen[digest] = true
	}
	return nil
}

type contentChain struct {
	root, manifest, config string
}

func resolve(root, osName, arch string, read func(string) ([]byte, error)) (contentChain, error) {
	result := contentChain{root: root, manifest: root}
	// Published images are either platform manifests or an index of platform manifests.
	for depth := 0; depth < 2; depth++ {
		if !digestPattern.MatchString(result.manifest) {
			return result, errors.New("invalid manifest digest")
		}
		data, err := read(result.manifest)
		if err != nil {
			return result, err
		}
		var document struct {
			Config    struct{ Digest string }
			Manifests []struct {
				Digest   string
				Platform struct{ OS, Architecture string }
			}
		}
		if err := json.Unmarshal(data, &document); err != nil {
			return result, err
		}
		if digestPattern.MatchString(document.Config.Digest) {
			result.config = document.Config.Digest
			data, err = read(result.config)
			if err != nil {
				return result, err
			}
			var platform struct{ OS, Architecture string }
			if err := json.Unmarshal(data, &platform); err != nil {
				return result, err
			}
			if platform.OS != osName || platform.Architecture != arch {
				return result, fmt.Errorf("image configuration does not match %s/%s", osName, arch)
			}
			return result, nil
		}
		var selected []string
		for _, child := range document.Manifests {
			if child.Platform.OS == osName && child.Platform.Architecture == arch {
				selected = append(selected, child.Digest)
			}
		}
		if len(selected) != 1 {
			return result, fmt.Errorf("expected one manifest for %s/%s, got %d", osName, arch, len(selected))
		}
		result.manifest = selected[0]
	}
	return result, errors.New("platform image manifest is missing")
}

func (c contentChain) matches(repo, runtimeID string) bool {
	id := strings.TrimPrefix(runtimeID, "docker-pullable://")
	if name, digest, ok := strings.Cut(id, "@"); ok {
		if name != repo {
			return false
		}
		id = digest
	}
	return digestPattern.MatchString(id) && (id == c.root || id == c.manifest || id == c.config)
}

// CRI may report the multi-platform index for a running container. Resolve
// that runtime image through CRI as well and compare its actual configuration.
func (c contentChain) checkImageConfig(data []byte) error {
	var image struct{ Status struct{ ID string } }
	if err := json.Unmarshal(data, &image); err != nil {
		return err
	}
	if image.Status.ID != c.config {
		return fmt.Errorf("CRI reports image config %s, expected %s", image.Status.ID, c.config)
	}
	return nil
}

type containerIdentity struct{ id, image string }

func running(data []byte, server, container, pin string) (containerIdentity, error) {
	var pods struct {
		Items []struct {
			Metadata struct{ DeletionTimestamp *string }
			Spec     struct {
				NodeName   string
				Containers []struct{ Name, Image, ImagePullPolicy string }
			}
			Status struct {
				ContainerStatuses []struct {
					Name, ImageID, ContainerID string
					Ready                      bool
					State                      struct{ Running *struct{} }
				}
			}
		}
	}
	if err := json.Unmarshal(data, &pods); err != nil {
		return containerIdentity{}, err
	}
	var matches []containerIdentity
	for _, p := range pods.Items {
		if p.Metadata.DeletionTimestamp != nil {
			continue
		}
		if p.Spec.NodeName != server {
			return containerIdentity{}, errors.New("unexpected node in workload")
		}
		var pinned bool
		for _, c := range p.Spec.Containers {
			if c.Name == container && c.Image == pin && c.ImagePullPolicy == "Always" {
				pinned = true
			}
		}
		if !pinned {
			return containerIdentity{}, errors.New("pod was not configured to pull the expected digest")
		}
		for _, c := range p.Status.ContainerStatuses {
			id, ok := strings.CutPrefix(c.ContainerID, "containerd://")
			if c.Name == container && c.Ready && c.State.Running != nil && ok && id != "" && c.ImageID != "" {
				matches = append(matches, containerIdentity{id: id, image: c.ImageID})
			}
		}
	}
	if len(matches) != 1 {
		return containerIdentity{}, fmt.Errorf("expected one running, ready %s container, got %d", container, len(matches))
	}
	return matches[0], nil
}

package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const prefix = "localhost:5000/memql/"

func ref(name string) string {
	return fmt.Sprintf("%s%s@sha256:%x", prefix, name, sha256.Sum256([]byte(name)))
}

func TestPinSet(t *testing.T) {
	valid := map[string]string{"identity": ref("identity"), "api": ref("api"), "workbench": ref("workbench"), "sites": ref("sites")}
	test := func(t *testing.T, pins map[string]string, want bool) {
		b, _ := json.Marshal(pins)
		if err := checkPins("os", b); (err == nil) != want {
			t.Fatalf("pins %v: %v", pins, err)
		}
	}
	test(t, valid, true)
	for _, invalid := range []string{"", "registry/name:latest", ref("api"), strings.Replace(ref("sites"), "@sha256:", ":latest@sha256:", 1), strings.Replace(ref("sites"), "localhost:5000/", "", 1), ref("sites")[:48], strings.Replace(ref("sites"), "localhost:5000", "registry:5000:6000", 1)} {
		valid["sites"] = invalid
		test(t, valid, false)
	}
	delete(valid, "sites")
	test(t, valid, false)
	valid["sites"] = ref("sites")
	valid["surprise"] = ref("unexpected")
	test(t, valid, false)
}

func TestResolvePlatform(t *testing.T) {
	digest := func(role string) string { return strings.Split(ref(role), "@")[1] }
	top, arm, amd, cfg := digest("index"), digest("arm"), digest("amd"), digest("config")
	store := map[string]string{
		top: fmt.Sprintf(`{"manifests":[{"digest":%q,"platform":{"os":"linux","architecture":"amd64"}},{"digest":%q,"platform":{"os":"linux","architecture":"arm64"}}]}`, amd, arm),
		cfg: `{"os":"linux","architecture":"arm64"}`,
		arm: fmt.Sprintf(`{"config":{"digest":%q}}`, cfg),
	}
	get := func(key string) ([]byte, error) {
		v, ok := store[key]
		if !ok {
			return nil, fmt.Errorf("missing descriptor %s", key)
		}
		return []byte(v), nil
	}
	for _, pin := range []string{arm, top} {
		chain, err := resolve(pin, "linux", "arm64", get)
		if err != nil || chain.manifest != arm || chain.config != cfg {
			t.Fatalf("resolve %s = %+v, %v", pin, chain, err)
		}
		for _, id := range []string{pin, arm, cfg, prefix + "node@" + arm, "docker-pullable://" + prefix + "node@" + pin} {
			if !chain.matches(prefix+"node", id) {
				t.Errorf("expected runtime identity %q for %s", id, pin)
			}
		}
		for _, id := range []string{amd, ref("wrong"), prefix + "wrong@" + arm, "sha256:abc", ""} {
			if chain.matches(prefix+"node", id) {
				t.Errorf("accepted unrelated identity %q", id)
			}
		}
	}
	if _, err := resolve(arm, "linux", "amd64", get); err == nil {
		t.Fatal("accepted image config for wrong node architecture")
	}
	if _, err := resolve(top, "linux", "386", get); err == nil {
		t.Fatal("accepted missing platform")
	}
}

func TestRunningContainer(t *testing.T) {
	pin := ref("node")
	pod := fmt.Sprintf(`{"items":[{"spec":{"nodeName":"server","containers":[{"name":"node","image":%q,"imagePullPolicy":"Always"}]},"status":{"containerStatuses":[{"name":"node","ready":true,"containerID":"containerd://012345","imageID":%q,"state":{"running":{}}}]}}]}`, pin, pin)
	r, err := running([]byte(pod), "server", "node", pin)
	if err != nil || r.id != "012345" || r.image != pin {
		t.Fatalf("unexpected running image %+v: %v", r, err)
	}
	for _, edit := range [][2]string{{pin, ref("other")}, {"Always", "Never"}, {"true", "false"}, {"running", "terminated"}, {"server", "other-node"}, {"containerd://", ""}, {"\"spec\":", "\"metadata\":{\"deletionTimestamp\":\"now\"},\"spec\":"}} {
		bad := strings.Replace(pod, edit[0], edit[1], 1)
		if _, err := running([]byte(bad), "server", "node", pin); err == nil {
			t.Fatalf("accepted %v", edit)
		}
	}
}

func TestRuntimeConfigMatchesSelectedManifest(t *testing.T) {
	chain := contentChain{root: strings.Split(ref("root"), "@")[1], manifest: strings.Split(ref("arm"), "@")[1], config: strings.Split(ref("config"), "@")[1]}
	inspect := func(image string) []byte { return []byte(fmt.Sprintf(`{"status":{"id":%q}}`, image)) }
	if err := chain.checkImageConfig(inspect(chain.config)); err != nil {
		t.Fatal(err)
	}
	if err := chain.checkImageConfig(inspect(strings.Split(ref("other"), "@")[1])); err == nil {
		t.Fatal("accepted a different runtime image configuration")
	}
}

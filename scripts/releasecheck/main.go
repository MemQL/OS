package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

func verifyPod(args []string) error {
	if len(args) != 5 {
		return errors.New("expected server, platform OS, architecture, container name, and pinned image")
	}
	server, osName, arch, container, pin := args[0], args[1], args[2], args[3], args[4]
	repo, digest, _ := strings.Cut(pin, "@")
	pods, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	c, err := running(pods, server, container, pin)
	if err != nil {
		return err
	}
	inNode := func(cmd ...string) ([]byte, error) {
		process := exec.Command("docker", append([]string{"exec", server}, cmd...)...)
		process.Stderr = os.Stderr
		return process.Output()
	}
	chain, err := resolve(digest, osName, arch, func(id string) ([]byte, error) {
		return inNode("ctr", "-n", "k8s.io", "content", "get", id)
	})
	if err != nil {
		return fmt.Errorf("read pulled release descriptors: %w", err)
	}
	raw, err := inNode("crictl", "inspect", c.id)
	if err != nil {
		return err
	}
	var cri struct {
		Status struct{ ID, ImageRef, State string }
	}
	if err := json.Unmarshal(raw, &cri); err != nil {
		return err
	}
	if cri.Status.ID != c.id || cri.Status.State != "CONTAINER_RUNNING" || !chain.matches(repo, c.image) || !chain.matches(repo, cri.Status.ImageRef) {
		return fmt.Errorf("running container image differs from published %s (pod %s, CRI %s)", pin, c.image, cri.Status.ImageRef)
	}
	image, err := inNode("crictl", "inspecti", cri.Status.ImageRef)
	if err != nil {
		return err
	}
	if err := chain.checkImageConfig(image); err != nil {
		return err
	}
	fmt.Printf("Verified running %s (platform %s/%s, manifest %s, config %s)\n", pin, osName, arch, chain.manifest, chain.config)
	return nil
}

func run(args []string) error {
	if len(args) == 1 && args[0] == "install" {
		checker, err := os.Executable()
		if err != nil {
			return err
		}
		return withSnapshots(os.Getenv("D8_ENGINE_PINS"), os.Getenv("D8_OS_PINS"), os.Getenv("D8_VERIFICATION"), func(engine, app string) error {
			cmd := exec.Command("bash", "scripts/test-e7.sh", "--from-snapshots")
			cmd.Env = append(os.Environ(), "D8_ENGINE_PINS="+engine, "D8_OS_PINS="+app, "D8_CHECK="+checker)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			return cmd.Run()
		})
	}
	if len(args) > 0 && args[0] == "pod" {
		return verifyPod(args[1:])
	}
	return errors.New("expected install or pod")
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

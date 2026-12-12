//go:build live && e7

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Connect to the independently running E7 workloads. Everything after owner
// setup is a call from the same operator executable delivered to OS users.
func TestDeployCommandOnE7(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	required := func(name string) string {
		t.Helper()
		value := os.Getenv(name)
		if value == "" {
			t.Fatalf("missing %s: run make test-e7 against a fresh local instance", name)
		}
		return value
	}
	identity := required("E7_IDENTITY_ADDRESS")
	api := required("E7_API_ADDRESS")
	public := required("E7_SITES_ADDRESS")
	domain := required("E7_SITE_DOMAIN")
	token := required("E7_SOURCE_TOKEN")
	person := claimOwner(t, ctx, identity)
	call := func(args ...string) map[string]any {
		t.Helper()
		cmd := exec.CommandContext(ctx, "bin/os-deploy", args...)
		cmd.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + person.token}
		if args[0] == "credential" {
			cmd.Env = append(cmd.Env, "MEMQL_REPO_TOKEN="+token)
		}
		out, err := cmd.CombinedOutput()
		if strings.Contains(string(out), token) || strings.Contains(string(out), person.token) {
			t.Fatalf("%s printed a credential", args[0])
		}
		if err != nil {
			t.Fatalf("%s: %v: %s", args[0], err, out)
		}
		var row map[string]any
		if err := json.Unmarshal(out, &row); err != nil {
			t.Fatalf("decode %s result: %v", args[0], err)
		}
		return row
	}
	text := func(row map[string]any, key string) string {
		t.Helper()
		v, _ := row[key].(string)
		if v == "" {
			t.Fatalf("missing result field %s", key)
		}
		return v
	}
	cred := text(call("credential", "--label", "source fixture"), "credentialId")
	const pkg = "e7-sample"
	call("register", "--package", pkg, "--account", "self", "--repo", "https://github.com/example/sample", "--ref", "main", "--credential", cred)
	analysis := call("analyze", "--package", pkg)
	if analysis["status"] != "awaiting_confirm" {
		t.Fatal("fresh analysis did not wait for confirmation")
	}
	run := text(analysis, "deploymentId")
	call("confirm", "--package", pkg, "--run", run)
	host := "e7-sample." + domain
	// As with a developer's hosts entry, resolve just this fixture hostname
	// to the loopback port that kubectl forwards to the cluster's sites service.
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		h, _, err := net.SplitHostPort(address)
		if err != nil || h != host {
			return nil, errors.New("unexpected fixture destination")
		}
		var dialer net.Dialer
		return dialer.DialContext(ctx, network, public)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	page := func(status int, want string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer reply.Body.Close()
		body, err := io.ReadAll(io.LimitReader(reply.Body, 1<<16))
		if err != nil || reply.StatusCode != status || (want != "" && string(body) != want) {
			t.Fatalf("GET %s: status %d, expected %d and fixture content", host, reply.StatusCode, status)
		}
	}
	page(404, "")
	site := call("publish", "--package", pkg, "--run", run, "--deployable", "web")
	if site["hostname"] != host {
		t.Fatalf("unexpected serving hostname")
	}
	page(200, "published on the local cluster")
	status := call("status", "--package", pkg, "--run", run, "--deployable", "web")
	if status["siteId"] != site["siteId"] || status["siteStatus"] != "live" || status["runStatus"] != "succeeded" {
		t.Fatal("operator status does not match the public site")
	}
}

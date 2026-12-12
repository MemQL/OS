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
	person := claimOwner(t, ctx, requiredTestEnv(t, "E7_IDENTITY_ADDRESS"))
	cmd := testOperator{
		endpoint: requiredTestEnv(t, "E7_API_ADDRESS"), bearer: person.token,
		sourceToken: requiredTestEnv(t, "E7_SOURCE_TOKEN"),
	}
	cmd.publishSample(t, ctx, "e7-sample", requiredTestEnv(t, "E7_SITE_DOMAIN"),
		requiredTestEnv(t, "E7_SITES_ADDRESS"), "published on the local cluster")
}

func requiredTestEnv(t *testing.T, name string) string {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		t.Fatalf("missing %s for the installed-instance test", name)
	}
	return value
}

type testOperator struct {
	endpoint, bearer, sourceToken string
}

func (o testOperator) call(t *testing.T, ctx context.Context, args ...string) map[string]any {
	t.Helper()
	cmd := exec.CommandContext(ctx, "bin/os-deploy", args...)
	cmd.Env = []string{"MEMQL_ENDPOINT=" + o.endpoint, "MEMQL_ACCESS_TOKEN=" + o.bearer}
	if args[0] == "credential" {
		cmd.Env = append(cmd.Env, "MEMQL_REPO_TOKEN="+o.sourceToken)
	}
	out, err := cmd.CombinedOutput()
	for _, secret := range []string{o.sourceToken, o.bearer} {
		if secret != "" && strings.Contains(string(out), secret) {
			t.Fatalf("%s printed a credential", args[0])
		}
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

type installedSite struct {
	PackageID, RunID, SiteID, Hostname, Marker string
}

func (o testOperator) publishSample(t *testing.T, ctx context.Context, pkg, domain, public, marker string) installedSite {
	t.Helper()
	text := func(row map[string]any, key string) string {
		t.Helper()
		v, _ := row[key].(string)
		if v == "" {
			t.Fatalf("missing result field %s", key)
		}
		return v
	}
	cred := text(o.call(t, ctx, "credential", "--label", "source fixture"), "credentialId")
	registered := o.call(t, ctx, "register", "--package", pkg, "--account", "self", "--repo", "https://github.com/example/sample", "--ref", "main", "--credential", cred)
	analysis := o.call(t, ctx, "analyze", "--package", pkg)
	if analysis["status"] != "awaiting_confirm" {
		t.Fatal("fresh analysis did not wait for confirmation")
	}
	run := text(analysis, "deploymentId")
	o.call(t, ctx, "confirm", "--package", pkg, "--run", run)
	host := "e7-sample." + domain
	expectSitePage(t, ctx, public, host, 404, "")
	published := o.call(t, ctx, "publish", "--package", pkg, "--run", run, "--deployable", "web")
	if published["hostname"] != host {
		t.Fatal("unexpected serving hostname")
	}
	site := installedSite{PackageID: text(registered, "packageId"), RunID: run, SiteID: text(published, "siteId"), Hostname: host, Marker: marker}
	expectSitePage(t, ctx, public, host, 200, marker)
	o.checkLive(t, ctx, site)
	return site
}

func (o testOperator) checkLive(t *testing.T, ctx context.Context, site installedSite) {
	t.Helper()
	status := o.call(t, ctx, "status", "--package", site.PackageID, "--run", site.RunID, "--deployable", "web")
	if status["siteId"] != site.SiteID || status["hostname"] != site.Hostname || status["siteStatus"] != "live" || status["runStatus"] != "succeeded" {
		t.Fatal("operator status does not match the public site")
	}
}

// Resolve just the fixture hostname to the loopback port kubectl forwards to
// one particular sites service. Keep the HTTP Host header the real hostname.
func expectSitePage(t *testing.T, ctx context.Context, public, host string, status int, want string) {
	t.Helper()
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

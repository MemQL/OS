package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MemQL/Engine/sdk/go/client"
)

func TestParseRequiresExplicitRunAndKeepsSecretsOutOfArguments(t *testing.T) {
	for _, args := range [][]string{
		{"confirm", "--package", "sample"},
		{"confirm", "--package", "sample", "--run", "r", "--hostname", "sample.example.test"},
		{"publish", "--package", "sample", "--deployable", "web"},
		{"credential", "--label", "repo", "--token", "sentinel"},
		{"store", "--site", "demo", "--domain", "shop.myshopify.com", "sentinel"},
		{"register", "--package", "sample", "--repo", "https://github.com/test/sample", "--account", "a", "--account", "b"},
		{"status", "--package", "sample", "--deployable", "web"},
	} {
		if _, err := parseCommand(args); err == nil || strings.Contains(err.Error(), "sentinel") {
			t.Errorf("expected safe usage error")
		}
	}
	if _, err := parseCommand([]string{"publish", "--package", "sample", "--run", "r", "--deployable", "web"}); err != nil {
		t.Fatal(err)
	}
}

func TestDialCredentialsRequireTLSOutsideLoopback(t *testing.T) {
	for _, endpoint := range []string{"https://api.example.test", "grpcs://api.example.test:443", "127.0.0.1:5050", "[::1]:50051", "grpc://localhost:50051"} {
		if err := checkEndpoint(endpoint); err != nil {
			t.Errorf("%s: %v", endpoint, err)
		}
	}
	for _, endpoint := range []string{"api.example.test:5050", "http://api.example.test", "https://token@host.test", "https://host.test/secret", "https://host.test?token=secret", "unix:///socket", ""} {
		if err := checkEndpoint(endpoint); err == nil {
			t.Errorf("accepted %q", endpoint)
		}
	}
}

func TestRemoteFailuresOnlyPrintVerifiedReference(t *testing.T) {
	const ref = "ERR-0123456789abcdef0123456789abcdef"
	for _, e := range []error{errors.New("private request"), &client.QueryError{Reference: "private request", Code: "private request", Message: "private request"}, &client.QueryError{Reference: ref, Message: "private request", Code: "PermissionDenied"}} {
		public := publicCallError(e).Error()
		if strings.Contains(public, "private request") {
			t.Fatalf("private output")
		}
		q, ok := e.(*client.QueryError)
		if strings.Contains(public, ref) != (ok && q.Reference == ref) {
			t.Fatalf("incorrect reference handling: %s", public)
		}
	}
}

func TestDomainAndSettingsCommandsParse(t *testing.T) {
	for _, args := range [][]string{
		{"domain-add", "--site", "s1"},
		{"domain-add", "--hostname", "www.example.com"},
		{"domain"},
		{"domain-remove"},
		{"domains"},
		{"settings", "--site", "s1"},
		{"sandbox-settings", "--file", "settings.json"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	for _, args := range [][]string{
		{"domain-add", "--site", "s1", "--hostname", "www.example.com"},
		{"domains", "--site", "s1"},
		{"domain", "--id", "d1"},
		{"domain-remove", "--id", "d1"},
		{"settings", "--site", "s1", "--file", "settings.json"},
		{"sandbox-settings", "--site", "s1", "--file", "settings.json"},
	} {
		if _, err := parseCommand(args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestSettingsFileIsOneObjectOfStrings(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	got, err := readSettings(write("ok.json", `{"greeting": "hello", "empty": ""}`))
	if err != nil || len(got) != 2 || got["greeting"] != "hello" {
		t.Fatalf("got %v, %v", got, err)
	}
	for name, body := range map[string]string{"list.json": `["a"]`, "number.json": `{"a": 1}`, "nested.json": `{"a": {"b": "c"}}`, "bad.json": `{`, "two.json": `{"a": "b"} {"c": "d"}`} {
		if _, err := readSettings(write(name, body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := readSettings(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("a missing file was accepted")
	}
}

func TestShopperFormsCommandParses(t *testing.T) {
	for _, args := range [][]string{
		{"shopper-forms", "--site", "s", "--state", "maybe"},
		{"shopper-forms", "--site", "s"},
		{"shopper-forms", "--state", "on"},
		{"shopper-forms", "--site", "s", "--state", "ON"},
	} {
		if _, err := parseCommand(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	for _, state := range []string{"on", "off"} {
		c, err := parseCommand([]string{"shopper-forms", "--site", "s", "--state", state})
		if err != nil || c.values["state"] != state {
			t.Errorf("%s: %v %v", state, c, err)
		}
	}
}

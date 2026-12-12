package main

import (
	"errors"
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

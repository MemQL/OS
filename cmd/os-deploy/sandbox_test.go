package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestOperatorPrivateOperations(t *testing.T) {
	for _, tc := range []struct{ line, op string }{
		{"list", "query packagesTrackingRepos"},
		{"sandbox --site s", "builtin sitePreviewOpen"},
		{"track --package p --auto on", "builtin packageSetAutoDeploy"},
		{"track --package p --auto off", "builtin packageSetAutoDeploy"},
		{"sandbox-store --site s --domain demo.myshopify.com", "query siteById"},
		{"email-connection --endpoint https://x.communication.azure.com", "builtin emailSetConnection"},
		{"wholesale-applications --site s --store st", "query siteById"},
		{"wholesale-application --id a", "query applicationById"},
	} {
		t.Run(tc.line, func(t *testing.T) {
			c, err := parseCommand(strings.Fields(tc.line))
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			r, err := c.perform(t.Context(), func(_ context.Context, op string, a map[string]any) ([]map[string]any, error) {
				n++
				if n == 1 && op != tc.op {
					t.Fatal(op)
				}
				switch op {
				case "query packagesTrackingRepos":
					return []map[string]any{{"id": "p", "name": "project", "credentialId": "private-value"}}, nil
				case "builtin sitePreviewOpen":
					return []map[string]any{{"siteId": "s", "hostname": "test--docs.example.test", "url": "https://test--docs.example.test/", "ticket": "private-value"}}, nil
				case "builtin packageSetAutoDeploy":
					if a["autoDeploy"] != strings.HasSuffix(tc.line, "on") {
						t.Fatal("wrong switch")
					}
					return []map[string]any{a}, nil
				case "query packageById":
					return []map[string]any{{"id": "p", "autoDeploy": strings.HasSuffix(tc.line, "on")}}, nil
				case "query siteById":
					if c.name == "wholesale-applications" {
						return []map[string]any{{"id": "v1:deployables:site:s", "binding": map[string]any{"storeId": "st"}}}, nil
					}
				case "query applicationsForStore", "query applicationById":
					return []map[string]any{{"id": "v1:wholesale:application:a", "storeId": "st", "companyName": "Example Co",
						"details": map[string]any{"segment": "A"}, "sealedDetails": map[string]any{"taxId": "private-value"},
						"sealedFingerprints": map[string]any{"taxId": "...alue"}}}, nil
				case "builtin emailSetConnection":
					if a["endpoint"] != "https://x.communication.azure.com" || a["accessKey"] != "private-value" {
						t.Fatal("wrong connection")
					}
					return []map[string]any{{"reason": "ok", "endpoint": "https://x.communication.azure.com", "fingerprint": "...alue", "accessKey": "private-value"}}, nil
				}
				return nil, nil
			}, "private-value")
			if n == 0 || (err != nil && c.name != "sandbox-store") || strings.Contains(fmt.Sprint(r, err), "private-value") {
				t.Fatalf("unexpected operation result: %v", err)
			}
		})
	}
}

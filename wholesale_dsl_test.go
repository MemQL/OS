package main

// wholesale_dsl_test.go -- the access contract of the wholesale app: only its
// own builtins write its rows, the form's construct is an ordinary actor
// builtin any caller reaches, and setting a store up requires the manage part.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWholesaleContracts(t *testing.T) {
	for _, concept := range []string{"concept application", "concept wholesaleSettings"} {
		annotations, fields := appDecl(t, "wholesale", "concepts", concept)
		slices.Sort(annotations)
		if want := []string{"@belongsTo(account, stated)", `@rowAuthz(owner="ownerUserId", clusterOwner, account="accountId")`, "@serverWritten"}; !slices.Equal(annotations, want) {
			t.Errorf("%s is annotated %v, want %v", concept, annotations, want)
		}
		for _, field := range fields {
			if strings.HasPrefix(field, "addedBy ") {
				t.Errorf("%s declares %q", concept, field)
			}
		}
	}

	for _, mutation := range []string{"mutation application createApplicationRow", "mutation wholesaleSettings setWholesaleSettingsRow"} {
		annotations, _ := appDecl(t, "wholesale", "mutations", mutation)
		slices.Sort(annotations)
		if want := []string{"@actor", "@serverOnly"}; !slices.Equal(annotations, want) {
			t.Errorf("%s is annotated %v, want %v", mutation, annotations, want)
		}
	}

	annotations, args := appDecl(t, "wholesale", "builtins", "builtin wholesaleSubmitApplication")
	slices.Sort(annotations)
	if want := []string{`@args(profile="object")`, `@executor("integration.wholesale.submitApplication")`}; !slices.Equal(annotations, want) {
		t.Errorf("wholesaleSubmitApplication is annotated %v, want %v: no @serverOnly, no capability and no @sdk", annotations, want)
	}
	if want := []string{"storeId string!", "siteId string", "submissionId string", "accountId string",
		"companyName string!", "applicantName string!", "applicantEmail string!"}; !slices.Equal(args, want) {
		t.Errorf("wholesaleSubmitApplication takes %v, want %v", args, want)
	}

	annotations, args = appDecl(t, "wholesale", "builtins", "builtin wholesaleSetSettings")
	slices.Sort(annotations)
	if want := []string{`@args(profile="object")`, `@executor("integration.wholesale.setWholesaleSettings")`,
		`@requiresCapability("execute", "app:wholesale/manage")`}; !slices.Equal(annotations, want) {
		t.Errorf("wholesaleSetSettings is annotated %v, want %v", annotations, want)
	}
	if want := []string{"storeId string!", "siteId string!", "applicationsOpen bool!"}; !slices.Equal(args, want) {
		t.Errorf("wholesaleSetSettings takes %v, want %v", args, want)
	}

	files, err := filepath.Glob("wholesale/*.memql")
	if err != nil || len(files) == 0 {
		t.Fatalf("the wholesale app's DSL: %v %v", files, err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "@version") {
			t.Errorf("%s carries @version", file)
		}
	}
}

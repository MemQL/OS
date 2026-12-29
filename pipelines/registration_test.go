package pipelines

import (
	"maps"
	"testing"
)

func TestRegistrationRetryMatchesTheCallerAndTheFullSource(t *testing.T) {
	args := map[string]any{
		"packageId": "sample", "accountId": "self", "credentialId": "repo-token",
		"repoUrl": "https://github.com/example/sample", "repoRef": "main",
	}
	source, err := readRegistrationSource(args, "packageId")
	if err != nil {
		t.Fatal(err)
	}
	row := map[string]any{
		"id": packageConcept + ":sample", "accountId": accountConcept + ":self", "credentialId": credentialConcept + ":repo-token",
		"repoUrl": "https://github.com/example/Sample.git", "repoRef": "main", "status": "active", "sourceKind": "repo", "ownerUserId": "owner",
	}
	if !source.matches(row, "owner") {
		t.Fatal("the original registration must match its retry")
	}
	nobodys := maps.Clone(row)
	nobodys["ownerUserId"] = ""
	if !source.matches(nobodys, "") || source.matches(nobodys, "owner") || source.matches(row, "") {
		t.Fatal("a source that nobody added is nobody's, and no other is")
	}
	for field, changed := range map[string]string{
		"id": "other", "accountId": "other", "credentialId": "", "repoUrl": "https://github.com/example/other", "repoRef": "next",
		"status": "archived", "sourceKind": "other", "ownerUserId": "another",
	} {
		t.Run(field, func(t *testing.T) {
			other := maps.Clone(row)
			other[field] = changed
			if source.matches(other, "owner") {
				t.Fatalf("mismatched %s accepted", field)
			}
		})
	}
}

func TestRegistrationRejectsMisqualifiedIDs(t *testing.T) {
	for _, field := range []string{"packageId", "accountId", "credentialId"} {
		args := map[string]any{"packageId": "sample", "accountId": "self", "repoUrl": "https://github.com/example/sample"}
		args[field] = "v1:other:concept:sample"
		if _, err := readRegistrationSource(args, "packageId"); err == nil {
			t.Fatalf("accepted misqualified %s", field)
		}
	}
}

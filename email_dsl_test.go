package main

// email_dsl_test.go -- the access contract of a send receipt: only the
// server writes one, only server code reads one, and a row carries no part
// of the message in the clear.

import (
	"slices"
	"strings"
	"testing"
)

func TestEmailReceiptContract(t *testing.T) {
	annotations, fields := appDecl(t, "email", "concepts", "concept sendOperation")
	slices.Sort(annotations)
	if want := []string{`@belongsTo(account, shared, stated, stays="transit")`, "@rowAuthz(clusterOwner)", "@serverWritten"}; !slices.Equal(annotations, want) {
		t.Errorf("sendOperation is annotated %v, want %v", annotations, want)
	}
	if want := []string{"accountId string!", "providerMessageId string", "status string!", "nextPollAt datetime!", "encryptedValue string!"}; !slices.Equal(fields, want) {
		t.Errorf("sendOperation has the fields %v, want exactly %v", fields, want)
	}

	annotations, body := appDecl(t, "email", "mutations", "mutation sendOperation storeEmailSendOperation")
	if want := []string{"@serverOnly"}; !slices.Equal(annotations, want) {
		t.Errorf("storeEmailSendOperation is annotated %v, want %v", annotations, want)
	}
	const write = "args { id string! accountId string! providerMessageId string status string! nextPollAt datetime! encryptedValue string! versionTime datetime! } " +
		"insert { accept { id, accountId, providerMessageId, status, nextPollAt, encryptedValue } stamp { createdAt: args.versionTime } }"
	if got := strings.Join(body, " "); got != write {
		t.Errorf("storeEmailSendOperation is %q, want %q", got, write)
	}

	for _, query := range []string{"query sendOperation emailSendOperationById", "query sendOperation emailPendingSendOperations"} {
		annotations, _ := appDecl(t, "email", "queries", query)
		slices.Sort(annotations)
		if want := []string{"@actor", "@cache(0)", "@serverOnly"}; !slices.Equal(annotations, want) {
			t.Errorf("%s is annotated %v, want %v", query, annotations, want)
		}
	}

	_, projection := appDecl(t, "email", "shapes", "shape sendOperation emailSendOperationStored")
	if want := strings.Fields("row.id row.createdAt accountId status nextPollAt encryptedValue"); !slices.Equal(projection, want) {
		t.Errorf("emailSendOperationStored projects %v, want %v", projection, want)
	}
}

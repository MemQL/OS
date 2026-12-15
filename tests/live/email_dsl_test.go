package live

// email_dsl_test.go -- the access contract of a send receipt: only the
// server writes one, only server code runs its queries, and a row carries no
// part of the message in the clear. Only the schedule settles one, and only the
// owner connects the instance.

import (
	"os"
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

// TestEmailOperationSweepContract: the schedule settles the receipts every
// minute, on the workbench, one pass at a time on the node holding the lease.
// After the lease moves, an old pass may run beside the new one, and the
// receipt locks make that safe. Its builtin is no SDK call and requires no
// capability: the handler is the gate, and refuses every caller but the
// schedule.
func TestEmailOperationSweepContract(t *testing.T) {
	annotations, body := appDecl(t, "email", "builtins", "builtin emailOperationSweep")
	if want := []string{`@executor("integration.email.operationSweep")`}; !slices.Equal(annotations, want) || len(body) != 0 {
		t.Errorf("emailOperationSweep is annotated %v with the arguments %v, want %v and none", annotations, body, want)
	}
	annotations, body = appDecl(t, "email", "automations", "automation sweepEmailOperations")
	if want := []string{`@trigger(schedule="0 * * * * *", node="workbench", lease="email-operations")`, "@mode(single)"}; !slices.Equal(annotations, want) {
		t.Errorf("sweepEmailOperations is annotated %v, want %v", annotations, want)
	}
	if want := []string{"sweep := builtin emailOperationSweep()"}; !slices.Equal(body, want) {
		t.Errorf("sweepEmailOperations runs %v, want %v", body, want)
	}
}

// TestEmailConnectionContract: the owner connects the instance through an SDK
// builtin that requires execute on app:email/connection, with the access key
// a secret argument, and the owner's role alone holds that part: the
// connection is two instance secrets, which the cluster owner alone may read
// or write.
func TestEmailConnectionContract(t *testing.T) {
	annotations, body := appDecl(t, "email", "builtins", "builtin emailSetConnection")
	slices.Sort(annotations)
	if want := []string{`@executor("integration.email.setConnection")`, `@requiresCapability("execute", "app:email/connection")`, "@sdk"}; !slices.Equal(annotations, want) {
		t.Errorf("emailSetConnection is annotated %v, want %v", annotations, want)
	}
	if want := []string{"endpoint string!", "accessKey string! @secret"}; !slices.Equal(body, want) {
		t.Errorf("emailSetConnection takes %v, want %v", body, want)
	}

	raw, err := os.ReadFile("email/seeds.memql")
	if err != nil {
		t.Fatal(err)
	}
	const want = `seed capability cap-owner-execute-app-email-connection { roleSlug: "owner" verb: "execute" resourceType: "app:email/connection" predefined: true }`
	held := false
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line == want {
			held = true
		} else if strings.Contains(line, `"app:email/connection"`) && !strings.HasPrefix(line, "//") && !strings.HasPrefix(line, "@description(") {
			t.Errorf("another row names the connection's part: %s", line)
		}
	}
	if !held {
		t.Errorf("email/seeds.memql lacks %s", want)
	}
}

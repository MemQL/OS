//go:build live

package live

// erased_person_live_test.go -- what an instance has of somebody before they are erased, one row in
// each app that keeps something personal, and every place that names them.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// seeded is what somebody has: the places that have to be empty after they are erased, those where
// their id stays, and their file.
type seeded struct {
	goes, stays []string
	file        string
}

// seedsOf gives somebody one row in every app that has something personal, and a file. Their address
// is written in other letters than their own row has it.
func seedsOf(t *testing.T, ctx context.Context, db *sql.DB, id, files string) (is seeded) {
	t.Helper()
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"pipelines/hosted_queue.sql", "pipelines/hosted_notifications.sql"} {
		schema, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(schema))
	}
	whole, address := "v1:identity:user:"+id, strings.ToUpper(id[:1])+id[1:]+"@Example.test"
	const self = "v1:accounts:account:self"
	at := time.Now().Add(-time.Hour)
	stores := func(concept, name string, fields fm) {
		t.Helper()
		at = at.Add(time.Second)
		payload, _ := json.Marshal(fields)
		exec(`INSERT INTO "MemoryNodes" (id, "createdAt", "createdBy", concept, type, schema, payload, provenance)
			SELECT $1::text || ':' || $2::text, $3, $4, $1, type, schema, $5::jsonb, provenance FROM "MemoryNodes" WHERE concept = 'v1:identity:user' LIMIT 1`, concept, name, at, whole, string(payload))
	}
	now := at.UTC().Format(time.RFC3339)
	// What is theirs alone.
	stores("v1:pipelines:sourceCredential", "hers", fm{"ownerUserId": whole, "host": "github.com", "label": address, "encryptedValue": "sealed", "fingerprint": "...abcd", "status": "active"})
	stores("v1:work:workGoal", "hers", fm{"statement": "Write to " + address, "origin": "user", "requestedVia": "assistant", "client": "Example", "surface": "chat", "status": "active", "startedAt": now, "ownerUserId": id, "accountId": self})
	stores("v1:work:workRun", "hers", fm{"goalId": "hers", "driver": "assistant", "place": "cluster", "status": "running", "startedAt": now, "heartbeatAt": now, "ownerUserId": whole, "accountId": self})
	stores("v1:work:workStep", "hers", fm{"runId": "hers", "seq": 1, "app": "campaigns", "task": "x", "status": "done", "startedAt": now, "ownerUserId": whole, "accountId": self})
	stores("v1:common:attachment", "hers", fm{"fileName": address + ".png", "blobUrl": "spaces/hers.png", "mimeType": "image/png", "status": "ready", "uploadedBy": whole, "accountId": self})
	is.file = filepath.Join(files, "spaces", "hers.png")
	if err := os.MkdirAll(filepath.Dir(is.file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(is.file, []byte("a picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	for table, fields := range map[string]string{
		"hosted_pipeline_subscriptions": `(account_id, package_id, owner_id, mode) VALUES ('self', 'p', $1, 'off')`,
		"hosted_pipeline_notices": `(version, account_id, package_id, owner_id, generation, attempt, revision, state, steps, completed, email_state, discord_state)
			VALUES (1, 'self', 'p', $1, 1, 1, repeat('a', 40), 'succeeded', 1, 1, 'off', 'off')`,
	} {
		exec("INSERT INTO public."+table+" "+fields, whole)
	}
	// A setting that had their address earlier.
	for _, email := range []string{address, "orders@example.test"} {
		stores("v1:wholesale:wholesaleTeam", "shop", fm{"ownerUserId": "v1:identity:user:owner", "storeId": "shop", "accountId": self, "email": email})
	}
	// The work of the organization, which they did.
	stores("v1:campaigns:audience", "hers", fm{"ownerUserId": whole, "accountId": self, "name": "Readers", "status": "active", "confirmation": "none"})
	stores("v1:campaigns:journey", "hers", fm{"ownerUserId": whole, "accountId": self, "name": "Paused", "status": "paused", "trigger": fm{"kind": "joined", "audienceId": "hers"}, "steps": []any{}, "revision": "1"})
	stores("v1:deployables:site", "hers", fm{"ownerUserId": whole, "accountId": self, "hostname": id + "-site.example.test", "kind": "static", "bundleRef": "blob://sites/hers/first/", "status": "live"})
	stores("v1:deployables:packageDeployment", "hers", fm{"ownerUserId": whole, "requestedBy": id, "accountId": self, "packageId": "none", "status": "succeeded"})
	stores("v1:wholesale:applicationDecision", "hers", fm{"ownerUserId": "v1:identity:user:owner", "accountId": self, "applicationId": "a", "storeId": "shop", "siteId": "s", "transition": "approve", "decidedBy": whole})

	is.goes = []string{"v1:pipelines:sourceCredential ownerUserId", "v1:pipelines:sourceCredential label", "v1:work:workGoal ownerUserId", "v1:work:workGoal statement", "v1:work:workRun ownerUserId",
		"v1:work:workStep ownerUserId", "v1:common:attachment uploadedBy", "v1:common:attachment fileName", "hosted_pipeline_subscriptions owner_id", "hosted_pipeline_notices owner_id",
		"v1:wholesale:wholesaleTeam email", "v1:campaigns:senderIdentity address", "fleet_machine payload"}
	is.stays = []string{"v1:campaigns:audience ownerUserId", "v1:campaigns:journey ownerUserId", "v1:deployables:site ownerUserId", "v1:deployables:packageDeployment requestedBy", "v1:wholesale:applicationDecision decidedBy"}
	return is
}

// mayStay says why somebody's id is in a place after they were erased, and nothing where it may not
// be. An address never may.
func mayStay(place string) string {
	of, field, _ := strings.Cut(place, " ")
	switch {
	case strings.HasSuffix(place, "(address)"):
		return ""
	case of == "v1:identity:user" && field == "id":
		return "their own row, with the name"
	case of == "v1:identity:auditEvent":
		return "the log: who did what"
	case field == "createdBy":
		return "who wrote a row"
	case of == "v1:identity:groupMembership":
		return "that they were in the organization once"
	case slices.Contains([]string{"ownerUserId", "requestedBy", "decidedBy"}, field) && !strings.HasPrefix(of, "v1:work:") && of != "v1:pipelines:sourceCredential":
		return "whose work it was, for the organization"
	}
	return ""
}

// whereNamed is every place of the database that has this id, by itself or in its whole form, or this
// address, whatever the letters: "kind field" for a record, and "table column" for another table. One
// with the address says so.
func whereNamed(t *testing.T, ctx context.Context, db *sql.DB, id, address string) []string {
	t.Helper()
	list := func(query string, args ...any) (all []string) {
		t.Helper()
		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var one string
			if err := rows.Scan(&one); err != nil {
				t.Fatal(err)
			}
			all = append(all, one)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return all
	}
	itself := regexp.MustCompile(`(?i)(^|[^a-z0-9-])` + regexp.QuoteMeta(id) + `($|[^a-z0-9@-])`)
	places := map[string]bool{}
	// The parts of a table in time are read with the table.
	for _, table := range list(`SELECT format('%I.%I', schemaname, tablename) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema') AND schemaname NOT LIKE '\_timescaledb%' ORDER BY 1`) {
		for _, text := range list(`SELECT to_jsonb(x)::text FROM `+table+` x WHERE position(lower($1) IN lower(x::text)) > 0`, id) {
			var row map[string]any
			if err := json.Unmarshal([]byte(text), &row); err != nil {
				t.Fatal(err)
			}
			of := strings.TrimPrefix(table, "public.")
			if concept, _ := row["concept"].(string); concept != "" {
				of = concept
				if payload, has := row["payload"].(map[string]any); has {
					delete(row, "payload")
					maps.Copy(row, payload)
				}
			}
			for field, value := range row {
				words, is := value.(string)
				if !is {
					words = fmt.Sprint(value)
				}
				if strings.Contains(strings.ToLower(words), address) {
					places[of+" "+field+" (address)"], places[of+" "+field] = true, true
				}
				if itself.MatchString(words) {
					places[of+" "+field] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(places))
}

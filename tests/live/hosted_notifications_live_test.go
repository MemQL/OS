//go:build live

package live

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/pipelines"
)

func installHostedNotifications(t *testing.T, db *sql.DB) {
	t.Helper()
	schema, err := os.ReadFile("pipelines/hosted_notifications.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = db.Exec(string(schema)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHostedNotificationsLive(t *testing.T) {
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "hosted pipeline notices"))
	ctx := context.Background()
	q := hostedTestQueue(t)
	installHostedNotifications(t, q.DB)
	target := pipelines.HostedTarget{Account: "v1:accounts:account:self", Package: "v1:deployables:package:sample", Owner: "v1:identity:user:author", Revision: strings.Repeat("c", 40), Image: "local.example/worker@sha256:" + strings.Repeat("b", 64), Steps: 2, Archive: "sha256:" + strings.Repeat("a", 64)}
	start := func(id string) pipelines.HostedStatus {
		target.Deployment = "v1:deployables:packageDeployment:" + id
		queued, err := q.Request(ctx, target, pipelines.HostedStatus{}, "runPipeline")
		if err != nil {
			t.Fatal(err)
		}
		running, err := q.Claim(ctx, target, queued)
		if err != nil {
			t.Fatal(err)
		}
		return running
	}
	count := func(want int) {
		t.Helper()
		var n int
		if err := q.DB.QueryRow("SELECT count(*) FROM public.hosted_pipeline_notices").Scan(&n); err != nil || n != want {
			t.Fatalf("got %d notices, expected %d (%v)", n, want, err)
		}
	}
	running := start("disabled")
	if _, err := q.Report(ctx, target, running, "failed", 0); err != nil {
		t.Fatal(err)
	}
	count(0)
	if _, err := q.DB.Exec("INSERT INTO public.hosted_pipeline_subscriptions(account_id,package_id,owner_id,mode) VALUES ($1,$2,$3,'issues'),($1,$2,$4,'all')", target.Account, target.Package, target.Owner, target.Owner+"2"); err != nil {
		t.Fatal(err)
	}
	running = start("success")
	if _, err := q.Report(ctx, target, running, "succeeded", 2); err != nil {
		t.Fatal(err)
	}
	count(0)
	running = start("issue")
	count(0)
	blocked, err := q.Report(ctx, target, running, "cleanup", 1)
	if err != nil {
		t.Fatal(err)
	}
	count(1)
	if _, err = q.Report(ctx, target, blocked, "failed", 1); err != nil {
		t.Fatal(err)
	}
	count(2)
	if _, err = q.Report(ctx, target, blocked, "failed", 1); err == nil {
		t.Fatal("stale report")
	}
	count(2)
	var matches int
	if err = q.DB.QueryRow("SELECT count(*) FROM public.hosted_pipeline_notices WHERE owner_id=$1 AND seen_at IS NULL AND email_state='off' AND discord_state='off'", target.Owner).Scan(&matches); err != nil || matches != 2 {
		t.Fatal("scope or external consent")
	}
}

func hostedInboxReview(t *testing.T, ctx context.Context, sources *pipelines.Sources, q pipelines.HostedQueue, page func() map[string]any, change func(string, string, string)) {
	installHostedNotifications(t, q.DB)
	t.Setenv("MEMQL_HOSTED_PIPELINE_NOTIFICATIONS", "on")
	t.Setenv("MEMQL_HOSTED_PIPELINE_DELIVERY", "")
	t.Setenv("MEMQL_HOSTED_PIPELINE_IMAGE", "local.example/worker@sha256:"+strings.Repeat("2", 64))
	offers := func(op string) bool { return strings.Contains(fmt.Sprint(page()["records"]), op) }
	if !offers("notifyAll") || offers("notifyEmail") || offers("notifyRead") {
		t.Fatal("notifications default")
	}
	change("tracking", "", "notifyAll")
	if offers("rerunPipeline") {
		change("tracking", "", "rerunPipeline")
	} else {
		change("tracking", "", "runPipeline")
	}
	change("tracking", "", "cancelPipeline")
	if !offers("notifyRead") || !strings.Contains(fmt.Sprint(page()["facts"]), "Unread") {
		t.Fatal("missing inbox item")
	}
	change("tracking", "", "notifyRead")
	if offers("notifyRead") || strings.Contains(fmt.Sprint(page()["facts"]), "Unread") {
		t.Fatal("read receipt")
	}
	// No real provider. Substitute before selecting a channel and remove
	// private configuration before restoring the previous transport.
	fake := &inboxTransport{previous: http.DefaultTransport}
	http.DefaultTransport = fake
	t.Cleanup(func() { http.DefaultTransport = fake.previous })
	var account, pkg, owner string
	if err := q.DB.QueryRow("SELECT account_id,package_id,owner_id FROM public.hosted_pipeline_notices").Scan(&account, &pkg, &owner); err != nil {
		t.Fatal(err)
	}
	scope := map[string]string{"Account": account, "Package": pkg, "Owner": owner}
	route := "https://discord.com/api/webhooks/123456789012345678/" + strings.Repeat("x", 64)
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(route)))
	for env, value := range map[string]string{"MEMQL_HOSTED_PIPELINE_CHANNELS_FILE": key, "MEMQL_HOSTED_PIPELINE_ROUTES_FILE": route} {
		data, _ := json.Marshal([]map[string]any{{"Scope": scope, "Discord": value}})
		path := filepath.Join(t.TempDir(), "config")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(env, path)
	}
	t.Setenv("MEMQL_HOSTED_PIPELINE_DELIVERY", "on")
	if !offers("notifyDiscord") || offers("notifyEmail") || strings.Contains(fmt.Sprint(page()), key) || strings.Contains(fmt.Sprint(page()), "discord.com") {
		t.Fatal("unapproved or exposed route")
	}
	change("tracking", "", "notifyDiscord")
	change("tracking", "", "rerunPipeline")
	change("tracking", "", "cancelPipeline")
	// Somebody who is not there, whose notice is newer.
	nobody := "v1:identity:user:nobody"
	if _, err := q.DB.Exec(`INSERT INTO public.hosted_pipeline_notices
		(version,account_id,package_id,owner_id,generation,attempt,revision,state,steps,completed,email_state,discord_state)
		SELECT max(version)+1000,$1,$2,$3,1,1,repeat('c',40),'failed',1,0,'off','pending' FROM public.hosted_pipeline_notices`, account, pkg, nobody); err != nil {
		t.Fatal(err)
	}
	last := func(owner string) (state string) {
		t.Helper()
		if err := q.DB.QueryRow("SELECT discord_state FROM public.hosted_pipeline_notices WHERE owner_id=$1 ORDER BY version DESC LIMIT 1", owner).Scan(&state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	// A grant that gives the owner nothing new, so that there is one to read.
	if _, err := q.DB.Exec(`INSERT INTO "MemoryNodes" (id,"createdAt","createdBy",concept,type,schema,provenance,payload)
		VALUES ('v1:rbac:grant:sample',now(),'test-fixture','v1:rbac:grant','object','{}','{"kind":"system","name":"test-fixture"}',
		jsonb_build_object('subjectKind','user','subjectId',$1::text,'verb','read','resourceType','app:pipelines','effect','allow','active',true))`, owner); err != nil {
		t.Fatal(err)
	}
	// What cannot be read at the moment is asked again by the next pass. It keeps no other
	// notice waiting.
	reads := []string{"v1:identity:user", "v1:accounts:account", "v1:deployables:package"}
	if !auth.PlacesDecide() { // where they do, nobody has anything by a grant
		reads = append(reads, "v1:rbac:grant")
	}
	for _, unread := range reads {
		back := unreadable(t, q.DB, unread)
		got, err := sources.DeliverNotifications(ctx, 10)
		back()
		if got != 0 || err == nil || fake.count.Load() != 0 || last(owner) != "pending" {
			t.Errorf("without %s: %d were sent (%v), and the notice is %s", unread, got, err, last(owner))
		}
	}
	if last(nobody) != "skipped" {
		t.Errorf("the notice of somebody who is not there is %s", last(nobody))
	}
	for _, want := range []int{1, 0} {
		if got, err := sources.DeliverNotifications(ctx, 10); err != nil || got != want || fake.count.Load() != 1 {
			t.Fatal("owner notification delivery", got, err)
		}
	}
	change("tracking", "", "rerunPipeline")
	change("tracking", "", "cancelPipeline")
	change("tracking", "", "notifyStopDiscord")
	if got, err := sources.DeliverNotifications(ctx, 10); err != nil || got != 0 || fake.count.Load() != 1 {
		t.Fatal("delivered after opting out")
	}
	// A source that is theirs no more is a plain no, and the notice is not tried again.
	change("tracking", "", "notifyDiscord")
	change("tracking", "", "rerunPipeline")
	change("tracking", "", "cancelPipeline")
	belongsTo := func(owner string) {
		t.Helper()
		if _, err := q.DB.Exec(`UPDATE "MemoryNodes" SET payload = payload || jsonb_build_object('ownerUserId', $1::text) WHERE id = $2`, owner, pkg); err != nil {
			t.Fatal(err)
		}
	}
	belongsTo(nobody)
	got, err := sources.DeliverNotifications(ctx, 10)
	belongsTo(owner)
	if got != 0 || err != nil || last(owner) != "skipped" {
		t.Errorf("a source that is somebody else's: %d were sent (%v), and the notice is %s", got, err, last(owner))
	}
	if got, err := sources.DeliverNotifications(ctx, 10); err != nil || got != 0 || fake.count.Load() != 1 {
		t.Fatal("a skipped notice was sent", got, err)
	}
	// One that waited for more than a week is skipped, and a younger one goes out.
	for wait, want := range map[string]int{"8 days": 0, "6 days": 1} {
		before := fake.count.Load()
		change("tracking", "", "rerunPipeline")
		change("tracking", "", "cancelPipeline")
		if _, err := q.DB.Exec("UPDATE public.hosted_pipeline_notices SET occurred_at=now()-$1::interval WHERE discord_state='pending'", wait); err != nil {
			t.Fatal(err)
		}
		if got, err := sources.DeliverNotifications(ctx, 10); err != nil || got != want || fake.count.Load() != before+int32(want) {
			t.Errorf("after %s: %d were sent (%v), and the notice is %s", wait, got, err, last(owner))
		}
	}
	change("tracking", "", "notifyIssues")
	change("tracking", "", "notifyOff")
	if !offers("notifyAll") || offers("notifyOff") {
		t.Fatal("could not unsubscribe")
	}
}

// unreadable makes every read of one kind of record fail, until back is called. The
// condition is dear, so the database asks it last, of the rows that a read is about.
func unreadable(t *testing.T, db *sql.DB, concept string) (back func()) {
	t.Helper()
	change := func(statements string) {
		t.Helper()
		if _, err := db.Exec(statements); err != nil {
			t.Fatal(err)
		}
	}
	change(fmt.Sprintf(`BEGIN;
		CREATE FUNCTION readable(concept text) RETURNS boolean LANGUAGE plpgsql COST 1000000 AS $$ BEGIN
			IF concept = '%s' THEN RAISE EXCEPTION 'this kind cannot be read'; END IF;
			RETURN true; END $$;
		ALTER TABLE "MemoryNodes" RENAME TO "MemoryNodes_away";
		CREATE VIEW "MemoryNodes" AS SELECT * FROM "MemoryNodes_away" WHERE readable(concept);
		COMMIT`, concept))
	back = sync.OnceFunc(func() {
		change(`BEGIN;
			DROP VIEW "MemoryNodes";
			ALTER TABLE "MemoryNodes_away" RENAME TO "MemoryNodes";
			DROP FUNCTION readable(text);
			COMMIT`)
	})
	t.Cleanup(back)
	return back
}

type inboxTransport struct {
	previous http.RoundTripper
	count    atomic.Int32
}

func (f *inboxTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "discord.com" {
		return f.previous.RoundTrip(r)
	}
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if !strings.Contains(string(body), "Cancelled") || strings.Contains(string(body), "v1:") {
		return fakeAnswer(r, 400, ""), nil
	}
	f.count.Add(1)
	return fakeAnswer(r, 204, ""), nil
}

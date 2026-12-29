//go:build live

package live

// ticks_pages_live_test.go -- what can be done on a website's page only after something else was
// done there, on an instance where places decide: a pipeline and its notices, an analysis that is
// out of date, and the way of an application for wholesale. Whoever has the permission alone goes
// all the way, and so does a Manager. Before each step somebody with every other permission is
// refused it. What can be done at once stands in ticks_table_live_test.go. The commands of os-deploy
// that change a website for whoever has the permission are here too.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables"
	"github.com/MemQL/OS/internal/deploycmd"
)

func TestATickIsEnoughForEachStepLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	w := newTicking(t, ctx)
	theTeams := everyTick(t, enough)
	manager, other := w.becomesManager(t), w.comesIn(t)
	members := map[string]*livePerson{}
	for _, name := range []string{"pipelines/connect", "deployables/build + pipelines/connect", "wholesale/decide", "wholesale/set-up", "deployables/publish", "deployables/domains", "deployables/store"} {
		members[name] = w.withTicks(t, strings.Split(name, " + ")...)
	}
	w.managers = []*livePerson{manager}
	w.furnishesTicks(t, []*livePerson{w.owner, manager, other, members["pipelines/connect"], members["deployables/build + pipelines/connect"]}, 3)

	done := map[string]bool{}
	// step makes one change as somebody, after somebody without this permission was refused it.
	step := func(p *livePerson, page fm, operation string, more fm) {
		t.Helper()
		shown := w.does(t, p, "builtin deployableSection", page)[0]
		if !strings.Contains(fmt.Sprint(shown["records"]), operation) {
			t.Fatalf("%v: %s is not offered: %v", page, operation, shown["records"])
		}
		change := with(page, more, fm{"operation": operation, "revision": shown["revision"]})
		if got := w.asks(other, "deployableChange", call(t, "builtin deployableChange", change)); !refusesThem.MatchString(got.refused) {
			t.Errorf("%v: %s, asked by a member without the permission: %q %s", page, operation, got.refused, got.body)
		}
		if got := w.does(t, p, "builtin deployableChange", change)[0]; got["applied"] != operation {
			t.Fatalf("%v: %s is answered with %v", page, operation, got)
		}
		name, _, _ := strings.Cut(operation, ".")
		done[name] = true
	}
	// each goes through the steps as the member who has the permission, and then as the Manager.
	each := func(name string, steps func(p *livePerson, who string)) {
		w.ticks(t, other, slices.DeleteFunc(slices.Clone(theTeams), func(p string) bool {
			without := strings.Split(name, " + ")[0]
			return p == without || needs(t, p, without)
		}))
		steps(members[name], "a member with "+name)
		steps(manager, "the Manager")
	}

	// Each of them adds a repository with a pipeline, which the Owner builds and places. The notices
	// of a pipeline are for whoever added its repository.
	queue := hostedTestQueue(t)
	installHostedNotifications(t, queue.DB)
	t.Setenv("MEMQL_HOSTED_PIPELINE_IMAGE", "local.example/worker@sha256:"+strings.Repeat("2", 64))
	t.Setenv("MEMQL_HOSTED_PIPELINE_NOTIFICATIONS", "on")
	upstream := sourceFixture(t)
	commits := 0
	advance := func() {
		t.Helper()
		commits++
		upstream.advance(t, fmt.Sprintf("%040x", commits), map[string]string{"dist/index.html": "Hello", "memql-package.yaml": fmt.Sprintf(`formatVersion: 1
name: stepped
deployables: [{name: stepped, kind: static, path: ., deployment: {slug: stepped%d}}]
pipeline:
  stages:
    - {name: first, steps: [{name: check, run: echo one}]}
    - {name: second, needs: [first], steps: [{name: verify, run: echo two}]}
`, commits)})
	}
	adds := func(p *livePerson) (source string, tracking fm) {
		t.Helper()
		advance()
		source = fmt.Sprintf("stepped%d", commits)
		saved := w.does(t, p, "builtin sourceCredentialCreate", fm{"label": "Steps", "host": "github.com", "token": upstream.token})[0]
		w.does(t, p, "builtin packageRegisterSource", fm{"packageId": source, "accountId": "self", "repoUrl": upstream.repoURL, "repoRef": "main", "credentialId": saved["credentialId"]})
		analysis := w.does(t, w.owner, "builtin packageDeploy", fm{"packageId": source})[0]
		if built := w.does(t, w.owner, "builtin packageDeploy", fm{"packageId": source, "deploymentId": analysis["deploymentId"], "confirm": true})[0]; built["status"] != "succeeded" {
			t.Fatalf("the first build: %v", built)
		}
		site := memql.BareShortId(fmt.Sprint(w.does(t, w.owner, "query sitesForPackage", fm{"packageId": source})[0]["id"]))
		return source, fm{"accountId": "self", "siteId": site, "section": "tracking"}
	}

	each("pipelines/connect", func(p *livePerson, who string) {
		source, tracking := adds(p)
		// An operator has approved two channels for them.
		data, _ := json.Marshal([]fm{{"Scope": fm{"Account": accountKind + ":self", "Package": packageKind + ":" + source, "Owner": userKind + ":" + p.id}, "Email": strings.Repeat("a", 64), "Discord": strings.Repeat("b", 64)}})
		approved := filepath.Join(t.TempDir(), "channels")
		if err := os.WriteFile(approved, data, 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("MEMQL_HOSTED_PIPELINE_CHANNELS_FILE", approved)
		t.Setenv("MEMQL_HOSTED_PIPELINE_DELIVERY", "on")
		for _, operation := range []string{"notifyAll", "notifyEmail", "notifyStopEmail", "notifyDiscord", "notifyStopDiscord", "runPipeline", "cancelPipeline", "notifyRead", "notifyIssues", "notifyOff", "rerunPipeline"} {
			step(p, tracking, operation, nil)
		}
		// The second step fails, and is run again with the first left as it was.
		var version int64
		if err := queue.DB.QueryRowContext(ctx, "SELECT version FROM public.hosted_pipeline_attempts WHERE state='queued'").Scan(&version); err != nil {
			t.Fatal(who, err)
		}
		target, status, err := queue.Queued(ctx, packageKind+":"+source, version)
		if err != nil {
			t.Fatal(who, err)
		}
		if status, err = queue.Claim(ctx, target, status); err != nil {
			t.Fatal(who, err)
		}
		if status, err = queue.Report(ctx, target, status, "running", 1); err != nil {
			t.Fatal(who, err)
		}
		if _, err = queue.ReportStepFailure(ctx, target, status); err != nil {
			t.Fatal(who, err)
		}
		step(p, tracking, "rerunFailedPipeline", nil)
		step(p, tracking, "cancelPipeline", nil)
	})

	// An analysis that waits while the repository goes on.
	each("deployables/build + pipelines/connect", func(p *livePerson, who string) {
		source, tracking := adds(p)
		advance()
		run := w.does(t, w.owner, "builtin packageDeploy", fm{"packageId": source})[0]
		if run["status"] != "awaiting_confirm" {
			t.Fatalf("%s: the analysis: %v", who, run)
		}
		advance()
		w.does(t, p, "builtin deployableChange", with(tracking, fm{"operation": "checkSource", "revision": w.does(t, p, "builtin deployableSection", tracking)[0]["revision"]}))
		step(p, with(tracking, fm{"section": "history", "selection": memql.BareShortId(fmt.Sprint(run["deploymentId"]))}), "discardAnalysis", nil)
	})

	website, evidence := w.of(siteKind, aDevelopers).id, fm{"evidenceKey": "case-1"}
	program := fm{"accountId": "self", "siteId": website, "section": "wholesale"}
	each("wholesale/set-up", func(p *livePerson, _ string) {
		step(p, program, "close", nil)
		step(p, program, "open", nil)
	})
	each("wholesale/decide", func(p *livePerson, who string) {
		apply := func(what string) fm {
			t.Helper()
			one := w.holds(aDevelopers, "v1:wholesale:application", what+" of "+who)
			w.stores(t, []*held{one})
			return fm{"accountId": "self", "siteId": website, "section": "applications", "selection": one.id}
		}
		first, second := apply("application"), apply("another application")
		for _, document := range []string{"publishTerms", "publishMapPolicy", "publishPriceSheet"} {
			step(p, program, document, fm{"versionKey": "for " + strings.ReplaceAll(who, "/", " "), "documentKey": "What holds for " + who})
		}
		step(p, program, "enableFollowUp", nil)
		step(p, program, "requireTerms", nil)
		step(p, first, "prepareTermsNotice", nil)
		step(p, first, "withdrawTask", nil)
		step(p, first, "followUpFailed", evidence)
		step(p, first, "recordFollowUp", evidence)
		step(p, first, "recordTerms", evidence)
		step(p, program, "requireSignedTerms", nil)
		step(p, first, "recordSignedTerms", evidence)
		for _, operation := range []string{"approve", "prepareGrant", "grantFailed", "grantRetry", "grantVerified", "prepareApprovalNotice", "withdrawTask",
			"revoke", "prepareRemoval", "removalFailed", "removalRetry", "removalVerified", "prepareRevocationNotice", "suppressNotice"} {
			step(p, first, operation, nil)
		}
		step(p, second, "reject", nil)
		step(p, second, "prepareRejectionNotice", nil)
		step(p, program, "waiveTerms", nil)
		step(p, program, "disableFollowUp", nil)
	})

	// What os-deploy does for them, with the calls that it makes.
	commands := func(p *livePerson) deploycmd.Call {
		return func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
			_, name, _ := strings.Cut(op, " ")
			result, err := p.queries.ExecuteNamed(ctx, name, call(t, op, args))
			if err != nil {
				return nil, err
			}
			return result.Rows(), nil
		}
	}
	// runs one command as them, after somebody without this permission was refused it.
	runs := func(p *livePerson, command string, run func(deploycmd.Call) (map[string]any, error)) map[string]any {
		t.Helper()
		if out, err := run(commands(other)); err == nil || !strings.Contains(err.Error(), "capability_not_held") {
			t.Errorf("%s by a member without the permission: %v, %v", command, out, err)
		}
		out, err := run(commands(p))
		if err != nil {
			t.Fatalf("%s: %v", command, err)
		}
		return out
	}
	ours := memql.BareShortId(w.of(siteKind, theOrgs).id)
	each("deployables/publish", func(p *livePerson, who string) {
		if out := runs(p, "settings", func(c deploycmd.Call) (map[string]any, error) {
			return deploycmd.Settings(ctx, c, ours, map[string]string{"greeting": who}, false)
		}); fmt.Sprint(out["settings"]) != fmt.Sprint(fm{"greeting": who}) {
			t.Errorf("%s: the settings are %v", who, out)
		}
		for _, on := range []bool{true, false} {
			if out := runs(p, "shopper-forms", func(c deploycmd.Call) (map[string]any, error) { return deploycmd.ShopperForms(ctx, c, ours, on) }); out["shopperForms"] != on {
				t.Errorf("%s: the forms are %v, want %t", who, out, on)
			}
		}
	})
	each("deployables/domains", func(p *livePerson, who string) {
		added := w.does(t, p, "builtin customDomainAdd", fm{"siteId": ours, "hostname": "www." + strings.ToLower(memql.BareShortId(p.id)) + ".example"})[0]
		if out := runs(p, "domain-remove", func(c deploycmd.Call) (map[string]any, error) {
			return deploycmd.DomainRemove(ctx, c, fmt.Sprint(added["domainId"]))
		}); out["status"] != "removing" || out["hostname"] != added["hostname"] {
			t.Errorf("%s: %v, after %v was added", who, out, added)
		}
	})
	each("deployables/store", func(p *livePerson, who string) {
		store := memql.BareShortId(w.of(storeKind, theOrgs).id)
		for _, version := range []string{"2026-04", "2026-07"} {
			runs(p, "the store's API version", func(c deploycmd.Call) (map[string]any, error) {
				_, err := c(ctx, "builtin storeDetailsSet", fm{"storeId": store, "apiVersion": version, "isDevelopment": version == "2026-04"})
				return nil, err
			})
			if row := w.does(t, p, "query storeById", fm{"storeId": store})[0]; row["apiVersion"] != version || row["isDevelopment"] != (version == "2026-04") {
				t.Errorf("%s: the store is %v", who, row)
			}
		}
	})

	// Every change of a page is made here or stands in the table.
	for _, texts := range notHere {
		for _, text := range texts {
			if _, change, found := strings.Cut(text, ": "); found {
				done[change] = true
			}
		}
	}
	for _, uses := range enough {
		for _, one := range uses {
			if _, change, found := strings.Cut(one.text, ": "); found {
				done[change] = true
			}
		}
	}
	for text := range deployables.PageTakes() {
		if _, change, found := strings.Cut(text, ": "); found && !done[change] {
			t.Errorf("nobody makes the change %s of a page", change)
		}
	}
}

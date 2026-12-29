//go:build live

package live

// ticks_pages_live_test.go -- what can be done on a website's page only after something else was
// done there, on an instance where places decide: a pipeline and its notices, an analysis that is
// out of date, and the way of an application for wholesale. Whoever has the permission alone goes
// all the way, and so does a Manager. Before each step somebody with every other permission is
// refused it. What can be done at once stands in ticks_table_live_test.go.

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
)

func TestATickIsEnoughForEachStepLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	w := newTicking(t, ctx)
	theTeams := everyTick(t, enough)
	manager, other := w.becomesManager(t), w.comesIn(t)
	members := map[string]*livePerson{}
	for _, name := range []string{"pipelines/connect", "deployables/build + pipelines/connect", "wholesale/decide", "wholesale/set-up"} {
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

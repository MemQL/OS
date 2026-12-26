package deployables

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestGeneratedStageVerification(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	const pkg = "v1:deployables:package:demo"
	const acct = "v1:accounts:account:self"
	const when = "2026-11-19T08:00:00Z"
	version := "v" + strings.Repeat("1", 64)
	other := "v" + strings.Repeat("2", 64)
	commit := strings.Repeat("a", 40)
	source := map[string]any{"id": pkg, "accountId": acct, "createdAt": when}
	plans := []any{}
	sites := []map[string]any{}
	ref := func(name, digest string) string { return "blob://sites/" + name + "/" + digest + "/" }
	for _, name := range []string{"one", "two", "three"} {
		plans = append(plans, map[string]any{"name": name, "kind": "static", "command": "not-public"})
		sites = append(sites, map[string]any{
			"id": "v1:deployables:site:" + name, "accountId": acct, "packageId": pkg, "hostname": name + ".apps.example",
			"packageDeployableName": name, "kind": "static", "status": "live", "createdAt": when,
			"candidateRef": ref(name, version), "bundleRef": ref(name, other), "settings": map[string]any{"hidden": "not-public"},
		})
	}
	sites[1]["candidateRef"] = ref("two", other)
	sites[2]["candidateRef"] = ""
	sites[2]["bundleRef"] = ref("three", version)
	report := map[string]any{"ok": true, "sourceVersion": commit, "deployables": plans}
	first := map[string]any{"name": "one", "version": version, "siteId": sites[0]["id"], "hostname": sites[0]["hostname"], "candidateRef": ref("one", version)}
	run := map[string]any{
		"id": "v1:deployables:packageDeployment:attempt", "accountId": acct, "packageId": pkg, "sourceVersion": commit, "status": "failed", "createdAt": when,
		"report": report, "deployables": []any{first}, "error": map[string]any{"code": "deployment_failed", "scope": "publish", "message": "not-public"},
	}
	grants := map[string]bool{partPrefix + "deploy": true, partPrefix + "preview": true}
	reads := 0
	r := inventoryReader{can: func(name string) bool { return grants[name] }, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return sites[:1], nil
		case "packageById":
			return []map[string]any{source}, nil
		case "packageDeploymentById":
			return []map[string]any{run}, nil
		case "sitesForPackage":
			reads++
			if args["packageId"] != pkg {
				t.Fatal("unexpected package")
			}
			return sites, nil
		}
		t.Fatal("unexpected inventory read", name)
		return nil, nil
	}}
	page := func() (*operationPage, string) {
		t.Helper()
		v, err := r.section(context.Background(), acct, map[string]any{"siteId": "one", "section": "history", "selection": "attempt"})
		if err != nil || len(v.Records) > 0 || len(v.changes) > 0 {
			t.Fatal("must stay read only", err)
		}
		data, _ := json.Marshal(v)
		for _, hidden := range []string{"blob://", "not-public", "v1:deployables:"} {
			if strings.Contains(string(data), hidden) {
				t.Fatal("unsafe detail")
			}
		}
		return v, string(data)
	}
	v, partial := page()
	for _, want := range []string{"one.apps.example", "two.apps.example", "three.apps.example", "Sandbox matches", "No recorded outcome", "replace matching candidates"} {
		if !strings.Contains(partial, want) {
			t.Fatal("missing historical detail", want)
		}
	}
	run["error"].(map[string]any)["code"] = "deployment_interrupted"
	if _, interrupted := page(); !strings.Contains(interrupted, "Sandbox matches") {
		t.Error("an interrupted build says nothing of its sandboxes")
	}
	result := func(index int, code string) map[string]any {
		s := sites[index]
		return map[string]any{"name": s["packageDeployableName"], "siteId": s["id"], "hostname": s["hostname"], "version": version, "refusal": map[string]any{"code": code, "message": "not-public"}}
	}
	second, third := result(1, "stage_unconfirmed"), result(2, "stage_not_attempted")
	run["deployables"] = []any{first, second, third}
	_, full := page()
	for _, want := range []string{"Write unconfirmed", "Sandbox differs", "Not attempted", "No sandbox candidate", "Production bundle matches", "1 of 3"} {
		if !strings.Contains(full, want) {
			t.Fatal("missing detail", want)
		}
	}
	sites[1]["candidateRef"] = ref("two", version)
	sites[1]["createdAt"] = "2026-11-19T08:01:00Z"
	updated, text := page()
	if updated.Revision == v.Revision || !strings.Contains(text, "2 of 3") || !strings.Contains(text, "Write unconfirmed") {
		t.Fatal("match must not imply a write succeeded")
	}
	second["refusal"] = map[string]any{"code": "stage_access_changed"}
	_, text = page()
	if !strings.Contains(text, "Access changed") {
		t.Fatal("no fixed refusal detail")
	}
	for _, tc := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{second, "siteId", sites[0]["id"]}, {second, "hostname", "hidden.apps.example"}, {first, "candidateRef", ref("two", version)},
		{sites[1], "accountId", "elsewhere"}, {sites[1], "status", "archived"}, {sites[1], "packageId", "elsewhere"},
		{sites[1], "packageDeployableName", "one"}, {report, "sourceVersion", "different"}, {second, "name", "one"},
	} {
		old := tc.row[tc.key]
		tc.row[tc.key] = tc.value
		_, txt := page()
		if strings.Contains(txt, "two.apps.example") || strings.Contains(txt, "hidden.apps.example") || strings.Contains(txt, "2 of 3") {
			t.Fatal("unsafe comparisons", tc.key)
		}
		tc.row[tc.key] = old
	}
	for grant := range grants {
		grants[grant] = false
		before := reads
		_, txt := page()
		if reads != before || strings.Contains(txt, "two.apps.example") {
			t.Fatal("authorized scope required", grant)
		}
		grants[grant] = true
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	run["status"] = "succeeded"
	for _, o := range []map[string]any{second, third} {
		delete(o, "refusal")
		o["candidateRef"] = ref(o["name"].(string), version)
	}
	_, text = page()
	if !strings.Contains(text, "2 of 3") || strings.Contains(text, "Write unconfirmed") {
		t.Fatal("verify completed staging in read-only mode")
	}
}

func TestFailedStageOutcomesSeparateIntendedVersions(t *testing.T) {
	const account = "v1:accounts:account:self"
	version := "v" + strings.Repeat("4", 64)
	var stages []siteStage
	for _, name := range []string{"one", "two", "three"} {
		stage := siteStage{reviewed: true, account: account, siteID: "v1:deployables:site:" + name, hostname: name + ".apps.example", ref: "blob://sites/" + name + "/" + version + "/"}
		stage.plan.Name = name
		stages = append(stages, stage)
	}
	saved := []map[string]any{{"name": "one", "candidateRef": stages[0].ref}}
	for _, accessChange := range []bool{true, false} {
		out := failedStages(saved, stages, account, accessChange)
		if len(out) != 3 || out[0]["candidateRef"] != stages[0].ref {
			t.Fatal("missing committed result")
		}
		for i := 1; i < 3; i++ {
			if out[i]["candidateRef"] != nil || out[i]["bundleRef"] != nil || out[i]["version"] != version || out[i]["siteId"] != stages[i].siteID {
				t.Fatal("unconfirmed outcome claimed a placement")
			}
			code := "stage_not_attempted"
			if i == 1 {
				code = map[bool]string{true: "stage_access_changed", false: "stage_unconfirmed"}[accessChange]
			}
			raw, _ := json.Marshal(out[i]["refusal"])
			if !strings.Contains(string(raw), code) {
				t.Fatal("wrong refusal code", code)
			}
		}
	}
	stages[1].account = "other"
	if len(failedStages(saved, stages, account, false)) != 1 {
		t.Fatal("cross-account diagnostic")
	}
	stages[1].account = account
	stages[2].reviewed = false
	if len(failedStages(saved, stages, account, false)) != 1 {
		t.Fatal("unreviewed diagnostic")
	}
}

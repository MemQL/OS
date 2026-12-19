package deployables

import (
	"context"
	"encoding/json"
	"github.com/MemQL/Engine/component/language/parser"
	"strings"
	"testing"
)

func TestGeneratedPackagePlacements(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	const account = "v1:accounts:account:self"
	const pkg = "v1:deployables:package:project"
	const when = "2026-09-19T17:06:00Z"
	source := map[string]any{"id": pkg, "accountId": account, "createdAt": when}
	makeSite := func(name string) map[string]any {
		return map[string]any{"id": "v1:deployables:site:" + name, "accountId": account, "hostname": name + ".apps.example", "packageId": pkg, "packageDeployableName": name, "kind": "static", "status": "live", "createdAt": when, "settings": map[string]any{"private": "excluded"}}
	}
	web, docs := makeSite("web"), makeSite("docs")
	siblings := []map[string]any{web, docs}
	spec := func(name string) any {
		return map[string]any{"name": name, "kind": "static", "output": "dist", "command": "excluded"}
	}
	report := map[string]any{"ok": true, "deployables": []any{spec("web"), spec("docs")}}
	run := map[string]any{"id": "v1:deployables:packageDeployment:run", "createdAt": when, "packageId": pkg, "accountId": account, "status": "awaiting_confirm", "report": report, "sourceVersion": "abc"}
	preview, deploy := true, true
	reads := 0
	r := inventoryReader{can: func(c string) bool { return deploy && c == partPrefix+"deploy" || preview && c == partPrefix+"preview" }, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{web}, nil
		case "packageById":
			return []map[string]any{source}, nil
		case "packageDeploymentById", "packageDeployments":
			return []map[string]any{run}, nil
		case "sitesForPackage":
			reads++
			if args["packageId"] != pkg {
				t.Fatal("wrong package")
			}
			return siblings, nil
		}
		t.Fatal("unexpected read", name)
		return nil, nil
	}}
	page := func() *operationPage {
		v, err := r.section(context.Background(), account, map[string]any{"siteId": "web", "section": "history", "selection": "run"})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	show := func(v *operationPage) string { raw, _ := json.Marshal(v); return string(raw) }
	first := page()
	cmd, ok := first.changes["build"]
	if !ok || !strings.Contains(show(first), "docs.apps.example") || strings.Contains(show(first), "excluded") {
		t.Fatal("incomplete placement review")
	}
	places, ok := cmd.fields["placements"].(map[string]any)
	if !ok || len(places) != 2 || cmd.name != "builtin packageDeploy" || cmd.fields["confirm"] != true {
		t.Fatal("missing fixed plan")
	}
	if _, err := parser.RenderCall(cmd.name, cmd.fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"web", "docs"} {
		p := places[name].(map[string]any)
		if p["hostname"] != name+".apps.example" || p["target"] != "candidate" || p["accountId"] != account || len(p) != 3 {
			t.Fatal("unbounded placement")
		}
	}
	docs["createdAt"] = "2026-09-19T17:09:00Z"
	next := page()
	if next.Revision == first.Revision {
		t.Fatal("sibling revision did not invalidate the review")
	}
	if _, err := next.apply(context.Background(), map[string]any{"operation": "build", "revision": first.Revision}, nil); err == nil {
		t.Fatal("stale review")
	}
	denied := func() {
		v := page()
		if _, ok := v.changes["build"]; ok || strings.Contains(show(v), "docs.apps.example") {
			t.Fatal("partial or unverified plan")
		}
	}
	for key, bad := range map[string]any{"accountId": "elsewhere", "packageId": "another", "status": "archived", "kind": "spa", "id": web["id"], "hostname": "public.example", "createdAt": ""} {
		saved := docs[key]
		docs[key] = bad
		denied()
		docs[key] = saved
	}
	siblings = siblings[:1]
	denied()
	siblings = append(siblings, docs)
	report["deployables"] = []any{spec("web"), spec("docs"), spec("docs")}
	denied()
	report["deployables"] = []any{spec("web"), spec("docs")}
	report["ok"] = false
	denied()
	report["ok"] = true
	run["automatic"] = true
	denied()
	run["automatic"] = false
	report["sourceVersion"] = "different"
	denied()
	report["sourceVersion"] = run["sourceVersion"]
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	denied()
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	before := reads
	preview = false
	denied()
	preview = true
	deploy = false
	denied()
	if reads != before {
		t.Fatal("ungranted placement inventory read")
	}
}

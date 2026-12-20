package deployables

import (
	"context"
	"github.com/MemQL/OS/deployables/siteaccess"
	"testing"
	"time"
)

func TestGeneratedSiteAccess(t *testing.T) {
	t.Setenv("MEMQL_SITE_ACCESS", "")
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const account = "v1:accounts:account:test"
	site := map[string]any{"id": "v1:deployables:site:one", "accountId": account, "status": "live", "createdAt": time.Now(), "hostname": "example.test"}
	r := inventoryReader{read: func(context.Context, string, map[string]any) ([]map[string]any, error) {
		return []map[string]any{site}, nil
	}}
	args := map[string]any{"siteId": "one", "section": "siteAccess"}
	v, err := r.section(t.Context(), account, args)
	if err != nil || len(v.changes) != 0 || len(v.Facts) == 0 {
		t.Fatal("unconfigured", err)
	}
	args["selection"] = "gate-reports"
	if _, err = r.section(t.Context(), account, args); err == nil {
		t.Fatal("unconfigured selection")
	}
	t.Setenv("MEMQL_SITE_ACCESS", "[{}]")
	if _, err = r.section(t.Context(), account, args); err == nil {
		t.Fatal("missing grant")
	}
	r.can = func(grant string) bool { return grant == partPrefix+"access" }
	r.access = &accessReader{actor: "member", policy: func(map[string]any) (*siteaccess.Policy, error) {
		return &siteaccess.Policy{Gates: []string{"reports"}, Scope: "one"}, nil
	}, list: func(context.Context, *siteaccess.Policy) (siteaccess.State, error) { return siteaccess.State{}, nil }, edit: func(_ context.Context, _ map[string]any, _ *siteaccess.Policy, _ int64, c siteaccess.Change) error {
		if c.Label != "Trial" || c.Minutes != 90 || c.Gate != "reports" {
			t.Fatal("incorrect scope")
		}
		return nil
	}}
	v, err = r.section(t.Context(), account, args)
	if err != nil || len(v.changes) != 2 {
		t.Fatal("issue and guest actions missing", err)
	}
	in := map[string]any{"operation": "issueAccess", "passLabelKey": "Trial", "passMinutesKey": "90", "passDigestKey": siteaccess.Digest("sample"), "revision": v.Revision}
	if _, err = v.apply(t.Context(), in, nil); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"field", "edits", "versionKey", "evidenceKey", "lifetimeKey", "entry"} {
		in[k] = "x"
		if _, err = v.apply(t.Context(), in, nil); err == nil {
			t.Fatal("accepted " + k)
		}
		delete(in, k)
	}
	r.can = func(string) bool { return false }
	if _, err = r.section(t.Context(), account, args); err == nil {
		t.Fatal("lost grant")
	}
}

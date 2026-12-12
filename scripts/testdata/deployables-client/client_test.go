package clientcheck

import (
	"reflect"
	"testing"

	"pinned/component/language/parser"
	"pinned/sdk/go/client"
)

// The builders and client methods come from the OS declarations in this run.
func siteCall(t *testing.T, kind, name, wire string, want map[string]any) {
	t.Helper()
	if got := client.BoundConcepts[name]; got != "v1:deployables:site" {
		t.Fatalf("%s binds to %q, want the Deployables site", name, got)
	}
	expr, err := parser.ParseExpression(wire)
	if err != nil {
		t.Fatal(err)
	}
	call, ok := expr.(*parser.FunctionCallExpr)
	if !ok || call.Kind != kind || call.Name != name {
		t.Fatalf("expected a named %s %s call, got %s", kind, name, wire)
	}
	if !reflect.DeepEqual(call.Args, want) {
		t.Fatalf("%s arguments = %#v, want %#v", name, call.Args, want)
	}
}

func TestSiteByIDClientCall(t *testing.T) {
	_ = (*client.QueryClient).SiteById
	const id = "site-17"
	wire := client.SiteByIdBuild(client.SiteByIdArgs{SiteId: id})
	siteCall(t, "query", "siteById", wire, map[string]any{"siteId": id})
}

func TestUpdateSiteSandboxSettingsClientCall(t *testing.T) {
	_ = (*client.QueryClient).UpdateSiteSandboxSettings
	const id = "site-23"
	const label = `preview "blue"`
	wire := client.UpdateSiteSandboxSettingsBuild(client.UpdateSiteSandboxSettingsArgs{
		SiteId: id, Settings: map[string]any{"display-label": label},
	})
	siteCall(t, "mutation", "updateSiteSandboxSettings", wire, map[string]any{
		"siteId": id, "settings": map[string]any{"display-label": label},
	})
}

func TestSandboxSessionLookupIsAbsentFromPublicClient(t *testing.T) {
	if _, ok := reflect.TypeOf((*client.QueryClient)(nil)).MethodByName("SiteSandboxSessionByDigest"); ok {
		t.Fatal("server-only sandbox session lookup has a public client method")
	}
}

func TestBrandKitOperations(t *testing.T) {
	_ = (*client.QueryClient).BrandKitCreate
	_ = (*client.QueryClient).BrandKitUpdate
	_ = (*client.QueryClient).BrandKitDelete
	_ = (*client.QueryClient).BrandKitSelectDefault
	_ = (*client.QueryClient).BrandKitList
	_ = (*client.QueryClient).BrandKitResolve
	wire := client.BrandKitResolveBuild(client.BrandKitResolveArgs{AccountId: "self"})
	if wire != `builtin brandKitResolve(accountId: "self")` {
		t.Fatalf("unexpected default selection %s", wire)
	}
}

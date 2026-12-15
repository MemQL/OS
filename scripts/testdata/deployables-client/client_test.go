package clientcheck

import (
	"fmt"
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

// A kit is offered, or no longer, through its create and update. An update
// that does not say leaves it as it was.
func TestBrandKitOffered(t *testing.T) {
	light := map[string]any{"accent": "#1D4ED8"}
	for _, tc := range []struct {
		name, wire string
		want       map[string]any
	}{
		{"brandKitCreate", client.BrandKitCreateBuild(client.BrandKitCreateArgs{AccountId: "self", Name: "Harbor", Light: light, Dark: light, Offered: true, OfferedSet: true}),
			map[string]any{"accountId": "self", "name": "Harbor", "light": light, "dark": light, "offered": true}},
		{"brandKitUpdate", client.BrandKitUpdateBuild(client.BrandKitUpdateArgs{AccountId: "self", KitId: "k", ExpectedRevision: "r", Name: "Harbor", Light: light, Dark: light, Offered: false, OfferedSet: true}),
			map[string]any{"accountId": "self", "kitId": "k", "expectedRevision": "r", "name": "Harbor", "light": light, "dark": light, "offered": false}},
		{"brandKitUpdate", client.BrandKitUpdateBuild(client.BrandKitUpdateArgs{AccountId: "self", KitId: "k", ExpectedRevision: "r", Name: "Harbor", Light: light, Dark: light}),
			map[string]any{"accountId": "self", "kitId": "k", "expectedRevision": "r", "name": "Harbor", "light": light, "dark": light}},
	} {
		expr, err := parser.ParseExpression(tc.wire)
		if err != nil {
			t.Fatal(err)
		}
		call, ok := expr.(*parser.FunctionCallExpr)
		if !ok || call.Kind != "builtin" || call.Name != tc.name {
			t.Fatalf("expected a builtin %s call, got %s", tc.name, tc.wire)
		}
		if !reflect.DeepEqual(call.Args, tc.want) {
			t.Fatalf("%s arguments = %#v, want %#v", tc.name, call.Args, tc.want)
		}
	}
}

// The files made from a kit for each platform are listed and read through the
// same client.
func TestBrandOutputOperations(t *testing.T) {
	_ = (*client.QueryClient).BrandOutputList
	_ = (*client.QueryClient).BrandOutputRead
	for _, tc := range []struct {
		name, wire string
		want       map[string]any
	}{
		{"brandOutputList", client.BrandOutputListBuild(client.BrandOutputListArgs{AccountId: "self"}),
			map[string]any{"accountId": "self"}},
		{"brandOutputList", client.BrandOutputListBuild(client.BrandOutputListArgs{AccountId: "self", KitId: "k", Revision: "r"}),
			map[string]any{"accountId": "self", "kitId": "k", "revision": "r"}},
		{"brandOutputRead", client.BrandOutputReadBuild(client.BrandOutputReadArgs{AccountId: "self", KitId: "k", Name: "web/favicon.ico", Revision: "r", Offset: 2 << 20}),
			map[string]any{"accountId": "self", "kitId": "k", "name": "web/favicon.ico", "revision": "r", "offset": "2097152"}},
	} {
		expr, err := parser.ParseExpression(tc.wire)
		if err != nil {
			t.Fatal(err)
		}
		call, ok := expr.(*parser.FunctionCallExpr)
		if !ok || call.Kind != "builtin" || call.Name != tc.name {
			t.Fatalf("expected a builtin %s call, got %s", tc.name, tc.wire)
		}
		got := map[string]any{}
		for k, v := range call.Args {
			if s, ok := v.(string); ok {
				got[k] = s
			} else {
				got[k] = fmt.Sprint(v)
			}
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s arguments = %#v, want %#v", tc.name, got, tc.want)
		}
	}
}

// Assets, palettes and pinned revisions are reached through the same client.
func TestBrandAssetOperations(t *testing.T) {
	_ = (*client.QueryClient).BrandAssetUpload
	_ = (*client.QueryClient).BrandAssetRead
	_ = (*client.QueryClient).BrandAssetDelete
	_ = (*client.QueryClient).BrandKitSetPalette
	colors := []any{map[string]any{"name": "Evergreen", "value": "#1F6F4A"}}
	for _, tc := range []struct {
		name, wire string
		want       map[string]any
	}{
		{"brandKitResolve", client.BrandKitResolveBuild(client.BrandKitResolveArgs{AccountId: "self", KitId: "k", Revision: "r"}),
			map[string]any{"accountId": "self", "kitId": "k", "revision": "r"}},
		{"brandAssetUpload", client.BrandAssetUploadBuild(client.BrandAssetUploadArgs{AccountId: "self", KitId: "k", ExpectedRevision: "r", Kind: "font", Content: "AAAA", Family: "Example Sans", Weight: 400, Style: "normal"}),
			map[string]any{"accountId": "self", "kitId": "k", "expectedRevision": "r", "kind": "font", "content": "AAAA", "family": "Example Sans", "weight": "400", "style": "normal"}},
		{"brandAssetRead", client.BrandAssetReadBuild(client.BrandAssetReadArgs{AccountId: "self", KitId: "k", AssetId: "a", Revision: "r", Offset: 2 << 20}),
			map[string]any{"accountId": "self", "kitId": "k", "assetId": "a", "revision": "r", "offset": "2097152"}},
		{"brandAssetDelete", client.BrandAssetDeleteBuild(client.BrandAssetDeleteArgs{AccountId: "self", KitId: "k", ExpectedRevision: "r", AssetId: "a"}),
			map[string]any{"accountId": "self", "kitId": "k", "expectedRevision": "r", "assetId": "a"}},
		{"brandKitSetPalette", client.BrandKitSetPaletteBuild(client.BrandKitSetPaletteArgs{AccountId: "self", KitId: "k", ExpectedRevision: "r", Colors: colors}),
			map[string]any{"accountId": "self", "kitId": "k", "expectedRevision": "r", "colors": "[map[name:Evergreen value:#1F6F4A]]"}},
	} {
		expr, err := parser.ParseExpression(tc.wire)
		if err != nil {
			t.Fatal(err)
		}
		call, ok := expr.(*parser.FunctionCallExpr)
		if !ok || call.Kind != "builtin" || call.Name != tc.name {
			t.Fatalf("expected a builtin %s call, got %s", tc.name, tc.wire)
		}
		got := map[string]any{}
		for k, v := range call.Args {
			if s, ok := v.(string); ok {
				got[k] = s
			} else {
				got[k] = fmt.Sprint(v)
			}
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s arguments = %#v, want %#v", tc.name, got, tc.want)
		}
	}
}

package deployables

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// Whoever came in by the link of an invitation may be another than the one it was for, and an
// access code that they make opens a website's closed part for up to a year, to anybody who has
// it. So nothing about a website is changed before the person has shown that the address is
// theirs, nor over a stream of theirs from before. They read the website as before, and nothing
// changes for anybody else.
func TestNoWebsiteIsChangedBeforeAnAddressIsShown(t *testing.T) {
	discoverytest.BothWays(t, testNoWebsiteIsChangedBeforeAnAddressIsShown)
}

func testNoWebsiteIsChangedBeforeAnAddressIsShown(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "example.test")
	ended := errors.New("the credential has ended")
	// asked reads a website's release as a developer, and takes the website offline.
	asked := func(person map[string]any, over context.Context, stands error) (read, changed error) {
		t.Helper()
		row := discoverytest.Row{Kind: "v1:identity:user", ID: discoverytest.Person, Fields: map[string]any{"role": auth.RoleDeveloper, "active": true, "displayName": "A Person", "primaryEmail": "person@example.test"}}
		for name, value := range person {
			row.Fields[name] = value
		}
		e := discoverytest.Instance(t, auth.RoleDeveloper, false, "", row,
			discoverytest.Row{Kind: "v1:rbac:capability", ID: "opens", Fields: map[string]any{"roleSlug": "developer", "verb": "read", "resourceType": "app:deployables"}},
			discoverytest.Row{Kind: "v1:rbac:capability", ID: "publishes", Fields: map[string]any{"roleSlug": "developer", "verb": "execute", "resourceType": "app:deployables/publish"}},
			discoverytest.Row{Kind: sites.SiteConcept, ID: "web", Fields: map[string]any{
				"accountId": "v1:accounts:account:self", "hostname": "web.example.test", "kind": "static", "status": "live"}})
		p := &publisher{engine: e, capable: e.OrganizationCapable}
		if err := e.RegisterIntegration(p); err != nil {
			t.Fatal(err)
		}
		ctx := auth.ContextWithCredentialStanding(over, discoverytest.Person, func() error { return stands })
		call := func(name string, args map[string]any) (map[string]any, error) {
			args["accountId"], args["siteId"], args["section"] = "self", "web", "release"
			text, err := parser.RenderCall("builtin "+name, args)
			if err != nil {
				t.Fatal(err)
			}
			result, err := e.Execute(ctx, text)
			if err != nil {
				return nil, err
			}
			return memql.MaterializeRows(result.OutputPayload())[0], nil
		}
		page, read := call("deployableSection", map[string]any{})
		revision, _ := page["revision"].(string)
		_, changed = call("deployableChange", map[string]any{"operation": "pause", "revision": revision})
		return read, changed
	}
	theirs := discoverytest.CallIn(auth.RoleDeveloper, "self", nil)
	byALink := map[string]any{"letInBy": "an-invitation"}
	shown := map[string]any{"letInBy": "an-invitation", "addressShownAt": "2026-12-24T10:00:00Z"}
	// The stand-in has no table of host names. A change that is let through gets as far as
	// writing the website, and ends there.
	written := func(err error) bool { return err != nil && strings.Contains(err.Error(), "claim hostname") }
	for who, c := range map[string]struct {
		person map[string]any
		stands error
		want   func(error) bool
	}{
		"somebody without a mark":      {nil, nil, written},
		"their sign-in that showed it": {shown, nil, written},
		"whoever came in by a link": {byALink, nil, func(err error) bool {
			refusal := (*memql.BuiltinRefusal)(nil)
			return errors.As(err, &refusal) && refusal.Code == memql.ErrOwnAddressNotShown.Code
		}},
		"their stream from before the address was shown": {shown, ended, func(err error) bool { return errors.Is(err, ended) }},
	} {
		read, changed := asked(c.person, theirs, c.stands)
		if read != nil {
			t.Errorf("%s does not read the website: %v", who, read)
		}
		if !c.want(changed) {
			t.Errorf("%s takes the website offline: %v", who, changed)
		}
	}
}

package siteaccess

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
)

const declaration = `@accessGate(deployable="desk", gate="reports")
@actor
@serverOnly
@cache(0)
query brief reports {
 args {
   siteId string!
   accessCodeId string!
   topic string!
 }
 filter row => row.siteId == args.siteId && row.accessCodeId == args.accessCodeId && row.topic == args.topic
 shape briefFull
}`

func TestGateDeclaration(t *testing.T) {
	b := Binding{Account: "v1:accounts:account:a", Site: "v1:deployables:site:b", Package: "v1:deployables:package:p", Deployable: "desk", Domain: "client"}
	find := func(name string) (*memql.Function, bool) {
		return &memql.Function{Name: "reports", Origin: "unified:client/queries.memql", FunctionKind: "query", BoundConcept: "v1:client:brief", Enabled: true, ServerOnly: true, CacheTTL: "0", ArgsSchema: &memql.ArgsSchemaConfig{Fields: []*memql.FunctionArgsField{
			{Name: "siteId", Type: "string"}, {Name: "accessCodeId", Type: "string"}, {Name: "topic", Type: "string"},
		}}}, name == "client.reports"
	}
	load := func(src string) (*Policy, error) {
		return loadPolicy(b, fstest.MapFS{"client/queries.memql": {Data: []byte(src)}}, find)
	}
	p, err := load(declaration)
	if err != nil || len(p.Calls) != 1 || p.Calls["reports"].Gate != "reports" {
		t.Fatalf("valid gate: %v", err)
	}
	c := Code{Gate: "reports", ID: "case"}
	for _, args := range []map[string]any{{"siteId": "other", "topic": "ok"}, {"topic": "ok", "accessGuest": true}, {"oops": "ok"}, {"topic": false}, nil} {
		if _, ok := p.statement(c, "reports", args); ok {
			t.Fatal("forged or missing argument")
		}
	}
	if q, ok := p.statement(c, "reports", map[string]any{"topic": "one"}); !ok || !strings.Contains(q, b.Site) || !strings.Contains(q, "case") {
		t.Fatal("server context")
	}
	for _, change := range []func(*memql.Function){
		func(fn *memql.Function) { fn.Origin = "unified:client/other.memql" },
		func(fn *memql.Function) { fn.Name = "other" },
		func(fn *memql.Function) { fn.BoundConcept = "v1:client:other" },
		func(fn *memql.Function) { fn.ArgsSchema.Fields[0].Type = "number" },
		func(fn *memql.Function) { fn.ArgsSchema.Fields[1].Optional = true },
		func(fn *memql.Function) { fn.ArgsSchema.Fields[2].MaxLength = 1 },
		func(fn *memql.Function) { fn.ArgsSchema.Fields[2].Secret = true },
		func(fn *memql.Function) { fn.ArgsSchema.Fields = fn.ArgsSchema.Fields[:2] },
		func(fn *memql.Function) { fn.ArgsSchema = nil },
		func(fn *memql.Function) { fn.ServerOnly = false },
	} {
		altered := func(name string) (*memql.Function, bool) { fn, ok := find(name); change(fn); return fn, ok }
		if _, err := loadPolicy(b, fstest.MapFS{"client/queries.memql": {Data: []byte(declaration)}}, altered); err == nil {
			t.Fatal("loaded contract mismatch")
		}
	}
	// A qualified collection operator parses as a method even if a
	// registry entry happens to have that name.
	method := strings.Replace(declaration, "brief reports", "brief count", 1)
	if _, err := loadPolicy(b, fstest.MapFS{"client/queries.memql": {Data: []byte(method)}}, func(name string) (*memql.Function, bool) {
		fn, _ := find("client.reports")
		fn.Name = "count"
		return fn, name == "client.count"
	}); err == nil {
		t.Fatal("collection method mistaken for a construct")
	}
	for _, src := range []string{strings.Replace(declaration, "@serverOnly", "", 1), strings.Replace(declaration, "desk", "other", 1), strings.Replace(declaration, "reports", "calls-testers", 1), declaration + "\n" + declaration, strings.Replace(declaration, "@cache(0)", "@cache(60)", 1), strings.Replace(declaration, "siteId", "another", 1)} {
		if _, err := load(src); err == nil {
			t.Fatal("invalid declaration accepted")
		}
	}
}

// A construct runs as the site's own work, which the Engine holds to no organization. So one that asks
// for the organization is told the site's own, and never what a visitor sends.
func TestAVisitorNamesNoOrganization(t *testing.T) {
	b := Binding{Account: "v1:accounts:account:a", Site: "v1:deployables:site:b", Package: "v1:deployables:package:p", Deployable: "desk", Domain: "client"}
	c := Code{Gate: "reports", ID: "case"}
	for _, optional := range []bool{false, true} {
		declared := "accountId string!"
		if optional {
			declared = "accountId string"
		}
		find := func(kind string) func(string) (*memql.Function, bool) {
			return func(name string) (*memql.Function, bool) {
				return &memql.Function{Name: "reports", Origin: "unified:client/queries.memql", FunctionKind: "query", BoundConcept: "v1:client:brief", Enabled: true, ServerOnly: true, CacheTTL: "0", ArgsSchema: &memql.ArgsSchemaConfig{Fields: []*memql.FunctionArgsField{
					{Name: "siteId", Type: "string"}, {Name: "accessCodeId", Type: "string"}, {Name: "topic", Type: "string"}, {Name: "accountId", Type: kind, Optional: optional},
				}}}, name == "client.reports"
			}
		}
		load := func(kind string) (*Policy, error) {
			src := strings.Replace(declaration, "topic string!", "topic string!\n   "+strings.Replace(declared, "string", kind, 1), 1)
			return loadPolicy(b, fstest.MapFS{"client/queries.memql": {Data: []byte(src)}}, find(kind))
		}
		p, err := load("string")
		if err != nil {
			t.Fatal(err)
		}
		if q, ok := p.statement(c, "reports", map[string]any{"topic": "one"}); !ok || !strings.Contains(q, `accountId: "v1:accounts:account:a"`) {
			t.Errorf("%s: it is not told the site's own organization: %v, %s", declared, ok, q)
		}
		for _, named := range []string{"v1:accounts:account:another", b.Account} {
			if q, ok := p.statement(c, "reports", map[string]any{"topic": "one", "accountId": named}); ok {
				t.Errorf("%s: a visitor names %s: %s", declared, named, q)
			}
		}
		if _, err := load("number"); err == nil {
			t.Errorf("%s: an organization that is a number is accepted", declared)
		}
	}
}
func TestAccessChanges(t *testing.T) {
	now := time.Unix(1790000000, 0).UTC()
	input := Change{Action: "issueAccess", Gate: "reports", Label: "Test", Minutes: 120, Digest: Digest("synthetic")}
	state := State{}
	c, err := state.edit(input, now)
	if err != nil || c.Hint == "" || c.Expires != now.Add(2*time.Hour) {
		t.Fatal("issue", err)
	}
	for _, minutes := range []int{-1, 0, 366*1440 + 1} {
		if _, err = state.edit(Change{Action: "accessExpiry", ID: c.ID, Minutes: minutes}, now); err == nil {
			t.Fatal("duration")
		}
	}
	for _, op := range []string{"issueAccess", "rotateAccess", "revokeAccess", "accessExpiry", "issueGuest"} {
		bad := input
		bad.Action = op
		bad.ID = c.ID
		if _, err := state.edit(bad, now); err == nil {
			t.Fatalf("irrelevant input accepted for %s", op)
		}
	}
	if _, err := state.edit(Change{Action: "issueGuest", Gate: "reports", Minutes: 5}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := state.edit(Change{Action: "issueGuest", Gate: "other", Minutes: 5}, now); err == nil {
		t.Fatal("second guest")
	}
	if _, err := state.edit(Change{Action: "issueGuest", Gate: "other", Minutes: 5}, now.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
}

// The unified loader resolves the declaration and its row concept in
// memory. No database connection or execution is needed to check the exact
// registry name and runtime parser for both supported kinds.
func TestGateLoadedByEngine(t *testing.T) {
	const mutation = `@accessGate(deployable="desk", gate="reports")
@actor
@serverOnly
mutation brief submitBrief {
 args {
  siteId string!
  accessCodeId string!
  topic string! @maxLength(12)
 }
 insert {
  accept { siteId, accessCodeId, topic }
 }
}`
	files := fstest.MapFS{
		"memql.toml":      {Data: []byte("memql = \"1.0\"\nedition = \"2026\"\n")},
		"queries.memql":   {Data: []byte(declaration)},
		"mutations.memql": {Data: []byte(mutation)},
		"concepts.memql": {Data: []byte(`@serverWritten
concept brief {
 siteId string!
 accessCodeId string!
 topic string!
}`)},
		"shapes.memql": {Data: []byte(`@row
shape brief briefFull {
 row.id
 topic
}`)},
	}
	root := t.TempDir()
	dir := filepath.Join(root, "gatefixture")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for path, item := range files {
		if err := os.WriteFile(filepath.Join(dir, path), item.Data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MEMQL_DSL_PATH", root)
	if mounted := dsl.MountRuntimeDomainsFromEnv(nil); len(mounted) != 1 || mounted[0] != "gatefixture" {
		t.Fatal("synthetic runtime domain")
	}
	t.Cleanup(func() { dsl.UnregisterTree("gatefixture") })
	concepts, skips, err := memql.BuildUnifiedConcepts(nil, dsl.Tree())
	if err != nil || len(skips) > 0 {
		t.Fatal("synthetic concepts", skips, err)
	}
	e, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	if err = e.Init(memorynodes.NewRegistry(concepts)); err != nil {
		t.Fatal("boot synthetic declarations", err)
	}
	b := Binding{Account: "v1:accounts:account:a", Site: "v1:deployables:site:b", Package: "v1:deployables:package:p", Deployable: "desk", Domain: "gatefixture"}
	resolve := func() (*Policy, error) {
		encoded, err := json.Marshal([]Binding{b})
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("MEMQL_SITE_ACCESS", string(encoded))
		return Resolve(e, b.Site, map[string]any{"status": "live", "accountId": b.Account, "packageId": b.Package, "packageDeployableName": b.Deployable})
	}
	if _, err := resolve(); err == nil {
		t.Fatal("unapproved runtime source")
	}
	b.Manifest = Digest("queries.memql=" + Digest(declaration) + "\nmutations.memql=" + Digest(mutation) + "\n")
	p, err := resolve()
	if err != nil || len(p.Calls) != 2 {
		t.Fatal("real engine policy", err)
	}
	code := Code{Gate: "reports", ID: "case"}
	for name, kind := range map[string]string{"reports": "query", "submitBrief": "mutation"} {
		q, ok := p.statement(code, name, map[string]any{"topic": "a test"})
		if !ok {
			t.Fatal("could not render", name)
		}
		expr, err := parser.ParseExpression(q)
		call, ok := expr.(*parser.FunctionCallExpr)
		if err != nil || !ok || call.Kind != kind || call.Name != "gatefixture."+name || call.Args["siteId"] != b.Site || call.Args["accessCodeId"] != code.ID {
			t.Fatal("runtime parse", name, err)
		}
	}
	if _, ok := p.statement(code, "submitBrief", map[string]any{"topic": "more than twelve"}); ok {
		t.Fatal("loaded limit ignored")
	}
	if err := os.WriteFile(filepath.Join(dir, "queries.memql"), []byte(strings.Replace(declaration, "reports", "other", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolve(); err == nil {
		t.Fatal("gate drift accepted after engine boot")
	}
}

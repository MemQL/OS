package live

// wholesale_fields_test.go -- the rules a store's declared fields keep are
// held twice: by the shopper surface, which judges the fields of every form,
// and by wholesale/fields, which os-deploy links without the server. These
// tests hold the two to one another, and wholesale/fields to its boundary.

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"os/exec"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/wholesale"
	"github.com/MemQL/OS/wholesale/fields"
)

// literalsOf are the string literals of the package-level var name in file:
// a map's keys, or a list's members.
func literalsOf(t *testing.T, file, name string) []string {
	t.Helper()
	parsed, err := goparser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range parsed.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok || len(value.Names) != 1 || value.Names[0].Name != name || len(value.Values) != 1 {
				continue
			}
			literal, ok := value.Values[0].(*ast.CompositeLit)
			if !ok {
				t.Fatalf("%s: %s is not a composite literal", file, name)
			}
			var out []string
			for _, elt := range literal.Elts {
				if kv, ok := elt.(*ast.KeyValueExpr); ok {
					elt = kv.Key
				}
				lit, ok := elt.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("%s: %s holds %T, want string literals", file, name, elt)
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, s)
			}
			slices.Sort(out)
			return out
		}
	}
	t.Fatalf("%s declares no var %s", file, name)
	return nil
}

// bounded is a numeric field from minimum to maximum.
func bounded(name string, minimum, maximum int) fields.Field {
	return fields.Field{Name: name, Numeric: true, Minimum: &minimum, Maximum: &maximum}
}

// TestTheDeclaredFieldsKeepTheShopperSurfacesRules: whatever the shopper
// surface refuses of a store's declaration, wholesale/fields refuses too, so
// os-deploy never stores a declaration every post would then fail on. The
// twin lists are one list, and the twin bounds one bound.
func TestTheDeclaredFieldsKeepTheShopperSurfacesRules(t *testing.T) {
	stamped := literalsOf(t, "deployables/shopper/registry.go", "reserved")
	if twin := literalsOf(t, "wholesale/fields/fields.go", "stamped"); !slices.Equal(twin, stamped) {
		t.Fatalf("wholesale/fields stamps %v, the shopper surface %v", twin, stamped)
	}
	form, ok := shopper.FormFor(wholesale.Domain, "application")
	if !ok {
		t.Fatal("the application form is not declared")
	}
	surface := func(decl []fields.Field) error { return shopper.CheckExtraFields(form, wholesale.Surface(decl)) }

	numberWithFormat := bounded("branches", 1, 9)
	numberWithFormat.Format = shopper.FormatEmail
	refusedByBoth := map[string][]fields.Field{
		"the argument the values travel in": {{Name: shopper.ExtraArg}},
		"a field of the application":        {{Name: "companyName"}},
		"a name declared twice":             {{Name: "notes"}, {Name: "notes"}},
		"a negative maxLength":              {{Name: "notes", MaxLength: -1}},
		"an unknown format":                 {{Name: "notes", Format: "uri"}},
		"a format on a number":              {numberWithFormat},
		"a format on an enum":               {{Name: "segment", Enum: []string{"A"}, Format: shopper.FormatEmail}},
		"a number with an enum":             {{Name: "segment", Numeric: true, Minimum: new(int), Maximum: new(int), Enum: []string{"1"}}},
		"a minimum above the maximum":       {bounded("branches", 5, 1)},
	}
	for _, name := range stamped {
		refusedByBoth["the stamped "+name] = []fields.Field{{Name: name}}
		if !shopper.IsReserved(name) {
			t.Errorf("the shopper surface does not reserve %s", name)
		}
	}
	for _, keyword := range []string{"in", "not", "nil", "where", "startsWith", "func", "for", "range", "if", "else",
		"switch", "case", "default", "continue", "break", "return", "retry", "when", "as", "use", "import", "has"} {
		refusedByBoth["the keyword "+keyword] = []fields.Field{{Name: keyword}}
	}
	for label, decl := range refusedByBoth {
		if surface(decl) == nil {
			t.Errorf("%s: the shopper surface accepts it", label)
		}
		if fields.Check(decl) == nil {
			t.Errorf("%s: wholesale/fields accepts it, and every post would fail on it", label)
		}
	}

	// Stricter than the surface: these the surface takes and the app does not.
	stricter := map[string][]fields.Field{
		"a capital first":            {{Name: "Segment"}},
		"an underscore":              {{Name: "tax_id"}},
		"maxLength past the surface": {{Name: "notes", MaxLength: shopper.DefaultMaxLength + 1}},
		"an unbounded number":        {{Name: "branches", Numeric: true}},
		"a sealed number":            {{Name: "branches", Numeric: true, Minimum: new(int), Maximum: new(int), Sealed: true}},
		"an empty enum":              {{Name: "segment", Enum: []string{}}},
	}
	for label, decl := range stricter {
		if fields.Check(decl) == nil {
			t.Errorf("%s: wholesale/fields accepts it", label)
		}
	}

	good := []fields.Field{
		{Name: "segment", Required: true, Enum: []string{"A", "B"}},
		bounded("branches", 1, 9999),
		{Name: "contact", Format: shopper.FormatEmail, MaxLength: shopper.DefaultMaxLength},
		{Name: "digest", Format: shopper.FormatSHA256},
		{Name: "taxId", MaxLength: 20, Sealed: true},
	}
	if err := fields.Check(good); err != nil {
		t.Fatalf("wholesale/fields: %v", err)
	}
	if err := surface(good); err != nil {
		t.Fatalf("the shopper surface: %v", err)
	}
	many := make([]fields.Field, fields.Max)
	for i := range many {
		many[i] = fields.Field{Name: fmt.Sprintf("field%d", i+1)}
	}
	if fields.Check(many) != nil || fields.Check(append(many, fields.Field{Name: "more"})) == nil {
		t.Errorf("wholesale/fields does not take exactly %d fields", fields.Max)
	}

	// The form's own fields are the pack's.
	own := slices.Clone(form.Fields)
	for i := range own {
		own[i].Description = ""
	}
	if !reflect.DeepEqual(own, wholesale.Surface(fields.Pack)) {
		t.Fatalf("the form's own fields are %+v, the pack's %+v", own, wholesale.Surface(fields.Pack))
	}
}

// TestTheDeclaredFieldsLinkNoServer: wholesale/fields imports the Engine's
// DSL parser and the standard library and nothing more, and os-deploy links
// neither the shopper surface nor the app, so os-deploy can read and check a
// declaration through the public SDK alone.
func TestTheDeclaredFieldsLinkNoServer(t *testing.T) {
	deps := func(pkg string) []string {
		out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", pkg).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", pkg, err, out)
		}
		return strings.Fields(string(out))
	}
	parser := deps("github.com/MemQL/Engine/component/language/parser")
	for _, dep := range deps("./wholesale/fields") {
		if dep != "github.com/MemQL/OS/wholesale/fields" && !slices.Contains(parser, dep) {
			t.Errorf("wholesale/fields depends on %s", dep)
		}
	}
	for _, dep := range deps("./cmd/os-deploy") {
		if dep == "github.com/MemQL/OS/deployables/shopper" || dep == "github.com/MemQL/OS/wholesale" ||
			dep == "github.com/MemQL/Engine/component/memql" {
			t.Errorf("os-deploy links %s", dep)
		}
	}
}

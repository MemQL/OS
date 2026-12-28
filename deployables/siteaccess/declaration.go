// Package siteaccess binds a deployed site's reviewed, server-only calls to
// visitor passes. A package cannot configure this boundary from its own files.
package siteaccess

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
)

type Binding struct {
	Account, Site, Package, Deployable, Domain string
	// A runtime domain lives on disk. Pin the reviewed gate files before
	// booting it. Hash the lines "filename=hexSHA256(body)\n", queries.memql
	// then mutations.memql, skipping absent files. Use lowercase hex.
	Manifest string `json:",omitempty"`
}
type Policy struct {
	Binding
	Scope string
	Gates []string
	Calls map[string]call
}
type call struct {
	Gate, statement string
	fields          map[string]bool
	validate        func(map[string]any) error
}

var (
	// Denied is what is not theirs to do, or is so no longer. Whatever else a Store ends
	// with, the database could not do.
	Denied     = errors.New("site access unavailable")
	denied     = Denied
	word       = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9_]{0,63}$")
	gateName   = regexp.MustCompile("^[a-z][a-z0-9-]{0,39}$")
	targetName = regexp.MustCompile("^[a-z][a-z0-9-]{0,62}$")
	// Match the canonical row binding before NormaliseAll rewrites it.
	signature = regexp.MustCompile(`(?m)^[ \t]*(query|mutation)[ \t]+([A-Za-z_][A-Za-z0-9_]*)[ \t]+([A-Za-z_][A-Za-z0-9_]*)[ \t]*\{`)
)

func Enabled() bool { return os.Getenv("MEMQL_SITE_ACCESS") != "" }

// Resolve requires a unique operator binding and the active package identity.
// No mapping is the ordinary, unconfigured state. A broken mapping is an error.
func Resolve(e *memql.MemQLEngine, id string, fields map[string]any) (*Policy, error) {
	if !Enabled() {
		return nil, nil
	}
	var list []Binding
	if json.Unmarshal([]byte(os.Getenv("MEMQL_SITE_ACCESS")), &list) != nil {
		return nil, denied
	}
	var match *Binding
	for _, b := range list {
		if b.Site != id {
			continue
		}
		if match != nil || fields["accountId"] != b.Account || fields["packageId"] != b.Package || fields["packageDeployableName"] != b.Deployable || fields["status"] != "live" || fields["deleted"] == true || !strings.HasPrefix(b.Account, "v1:accounts:account:") || !strings.HasPrefix(b.Package, "v1:deployables:package:") || !strings.HasPrefix(id, "v1:deployables:site:") || !word.MatchString(b.Domain) || !targetName.MatchString(b.Deployable) || dsl.PackDomainDisabled(b.Domain) {
			return nil, denied
		}
		match = &b
	}
	if match == nil {
		return nil, nil
	}
	if e == nil || e.Functions() == nil {
		return nil, denied
	}
	return loadPolicy(*match, dsl.Tree(), e.Functions().Lookup)
}

// The Engine pin recognizes the annotation but does not enforce it. Require
// serverOnly in BOTH the declaration and the actual registered construct.
// A client-origin call can never enter one of these functions directly.
func loadPolicy(b Binding, tree fs.FS, lookup func(string) (*memql.Function, bool)) (*Policy, error) {
	p := &Policy{Binding: b, Calls: map[string]call{}}
	manifest, _ := json.Marshal(b)
	runtime := dsl.SourceOf(tree, b.Domain+"/queries.memql") == dsl.SourceRuntime
	if runtime && !hex64.MatchString(b.Manifest) {
		return nil, denied
	}
	var files strings.Builder
	for _, kind := range []string{"query", "mutation"} {
		base := map[string]string{"query": "queries.memql", "mutation": "mutations.memql"}[kind]
		file := b.Domain + "/" + base
		src, err := fs.ReadFile(tree, file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, denied
		}
		digest := Digest(string(src))
		files.WriteString(base + "=" + digest + "\n")
		manifest = append(manifest, []byte(file+digest)...)
		if !strings.Contains(string(src), "@accessGate") {
			continue
		}
		// Use the loader's declaration boundaries and imports. Parsing the
		// entire file here could attach a detached annotation to another call.
		for _, piece := range memql.ExtractFunctionSlices(string(src)) {
			if !strings.Contains(piece.Source, "@accessGate") {
				continue
			}
			normalized, err := parser.NormaliseAll(piece.Source)
			if err != nil {
				return nil, denied
			}
			f, err := parser.ParseFile(normalized)
			if err != nil || len(f.Definitions) != 1 {
				return nil, denied
			}
			fn, ok := f.Definitions[0].(*parser.FunctionDef)
			if !ok || fn.Name != piece.Name || fn.Type != piece.Kind {
				return nil, denied
			}
			var gate, deploy string
			server := false
			for _, a := range fn.Attributes {
				switch a.Name {
				case "serverOnly":
					server = true
				case parser.AttrAccessGate:
					if deploy != "" || len(a.Args) != 2 || len(a.ArgKeys) != 2 {
						return nil, denied
					}
					deploy, _ = a.Args["deployable"].(string)
					gate, _ = a.Args["gate"].(string)
					if !targetName.MatchString(deploy) || !gateName.MatchString(gate) || gate == "calls-testers" {
						return nil, denied
					}
				}
			}
			if deploy != b.Deployable {
				continue
			}
			bound := signature.FindAllStringSubmatch(parser.BlankComments(piece.Source), -1)
			if len(bound) != 1 || bound[0][1] != kind || bound[0][3] != fn.Name || !fn.Enabled || !server || string(fn.Type) != kind || !word.MatchString(fn.Name) || fn.ArgsSchema == nil {
				return nil, denied
			}
			name := memql.QualifyConstruct(b.Domain, fn.Name)
			loaded, ok := lookup(name)
			if !ok || loaded == nil || loaded.Name != fn.Name || loaded.Origin != "unified:"+file || loaded.IsBuiltin() ||
				!loaded.Enabled || !loaded.ServerOnly || loaded.FunctionKind != kind || loaded.BoundConcept != "v1:"+b.Domain+":"+bound[0][2] ||
				loaded.RequiresRank != "" || loaded.RequiresCapability != (memql.CapabilityRequirement{}) ||
				kind == "query" && (fn.CacheTTL != "0" || loaded.CacheTTL != "0") ||
				loaded.ArgsSchema == nil || len(loaded.ArgsSchema.Fields) != len(fn.ArgsSchema.Fields) ||
				!reflect.DeepEqual(fn.ArgsSchema.AdditionalProperties, loaded.ArgsSchema.AdditionalProperties) {
				return nil, denied
			}
			c := call{Gate: gate, statement: kind + " " + name, fields: map[string]bool{}, validate: loaded.SnapshotArgumentValidator()}
			// Some dotted names denote collection methods. They are not
			// callable constructs even if the registry has an exact match.
			expr, err := parser.ParseExpression(c.statement + "()")
			invocation, ok := expr.(*parser.FunctionCallExpr)
			if err != nil || !ok || invocation.Name != name || invocation.Kind != kind {
				return nil, denied
			}
			for i, field := range fn.ArgsSchema.Fields {
				if !sameField(field, loaded.ArgsSchema.Fields[i]) {
					return nil, denied
				}
				if _, exists := c.fields[field.Name]; exists || !word.MatchString(field.Name) {
					return nil, denied
				}
				c.fields[field.Name] = !field.Optional
			}
			if !c.fields["siteId"] || !c.fields["accessCodeId"] {
				return nil, denied
			}
			if _, exists := p.Calls[fn.Name]; exists {
				return nil, denied
			}
			p.Calls[fn.Name] = c
			if !slices.Contains(p.Gates, gate) {
				p.Gates = append(p.Gates, gate)
			}
		}
	}
	if len(p.Calls) == 0 || b.Manifest != "" && b.Manifest != Digest(files.String()) {
		return nil, denied
	}
	slices.Sort(p.Gates)
	p.Scope = Digest(string(manifest))
	return p, nil
}

// The visitor protocol accepts scalar values only. Reject an unexpected
// field shape, changed constraint or secret even when the name still matches.
func sameField(field *parser.ArgsField, loaded *memql.FunctionArgsField) bool {
	if field == nil || loaded == nil || loaded.Secret || loaded.Redact || field.Items != nil || loaded.Items != nil ||
		len(field.Nested) != 0 || len(loaded.Nested) != 0 || field.Type == "object" || field.Type == "array" {
		return false
	}
	switch field.Name {
	case "accountId", "siteId", "accessCodeId", "accessGate", "accessCodeLabel", "accessSubject":
		if field.Type != "string" {
			return false
		}
	case "accessGuest":
		if field.Type != "bool" {
			return false
		}
	}
	return field.Name == loaded.Name && field.Type == loaded.Type && field.Optional == loaded.Optional &&
		field.Format == loaded.Format && field.Pattern == loaded.Pattern && field.MaxLength == loaded.MaxLength &&
		reflect.DeepEqual(field.Minimum, loaded.Minimum) && reflect.DeepEqual(field.Maximum, loaded.Maximum) &&
		reflect.DeepEqual(field.Enum, loaded.Enum) && reflect.DeepEqual(field.AdditionalProperties, loaded.AdditionalProperties)
}

func (p *Policy) statement(code Code, name string, args map[string]any) (string, bool) {
	c, ok := p.Calls[name]
	if !ok || c.Gate != code.Gate {
		return "", false
	}
	trusted := map[string]any{"accountId": p.Account, "accessCodeId": code.ID, "siteId": p.Site, "accessGate": code.Gate, "accessGuest": code.Guest, "accessCodeLabel": code.Label, "accessSubject": code.Subject}
	values := map[string]any{}
	for k, v := range args {
		if _, reserved := trusted[k]; reserved {
			return "", false
		}
		if _, declared := c.fields[k]; !declared {
			return "", false
		}
		switch v.(type) {
		case bool, string, float64:
			values[k] = v
		default:
			return "", false
		}
	}
	for k, required := range c.fields {
		if v, ok := trusted[k]; ok {
			values[k] = v
		}
		if _, ok := values[k]; required && !ok {
			return "", false
		}
	}
	if c.validate == nil || c.validate(values) != nil {
		return "", false
	}
	q, err := parser.RenderCall(c.statement, values)
	return q, err == nil
}

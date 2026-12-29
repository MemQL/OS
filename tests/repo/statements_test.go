package repo

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// composed are the statements that are made otherwise than TestNoArgumentReachesAStatementAsText
// knows of, by file and by what is passed, each with why no argument of a caller is text in it.
var composed = map[string]string{
	"deployables/siteaccess/http.go: statement": "h.run is given what the reviewed gate of the website makes of a form, by its own names and with RenderCall",
	"interface/store/rows.go: concept":          "each caller of row names one of the store's own concepts",
	"people/provider.go: statement":             "ask is given what call has made with RenderCall",
	"cmd/memql-owner/ticket.go: text":           "the owner's own program, which passes on what it has rendered",
}

// What an app asks the engine for is a text. A value of whoever calls the app may stand in it as a
// value alone, quoted, or it could say something else than the app does, with the app's rights. So
// each text is made of what stands in the source, by parser.RenderCall, or with a value that
// parser.QuoteString or json.Marshal has quoted.
func TestNoArgumentReachesAStatementAsText(t *testing.T) {
	files, found := token.NewFileSet(), 0
	unused := map[string]bool{}
	for at := range composed {
		unused[at] = true
	}
	err := filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name := entry.Name(); entry.IsDir() && (name == "testdata" || name == "node_modules" || name != ".." && strings.HasPrefix(name, ".")) {
			return fs.SkipDir
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			return err
		}
		name, err := filepath.Rel("../..", path)
		if err != nil {
			return err
		}
		statements, problems := textsIn(file)
		found += statements
		for _, p := range problems {
			key := filepath.ToSlash(name) + ": " + p.what
			if composed[key] == "" {
				t.Errorf("%s: %s: %s", files.Position(p.at), p.what, p.why)
			}
			delete(unused, key)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found < 30 {
		t.Errorf("only %d statements were found, so this looks in the wrong place", found)
	}
	for at := range unused {
		t.Errorf("%s is no longer passed: take it off composed", at)
	}
}

type textProblem struct {
	at        token.Pos
	what, why string
}

// textsIn counts the statements that a file runs, and says which of them it can't tell to be safe.
func textsIn(file *ast.File) (statements int, problems []textProblem) {
	constants := map[string]bool{}
	for _, d := range file.Decls {
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.CONST {
			for _, s := range g.Specs {
				for _, n := range s.(*ast.ValueSpec).Names {
					constants[n.Name] = true
				}
			}
		}
	}
	for _, d := range file.Decls {
		f, ok := d.(*ast.FuncDecl)
		if !ok || f.Body == nil {
			continue
		}
		ast.Inspect(f.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch name := calledName(call); {
			case (name == "Execute" || name == "ExecuteNamed") && len(call.Args) >= 2 && !isTemplate(call):
				statements++
				// A runner that stands before another passes on what it was given, and whoever
				// gave it is looked at where they run it.
				if own, ok := call.Args[len(call.Args)-1].(*ast.Ident); ok && f.Name.Name == name && isParameter(f.Type, own.Name) {
					return true
				}
				for _, part := range unsafeParts(call.Args[len(call.Args)-1], f, constants) {
					problems = append(problems, textProblem{part.Pos(), textOf(part), "a statement is made with parser.RenderCall, and a value in it is quoted with parser.QuoteString"})
				}
			case name == "WalkQueryPages" && len(call.Args) == 5:
				statements++
				for _, part := range unsafeParts(call.Args[2], f, constants) {
					problems = append(problems, textProblem{part.Pos(), textOf(part), "a statement is made with parser.RenderCall, and a value in it is quoted with parser.QuoteString"})
				}
			case name == "RenderCall" && len(call.Args) == 2:
				for _, part := range parts(call.Args[0]) {
					switch part := part.(type) {
					case *ast.BasicLit, *ast.Ident, *ast.SelectorExpr:
						continue
					case *ast.CallExpr:
						if calledName(part) == "CallPrefix" {
							continue
						}
					}
					problems = append(problems, textProblem{part.Pos(), textOf(part), "the name of a call is no argument of a caller"})
				}
			}
			return true
		})
		problems = append(problems, passedOnWhole(f)...)
	}
	return statements, problems
}

// passedOnWhole are the calls that a handler makes with the very arguments that it was given, or with
// a copy of them: RenderCall itself, or a function of the app that is told the operation by its name
// and hands them on to it. Their names are text in the statement, and any name can be among them.
func passedOnWhole(f *ast.FuncDecl) (problems []textProblem) {
	look := func(params *ast.FieldList, body *ast.BlockStmt) {
		if params == nil || len(params.List) != 3 || len(params.List[1].Names) != 1 {
			return
		}
		if count, ok := params.List[2].Type.(*ast.Ident); !ok || count.Name != "int" {
			return
		}
		if _, ok := params.List[1].Type.(*ast.MapType); !ok {
			return
		}
		given := map[string]bool{params.List[1].Names[0].Name: true}
		whole := func(e ast.Expr) bool {
			if call, ok := e.(*ast.CallExpr); ok && textOf(call.Fun) == "maps.Clone" && len(call.Args) == 1 {
				e = call.Args[0]
			}
			name, ok := e.(*ast.Ident)
			return ok && given[name.Name]
		}
		ast.Inspect(body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				for i, left := range n.Lhs {
					if name, ok := left.(*ast.Ident); ok && len(n.Lhs) == len(n.Rhs) && whole(n.Rhs[i]) {
						given[name.Name] = true
					}
				}
			case *ast.CallExpr:
				named := calledName(n) == "RenderCall"
				for _, arg := range n.Args {
					if named && whole(arg) {
						problems = append(problems, textProblem{n.Pos(), textOf(arg), "a handler names the arguments that it passes on"})
					}
					text, ok := arg.(*ast.BasicLit)
					named = named || ok && text.Kind == token.STRING
				}
			}
			return true
		})
	}
	look(f.Type.Params, f.Body)
	ast.Inspect(f.Body, func(n ast.Node) bool {
		if inner, ok := n.(*ast.FuncLit); ok {
			look(inner.Type.Params, inner.Body)
		}
		return true
	})
	return problems
}

// unsafeParts are the parts of a text that are neither in the source nor quoted.
func unsafeParts(text ast.Expr, f *ast.FuncDecl, constants map[string]bool) (unsafe []ast.Expr) {
	for _, part := range parts(text) {
		switch part := part.(type) {
		case *ast.BasicLit:
			continue
		case *ast.CallExpr:
			name := calledName(part)
			if name == "QuoteString" || name == "string" && len(part.Args) == 1 && comesFrom(f, part.Args[0], "Marshal") {
				continue
			}
		case *ast.Ident:
			if constants[part.Name] || comesFrom(f, part, "RenderCall", "statement") {
				continue
			}
		}
		unsafe = append(unsafe, part)
	}
	return unsafe
}

// comesFrom is whether a variable of this function has its value from these calls and from nothing
// else.
func comesFrom(f *ast.FuncDecl, variable ast.Expr, calls ...string) bool {
	name, ok := variable.(*ast.Ident)
	if !ok || isParameter(f.Type, name.Name) {
		return false
	}
	from, other := false, false
	ast.Inspect(f.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			// The variable is another one where a function in it has a parameter of that name.
			other = other || isParameter(n.Type, name.Name) && n.Pos() <= name.Pos() && name.Pos() <= n.End()
		case *ast.AssignStmt:
			for i, left := range n.Lhs {
				if id, ok := left.(*ast.Ident); !ok || id.Name != name.Name {
					continue
				}
				call, isCall := n.Rhs[min(i, len(n.Rhs)-1)].(*ast.CallExpr)
				if isCall && i == 0 && n.Tok != token.ADD_ASSIGN && slices.Contains(calls, calledName(call)) {
					from = true
				} else {
					other = true
				}
			}
		}
		return true
	})
	return from && !other
}

func parts(text ast.Expr) []ast.Expr {
	switch text := text.(type) {
	case *ast.ParenExpr:
		return parts(text.X)
	case *ast.BinaryExpr:
		return append(parts(text.X), parts(text.Y)...)
	}
	return []ast.Expr{text}
}

func isParameter(f *ast.FuncType, name string) bool {
	return slices.ContainsFunc(f.Params.List, func(field *ast.Field) bool {
		return slices.ContainsFunc(field.Names, func(n *ast.Ident) bool { return n.Name == name })
	})
}

func calledName(call *ast.CallExpr) string {
	switch f := call.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

// isTemplate is whether this fills in a template, which is no statement: that writes to somewhere.
func isTemplate(call *ast.CallExpr) bool {
	to, ok := call.Args[0].(*ast.UnaryExpr)
	return ok && to.Op == token.AND
}

func textOf(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return textOf(e.X) + "." + e.Sel.Name
	case *ast.CallExpr:
		return textOf(e.Fun) + "(…)"
	case *ast.IndexExpr:
		return textOf(e.X) + "[…]"
	}
	return fmt.Sprintf("%T", e)
}

func TestAComposedStatementIsSeen(t *testing.T) {
	for body, seen := range map[string]bool{
		`q, err := parser.RenderCall("query a", x); e.Execute(ctx, q)`:    false,
		`e.Execute(ctx, "concept==a && name=="+parser.QuoteString(who))`:  false,
		`b, _ := json.Marshal(who); e.Execute(ctx, "row.id=="+string(b))`: false,
		`e.Execute(ctx, "concept==a && name=="+who)`:                      true,
		`e.Execute(ctx, who)`:                                                                      true,
		`e.Execute(ctx, fmt.Sprintf("name==%q", who))`:                                             true,
		`q, _ := parser.RenderCall("query a", x); q += who; e.Execute(ctx, q)`:                     true,
		`q, _ := parser.RenderCall("query a", x); if a { q = who }; e.Execute(ctx, q)`:             true,
		`b := []byte(who); e.Execute(ctx, "row.id=="+string(b))`:                                   true,
		`q, _ := parser.RenderCall("query "+text(args, "name"), x); e.Execute(ctx, q)`:             true,
		`q, _ := parser.RenderCall("query a", args); e.Execute(ctx, q)`:                            true,
		`memql.WalkQueryPages(ctx, e.Execute, "query a()", 9, see)`:                                false,
		`q, _ := parser.RenderCall("query a", x); memql.WalkQueryPages(ctx, e.Execute, q, 9, see)`: false,
		`memql.WalkQueryPages(ctx, e.Execute, "name=="+who, 9, see)`:                               true,
		`s.write(ctx, "setThing", map[string]any{"id": text(args, "id")})`:                         false,
		`s.write(ctx, "setThing", args)`:                                                           true,
		`s.write(ctx, "setThing", maps.Clone(args))`:                                               true,
		`x := maps.Clone(args); x["by"] = who; s.write(ctx, "setThing", x)`:                        true,
		`set := func() error { return s.write(ctx, "setThing", args) }; return set()`:              true,
		`x := args; q, _ := parser.RenderCall("query a", x); e.Execute(ctx, q)`:                    true,
		`q, _ := parser.RenderCall("query a", maps.Clone(args)); e.Execute(ctx, q)`:                true,
		`run := func(q string) { e.Execute(ctx, q) }; q, _ := parser.RenderCall(a, x); run(q)`:     true,
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "a.go", "package a\nfunc handle(ctx C, args map[string]any, _ int) { "+body+" }", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, problems := textsIn(file); (len(problems) > 0) != seen {
			t.Errorf("%s: %v", body, problems)
		}
	}
}

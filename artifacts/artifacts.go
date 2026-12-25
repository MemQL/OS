// Package artifacts is the pages that people open inside their AI assistant, and
// how one is put together for an instance. README.md says how to work on them.
package artifacts

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Page is one page: whose artifacts it is among, the app it is for, and which of
// that app's pages it is.
type Page struct {
	By, App, Name string
	// Folder is where its files are.
	Folder string
	// Sample is what its instance.js says in the repository. The names are made up.
	Sample Instance
}

// Instance is what differs in a page from one instance to the next: what a person
// reads their connector and their assistant called.
type Instance struct{ Connector, Assistant string }

func (p Page) String() string { return p.By + "/" + p.App + "/" + p.Name }

// The two lines of a page's instance.js that differ from instance to instance.
var (
	connectorLine = regexp.MustCompile(`(?m)^export const CONNECTOR = '([^'\\]+)';$`)
	assistantLine = regexp.MustCompile(`(?m)^export const ASSISTANT = '([^'\\]+)';$`)
)

// Pages is every page under root, the folder artifacts/. Each is held to what it
// needs, so that none is there and left out of the tests.
func Pages(root string) ([]Page, error) {
	var pages []Page
	for _, by := range folders(root) {
		if by == "testdata" {
			continue
		}
		if there(root, by, "index.html") {
			return nil, fmt.Errorf("%s/index.html is nowhere a page is looked for: that is <whose>/<app>/<name>/", by)
		}
		for _, app := range folders(root, by) {
			if app == "kit" {
				continue
			}
			if there(root, by, app, "index.html") {
				return nil, fmt.Errorf("%s/%s/index.html is nowhere a page is looked for: that is <whose>/<app>/<name>/", by, app)
			}
			for _, name := range folders(root, by, app) {
				p := Page{By: by, App: app, Name: name, Folder: filepath.Join(root, by, app, name)}
				if err := p.check(); err != nil {
					return nil, fmt.Errorf("%s %w", p, err)
				}
				pages = append(pages, p)
			}
		}
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("there is no page in %s", root)
	}
	return pages, nil
}

func (p *Page) check() error {
	if !there(p.Folder, "index.html") {
		return errors.New("has no index.html")
	}
	if there(p.Folder, "kit") {
		return errors.New("has a kit of its own, where the shared one goes")
	}
	if tests, _ := filepath.Glob(filepath.Join(p.Folder, "test", "*.test.mjs")); len(tests) == 0 {
		return errors.New("has no test/*.test.mjs")
	}
	text, err := os.ReadFile(filepath.Join(p.Folder, "instance.js"))
	if err != nil {
		return errors.New("has no instance.js")
	}
	connector, assistant := connectorLine.FindAllSubmatch(text, -1), assistantLine.FindAllSubmatch(text, -1)
	if len(connector) != 1 {
		return errors.New("needs the line export const CONNECTOR = '<name>'; in its instance.js, once")
	}
	if len(assistant) != 1 {
		return errors.New("needs the line export const ASSISTANT = '<name>'; in its instance.js, once")
	}
	p.Sample = Instance{Connector: string(connector[0][1]), Assistant: string(assistant[0][1])}
	return nil
}

// PutTogether writes the page as it is published into a folder, in place of what is
// there: its own files at the top without test/, what is shared in kit/, and both
// names in instance.js. A page can say something before its scripts run, so where its
// HTML has the assistant's name of the sample, it gets the one given here. It answers
// the names of the files.
func (p Page) PutTogether(in Instance, into string) ([]string, error) {
	if err := cmp.Or(named("the connector", in.Connector), named("the assistant", in.Assistant)); err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	if err := collect(files, p.Folder, "", "test"); err != nil {
		return nil, err
	}
	if kit := filepath.Join(p.Folder, "..", "..", "kit"); there(kit) {
		if err := collect(files, kit, "kit", ""); err != nil {
			return nil, err
		}
	}
	quote := func(name string) string { return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(name) + "'" }
	files["instance.js"] = connectorLine.ReplaceAllLiteral(files["instance.js"], []byte("export const CONNECTOR = "+quote(in.Connector)+";"))
	files["instance.js"] = assistantLine.ReplaceAllLiteral(files["instance.js"], []byte("export const ASSISTANT = "+quote(in.Assistant)+";"))
	for name, text := range files {
		if filepath.Ext(name) == ".html" {
			files[name] = bytes.ReplaceAll(text, []byte(html.EscapeString(p.Sample.Assistant)), []byte(html.EscapeString(in.Assistant)))
		}
	}

	if err := os.RemoveAll(into); err != nil {
		return nil, err
	}
	var names []string
	for name, text := range files {
		file := filepath.Join(into, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(file, text, 0o644); err != nil {
			return nil, err
		}
		names = append(names, filepath.ToSlash(name))
	}
	slices.Sort(names)
	return names, nil
}

// named answers what is wrong with a name that people read on the page.
func named(whose, name string) error {
	switch {
	case name == "":
		return fmt.Errorf("say what %s is called", whose)
	case strings.TrimSpace(name) != name:
		return fmt.Errorf("the name %q of %s begins or ends with a blank", name, whose)
	case !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }):
		return fmt.Errorf("the name %q of %s has a character that does not show", name, whose)
	}
	return nil
}

// collect reads every file under a folder, by the name it gets, without what hides
// behind a dot and without the folder left out.
func collect(files map[string][]byte, folder, under, without string) error {
	return filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(folder, path)
		switch {
		case err != nil || name == ".":
			return err
		case d.IsDir() && (name == without || strings.HasPrefix(d.Name(), ".")):
			return fs.SkipDir
		case d.IsDir() || strings.HasPrefix(d.Name(), "."):
			return nil
		case !d.Type().IsRegular():
			return fmt.Errorf("%s is no file of its own", path)
		}
		files[filepath.Join(under, name)], err = os.ReadFile(path)
		return err
	})
}

// folders are the names of the folders in one, without what hides behind a dot.
func folders(path ...string) (names []string) {
	entries, _ := os.ReadDir(filepath.Join(path...))
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	return names
}

func there(path ...string) bool {
	_, err := os.Stat(filepath.Join(path...))
	return err == nil
}

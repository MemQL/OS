package artifacts

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const sample = "// The names.\nexport const CONNECTOR = 'MemQL - Sample';\nexport const ASSISTANT = 'Sample Helper';\n"

var names = Instance{Connector: "MemQL - Example LLC", Assistant: "Helper"}

// tree is a folder with these files in it.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// whole is a folder of artifacts with one page in it, and what is added to that or,
// where the text is "gone", left out of it.
func whole(more map[string]string) map[string]string {
	files := map[string]string{
		"README.md":                       "About all of it.",
		"testdata/browser/package.json":   "{}",
		"maker/kit/kit.css":               "body {}\r\n",
		"maker/kit/live.js":               "export {};",
		"maker/fleet/one/index.html":      "<!DOCTYPE html>\n<p>Sample Helper may ask.</p>\r\n",
		"maker/fleet/one/instance.js":     sample,
		"maker/fleet/one/marks/a.svg":     "<svg/>",
		"maker/fleet/one/.DS_Store":       "of the Finder",
		"maker/fleet/one/test/a.test.mjs": "",
		"maker/fleet/one/test/door.js":    "",
	}
	maps.Copy(files, more)
	maps.DeleteFunc(files, func(_, text string) bool { return text == "gone" })
	return files
}

// read is every file under a folder, by its path from there.
func read(t *testing.T, folder string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(folder, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		text, err := os.ReadFile(path)
		name, _ := filepath.Rel(folder, path)
		files[filepath.ToSlash(name)] = string(text)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func only(t *testing.T, files map[string]string) Page {
	t.Helper()
	pages, err := Pages(tree(t, files))
	if err != nil || len(pages) != 1 {
		t.Fatalf("one page is there, found %v, %v", pages, err)
	}
	return pages[0]
}

func TestAPageIsPutTogetherForAnInstance(t *testing.T) {
	page := only(t, whole(nil))
	if page.By != "maker" || page.App != "fleet" || page.Name != "one" || page.Sample != (Instance{"MemQL - Sample", "Sample Helper"}) {
		t.Errorf("the page is %+v", page)
	}
	into := filepath.Join(t.TempDir(), "a", "page")
	files, err := page.PutTogether(names, into)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"index.html":  "<!DOCTYPE html>\n<p>Helper may ask.</p>\r\n",
		"instance.js": "// The names.\nexport const CONNECTOR = 'MemQL - Example LLC';\nexport const ASSISTANT = 'Helper';\n",
		"marks/a.svg": "<svg/>",
		"kit/kit.css": "body {}\r\n",
		"kit/live.js": "export {};",
	}
	if got := read(t, into); !maps.Equal(got, want) {
		t.Errorf("put together is\n%q, want\n%q", got, want)
	}
	if !slices.Equal(files, slices.Sorted(maps.Keys(want))) {
		t.Errorf("it names %q", files)
	}
}

// What an earlier run left is not part of the page.
func TestPutTogetherStartsAfresh(t *testing.T) {
	page := only(t, whole(nil))
	into := tree(t, map[string]string{"old.js": "", "kit/old.js": ""})
	for _, missing := range []Instance{{}, {Connector: "MemQL"}, {Assistant: "Helper"}} {
		if _, err := page.PutTogether(missing, into); err == nil {
			t.Errorf("a page was put together for %+v", missing)
		}
	}
	if got := read(t, into); len(got) != 2 {
		t.Errorf("what is refused changes nothing, but there is %q", got)
	}
	if _, err := page.PutTogether(names, into); err != nil {
		t.Fatal(err)
	}
	if got := read(t, into); len(got) != 5 {
		t.Errorf("there is %q", got)
	}
}

// A name is somebody's, and stays the text that it is, in the script and in the page.
func TestANameStaysAName(t *testing.T) {
	page := only(t, whole(nil))
	for name, as := range map[string][2]string{
		"Joe's":                 {`'Joe\'s'`, "Joe&#39;s"},
		`a\`:                    {`'a\\'`, `a\`},
		`'; alert(1); //`:       {`'\'; alert(1); //'`, "&#39;; alert(1); //"},
		"</p><script>":          {"'</p><script>'", "&lt;/p&gt;&lt;script&gt;"},
		"$1 ${2} “MemQL” أمثلة": {"'$1 ${2} “MemQL” أمثلة'", "$1 ${2} “MemQL” أمثلة"},
	} {
		into := t.TempDir()
		if _, err := page.PutTogether(Instance{name, name}, into); err != nil {
			t.Errorf("%q: %v", name, err)
			continue
		}
		got := read(t, into)
		if want := "// The names.\nexport const CONNECTOR = " + as[0] + ";\nexport const ASSISTANT = " + as[0] + ";\n"; got["instance.js"] != want {
			t.Errorf("%q becomes %q, want %q", name, got["instance.js"], want)
		}
		if want := "<!DOCTYPE html>\n<p>" + as[1] + " may ask.</p>\r\n"; got["index.html"] != want {
			t.Errorf("%q becomes %q, want %q", name, got["index.html"], want)
		}
	}
	for _, name := range []string{"", "  ", " a", "a ", "a\nb", "a\x00b", "a\u2028b", "a\u202eb", "a\xff"} {
		for _, in := range []Instance{{name, "Helper"}, {"MemQL", name}} {
			if _, err := page.PutTogether(in, t.TempDir()); err == nil {
				t.Errorf("%q is taken for the names of an instance", in)
			}
		}
	}
}

func TestSeveralPagesStandBesideEachOther(t *testing.T) {
	pages, err := Pages(tree(t, whole(map[string]string{
		"maker/fleet/two/index.html": "", "maker/fleet/two/instance.js": sample, "maker/fleet/two/test/a.test.mjs": "",
		"other/work/one/index.html": "", "other/work/one/instance.js": sample, "other/work/one/test/a.test.mjs": "",
	})))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range pages {
		got = append(got, p.String())
	}
	if want := []string{"maker/fleet/one", "maker/fleet/two", "other/work/one"}; !slices.Equal(got, want) {
		t.Errorf("the pages are %q, want %q", got, want)
	}
	// Nothing is shared where there is one page.
	files, err := pages[2].PutTogether(names, t.TempDir())
	if want := []string{"index.html", "instance.js"}; err != nil || !slices.Equal(files, want) {
		t.Errorf("without a kit there is %q, %v, want %q", files, err, want)
	}
}

// A page that lacks something would be left out of the tests, or fail in front of
// whoever opens it. So it is said here.
func TestAPageHasWhatItNeeds(t *testing.T) {
	for _, tc := range []struct {
		name, says string
		more       map[string]string
	}{
		{"no index.html", "maker/fleet/one has no index.html", map[string]string{"maker/fleet/one/index.html": "gone"}},
		{"no instance.js", "maker/fleet/one has no instance.js", map[string]string{"maker/fleet/one/instance.js": "gone"}},
		{"no tests", "maker/fleet/one has no test/*.test.mjs", map[string]string{"maker/fleet/one/test/a.test.mjs": "gone"}},
		{"no connector", "the line export const CONNECTOR", map[string]string{"maker/fleet/one/instance.js": "export const ASSISTANT = 'a';\n"}},
		{"no assistant", "the line export const ASSISTANT", map[string]string{"maker/fleet/one/instance.js": "export const CONNECTOR = 'a';\n"}},
		{"both twice", "the line", map[string]string{"maker/fleet/one/instance.js": sample + sample}},
		{"a kit of its own", "kit of its own", map[string]string{"maker/fleet/one/kit/a.js": ""}},
		{"a page one level too high", "maker/index.html", map[string]string{"maker/index.html": ""}},
		{"a page without a version", "maker/fleet/index.html", map[string]string{"maker/fleet/index.html": ""}},
		{"no page at all", "no page", map[string]string{"maker/fleet/one/index.html": "gone", "maker/fleet/one/instance.js": "gone",
			"maker/fleet/one/marks/a.svg": "gone", "maker/fleet/one/.DS_Store": "gone", "maker/fleet/one/test/a.test.mjs": "gone", "maker/fleet/one/test/door.js": "gone"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if pages, err := Pages(tree(t, whole(tc.more))); err == nil || !strings.Contains(err.Error(), tc.says) {
				t.Errorf("found %v, %v, want an error with %q", pages, err, tc.says)
			}
		})
	}
}

// What a link in the folder leads to is not in the repository, and nobody has read it.
func TestALinkIsNotFollowed(t *testing.T) {
	root := tree(t, whole(nil))
	if err := os.Symlink(filepath.Join(root, "README.md"), filepath.Join(root, "maker/fleet/one/notes.md")); err != nil {
		t.Fatal(err)
	}
	pages, err := Pages(root)
	if err != nil || len(pages) != 1 {
		t.Fatalf("one page is there, found %v, %v", pages, err)
	}
	if _, err := pages[0].PutTogether(names, t.TempDir()); err == nil || !strings.Contains(err.Error(), "notes.md") {
		t.Errorf("a link in a page: %v", err)
	}
}

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repository is a small one with three pages, two of them of one name.
func repository(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, page := range []string{"first/fleet/one", "second/fleet/one", "second/work/two"} {
		for name, text := range map[string]string{"index.html": page, "instance.js": "export const CONNECTOR = 'Sample';\nexport const ASSISTANT = 'Sample Helper';\n", "test/a.test.mjs": ""} {
			file := filepath.Join(root, "artifacts", page, name)
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

func TestThePageThatIsNamedIsPutTogether(t *testing.T) {
	// Whoever put it together compares the two names with what they typed.
	const connector, assistant = `Joe's "best" \ shop`, `The "Helper"`
	for _, page := range []struct{ by, app, name, folder string }{
		{"first", "fleet", "one", "first/fleet/one"},
		{"second", "fleet", "one", "second/fleet/one"},
		{"", "work", "two", "second/work/two"}, // there is one of that name, so nobody has to say whose
	} {
		root, out := repository(t), new(strings.Builder)
		env := map[string]string{"BY": page.by, "APP": page.app, "NAME": page.name, "CONNECTOR": connector, "ASSISTANT": assistant, "TYPED": "make artifact"}
		if err := run(t.Context(), root, false, func(name string) string { return env[name] }, out); err != nil {
			t.Fatal(err)
		}
		into := filepath.Join(root, "bin", "artifacts", page.folder)
		index, _ := os.ReadFile(filepath.Join(into, "index.html"))
		instance, _ := os.ReadFile(filepath.Join(into, "instance.js"))
		if string(index) != page.folder || string(instance) != "export const CONNECTOR = 'Joe\\'s \"best\" \\\\ shop';\nexport const ASSISTANT = 'The \"Helper\"';\n" {
			t.Errorf("put together is %q with %q", index, instance)
		}
		// Whoever publishes it reads every file first, so each is named.
		for _, said := range []string{into, connector, assistant, "index.html", "instance.js"} {
			if !strings.Contains(out.String(), said) {
				t.Errorf("it says %q, without %s", out, said)
			}
		}
	}
}

// Where nothing shows how make was called, a name may be another one than was typed.
func TestANameThatCannotBeComparedIsRefused(t *testing.T) {
	root := repository(t)
	env := map[string]string{"APP": "work", "NAME": "two", "CONNECTOR": "MemQL", "ASSISTANT": "Helper", "TYPED": " \n"}
	if err := run(t.Context(), root, false, func(name string) string { return env[name] }, new(strings.Builder)); err == nil || !strings.Contains(err.Error(), "how make was called") {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(root, "bin")); err == nil {
		t.Error("something was put together")
	}
}

func TestWhatIsMissingIsSaid(t *testing.T) {
	const all = "first/fleet/one, second/fleet/one, second/work/two"
	for _, tc := range []struct{ by, app, name, connector, assistant, says string }{
		{"", "", "", "MemQL", "Helper", all},
		{"", "fleet", "two", "MemQL", "Helper", all},
		{"", "fleet", "one", "MemQL", "Helper", "BY"},
		{"first", "work", "two", "MemQL", "Helper", all},
		{"", "..", "work", "MemQL", "Helper", all},
		{"", "work", "two", "", "Helper", "CONNECTOR"},
		{"", "work", "two", "MemQL", "", "ASSISTANT"},
	} {
		root := repository(t)
		env := map[string]string{"BY": tc.by, "APP": tc.app, "NAME": tc.name, "CONNECTOR": tc.connector, "ASSISTANT": tc.assistant}
		err := run(t.Context(), root, false, func(name string) string { return env[name] }, new(strings.Builder))
		if err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%+v: %v", tc, err)
		}
		if _, err := os.Stat(filepath.Join(root, "bin")); err == nil {
			t.Errorf("%+v: something was put together", tc)
		}
	}
}

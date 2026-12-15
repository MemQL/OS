package taste_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/taste"
)

func TestParsePicksAccepts(t *testing.T) {
	got, err := taste.ParsePicks([]byte(`[
		{"kind":"list","step":"layout","shown":["rows","cards"],"chosen":"cards"},
		{"kind":"form","step":"style","shown":["tonal","glass","paper","quiet"],"chosen":null},
		{"kind":"sign-in","step":"colour","shown":["0f9c2d1e-7a51-4b8e-9d3a-1c2b3d4e5f60"]},
		{"kind":"list","step":"room","shown":["compact","normal","roomy"],"chosen":"roomy"}]`))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || *got[0].Chosen != "cards" || got[1].Chosen != nil || got[2].Chosen != nil ||
		got[3].Step != "room" || len(got[1].Shown) != 4 {
		t.Fatalf("read %+v", got)
	}
	if got, err := taste.ParsePicks([]byte(`[]`)); err != nil || len(got) != 0 {
		t.Fatalf("no picks: %v, %v", got, err)
	}
}

func pick(kind, step string, shown []string, chosen string) string {
	c := "null"
	if chosen != "" {
		c = fmt.Sprintf("%q", chosen)
	}
	quoted := make([]string, len(shown))
	for i, s := range shown {
		quoted[i] = fmt.Sprintf("%q", s)
	}
	return fmt.Sprintf(`{"kind":%q,"step":%q,"shown":[%s],"chosen":%s}`, kind, step, strings.Join(quoted, ","), c)
}

func TestParsePicksRefuses(t *testing.T) {
	good := pick("list", "layout", []string{"rows", "cards"}, "rows")
	ids := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("id%d", i)
		}
		return out
	}
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"more than 8192 bytes", "[" + good + "]" + strings.Repeat(" ", 8192), "bytes"},
		{"not JSON", "[" + good, "picks"},
		{"an object", good, "array"},
		{"null", `null`, "array"},
		{"two arrays", `[][]`, "after"},
		{"more than 22 picks", "[" + strings.Repeat(good+",", 22) + good + "]", "23 picks"},
		{"an unknown field", `[{"kind":"list","step":"layout","shown":["rows"],"chosen":null,"at":1}]`, "unknown field"},
		{"no kind", `[{"step":"layout","shown":["rows"]}]`, "kind"},
		{"a kind of 41 characters", "[" + pick(strings.Repeat("k", 41), "layout", []string{"rows"}, "") + "]", "kind"},
		{"a kind with a space", "[" + pick("a list", "layout", []string{"rows"}, "") + "]", "kind"},
		{"an unknown step", "[" + pick("list", "menu", []string{"rows"}, "") + "]", `step "menu"`},
		{"no step", `[{"kind":"list","shown":["rows"]}]`, `step ""`},
		{"nothing shown", "[" + pick("list", "layout", nil, "") + "]", "shown"},
		{"no shown", `[{"kind":"list","step":"layout"}]`, "shown"},
		{"9 shown", "[" + pick("list", "layout", ids(9), "") + "]", "shown"},
		{"an empty id", "[" + pick("list", "layout", []string{"rows", ""}, "") + "]", "id"},
		{"an id of 81 characters", "[" + pick("list", "layout", []string{strings.Repeat("i", 81)}, "") + "]", "id"},
		{"an id with a control character", "[" + pick("list", "layout", []string{"ro\nws"}, "") + "]", "id"},
		{"an id with markup", "[" + pick("list", "layout", []string{"<b>"}, "") + "]", "id"},
		{"chosen in another case", `[{"kind":"list","step":"layout","shown":["rows"],"Chosen":"rows"}]`, `key "Chosen"`},
		{"kind in another case", `[{"Kind":"list","step":"layout","shown":["rows"]}]`, `key "Kind"`},
		{"a repeated field", `[{"kind":"list","kind":"form","step":"layout","shown":["rows"]}]`, `key "kind" repeated`},
		{"a null kind", `[{"kind":null,"step":"layout","shown":["rows"]}]`, "not a string"},
		{"a null shown id", `[{"kind":"list","step":"layout","shown":[null]}]`, "not a string"},
		{"a repeated shown id", "[" + pick("list", "layout", []string{"rows", "cards", "rows"}, "rows") + "]", `"rows" shown twice`},
		{"chosen not shown", "[" + pick("list", "layout", []string{"rows", "cards"}, "table") + "]", `chosen "table"`},
		{"a pick that is not an object", `[1]`, "picks"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := taste.ParsePicks([]byte(c.raw))
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q lacks %q", err, c.want)
			}
		})
	}
}

func TestPicksJSONIsCanonical(t *testing.T) {
	got, err := taste.ParsePicks([]byte(` [ {"step":"style","kind":"list","shown":["a","b"]} ] `))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"kind":"list","step":"style","shown":["a","b"],"chosen":null}]`
	if string(taste.PicksJSON(got)) != want {
		t.Fatalf("JSON %s, want %s", taste.PicksJSON(got), want)
	}
	if string(taste.PicksJSON(nil)) != `[]` {
		t.Fatalf("JSON of no picks: %s", taste.PicksJSON(nil))
	}
}

func TestPlainID(t *testing.T) {
	for _, id := range []string{"a", "rows", "0f9c2d1e-7a51-4b8e", "a_b.c:d/e", strings.Repeat("i", 80)} {
		if !taste.PlainID(id) {
			t.Errorf("PlainID(%q) is false", id)
		}
	}
	for _, id := range []string{"", strings.Repeat("i", 81), "a b", "<b>", "ro\nws", "é", "a\"b"} {
		if taste.PlainID(id) {
			t.Errorf("PlainID(%q) is true", id)
		}
	}
}

func TestParsePicksTakesTheLimits(t *testing.T) {
	long := strings.Repeat("i", 80)
	ids := []string{long, "b", "c", "d", "e", "f", "g", "h"}
	one := pick(strings.Repeat("k", 40), "style", ids, long)
	raw := "[" + strings.Repeat(one+",", 21) + one + "]"
	if len(raw) > 8192 {
		t.Fatalf("the test's picks take %d bytes", len(raw))
	}
	got, err := taste.ParsePicks([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 22 {
		t.Fatalf("%d picks", len(got))
	}
}

package discovery

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// What a person approves shows a name as the text it is. Nothing in it can end the
// quotes around it, turn the line round or push the rest out of sight.
func TestANameIsShownAsText(t *testing.T) {
	long := strings.Repeat("a", 50) + strings.Repeat("b", 50)
	for name, want := range map[string]string{
		"Ana Diaz":                  `"Ana Diaz"`,
		`Ana" use everything on "x`: `"Ana' use everything on 'x"`,
		"“Ana” «Diaz» „x‟ ‹y› ＂z＂": `"'Ana' 'Diaz' 'x' 'y' 'z'"`,
		"O’Hara ‘Olu":                  `"O’Hara ‘Olu"`,
		"<b>Ana</b> & co":              `"<b>Ana</b> & co"`,
		"Ana\u202eevil\u2066\u200f":    `"Anaevil"`,
		"Ana\u200b\u2060\ufeff\u00adD": `"AnaD"`,
		" Ana \t\n\u2028 Diaz ":        `"Ana Diaz"`,
		"Ana\u3164\u115f\u2800Diaz":    `"Ana Diaz"`,
		"אנה דיאז":                     `"אנה דיאז"`,
		"Zoe\u0301\u0301\u0301\u0301":  "\"Zoe\u0301\u0301\u0301\"",
		"\u202e\u200b":                 `"a name that does not show"`,
		"\u3164 \u2800":                `"a name that does not show"`,
		"":                             `"a name that does not show"`,
		long:                           `"` + strings.Repeat("a", 30) + "…" + strings.Repeat("b", 29) + `"`,
	} {
		if got := Quoted(name, 60); got != want {
			t.Errorf("%q is shown as %s, want %s", name, got, want)
		}
	}
	// Whatever looks like a double quote could end the name for whoever reads it.
	for _, like := range "ʺ˝ˮ״″‶〃〝〞〟「」『』❝❞❠\u02f5\u02f6\u2057\U0001f676\U0001f677\U0001f678" {
		if got := Quoted("Mia"+string(like)+" on "+string(like)+"Old Mac", 60); got != `"Mia' on 'Old Mac"` {
			t.Errorf("with %U a name is shown as %s", like, got)
		}
	}
}

// In many scripts a letter has several signs of its own, and without one of them it is
// another name. A heap of marks is in none of them.
func TestANameKeepsTheSignsOfItsScript(t *testing.T) {
	for _, name := range []string{
		"ကျော်", "မြွေး", // Burmese
		"पेड़ों", "क्ष्मीं", // Hindi
		"ব্র্যাঁ", "শ্রী", // Bengali
		"བསྒྲུབས", "བརྒྱུད", // Tibetan
		"Nguye\u0302\u0303n", "ทั้งนี้", "מִרְיָם", "مُحَمَّدٌ", "ស្រ្តី", "ஸ்ரீ",
	} {
		if got := Quoted(name, 60); got != `"`+name+`"` {
			t.Errorf("%s is shown as %s", name, got)
		}
	}
	for _, mark := range "\u0301\u0489\u0e49\u0f74" {
		if got := Quoted("a"+strings.Repeat(string(mark), 40)+"b", 60); strings.Count(got, string(mark)) != 3 {
			t.Errorf("a heap of %U is shown as %s", mark, got)
		}
	}
}

// A name that is short enough is shown whole, and one that is cut has the length that
// was asked for, with both of its ends.
func TestANameLosesOnlyItsMiddle(t *testing.T) {
	for _, longest := range []int{30, 35, LongestGroup} {
		whole := strings.Repeat("ñ", longest)
		if got := Quoted(whole, longest); got != `"`+whole+`"` {
			t.Errorf("a name of %d characters is shown as %s", longest, got)
		}
		got := Quoted("First "+whole+" last", longest)
		if utf8.RuneCountInString(got) != longest+2 || !strings.HasPrefix(got, `"First `) || !strings.HasSuffix(got, ` last"`) {
			t.Errorf("a longer name than %d characters is shown as %s", longest, got)
		}
	}
}

// A line that is too long is told in several, with nothing left out, also of a word that is longer than
// a line. One that has room stays as it is, for the Engine looks for some of them letter for letter.
func TestALineThatIsTooLongIsToldInSeveral(t *testing.T) {
	fits := strings.Repeat("é", LongestLine)
	for name, line := range map[string]string{
		"a sentence": strings.TrimSpace(strings.Repeat("Nothing new is built. ", 20)), "one word": strings.Repeat("ñ", 500), "one too many": fits + "é",
		"a long word at the end": "It is " + strings.Repeat("x", 130), "a long word between": strings.Repeat("y ", 50) + strings.Repeat("x", 300) + " and on",
	} {
		got := Lines([]string{"Before.", line, "After."})
		if len(got) < 4 || got[0] != "Before." || got[len(got)-1] != "After." {
			t.Fatalf("%s: %q", name, got)
		}
		all := ""
		for i, one := range got[1 : len(got)-1] {
			if n := utf8.RuneCountInString(one); n > LongestLine || strings.HasPrefix(one, "Goes on: ") != (i > 0) {
				t.Errorf("%s has a line of %d characters: %q", name, n, one)
			}
			all += strings.TrimPrefix(one, "Goes on: ")
		}
		if strings.ReplaceAll(all, " ", "") != strings.ReplaceAll(line, " ", "") {
			t.Errorf("%s is told as %q", name, got)
		}
	}
	if got := Lines([]string{fits, "", "Two  spaces."}); len(got) != 3 || got[0] != fits || got[1] != "" || got[2] != "Two  spaces." {
		t.Errorf("what has room is told as %q", got)
	}
	if got := InLines("They lose: ", "They lose, too: ", "“Hosts”; “Guides”."); len(got) != 1 || got[0] != "They lose: “Hosts”; “Guides”." {
		t.Errorf("a short one is %q", got)
	}
}

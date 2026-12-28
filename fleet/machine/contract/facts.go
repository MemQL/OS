package contract

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// Facts is what a machine says of itself when it asks to be added. Nobody has
// vouched for any of it, and a person reads it on the page where they approve.
type Facts struct {
	Name    string `json:"name"`
	Chip    string `json:"chip"`
	Memory  int    `json:"memory"`
	System  string `json:"system"`
	Version string `json:"version"`
}

// MaxName is how many characters a machine's name has at most. maxMarks is how
// many of them may stand over or under one letter: scripts need up to three, and
// a pile of them is drawn across the lines above and below the name. signs may
// stand in it too.
const (
	MaxName  = 64
	maxMarks = 3
	signs    = ".,-_&+#()"
)

var (
	plainChip    = regexp.MustCompile(`\AApple [MA][1-9][0-9]?( [A-Z][a-z]{1,9})?\z`)
	plainSystem  = regexp.MustCompile(`\AmacOS [1-9][0-9]?(\.[0-9]{1,3}){0,2}\z`)
	plainVersion = regexp.MustCompile(`\A[0-9A-Za-z][0-9A-Za-z.-]{0,19}\z`)
)

// scripts are the ones in everyday use, by Unicode's list (UAX 31, table 5). The
// others have dozens of small letters that are drawn as a quotation mark is, and
// few people name a Mac in them.
var scripts = []*unicode.RangeTable{
	unicode.Arabic, unicode.Armenian, unicode.Bengali, unicode.Bopomofo, unicode.Cyrillic, unicode.Devanagari,
	unicode.Ethiopic, unicode.Georgian, unicode.Greek, unicode.Gujarati, unicode.Gurmukhi, unicode.Han,
	unicode.Hangul, unicode.Hebrew, unicode.Hiragana, unicode.Kannada, unicode.Katakana, unicode.Khmer,
	unicode.Lao, unicode.Latin, unicode.Malayalam, unicode.Myanmar, unicode.Oriya, unicode.Sinhala,
	unicode.Tamil, unicode.Telugu, unicode.Thaana, unicode.Thai, unicode.Tibetan,
}

// plainLetter is whether r is a letter that is not drawn as a quotation mark is. A
// modifier letter is a small sign beside others, except where it lengthens or
// repeats one, as ー and 々 do. A presentation form is a piece of Arabic or Hebrew
// writing that nobody types.
func plainLetter(r rune) bool {
	switch {
	case r == 'ー': // it is of two scripts, and so of none
		return true
	case !unicode.IsLetter(r), !unicode.In(r, scripts...), strings.ContainsRune("ŉꞋꞌײ", r), r >= 0xfb1d && r <= 0xfefc:
		return false
	}
	return !unicode.Is(unicode.Lm, r) || unicode.Is(unicode.Extender, r)
}

// plainMark is whether the mark r may stand on this letter: an accent on a Latin,
// Greek or Cyrillic one, and any other on those of the other scripts. On a Latin
// letter those are drawn after it, where a quotation mark would be, and so is one
// of the accents, a comma.
func plainMark(r, letter rune) bool {
	accent, european := r < 0x0370, unicode.In(letter, unicode.Latin, unicode.Greek, unicode.Cyrillic)
	return letter != 0 && accent == european && r != 0x0315
}

// Plain is whether the facts can stand in a sentence a person approves: a name
// of PlainName's making, and the rest in the few forms that a Mac gives it.
func (f Facts) Plain() bool {
	return f.Name != "" && f.Name == PlainName(f.Name) && plainChip.MatchString(f.Chip) &&
		f.Memory > 0 && f.Memory <= 1<<14 && plainSystem.MatchString(f.System) && plainVersion.MatchString(f.Version)
}

// Hardware is the machine in one line.
func (f Facts) Hardware() string {
	return fmt.Sprintf("%s, %d GB of memory, %s", f.Chip, f.Memory, f.System)
}

// PlainName is a name as one short line of letters, digits and a few signs, or
// "". What is left out are line breaks, characters that show nothing or turn
// the direction of the text, markup, and what looks like a quotation mark, as the
// name stands between two of them. An apostrophe therefore needs a letter or a
// digit before it: two in a row look like one mark.
func PlainName(name string) string {
	var out []rune
	var letter rune // that a mark would stand on, or 0
	gap, marks := false, 0
	for _, r := range strings.ToValidUTF8(name, "") {
		switch {
		case unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r), unicode.Is(unicode.Variation_Selector, r), unicode.Is(unicode.Cf, r):
			continue
		case unicode.IsMark(r):
			if marks < maxMarks && !gap && plainMark(r, letter) {
				out = append(out, r)
				marks++
			}
			continue
		case plainLetter(r), unicode.IsDigit(r):
		case strings.ContainsRune(signs, r) && len(out) > 0:
		case strings.ContainsRune("'’", r) && len(out) > 0 && !gap && !strings.ContainsRune(signs+"'’", out[len(out)-1]):
		default:
			gap = true
			continue
		}
		if gap && len(out) > 0 {
			out = append(out, ' ')
		}
		gap, marks, letter = false, 0, 0
		if unicode.IsLetter(r) {
			letter = r
		}
		out = append(out, r)
	}
	return strings.TrimSpace(string(out[:min(len(out), MaxName)]))
}

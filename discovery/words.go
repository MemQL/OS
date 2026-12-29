package discovery

// words.go -- names in the words that somebody reads before they approve a change.
// People choose their names themselves, and an assistant names groups and machines. So
// a name stands in quotes that it cannot end, holds nothing that does not show, and
// loses its middle when it is too long, never its end. Every app shows a name by this
// one rule, so that it reads the same wherever it is approved.

import (
	"cmp"
	"strings"
	"unicode"
)

// LongestGroup is how long the name of a group may be, in characters. It is shown whole
// wherever somebody approves something about the group, whichever app asks.
const LongestGroup = 100

// AddressNotShown is said wherever somebody approves a change for one person, when the
// Engine marks them with addressNotShown: they came in by the link of an invitation, and
// whoever has a link is let in. Where there is no such mark nothing is known, so nobody
// is told that an address is confirmed.
const AddressNotShown = "They came in by a link, and nobody has shown that the address is theirs, so it could be somebody else."

// unreadable stands for a name that has nothing to read.
const unreadable = "a name that does not show"

// likeQuotes are characters that look like a double quote and are none: the double
// primes and accents, the Hebrew gershayim, the ditto mark and the ornaments.
const likeQuotes = "\u02ba\u02dd\u02ee\u02f5\u02f6\u05f4\u2033\u2036\u2057\u3003\u275d\u275e\u2760\U0001f676\U0001f677\U0001f678"

// blanks are letters and signs that show as a gap, which is what they count as here.
const blanks = "\u115f\u1160\u2800\u3164\uffa0"

// NoName stands in a list for the name of somebody who never gave one.
const NoName = "No name given yet"

// Shown is a text on one line, of characters that can be seen and single spaces.
func Shown(text string) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r), strings.ContainsRune(blanks, r):
			return ' '
		case !unicode.IsPrint(r), unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
			return -1
		}
		return r
	}, text)
	return strings.Join(strings.Fields(text), " ")
}

// Short is a text of at most so many characters, without its middle if it has more. Two
// long ones that differ at either end still look different.
func Short(text string, longest int) string {
	runes := []rune(text)
	if len(runes) <= longest {
		return text
	}
	head := longest / 2
	return string(runes[:head]) + "…" + string(runes[len(runes)-(longest-head-1):])
}

// Quoted is a name in quotes, in at most so many characters between them.
func Quoted(name string, longest int) string {
	marks := 0
	name = strings.Map(func(r rune) rune {
		// Signs that take room of their own, as in Burmese and Hindi, are no such marks.
		if marks++; !unicode.In(r, unicode.Mn, unicode.Me) {
			marks = 0
		}
		switch {
		// Ordinary names have at most three above and below a letter. A heap of them runs over
		// the next line.
		case marks > 3:
			return -1
		case unicode.Is(unicode.Quotation_Mark, r) && r != '’' && r != '‘', strings.ContainsRune(likeQuotes, r):
			return '\''
		}
		return r
	}, Shown(name))
	return `"` + Short(cmp.Or(name, unreadable), longest) + `"`
}

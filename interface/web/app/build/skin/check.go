// Package skin holds the rules a look's skin keeps, and the check that holds
// every skin to them. A skin is one stylesheet that restyles what the plain
// way draws; it adds no element, no word and no behaviour, and it paints only
// with the look's palette and fonts.
package skin

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// MaxGzip is the most bytes a skin may weigh after gzip.
const MaxGzip = 4096

// Rules are the rules' short names, by number.
var Rules = map[int]string{
	1:  "the file is one @scope block of its look",
	2:  "nothing is fetched",
	3:  "no colour is written out",
	4:  "color is one ink",
	5:  "a background is a surface",
	6:  "the shade is only for shadows",
	7:  "nothing hidden, pinned or forced",
	8:  "content adds no word",
	9:  "only the look's fonts",
	10: fmt.Sprintf("at most %d bytes after gzip", MaxGzip),
}

// Problem is one way a skin breaks a rule.
type Problem struct {
	Rule int    // the rule's number, 1 to 10
	Line int    // the line of the skin it is on, from 1; 0 for the whole file
	Text string // what is wrong
}

func (p Problem) String() string {
	where := "the whole file"
	if p.Line > 0 {
		where = fmt.Sprintf("line %d", p.Line)
	}
	return fmt.Sprintf("%s: rule %d (%s): %s", where, p.Rule, Rules[p.Rule], p.Text)
}

// The palette's colours, by their names in --mi-c-<name>.
var (
	palette = []string{
		"background", "surface", "text", "textQuiet", "line", "lineStrong", "accent", "accentEdge",
		"onAccent", "focus", "problem", "success", "sunken", "wash", "accentText", "shade",
	}
	surfaces = []string{"var(--mi-c-background)", "var(--mi-c-surface)", "var(--mi-c-sunken)", "var(--mi-c-wash)"}
	inks     = []string{"var(--mi-c-text)", "var(--mi-c-textQuiet)", "var(--mi-c-accentText)", "var(--mi-c-problem)", "var(--mi-c-success)"}
	fonts    = []string{"var(--mi-font-text)", "var(--mi-font-display)"}
)

// namesThings are the properties whose words name properties, areas or
// containers, never colours, though a word may be spelled as one, such as
// background or mark.
var namesThings = map[string]bool{
	"transition": true, "transition-property": true, "will-change": true, "grid-area": true,
	"grid-template-areas": true, "container": true, "container-name": true,
}

const (
	onAccent = "var(--mi-c-onAccent)"
	accent   = "var(--mi-c-accent)"
	shade    = "var(--mi-c-shade)"
)

var (
	fetches     = regexp.MustCompile(`(?i)@import|\b(url|src|image|image-set|-webkit-image-set)\(`)
	colourFuncs = regexp.MustCompile(`(?i)\b(rgba?|hsla?|hwb|lab|lch|oklab|oklch|color|light-dark|device-cmyk)\(`)
	idents      = regexp.MustCompile(`-?-?[A-Za-z_][A-Za-z0-9_-]*\(?`)
	varRefs     = regexp.MustCompile(`var\(\s*(--[A-Za-z0-9_-]+)\s*[,)]`)
	important   = regexp.MustCompile(`(?i)!\s*important`)
	mixes       = regexp.MustCompile(`(?i)\b(color-mix|(repeating-)?(linear|radial|conic)-gradient)\(`)
	textFuncs   = regexp.MustCompile(`(?i)\b(attr|counters?)\(`)
	motion      = regexp.MustCompile(`^\(\s*prefers-reduced-motion\s*(:\s*(reduce|no-preference)\s*)?\)$`)
	container   = regexp.MustCompile(`^mi\s*\(.*\)$`)
	supports    = regexp.MustCompile(`^(not\s*)?\(.*\)$`)
	space       = regexp.MustCompile(`\s+`)
)

// Check returns every way the skin of the look id breaks the rules, by line.
// It reads the stylesheet as far as the rules need: comments are dropped,
// strings kept whole, and blocks and declarations found.
func Check(id string, css []byte) []Problem {
	c := &checker{id: id}
	if n := gzipped(css); n > MaxGzip {
		c.add(10, 0, fmt.Sprintf("%d bytes after gzip", n))
	}
	c.text = c.strip(string(css))
	for _, m := range fetches.FindAllStringIndex(c.text, -1) {
		c.add(2, c.line(m[0]), c.text[m[0]:m[1]])
	}
	c.top()
	slices.SortStableFunc(c.problems, func(a, b Problem) int {
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		return a.Rule - b.Rule
	})
	return c.problems
}

type checker struct {
	id       string
	text     string // the skin with each comment blanked, its lines kept
	problems []Problem
}

func (c *checker) add(rule, line int, text string) {
	c.problems = append(c.problems, Problem{Rule: rule, Line: line, Text: text})
}

// line is the line of the text's byte at i, from 1.
func (c *checker) line(i int) int { return strings.Count(c.text[:i], "\n") + 1 }

// strip blanks every comment, keeping its line breaks, and leaves strings as
// they are. An unclosed comment or string breaks rule 1.
func (c *checker) strip(css string) string {
	out := []byte(css)
	for i := 0; i < len(out); i++ {
		switch {
		case out[i] == '/' && i+1 < len(out) && out[i+1] == '*':
			end := strings.Index(css[i+2:], "*/")
			stop := len(out)
			if end < 0 {
				c.add(1, strings.Count(css[:i], "\n")+1, "a comment is not closed")
			} else {
				stop = i + 2 + end + 2
			}
			for j := i; j < stop; j++ {
				if out[j] != '\n' {
					out[j] = ' '
				}
			}
			i = stop - 1
		case out[i] == '"' || out[i] == '\'':
			end := stringEnd(css, i)
			if end < 0 {
				c.add(1, strings.Count(css[:i], "\n")+1, "a string is not closed")
				return string(out)
			}
			i = end
		}
	}
	return string(out)
}

// stringEnd is the index of the quote that closes the string opening at i,
// or -1.
func stringEnd(s string, i int) int {
	q := s[i]
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case q:
			return j
		case '\n':
			return -1
		}
	}
	return -1
}

// item is a rule or a declaration of a block.
type item struct {
	start       int    // where it starts, past white space
	head        string // a rule's prelude, or a declaration whole
	open, close int    // a rule's braces; -1 for a declaration
}

// items reads the items of the text between from and to, the inside of a
// block or the whole file. A block left open runs to the end, and breaks
// rule 1.
func (c *checker) items(from, to int) []item {
	var out []item
	t := c.text
	for i := from; i < to; {
		for i < to && unicode.IsSpace(rune(t[i])) {
			i++
		}
		if i >= to {
			break
		}
		start, depth := i, 0
		for i < to {
			ch := t[i]
			if ch == '"' || ch == '\'' {
				if end := stringEnd(t, i); end >= 0 {
					i = end + 1
					continue
				}
			}
			if ch == '(' {
				depth++
			} else if ch == ')' && depth > 0 {
				depth--
			} else if depth == 0 && (ch == '{' || ch == ';' || ch == '}') {
				break
			}
			i++
		}
		if i < to && t[i] == '{' {
			close := c.matching(i, to)
			out = append(out, item{start: start, head: strings.TrimSpace(t[start:i]), open: i, close: close})
			i = close + 1
			continue
		}
		if i < to && t[i] == '}' {
			c.add(1, c.line(i), "a block closes that was never opened")
		}
		if head := strings.TrimSpace(t[start:i]); head != "" {
			out = append(out, item{start: start, head: head, open: -1, close: -1})
		}
		i++
	}
	return out
}

// matching is the index of the brace that closes the one at open, before to,
// or to when there is none.
func (c *checker) matching(open, to int) int {
	t, depth := c.text, 0
	for i := open; i < to; i++ {
		switch t[i] {
		case '"', '\'':
			if end := stringEnd(t, i); end >= 0 {
				i = end
			}
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	c.add(1, c.line(open), "a block is not closed")
	return to
}

// top checks the file is the one block of its look, and what is inside it.
func (c *checker) top() {
	want := fmt.Sprintf(`@scope (.mi[data-look="%s"]) to (:scope .mi)`, c.id)
	scopes := 0
	for _, it := range c.items(0, len(c.text)) {
		line := c.line(it.start)
		if it.open >= 0 && bare(it.head) == bare(want) && scopes == 0 {
			scopes++
			c.block(it.open+1, it.close)
			continue
		}
		switch {
		case it.open >= 0 && strings.HasPrefix(it.head, "@scope") && scopes == 0:
			c.add(1, line, fmt.Sprintf("the block is %q, not %q", normal(it.head), want))
		case strings.HasPrefix(strings.ToLower(it.head), "@import"):
			// Rule 2 has it already.
		default:
			c.add(1, line, "something is outside the one @scope block: "+short(it.head))
		}
		if it.open >= 0 {
			c.block(it.open+1, it.close)
		}
	}
	if scopes == 0 && !slices.ContainsFunc(c.problems, func(p Problem) bool { return p.Rule == 1 }) {
		c.add(1, 1, "the file has no @scope block")
	}
}

// normal is a prelude with its white space made single spaces, and none
// inside parentheses' edges.
func normal(s string) string {
	s = space.ReplaceAllString(strings.TrimSpace(s), " ")
	return strings.NewReplacer("( ", "(", " )", ")").Replace(s)
}

// bare is a prelude with no quotes and no white space but between words, so
// a block's head reads the same minified or not.
func bare(s string) string {
	s = strings.NewReplacer(`"`, "", "'", "").Replace(normal(s))
	for _, c := range []string{"(", ")", "[", "]", "="} {
		s = strings.ReplaceAll(strings.ReplaceAll(s, " "+c, c), c+" ", c)
	}
	return s
}

func short(s string) string {
	s = space.ReplaceAllString(s, " ")
	if len(s) > 60 {
		return s[:60] + "…"
	}
	return s
}

// block checks the items of a block: its rules and at-rules, and its
// declarations against each other.
func (c *checker) block(from, to int) {
	var decls []declaration
	for _, it := range c.items(from, to) {
		line := c.line(it.start)
		if it.open < 0 {
			if strings.HasPrefix(it.head, "@") {
				if !strings.HasPrefix(strings.ToLower(it.head), "@import") {
					c.add(1, line, "an at-rule that is not allowed: "+short(it.head))
				}
				continue
			}
			prop, value, ok := strings.Cut(it.head, ":")
			if !ok {
				c.add(1, line, "not a declaration: "+short(it.head))
				continue
			}
			prop = strings.TrimSpace(prop)
			if !strings.HasPrefix(prop, "--") {
				prop = strings.ToLower(prop)
			}
			decls = append(decls, declaration{prop: prop, value: strings.TrimSpace(value), line: line})
			continue
		}
		if strings.HasPrefix(it.head, "@") {
			name, prelude, _ := strings.Cut(it.head[1:], " ")
			prelude = normal(prelude)
			allowed := false
			switch strings.ToLower(name) {
			case "media":
				allowed = motion.MatchString(prelude)
			case "container":
				allowed = container.MatchString(prelude)
			case "supports":
				allowed = supports.MatchString(prelude)
			}
			if !allowed {
				c.add(1, line, "an at-rule that is not allowed: "+short(it.head))
			}
		}
		c.block(it.open+1, it.close)
	}
	for _, d := range decls {
		c.declaration(d, decls)
	}
}

type declaration struct {
	prop, value string
	line        int
}

// declaration checks one declaration, with the others of its block beside it.
func (c *checker) declaration(d declaration, block []declaration) {
	add := func(rule int, why string) { c.add(rule, d.line, fmt.Sprintf("%s: %s (%s)", d.prop, d.value, why)) }
	value := d.value
	if important.MatchString(value) {
		add(7, "!important")
		value = strings.TrimSpace(important.ReplaceAllString(value, ""))
	}
	bare := withoutStrings(value)

	// 3. No colour written out.
	switch {
	case strings.HasPrefix(d.prop, "--mi-c-"), strings.HasPrefix(d.prop, "--mi-l-"), strings.HasPrefix(d.prop, "--mi-d-"):
		add(3, "a palette colour is not set anew")
	case strings.HasPrefix(d.prop, "--mi-font-"):
		add(9, "a look's font is not set anew")
	}
	if strings.Contains(bare, "#") {
		add(3, "a colour written with #")
	}
	if m := colourFuncs.FindString(bare); m != "" {
		add(3, "a colour written with "+m)
	}
	for _, w := range idents.FindAllString(bare, -1) {
		if !strings.HasPrefix(w, "--") && !strings.HasSuffix(w, "(") && namedColours[strings.ToLower(w)] && !namesThings[d.prop] {
			add(3, "the colour name "+w)
		}
	}
	refs := varRefs.FindAllStringSubmatch(bare, -1)
	for _, r := range refs {
		name := r[1]
		switch {
		case strings.HasPrefix(name, "--mi-l-"), strings.HasPrefix(name, "--mi-d-"):
			add(3, name+" is one mode's colour; use --mi-c-")
		case strings.HasPrefix(name, "--mi-c-") && !slices.Contains(palette, strings.TrimPrefix(name, "--mi-c-")):
			add(3, name+" is no colour of the palette")
		}
	}

	// 4. color is one ink.
	if d.prop == "color" {
		switch {
		case slices.Contains(inks, value), strings.EqualFold(value, "inherit"), strings.EqualFold(value, "currentColor"):
		case value == onAccent:
			if !slices.ContainsFunc(block, func(o declaration) bool {
				return (o.prop == "background" || o.prop == "background-color") && o.value == accent
			}) {
				add(4, "onAccent only where the same rule sets the background to the accent")
			}
		default:
			add(4, "not one ink")
		}
	}

	// 5. A background is a surface.
	if d.prop == "background" || d.prop == "background-color" || d.prop == "background-image" {
		if !background(value, bare, refs) {
			add(5, "not one surface, the accent, transparent or none, nor a gradient or mix of surfaces")
		}
	}

	// 6. The shade is only for shadows.
	if strings.Contains(bare, shade) && d.prop != "box-shadow" && d.prop != "filter" {
		add(6, "the shade outside box-shadow and filter")
	}

	// 7. Nothing hidden, pinned or forced.
	lower := strings.ToLower(bare)
	switch d.prop {
	case "visibility", "pointer-events":
		add(7, d.prop+" is not set")
	case "display":
		if hasWord(lower, "none") {
			add(7, "nothing is hidden")
		}
	case "position":
		if hasWord(lower, "fixed") || hasWord(lower, "sticky") {
			add(7, "nothing is pinned")
		}
	}

	// 8. content adds no word.
	if d.prop == "content" {
		if m := textFuncs.FindString(value); m != "" {
			add(8, m+" writes text")
		}
		for _, s := range stringsIn(value) {
			if strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
				add(8, "a letter or a digit")
				break
			}
		}
	}

	// 9. Only the look's fonts.
	if d.prop == "font-family" && !slices.Contains(fonts, value) && !strings.EqualFold(value, "inherit") {
		add(9, "not one of the look's fonts")
	}
	if d.prop == "font" && !strings.EqualFold(value, "inherit") {
		add(9, "the shorthand font may only inherit")
	}
}

// background says whether a background's value is allowed: exactly one
// surface, the accent, transparent or none; or gradients and mixes whose only
// colours are surfaces and transparent.
func background(value, bare string, refs [][]string) bool {
	switch {
	case slices.Contains(surfaces, value), value == accent:
		return true
	case strings.EqualFold(value, "transparent"), strings.EqualFold(value, "none"):
		return true
	case !mixes.MatchString(bare), hasWord(strings.ToLower(bare), "currentcolor"):
		return false
	}
	for _, r := range refs {
		if !slices.Contains(surfaces, "var("+r[1]+")") {
			return false
		}
	}
	return true
}

// hasWord says whether the word stands alone in the text.
func hasWord(text, word string) bool {
	for _, w := range idents.FindAllString(text, -1) {
		if w == word {
			return true
		}
	}
	return false
}

// withoutStrings is the value with each string emptied.
func withoutStrings(v string) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] == '"' || v[i] == '\'' {
			if end := stringEnd(v, i); end >= 0 {
				b.WriteString(`""`)
				i = end
				continue
			}
		}
		b.WriteByte(v[i])
	}
	return b.String()
}

// stringsIn are the strings of the value, each with its escapes read.
func stringsIn(v string) []string {
	var out []string
	for i := 0; i < len(v); i++ {
		if v[i] != '"' && v[i] != '\'' {
			continue
		}
		end := stringEnd(v, i)
		if end < 0 {
			break
		}
		out = append(out, unescape(v[i+1:end]))
		i = end
	}
	return out
}

// unescape reads a CSS string's escapes: a backslash and up to six hex
// digits, with one white space after them, is that character; a backslash
// and any other character is that character.
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		j := i + 1
		for j < len(s) && j < i+7 && strings.IndexByte("0123456789abcdefABCDEF", s[j]) >= 0 {
			j++
		}
		if j == i+1 {
			b.WriteByte(s[j])
			i = j
			continue
		}
		n, _ := strconv.ParseUint(s[i+1:j], 16, 32)
		b.WriteRune(rune(n))
		if j < len(s) && unicode.IsSpace(rune(s[j])) {
			j++
		}
		i = j - 1
	}
	return b.String()
}

func gzipped(b []byte) int {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Len()
}

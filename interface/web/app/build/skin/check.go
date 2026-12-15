// Package skin holds the rules a look's skin keeps, and the check that holds
// every skin to them. A skin is one stylesheet that restyles what the plain
// way draws; it adds no element, no word and no behaviour, and it paints only
// with the look's palette and fonts.
//
// The check reads a stylesheet as far as the rules need, not as a browser
// parses it, and it judges values one declaration at a time. A skin is
// checked as written and again as it is served, minified, for the minifier
// joins what a comment separates; and a comment may stand only between rules
// or declarations.
//
// It does not try to catch what is drawn with allowed values, which needs
// the layout. The measurement of looks (make test-looks) catches, by what is
// really painted: compounded opacity (a faded box inside a faded box); a
// control shrunk by scale, a transform, a zero width or height or a
// max-height; negative letter-spacing; a pseudo-element laid over a control;
// a text-shadow used to move text; an inset shadow with no blur, or a
// gradient of surfaces, painted over a box (a blurred inset shadow is only
// noted as not measured, so review and the gate's list of judged notes are
// what hold it); text the colour of what is behind it through
// a surface mix; an element moved off its place with margins; a focus ring
// removed (outline: none on focus) and a radio drawn with no edge, for it
// measures the focus ring and every control's shape; sizes compounding
// through nesting (.mi * { font-size: 0.5em }), by its smallest-text rule; a
// line clamp of 1 on a notice, by its clipped-text rule; and a selector that
// reaches a brand's area without naming it (.mi-frame > :first-child), by
// text contrast on what is painted and its rule that a dark screen stays
// dark. Review and the pictures catch reordering with order or a reversed
// flex direction, and symbols that change a figure's meaning ("-", "%", "✓"
// against "✗").
//
// By its nature the check also lets through what only the drawing shows,
// and these too are the measurement's to catch: a later or heavier rule that
// repaints a fill under an on… ink; a rule that matches a brand's area
// without naming it (*, :scope > *, positional selectors); a parent's
// pseudo-element laid over an area; transform: scale(0); a text-shadow glow;
// opacity on an area; a color-mix of the brand with almost all transparent;
// and both of the brand's marks shown at once.
//
// Where it can, the check allows a list rather than refuses one: a prefixed
// property is judged as its twin, a font size is a plain size or the look's,
// and a string holds only symbols and punctuation of named blocks.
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

	"github.com/MemQL/OS/interface/look"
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
	8:  "a skin adds no word",
	9:  "only the look's fonts",
	10: fmt.Sprintf("at most %d bytes after gzip", MaxGzip),
	11: "a skin's own custom properties start with --sk-",
}

// Problem is one way a skin breaks a rule.
type Problem struct {
	Rule int    // the rule's number, 1 to 11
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
		"brand", "onBrand",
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
	onBrand  = "var(--mi-c-onBrand)"
	brand    = "var(--mi-c-brand)"
	shade    = "var(--mi-c-shade)"
)

var (
	fetches       = regexp.MustCompile(`(?i)@import|\b(url|src|image|image-set|-webkit-image-set)\(`)
	colourFuncs   = regexp.MustCompile(`(?i)\b(rgba?|hsla?|hwb|lab|lch|oklab|oklch|color|light-dark|device-cmyk)\(`)
	idents        = regexp.MustCompile(`-?-?[A-Za-z_][A-Za-z0-9_-]*\(?`)
	varRefs       = regexp.MustCompile(`(?i)\bvar\(\s*(--[A-Za-z0-9_-]+)\s*[,)]`)
	important     = regexp.MustCompile(`(?i)!\s*important`)
	mixes         = regexp.MustCompile(`(?i)\b(color-mix|(repeating-)?(linear|radial|conic)-gradient)\(`)
	textFuncs     = regexp.MustCompile(`(?i)\bcounters?\(`)
	attr          = regexp.MustCompile(`(?i)\battr\(`)
	featureTag    = regexp.MustCompile(`^[A-Za-z0-9]{4}$`)
	prefix        = regexp.MustCompile(`^-(webkit|moz|ms|o)-`)
	vendor        = regexp.MustCompile(`(?i)^-(webkit|moz|ms|o)-`)
	plainNumber   = regexp.MustCompile(`^(\d+\.?\d*|\.\d+)$`)
	plainSize     = regexp.MustCompile(`^(\d+\.?\d*|\.\d+)(px|em|rem|%)$`)
	lookFontSize  = regexp.MustCompile(`^(?i:var)\((--mi-size-[A-Za-z0-9_-]+|--mi-name-size|--mi-name-small|--mi-mark-size)\)$`)
	lookValue     = regexp.MustCompile(`^(?i:var)\(--mi-[A-Za-z0-9_-]+\)$`)
	backdrops     = regexp.MustCompile(`(?i)^(blur|saturate)\($`)
	motion        = regexp.MustCompile(`^\(\s*prefers-reduced-motion\s*(:\s*(reduce|no-preference)\s*)?\)$`)
	opacityFilter = regexp.MustCompile(`opacity\(([^)]*)\)`)
	pseudoElement = regexp.MustCompile(`(?i)::?(before|after)$`)
	supports      = regexp.MustCompile(`^(not\s*)?\(.*\)$`)
	space         = regexp.MustCompile(`\s+`)
	regionAttr    = regexp.MustCompile(`(?i)\[\s*data-region\s*(?:([~|^$*]?=)\s*(?:"([^"]*)"|'([^']*)'|([^\s\]]+))\s*(?:[is]\s*)?)?\]`)
	signedSize    = regexp.MustCompile(`^([+-]?)(\d+\.?\d*|\.\d+)(px|em|rem|%)?$`)
	unitSize      = regexp.MustCompile(`^(\d+\.?\d*|\.\d+)([a-z]+)$`)
	leading       = regexp.MustCompile(`^(?i:var)\(--mi-leading-[A-Za-z0-9_-]+\)$`)
	namespace     = regexp.MustCompile(`\[[^\]=]*\|[^=]`)
	varCall       = regexp.MustCompile(`^var\(\s*(--[a-z0-9_-]+)\s*(,.*)?\)$`)
	notGroup      = regexp.MustCompile(`(?i):not\(`)
)

// Check returns every way the skin of the look id breaks the rules, by line.
// It reads the stylesheet as far as the rules need: comments are dropped,
// strings kept whole, and blocks and declarations found.
func Check(id string, css []byte) []Problem {
	c := &checker{id: id}
	if n := gzipped(css); n > MaxGzip {
		c.add(10, 0, fmt.Sprintf("%d bytes after gzip", n))
	}
	c.text = string(css)
	for i, ch := range c.text {
		if ch == '\\' {
			c.add(1, c.line(i), "a backslash: a skin needs no escape, and one could hide a comment or a rule")
		}
	}
	c.text = c.strip(string(css))
	for _, m := range fetches.FindAllStringIndex(c.text, -1) {
		c.add(2, c.line(m[0]), c.text[m[0]:m[1]])
	}
	pre := &checker{id: id, text: c.text, own: map[string][]string{}}
	pre.collect(0, len(c.text))
	c.own = pre.own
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
	own      map[string][]string // every value the skin declares for each --sk- property, lower-cased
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
			j := i - 1
			for j >= 0 && unicode.IsSpace(rune(out[j])) {
				j--
			}
			if j >= 0 && out[j] != ';' && out[j] != '{' && out[j] != '}' {
				c.add(1, strings.Count(css[:i], "\n")+1, "a comment inside a declaration, a selector or a prelude: it may stand only between rules or declarations")
			}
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
			c.block(it.open+1, it.close, "", false, false)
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
			c.block(it.open+1, it.close, "", false, false)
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

// atRules says which at-rules a skin may write.
const atRules = " (only @media (prefers-reduced-motion…), @container mi (…) and @supports (…))"

// collect gathers every value the skin declares for each of its own --sk-
// properties, in any rule, so a length cap can resolve them.
func (c *checker) collect(from, to int) {
	for _, it := range c.items(from, to) {
		if it.open >= 0 {
			c.collect(it.open+1, it.close)
			continue
		}
		prop, value, ok := strings.Cut(it.head, ":")
		if prop = strings.ToLower(strings.TrimSpace(prop)); ok && strings.HasPrefix(prop, "--sk-") {
			c.own[prop] = append(c.own[prop], strings.ToLower(strings.TrimSpace(value)))
		}
	}
}

// block checks the items of a block: its rules and at-rules, and its
// declarations against each other. selector is the style rule the block
// belongs to, or "" for one that belongs to none; area says whether it or a
// rule it is nested in names a brand's area, and inside whether it is
// certainly inside one.
func (c *checker) block(from, to int, selector string, area, inside bool) {
	var decls []declaration
	for _, it := range c.items(from, to) {
		line := c.line(it.start)
		if it.open < 0 {
			if strings.HasPrefix(it.head, "@") {
				if !strings.HasPrefix(strings.ToLower(it.head), "@import") {
					c.add(1, line, "an at-rule that is not allowed: "+short(it.head)+atRules)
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
			decls = append(decls, declaration{prop: prop, value: strings.TrimSpace(value), line: line, selector: selector, area: area, inside: inside})
			continue
		}
		inner, innerArea := it.head, area || namesArea(it.head)
		innerInside := certainlyInside(it.head) || (inside && staysInside(it.head))
		if !strings.HasPrefix(it.head, "@") && namespace.MatchString(it.head) {
			c.add(1, line, "a namespace in an attribute selector: write [data-region=…] with no |")
		}
		if strings.HasPrefix(it.head, "@") {
			innerArea, innerInside = area, inside
			at := it.head[1:]
			cut := strings.IndexFunc(at, func(r rune) bool { return unicode.IsSpace(r) || r == '(' })
			if cut < 0 {
				cut = len(at)
			}
			name, prelude := at[:cut], at[cut:]
			prelude = normal(prelude)
			allowed := false
			switch strings.ToLower(name) {
			case "media":
				allowed = motion.MatchString(prelude)
			case "container":
				allowed = oneContainer(prelude)
			case "supports":
				allowed = supports.MatchString(prelude)
			}
			switch {
			case strings.HasSuffix(strings.ToLower(name), "keyframes"):
				c.add(1, line, "@keyframes: "+noAnimation)
			case !allowed:
				c.add(1, line, "an at-rule that is not allowed: "+short(it.head)+atRules)
			}
			inner = selector
		}
		c.block(it.open+1, it.close, inner, innerArea, innerInside)
	}
	for _, d := range decls {
		c.declaration(d, decls)
	}
}

// oneContainer says whether a container query's prelude is one condition on
// the container mi: "mi" and one parenthesized group, and nothing after it.
func oneContainer(prelude string) bool {
	rest, ok := strings.CutPrefix(prelude, "mi")
	rest = strings.TrimSpace(rest)
	if !ok || !strings.HasPrefix(rest, "(") || !strings.HasSuffix(rest, ")") || strings.Contains(rest, ",") {
		return false
	}
	depth := 0
	for i, ch := range rest {
		switch ch {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(rest)-1 {
				return false
			}
		}
	}
	return depth == 0
}

type declaration struct {
	prop, value string
	line        int
	selector    string // the style rule's selector, or ""
	area        bool   // the rule or one it is nested in names a brand's area
	inside      bool   // every element the rule matches is certainly inside a brand's area
}

// varNames are the custom properties a value refers to with var(), in any
// case and spacing, with or without a fallback.
func varNames(value string) []string {
	var out []string
	for _, m := range varRefs.FindAllStringSubmatch(value, -1) {
		out = append(out, m[1])
	}
	return out
}

// textInks are the properties that colour text or what is drawn with it, and
// whether transparent is allowed for each: never for the text itself.
var textInks = map[string]bool{
	"color": false, "-webkit-text-fill-color": false, "fill": false, "stroke": false,
	"-webkit-text-stroke-color": true, "text-emphasis-color": true,
}

// textShorthands set a colour of text among other things: every palette
// colour they name is an ink.
var textShorthands = map[string]bool{"text-emphasis": true, "-webkit-text-stroke": true}

// lines are the properties that colour a caret, a line by the text or a
// tap, and may take any colour of the palette.
var lines = map[string]bool{
	"caret-color": true, "text-decoration-color": true, "text-decoration": true, "-webkit-tap-highlight-color": true,
}

// refused are the properties a skin never sets: they hide, cut away, shrink
// or move what is drawn.
var refused = map[string]bool{
	"visibility": true, "all": true, "interactivity": true,
	"unicode-bidi": true, "direction": true, "writing-mode": true, "text-orientation": true, "caret": true,
	"clip-path": true, "clip": true, "text-indent": true, "font-size-adjust": true, "zoom": true,
	"text-security": true,
}

// refusedProp says whether a skin may not set the property at all.
func refusedProp(prop string) bool {
	return refused[prop] || prop == "mask" || strings.HasPrefix(prop, "mask-") ||
		prop == "border-image" || strings.HasPrefix(prop, "border-image-")
}

// keptPrefixed are the prefixed properties a skin may write as they are,
// with no twin: the line clamp, the text's fill and stroke, smoothing and
// the tap's highlight.
var keptPrefixed = map[string]bool{
	"-webkit-line-clamp": true, "-webkit-box-orient": true, "-webkit-text-fill-color": true,
	"-webkit-text-stroke": true, "-webkit-text-stroke-color": true, "-webkit-text-stroke-width": true,
	"-webkit-font-smoothing": true, "-moz-osx-font-smoothing": true, "-webkit-tap-highlight-color": true,
}

// ruled are the unprefixed properties the check has a rule for, besides
// those it refuses: a prefixed property is judged as one of them, or refused.
var ruled = map[string]bool{
	"appearance": true, "user-select": true, "backdrop-filter": true, "filter": true, "opacity": true,
	"display": true, "position": true, "z-index": true, "font-size": true, "line-height": true,
	"list-style": true, "list-style-type": true, "content": true, "font": true, "font-family": true,
	"font-feature-settings": true, "font-variation-settings": true, "color": true, "fill": true, "stroke": true,
	"caret-color": true, "text-decoration": true, "text-decoration-color": true, "text-emphasis": true,
	"text-emphasis-color": true, "background": true, "background-color": true, "background-image": true,
	"box-shadow": true, "transition": true, "transition-property": true, "will-change": true,
	"mix-blend-mode": true, "pointer-events": true, "content-visibility": true, "contain": true,
	"background-blend-mode": true, "background-clip": true, "container-type": true,
	"word-spacing": true, "text-decoration-thickness": true, "outline-offset": true,
	"outline": true, "outline-color": true, "outline-width": true, "border": true, "border-width": true,
}

// twin is the property a written one is judged as: a prefixed property as
// its unprefixed twin, unless it is kept as it is. known is false for a
// prefixed property whose twin the check has no rule for.
func twin(prop string) (name string, known bool) {
	p := prefix.FindString(prop)
	if keptPrefixed[prop] || strings.HasPrefix(prop, "--") {
		return prop, true
	}
	if p == "" {
		return prop, !strings.HasPrefix(prop, "-")
	}
	t := prop[len(p):]
	return t, ruled[t] || refusedProp(t)
}

// knownTwins are the properties a browser's prefix spells that have an
// unprefixed form the check has no rule for. Any other prefixed property is
// not known to have one, and is told to use the standard property if there is one.
var knownTwins = map[string]bool{"tab-size": true, "hyphens": true, "text-size-adjust": true}

// unprefixed is the property a prefixed one is the browser's own form of:
// the written name without its -webkit-, -moz-, -ms- or -o-. ok is false
// unless the name is on the list of known twins.
func unprefixed(prop string) (name string, ok bool) {
	p := prefix.FindString(prop)
	if p == "" || !knownTwins[prop[len(p):]] {
		return "", false
	}
	return prop[len(p):], true
}

// browserWords are the prefixed value words a skin may write, by property.
var browserWords = map[string]map[string]bool{
	"display": {"-webkit-box": true, "-webkit-inline-box": true},
}

// sizes are the properties that may be the available size.
var sizes = map[string]bool{
	"width": true, "min-width": true, "max-width": true, "height": true, "min-height": true, "max-height": true,
	"inline-size": true, "min-inline-size": true, "max-inline-size": true,
	"block-size": true, "min-block-size": true, "max-block-size": true,
}

// browserWord says whether a prefixed value word is allowed in the property.
func browserWord(prop, w string) bool {
	w = strings.ToLower(w)
	if browserWords[prop][w] {
		return true
	}
	return sizes[prop] && (w == "-webkit-fill-available" || w == "-moz-available")
}

// listStyles are the markers a list may have.
var listStyles = map[string]bool{"none": true, "disc": true, "circle": true, "square": true}

// globals are the words every property takes. Where a property is held to a
// list they are allowed: they cannot hide or pin what a skin could not.
var globals = map[string]bool{"inherit": true, "initial": true, "unset": true, "revert": true, "revert-layer": true}

// minFontSizes are the least plain font size in each unit a skin may write.
var minFontSizes = map[string]float64{"px": 8, "em": 0.5, "rem": 0.5, "%": 50}

// fontSize says whether a font size is allowed: a plain size of at least the
// least of its unit, or exactly one of the look's sizes.
func fontSize(value, lower string) bool {
	if lookFontSize.MatchString(value) {
		return true
	}
	m := plainSize.FindStringSubmatch(lower)
	if m == nil {
		return false
	}
	n, err := strconv.ParseFloat(m[1], 64)
	return err == nil && n >= minFontSizes[m[2]]
}

// minLineHeights are the least plain line height in each unit, "" for none.
var minLineHeights = map[string]float64{"": 0.9, "em": 0.9, "rem": 0.9, "px": 12, "%": 90}

// lineHeight says whether a line height is allowed: normal, exactly one of
// the look's leadings, or a plain number or size of at least the least of
// its unit.
func lineHeight(value, lower string) bool {
	if lower == "normal" || leading.MatchString(value) {
		return true
	}
	m := signedSize.FindStringSubmatch(lower)
	if m == nil || m[1] != "" {
		return false
	}
	n, err := strconv.ParseFloat(m[2], 64)
	return err == nil && n >= minLineHeights[m[3]]
}

// lookLengths are the look's lengths a capped value may read, at the most
// any look may set them: the line at the looks' bound, look.MaxLine pixels.
var lookLengths = map[string]float64{"--mi-line": look.MaxLine}

// length is a plain length, in px or in em (rem as em, a % as a hundredth of
// an em); unit is "" for a bare zero.
type length struct {
	n    float64
	unit string
}

// lengths are the lengths of a value, top-level tokens that start with a
// digit, a point or a sign. A palette colour and a gradient or mix are
// passed by. A var() of the look's line counts as its most; a var() of the
// skin's own --sk- property is resolved from every value the skin declares
// for it, when own is true. ok is false when a length is not written plainly,
// a token is a function that computes such as calc(), or a var() does not
// resolve to plain lengths: no declaration, a fallback, or any other var().
func (c *checker) lengths(lower string, own bool) (out []length, ok bool) {
	ok = true
	for _, tok := range tokens(lower) {
		if i := strings.IndexByte(tok, '('); i >= 0 {
			switch tok[:i] {
			case "var":
				m := varCall.FindStringSubmatch(tok)
				switch {
				case m == nil || m[2] != "":
					ok = false
				case strings.HasPrefix(m[1], "--mi-c-"):
				case lookLengths[m[1]] > 0:
					out = append(out, length{lookLengths[m[1]], "px"})
				case own && strings.HasPrefix(m[1], "--sk-") && len(c.own[m[1]]) > 0:
					for _, v := range c.own[m[1]] {
						more, fine := c.lengths(v, false)
						out, ok = append(out, more...), ok && fine
					}
				default:
					ok = false
				}
			case "color-mix", "linear-gradient", "radial-gradient", "conic-gradient":
			default:
				ok = false
			}
			continue
		}
		if tok == "" || !strings.ContainsRune("0123456789.+-", rune(tok[0])) {
			continue
		}
		m := signedSize.FindStringSubmatch(tok)
		if m == nil {
			ok = false
			continue
		}
		n, _ := strconv.ParseFloat(m[2], 64)
		if m[1] == "-" {
			n = -n
		}
		switch m[3] {
		case "px":
			out = append(out, length{n, "px"})
		case "em", "rem":
			out = append(out, length{n, "em"})
		case "%":
			out = append(out, length{n / 100, "em"})
		default:
			if n != 0 {
				ok = false
			}
			out = append(out, length{n, ""})
		}
	}
	return out, ok
}

// within says whether every length of the value is written plainly, or
// resolves to plain lengths, and is at most px pixels or em ems across, and
// no keyword is wider.
func (c *checker) within(lower string, px, em float64, wide ...string) bool {
	ls, ok := c.lengths(lower, true)
	for _, l := range ls {
		limit := px
		if l.unit == "em" {
			limit = em
		}
		if l.n > limit || l.n < -limit {
			ok = false
		}
	}
	for _, w := range wide {
		if hasWord(lower, w) {
			ok = false
		}
	}
	return ok
}

// tokens splits a value at the spaces, commas and slashes outside
// parentheses.
func tokens(v string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(v); i++ {
		switch ch := v[i]; {
		case ch == '(':
			depth++
		case ch == ')':
			depth--
		case depth == 0 && (ch == ' ' || ch == ',' || ch == '/' || ch == '\t' || ch == '\n'):
			if start < i {
				out = append(out, v[start:i])
			}
			start = i + 1
		}
	}
	if start < len(v) {
		out = append(out, v[start:])
	}
	return out
}

// isBackground says whether a property fills a box.
func isBackground(prop string) bool {
	return prop == "background" || prop == "background-color" || prop == "background-image"
}

// isEdge says whether a property sets the width of a border or an outline.
func isEdge(prop string) bool {
	switch {
	case prop == "outline", prop == "outline-width":
		return true
	case !strings.HasPrefix(prop, "border"), strings.Contains(prop, "radius"), strings.HasSuffix(prop, "-color"),
		strings.HasSuffix(prop, "-style"), prop == "border-collapse", prop == "border-spacing":
		return false
	}
	return true
}

// positions are the positions a skin may set; absolute only on a
// pseudo-element.
var positions = map[string]bool{"static": true, "relative": true}

// minOpacity is the least opacity an element that is not a pseudo-element
// may have: below it, a control is as good as hidden.
const minOpacity = 0.3

// noAnimation is what a skin is told of an animation: the measurement
// switches animations off, so an element a skin brought in by one would be
// measured as it starts, hidden.
const noAnimation = "a skin does not animate; a transition on hover or focus is enough"

// isAnimation says whether a property is the animation shorthand or one of
// its longhands, prefixed or not.
func isAnimation(prop string) bool {
	t := strings.TrimPrefix(prop, prefix.FindString(prop))
	return t == "animation" || strings.HasPrefix(t, "animation-")
}

// declaration checks one declaration, with the others of its block beside it.
func (c *checker) declaration(d declaration, block []declaration) {
	written := d.prop
	add := func(rule int, why string) { c.add(rule, d.line, fmt.Sprintf("%s: %s (%s)", written, d.value, why)) }
	if isAnimation(d.prop) {
		add(7, noAnimation)
		return
	}
	prop, known := twin(d.prop)
	if !known {
		if t, ok := unprefixed(d.prop); ok {
			add(7, "a browser's own property a skin may not set: write the unprefixed property "+t)
		} else {
			add(7, "a browser's own property a skin may not set; use the standard property if there is one")
		}
	}
	d.prop = prop
	value := d.value
	if important.MatchString(value) {
		add(7, "!important: drop it; a skin's rules already come after the plain way's")
		value = strings.TrimSpace(important.ReplaceAllString(value, ""))
	}
	bare := withoutStrings(value)
	lower := strings.ToLower(bare)
	names := varNames(bare)
	refers := len(names) > 0
	global := globals[strings.TrimSpace(lower)]

	// 3. No colour written out; and a skin's own properties are its own.
	switch {
	case strings.HasPrefix(d.prop, "--mi-c-"), strings.HasPrefix(d.prop, "--mi-l-"), strings.HasPrefix(d.prop, "--mi-d-"):
		add(3, "a palette colour is not set anew")
	case strings.HasPrefix(d.prop, "--mi-font-"):
		add(9, "a look's font is not set anew")
	case strings.HasPrefix(strings.ToLower(d.prop), "--mi-"):
		add(11, "--mi- names are the look's; a skin's own start with --sk-")
	case strings.HasPrefix(d.prop, "--") && !strings.HasPrefix(d.prop, "--sk-"):
		add(11, "a skin's own property starts with --sk-")
	}
	if strings.Contains(bare, "#") {
		add(3, "a colour written with #: use a palette colour, var(--mi-c-…)")
	}
	if m := colourFuncs.FindString(bare); m != "" {
		add(3, "a colour written with "+m+": use a palette colour, var(--mi-c-…)")
	}
	for _, w := range idents.FindAllString(bare, -1) {
		if !strings.HasPrefix(w, "--") && !strings.HasSuffix(w, "(") && namedColours[strings.ToLower(w)] && !namesThings[d.prop] {
			add(3, "the colour name "+w+": use a palette colour, var(--mi-c-…)")
		}
		if vendor.MatchString(w) && !namesThings[d.prop] && !browserWord(d.prop, w) && !fetches.MatchString(w) {
			add(7, "a browser's own word: "+w)
		}
	}
	for _, name := range names {
		switch {
		case strings.HasPrefix(name, "--mi-l-"), strings.HasPrefix(name, "--mi-d-"):
			add(3, name+" is one mode's colour; use --mi-c-")
		case strings.HasPrefix(name, "--mi-c-") && !slices.Contains(palette, strings.TrimPrefix(name, "--mi-c-")):
			add(3, name+" is no colour of the palette")
		}
	}

	// 4. Text is coloured with one ink.
	if transparentOK, ok := textInks[d.prop]; ok {
		switch {
		case slices.Contains(inks, value), strings.EqualFold(value, "inherit"), strings.EqualFold(value, "currentColor"):
		case transparentOK && strings.EqualFold(value, "transparent"):
		case (d.prop == "fill" || d.prop == "stroke") && strings.EqualFold(value, "none"):
		case value == onAccent:
			if !fills(block, accent) {
				add(4, "onAccent only in a rule whose one background is the accent")
			}
		case value == onBrand:
			if !fills(block, brand) && !d.inside {
				add(4, "onBrand only in a rule whose one background is the brand, or whose every selector is inside [data-region=\"aside\"] or [data-region=\"backdrop\"]")
			}
		default:
			add(4, "not one ink: write var(--mi-c-text), textQuiet, accentText, problem or success, inherit or currentColor")
		}
	}
	if lines[d.prop] {
		for _, name := range names {
			if !strings.HasPrefix(name, "--mi-c-") {
				add(3, name+" is no colour of the palette")
			}
		}
	}
	if textShorthands[d.prop] {
		for _, name := range names {
			if !slices.Contains(inks, "var("+name+")") {
				add(4, name+" is not an ink")
			}
		}
	}

	// 5. A background is a surface.
	switch {
	case isBackground(d.prop) && d.area:
		if !brandFill(value, lower, names) {
			add(5, "a brand's area is filled with the brand's colour and nothing else")
		}
	case isBackground(d.prop):
		if !background(value, lower, names) {
			add(5, "not one surface, the accent, the brand, transparent or none, nor a gradient or mix of surfaces")
		}
	}

	// 7. A brand's area keeps its ring and is not repainted by its edges.
	if d.area {
		if (d.prop == "outline" || d.prop == "outline-color") && slices.Contains(names, "--mi-c-focus") {
			add(7, "the focus ring inside a brand's area is onBrand, not focus")
		}
		if isEdge(d.prop) && !c.within(lower, 8, 0.5, "thick") {
			add(7, "a border or an outline on a brand's area is at most 8px wide, written plainly, or a --sk- property whose every value is")
		}
		if d.prop == "box-shadow" {
			for _, shadow := range splitTop(lower) {
				if hasWord(shadow, "inset") && !c.within(shadow, 8, 0.5) {
					add(7, "an inset shadow on a brand's area is at most 8px, written plainly, or a --sk- property whose every value is")
					break
				}
			}
		}
	}

	// 6. The shade is only for shadows.
	if slices.Contains(names, "--mi-c-shade") && d.prop != "box-shadow" && d.prop != "filter" {
		add(6, "the shade outside box-shadow and filter")
	}

	// 7. Nothing hidden, pinned or forced.
	if refusedProp(d.prop) {
		add(7, d.prop+" is never set by a skin: leave it out")
	}
	if refusedProp(d.prop) {
		// Said above.
	} else if global {
		// A global word is allowed wherever a property is held to a list.
	} else {
		c.held(d, add, lower, refers)
	}
	if d.prop == "filter" {
		if !pseudoElements(d.selector) {
			add(7, "a filter only on ::before or ::after")
		}
	}

	// 8. No words added.
	c.words(d, add, value, bare)

	// 9. Only the look's fonts.
	if d.prop == "font-family" && !slices.Contains(fonts, value) && !strings.EqualFold(value, "inherit") {
		add(9, "not one of the look's fonts")
	}
	if d.prop == "font" && !strings.EqualFold(value, "inherit") {
		add(9, "the shorthand font may only inherit")
	}
}

// held checks the properties rule 7 holds to a list of values.
func (c *checker) held(d declaration, add func(int, string), lower string, refers bool) {
	lower = strings.TrimSpace(lower)
	switch d.prop {
	case "mix-blend-mode":
		if lower != "normal" {
			add(7, "a blend is normal")
		}
	case "line-height":
		if !lineHeight(strings.TrimSpace(d.value), lower) {
			add(7, "a line height is normal, var(--mi-leading-…), or plain: at least 0.9, 0.9em, 0.9rem, 12px or 90%")
		}
	case "background-blend-mode":
		if lower != "normal" {
			add(7, "a background's blend is normal")
		}
	case "background-clip":
		for _, w := range tokens(lower) {
			if w != "border-box" && w != "padding-box" {
				add(7, "a background is clipped to border-box or padding-box")
				break
			}
		}
	case "container-type":
		if lower != "normal" && lower != "inline-size" {
			add(7, "container-type is normal or inline-size")
		}
	case "container":
		if _, kind, ok := strings.Cut(lower, "/"); ok && strings.TrimSpace(kind) != "normal" && strings.TrimSpace(kind) != "inline-size" {
			add(7, "a container's type is normal or inline-size")
		}
	case "pointer-events", "user-select":
		if refers {
			add(7, d.prop+" is written out: auto, or none on ::before or ::after")
		}
		if lower == "none" && !pseudoElements(d.selector) {
			add(7, d.prop+": none only on ::before or ::after")
		}
		if d.prop == "pointer-events" && lower != "none" && lower != "auto" {
			add(7, "pointer-events is auto, or none on ::before or ::after")
		}
	case "content-visibility":
		if lower != "visible" {
			add(7, "content-visibility is visible")
		}
	case "contain":
		for _, w := range strings.Fields(lower) {
			if !(w == "none" || w == "content" || w == "layout" || w == "paint" || w == "inline-size" || w == "style") {
				add(7, "contain is none, content, or layout, paint, inline-size and style")
				break
			}
		}
	case "word-spacing":
		if ls, ok := c.lengths(lower, false); lower != "normal" && (!ok || len(ls) != 1 || ls[0].n < 0 || len(tokens(lower)) != 1) {
			add(7, "word-spacing is normal or a plain length of at least 0")
		}
	case "text-decoration-thickness", "text-decoration":
		if lower != "auto" && !c.within(lower, 4, 0.25) {
			add(7, "a decoration is at most 0.25em or 4px thick, written plainly, or a --sk- property whose every value is")
		}
	case "-webkit-text-stroke-width", "-webkit-text-stroke":
		if !c.within(lower, 2, 0.08, "medium", "thick") {
			add(7, "a stroke is at most 0.08em or 2px wide, written plainly, or a --sk- property whose every value is")
		}
	case "outline-offset":
		if ls, ok := c.lengths(lower, false); !ok || len(ls) != 1 || len(tokens(lower)) != 1 ||
			(ls[0].unit == "px" && ls[0].n < -4) || (ls[0].unit == "em" && ls[0].n < -0.25) {
			add(7, "an outline is offset by a plain length, inward by at most 4px or 0.25em")
		}
	case "caret-color":
		if m := varCall.FindStringSubmatch(lower); lower != "auto" && lower != "currentcolor" &&
			(m == nil || m[2] != "" || !strings.HasPrefix(m[1], "--mi-c-")) {
			add(7, "a caret is auto, currentColor or one palette colour, var(--mi-c-…)")
		}
	case "display":
		if hasWord(lower, "none") || hasWord(lower, "contents") || refers {
			add(7, "nothing is hidden or dissolved, and display is written out")
		}
	case "z-index":
		if lower != "auto" && !regexp.MustCompile(`^\d+$`).MatchString(lower) {
			add(7, "z-index is auto or a plain whole number")
		}
	case "font-size":
		if m := unitSize.FindStringSubmatch(lower); m != nil && minFontSizes[m[2]] == 0 {
			add(7, "the unit "+m[2]+" is not one of px, em, rem and %")
		} else if !fontSize(strings.TrimSpace(d.value), lower) {
			add(7, "a font size is at least 8px, 0.5em, 0.5rem or 50%, written plainly, or var(--mi-size-…)")
		}
	case "list-style-type", "list-style":
		for _, w := range strings.Fields(lower) {
			if d.prop == "list-style-type" || !hasWord("inside outside", w) {
				if !listStyles[w] {
					add(7, "a list's marker is none, disc, circle or square")
					break
				}
			}
		}
	case "backdrop-filter":
		if refers || colourFuncs.MatchString(lower) {
			add(7, "a backdrop filter is written out")
		}
		for _, w := range idents.FindAllString(lower, -1) {
			if strings.HasSuffix(w, "(") && !backdrops.MatchString(w) {
				add(7, "a backdrop filter only blurs and saturates")
				break
			}
		}
	case "position":
		switch {
		case refers:
			add(7, "position is written out")
		case positions[lower]:
		case lower == "absolute" && pseudoElements(d.selector):
		default:
			add(7, "position is static or relative, or absolute on a pseudo-element")
		}
	case "opacity":
		if !pseudoElements(d.selector) && !(opacity(lower) >= minOpacity) {
			add(7, fmt.Sprintf("an opacity is at least %v, written as a plain number, except on ::before or ::after", minOpacity))
		}
	case "filter":
		for _, m := range opacityFilter.FindAllStringSubmatch(lower, -1) {
			if !pseudoElements(d.selector) && !(opacity(m[1]) >= minOpacity) {
				add(7, fmt.Sprintf("an opacity is at least %v, written as a plain number, except on ::before or ::after", minOpacity))
			}
		}
	}
}

// words checks rule 8: strings hold only symbols and punctuation, nothing
// reads text from the page, and content is written out with no alternative
// text but an empty one.
func (c *checker) words(d declaration, add func(int, string), value, bare string) {
	fontSettings := d.prop == "font-feature-settings" || d.prop == "font-variation-settings"
	for _, s := range stringsIn(value) {
		if fontSettings && featureTag.MatchString(s) {
			continue
		}
		if strings.ContainsFunc(s, func(r rune) bool { return !symbol(r) }) {
			add(8, "a string may hold no word: only spaces, symbols and punctuation")
			break
		}
	}
	if m := attr.FindString(bare); m != "" {
		add(8, m+" reads text from the page: write the symbol as a string")
	}
	if d.prop != "content" {
		return
	}
	if !pseudoElements(d.selector) {
		add(8, "content only on ::before or ::after: on an element it replaces the element's own text")
	}
	if m := textFuncs.FindString(value); m != "" {
		add(8, m+" writes text: write the symbol as a string")
	}
	if len(varNames(bare)) > 0 {
		add(8, "content is written out, not read from a property")
	}
	if parts := slashes(value); len(parts) > 2 {
		add(8, "content has one alternative text at most")
	} else if len(parts) == 2 {
		if alt := strings.TrimSpace(parts[1]); alt != `""` && alt != "''" {
			add(8, "an alternative text is empty: \"\"")
		}
	}
}

// symbols are the blocks of symbols and punctuation a string may hold,
// besides a space and ASCII's punctuation and symbols.
var symbols = [][2]rune{
	{0x00A1, 0x00BF}, {0x00D7, 0x00D7}, {0x00F7, 0x00F7}, // Latin-1 punctuation and symbols, × and ÷
	{0x2010, 0x2027}, {0x2030, 0x205E}, // general punctuation
	{0x2190, 0x21FF},                                     // arrows
	{0x2200, 0x22FF},                                     // mathematical operators
	{0x2300, 0x23FF},                                     // miscellaneous technical
	{0x2500, 0x25FF},                                     // box drawing, block elements, geometric shapes
	{0x2600, 0x26FF},                                     // miscellaneous symbols
	{0x2700, 0x27BF},                                     // dingbats
	{0x27F0, 0x27FF}, {0x2900, 0x297F}, {0x2B00, 0x2BFF}, // supplemental arrows, symbols and arrows
}

// symbol says whether a string may hold r: a space, ASCII punctuation or a
// symbol, or a character of the blocks of symbols that is no letter, mark,
// number or invisible format character.
func symbol(r rune) bool {
	if r < 0x80 {
		return r == ' ' || (r > ' ' && r < 0x7F && !unicode.IsLetter(r) && !unicode.IsDigit(r))
	}
	if unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.Cf, unicode.Zs, unicode.Zl, unicode.Zp) {
		return false
	}
	for _, b := range symbols {
		if r >= b[0] && r <= b[1] {
			return true
		}
	}
	return false
}

// slashes splits a value at each slash outside strings and parentheses.
func slashes(v string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '"', '\'':
			if end := stringEnd(v, i); end >= 0 {
				i = end
			}
		case '(':
			depth++
		case ')':
			depth--
		case '/':
			if depth == 0 {
				out = append(out, v[start:i])
				start = i + 1
			}
		}
	}
	return append(out, v[start:])
}

// fills says whether the block has exactly one background, prefixed twins
// counted, and it is exactly the colour, written unprefixed: a second one,
// whatever it is, could paint over it, and a prefixed one may paint nothing.
func fills(block []declaration, colour string) bool {
	var found []declaration
	for _, o := range block {
		if t, _ := twin(o.prop); isBackground(t) {
			found = append(found, o)
		}
	}
	return len(found) == 1 && isBackground(found[0].prop) && strings.TrimSpace(found[0].value) == colour
}

// brandAreas are the regions the brand fills.
var brandAreas = []string{"aside", "backdrop"}

// namesArea says whether a selector names a brand's area anywhere: an
// attribute selector on data-region that could match aside or backdrop,
// with any operator, quoting, spacing, case or flag; a bare [data-region]
// names every region.
func namesArea(selector string) bool {
	for _, loc := range notGroup.FindAllStringIndex(selector, -1) {
		if strings.Contains(strings.ToLower(inParens(selector, loc[1]-1)), "data-region") {
			return true
		}
	}
	for _, m := range regionAttr.FindAllStringSubmatch(selector, -1) {
		op, v := m[1], strings.ToLower(m[2]+m[3]+m[4])
		if op == "" {
			return true
		}
		for _, a := range brandAreas {
			switch {
			case op == "^=" && v != "" && strings.HasPrefix(a, v),
				op == "$=" && v != "" && strings.HasSuffix(a, v),
				op == "*=" && v != "" && strings.Contains(a, v),
				(op == "=" || op == "~=" || op == "|=") && v == a:
				return true
			}
		}
	}
	return false
}

// inParens is what the parenthesis at open holds, to its match or the end.
func inParens(s string, open int) string {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[open+1 : i]
			}
		}
	}
	return s[open+1:]
}

// certainlyInside says whether every selector of the list matches only what
// is inside a brand's area, or the area itself: each has [data-region=aside]
// or [data-region=backdrop], with = or ~=, outside every parenthesis (so
// not in :not() or :has()), and no sibling combinator after it.
func certainlyInside(selector string) bool {
	parts := splitTop(selector)
	if len(parts) == 0 {
		return false
	}
	for _, p := range parts {
		if !oneInside(p) {
			return false
		}
	}
	return true
}

// oneInside is certainlyInside for one selector.
func oneInside(sel string) bool {
	top := atTop(sel)
	for _, loc := range regionAttr.FindAllStringSubmatchIndex(top, -1) {
		m := regionAttr.FindStringSubmatch(top[loc[0]:loc[1]])
		op, v := m[1], m[2]+m[3]+m[4]
		if (op != "=" && op != "~=") || (v != "aside" && v != "backdrop") {
			continue
		}
		if !strings.ContainsAny(top[loc[1]:], "+~") {
			return true
		}
	}
	return false
}

// atTop is the selector with what is inside each parenthesis blanked, and
// each attribute selector's operator and value kept: what stands at its top.
// The characters that give a selector its shape ([ ] ( ) + ~) are replaced by
// an underscore inside a string, so a string that spells another selector or
// a combinator is only text: [title='[data-region="aside"]'] names no area.
func atTop(sel string) string {
	b := []byte(sel)
	for i := 0; i < len(b); i++ {
		if b[i] != '"' && b[i] != '\'' {
			continue
		}
		end := stringEnd(sel, i)
		if end < 0 {
			break
		}
		for j := i + 1; j < end; j++ {
			if strings.IndexByte("[]()+~", b[j]) >= 0 {
				b[j] = '_'
			}
		}
		i = end
	}
	depth := 0
	for i := 0; i < len(b); i++ {
		switch {
		case b[i] == '(':
			depth++
			continue
		case b[i] == ')':
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth > 0 {
			b[i] = ' '
		}
	}
	return string(b)
}

// staysInside says whether a rule nested in one certainly inside an area
// matches only inside it too: no sibling combinator, and no & inside a
// parenthesis.
func staysInside(sel string) bool {
	if strings.ContainsAny(atTop(sel), "+~") {
		return false
	}
	for i := 0; i < len(sel); i++ {
		if sel[i] == '(' && strings.Contains(inParens(sel, i), "&") {
			return false
		}
	}
	return true
}

// brandFill says whether a brand's area is filled with the brand alone:
// exactly the brand, or a gradient or mix of the brand and transparent.
func brandFill(value, lower string, names []string) bool {
	if value == brand {
		return true
	}
	if !mixes.MatchString(lower) || hasWord(lower, "currentcolor") || len(names) == 0 {
		return false
	}
	for _, name := range names {
		if name != "--mi-c-brand" {
			return false
		}
	}
	return true
}

// pseudoElements says whether every selector of the list ends in ::before
// or ::after.
func pseudoElements(selector string) bool {
	parts := splitTop(selector)
	if len(parts) == 0 {
		return false
	}
	for _, p := range parts {
		if !pseudoElement.MatchString(strings.TrimSpace(p)) {
			return false
		}
	}
	return true
}

// splitTop splits a selector list at the commas outside parentheses.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i, ch := range s {
		switch ch {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	if strings.TrimSpace(s[start:]) != "" {
		out = append(out, s[start:])
	}
	return out
}

// opacity is an opacity written as a number or a percentage, or -1 when it
// is written another way.
func opacity(v string) float64 {
	v = strings.TrimSpace(v)
	scale := 1.0
	if p, ok := strings.CutSuffix(v, "%"); ok {
		v, scale = p, 100
	}
	if !plainNumber.MatchString(v) {
		return -1
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return -1
	}
	return n / scale
}

// background says whether a background's value is allowed: exactly one
// surface, the accent, the brand, transparent or none; or gradients and mixes
// whose only colours are surfaces and transparent.
func background(value, lower string, names []string) bool {
	switch {
	case slices.Contains(surfaces, value), value == accent, value == brand:
		return true
	case strings.EqualFold(value, "transparent"), strings.EqualFold(value, "none"):
		return true
	case !mixes.MatchString(lower), hasWord(lower, "currentcolor"):
		return false
	}
	for _, name := range names {
		if !slices.Contains(surfaces, "var("+name+")") {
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

// stringsIn are the strings of the value, as written: a skin has no
// backslash, so a string holds no escape.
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
		out = append(out, v[i+1:end])
		i = end
	}
	return out
}

func gzipped(b []byte) int {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Len()
}

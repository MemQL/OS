// Package skin holds the rules a look's skin keeps, and the check that holds
// every skin to them. A skin is one stylesheet that restyles what the plain
// way draws; it adds no element, no word and no behaviour, and it paints only
// with the look's palette and fonts.
//
// The check reads a stylesheet as far as the rules need, not as a browser
// parses it, and it judges values one declaration at a time. It does not try
// to catch what is drawn with allowed values: a huge inset shadow or a
// gradient of surfaces painted over a box, a transform or size that shrinks
// a control to nothing, text the colour of what is behind it through a
// surface mix, an element moved off its place with margins, a pseudo-element
// laid over a control, a text-shadow used to move text, or anything else that
// needs to know the layout. For those the measurement of looks and the
// pictures are the second line of defence, with review.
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
	zero          = regexp.MustCompile(`^[+-]?(0*\.?0+|0+\.)([a-z%]+)?$`)
	vendor        = regexp.MustCompile(`(?i)^-(webkit|moz)-`)
	backdrops     = regexp.MustCompile(`(?i)^(blur|saturate)\($`)
	motion        = regexp.MustCompile(`^\(\s*prefers-reduced-motion\s*(:\s*(reduce|no-preference)\s*)?\)$`)
	opacityFilter = regexp.MustCompile(`opacity\(([^)]*)\)`)
	pseudoElement = regexp.MustCompile(`(?i)::?(before|after)$`)
	supports      = regexp.MustCompile(`^(not\s*)?\(.*\)$`)
	space         = regexp.MustCompile(`\s+`)
	brandArea     = regexp.MustCompile(`(?i)\[\s*data-region\s*=\s*["']?(aside|backdrop)["']?\s*\]$`)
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
			c.block(it.open+1, it.close, "")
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
			c.block(it.open+1, it.close, "")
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
// declarations against each other. selector is the style rule the block
// belongs to, or "" for one that belongs to none.
func (c *checker) block(from, to int, selector string) {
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
			decls = append(decls, declaration{prop: prop, value: strings.TrimSpace(value), line: line, selector: selector})
			continue
		}
		inner := it.head
		if strings.HasPrefix(it.head, "@") {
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
			if !allowed {
				c.add(1, line, "an at-rule that is not allowed: "+short(it.head))
			}
			inner = selector
		}
		c.block(it.open+1, it.close, inner)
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
	"color": false, "-webkit-text-fill-color": false,
	"-webkit-text-stroke-color": true, "text-emphasis-color": true,
}

// textShorthands set a colour of text among other things: every palette
// colour they name is an ink.
var textShorthands = map[string]bool{"text-emphasis": true, "-webkit-text-stroke": true}

// lines are the properties that colour a caret or a line by the text, and
// may take any colour of the palette.
var lines = map[string]bool{"caret-color": true, "text-decoration-color": true, "text-decoration": true}

// refused are the properties a skin never sets: they hide, cut away or move
// what is drawn.
var refused = map[string]bool{
	"visibility": true, "pointer-events": true, "content-visibility": true, "all": true,
	"clip-path": true, "clip": true, "text-indent": true,
}

// refusedProp says whether a skin may not set the property at all.
func refusedProp(prop string) bool {
	return refused[prop] || prop == "mask" || strings.HasPrefix(prop, "mask-") || strings.HasPrefix(prop, "-webkit-mask") ||
		prop == "border-image" || strings.HasPrefix(prop, "border-image-")
}

// listStyles are the markers a list may have.
var listStyles = map[string]bool{"none": true, "disc": true, "circle": true, "square": true}

// lookValues are the custom properties the look sets for sizes and spacing,
// which a skin reads and never sets anew.
var lookValues = []string{"--mi-size-", "--mi-space-", "--mi-control", "--mi-radius", "--mi-fast", "--mi-slow"}

// positions are the positions a skin may set; absolute only on a
// pseudo-element.
var positions = map[string]bool{"static": true, "relative": true}

// minOpacity is the least opacity an element that is not a pseudo-element
// may have: below it, a control is as good as hidden.
const minOpacity = 0.3

// declaration checks one declaration, with the others of its block beside it.
func (c *checker) declaration(d declaration, block []declaration) {
	add := func(rule int, why string) { c.add(rule, d.line, fmt.Sprintf("%s: %s (%s)", d.prop, d.value, why)) }
	value := d.value
	if important.MatchString(value) {
		add(7, "!important")
		value = strings.TrimSpace(important.ReplaceAllString(value, ""))
	}
	bare := withoutStrings(value)
	lower := strings.ToLower(bare)
	names := varNames(bare)
	refers := len(names) > 0

	// 3. No colour written out.
	switch {
	case strings.HasPrefix(d.prop, "--mi-c-"), strings.HasPrefix(d.prop, "--mi-l-"), strings.HasPrefix(d.prop, "--mi-d-"):
		add(3, "a palette colour is not set anew")
	case strings.HasPrefix(d.prop, "--mi-font-"):
		add(9, "a look's font is not set anew")
	case slices.ContainsFunc(lookValues, func(p string) bool { return strings.HasPrefix(d.prop, p) }):
		add(7, "a look's size is not set anew")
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
		if vendor.MatchString(w) && !strings.HasSuffix(w, "(") {
			add(3, "the browser's own word "+w)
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
		case value == onAccent:
			if !fills(block, accent) {
				add(4, "onAccent only where the same rule sets the background to the accent")
			}
		case value == onBrand:
			if !fills(block, brand) {
				add(4, "onBrand only where the same rule sets the background to the brand")
			}
		default:
			add(4, "not one ink")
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
	if d.prop == "background" || d.prop == "background-color" || d.prop == "background-image" {
		if !background(value, lower, names) {
			add(5, "not one surface, the accent, the brand, transparent or none, nor a gradient or mix of surfaces")
		}
		if value == accent && brandAreas(d.selector) {
			add(5, "the brand's large area is filled with the brand, never the accent")
		}
	}

	// 6. The shade is only for shadows.
	if slices.Contains(names, "--mi-c-shade") && d.prop != "box-shadow" && d.prop != "filter" {
		add(6, "the shade outside box-shadow and filter")
	}

	// 7. Nothing hidden, pinned or forced.
	if refusedProp(d.prop) {
		add(7, d.prop+" is not set")
	}
	switch d.prop {
	case "display":
		if hasWord(lower, "none") || hasWord(lower, "contents") || refers {
			add(7, "nothing is hidden or dissolved, and display is written out")
		}
	case "z-index":
		if n, err := strconv.Atoi(strings.TrimSpace(lower)); lower != "auto" && (err != nil || n < 0) {
			add(7, "z-index is auto or a whole number of at least 0, written out")
		}
	case "font-size":
		if zero.MatchString(strings.TrimSpace(lower)) {
			add(7, "a font size of zero")
		}
		for _, name := range names {
			if !strings.HasPrefix(name, "--mi-") {
				add(7, "a font size reads only the look's sizes")
			}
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
			add(7, fmt.Sprintf("an element that is not a pseudo-element has an opacity of at least %v, written out", minOpacity))
		}
	case "filter":
		if !pseudoElements(d.selector) {
			add(7, "a filter only on ::before or ::after")
		}
		for _, m := range opacityFilter.FindAllStringSubmatch(lower, -1) {
			if !pseudoElements(d.selector) && !(opacity(m[1]) >= minOpacity) {
				add(7, fmt.Sprintf("an element that is not a pseudo-element is filtered to an opacity of at least %v, written out", minOpacity))
			}
		}
	}

	// 8. No words added: no letter or digit in any string, and content is
	// written out.
	fontSettings := d.prop == "font-feature-settings" || d.prop == "font-variation-settings"
	for _, s := range stringsIn(value) {
		if fontSettings && featureTag.MatchString(s) {
			continue
		}
		if strings.ContainsFunc(s, wordy) {
			add(8, "a letter, a mark or a number in a string")
			break
		}
	}
	if m := attr.FindString(bare); m != "" {
		add(8, m+" reads text from the page")
	}
	if d.prop == "content" {
		if m := textFuncs.FindString(value); m != "" {
			add(8, m+" writes text")
		}
		if refers {
			add(8, "content is written out, not read from a property")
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

// wordy says whether r could be read as part of a word: a letter, a mark or
// a number of any script, or an enclosed letter or number such as ① or 🅱.
func wordy(r rune) bool {
	return unicode.In(r, unicode.L, unicode.M, unicode.N) ||
		(r >= 0x2460 && r <= 0x24FF) || (r >= 0x1F100 && r <= 0x1F2FF)
}

// fills says whether the block sets the background to exactly the colour.
func fills(block []declaration, colour string) bool {
	return slices.ContainsFunc(block, func(o declaration) bool {
		return (o.prop == "background" || o.prop == "background-color") && o.value == colour
	})
}

// brandAreas says whether a selector of the list is the brand's large area:
// the aside or the backdrop region.
func brandAreas(selector string) bool {
	for _, p := range splitTop(selector) {
		if brandArea.MatchString(strings.TrimSpace(p)) {
			return true
		}
	}
	return false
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

package render

import (
	"errors"
	"strings"
)

// A drawing's style sheets are read as far as icons use them: rules whose
// selectors are types, classes and ids joined by descendant and child
// combinators, and media rules about the color scheme. A rule a still
// drawing never matches, such as one for :hover, is skipped. Anything else
// a browser would act on makes the drawing unsupported rather than drawn
// differently.

type declaration struct {
	prop, value string
	important   bool
}

// compound is one step of a selector: a type, an id and classes, all of
// which an element must have.
type compound struct {
	tag     string
	id      string
	classes []string
	child   bool // the element before it must be its parent, not any ancestor
}

type selector struct {
	parts []compound
	spec  int // ids, classes and types, weighted in that order
}

type rule struct {
	selectors []selector
	decls     []declaration
}

const (
	maxSelectorParts = 8
	maxMatchSteps    = 5_000_000
	maxMediaDepth    = 4
)

var errSkipRule = errors.New("rule never matches")

func cssSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' }

// stripComments removes comments and the markup comment tokens a style
// element may carry, leaving strings as they are.
func stripComments(css string) string {
	var b strings.Builder
	for i := 0; i < len(css); {
		switch {
		case css[i] == '"' || css[i] == '\'':
			j := i + 1
			for j < len(css) && css[j] != css[i] {
				j++
			}
			j = min(j+1, len(css))
			b.WriteString(css[i:j])
			i = j
		case strings.HasPrefix(css[i:], "/*"):
			end := strings.Index(css[i+2:], "*/")
			if end < 0 {
				return b.String()
			}
			b.WriteByte(' ')
			i += end + 4
		case strings.HasPrefix(css[i:], "<!--"):
			i += 4
		case strings.HasPrefix(css[i:], "-->"):
			i += 3
		default:
			b.WriteByte(css[i])
			i++
		}
	}
	return b.String()
}

// scanTo finds the first of the bytes in stop outside strings and brackets.
func scanTo(css string, i int, stop string) int {
	depth := 0
	for ; i < len(css); i++ {
		switch c := css[i]; {
		case c == '"' || c == '\'':
			j := strings.IndexByte(css[i+1:], c)
			if j < 0 {
				return -1
			}
			i += j + 1
		case c == '(' || c == '[':
			depth++
		case (c == ')' || c == ']') && depth > 0:
			depth--
		case depth == 0 && strings.IndexByte(stop, c) >= 0:
			return i
		}
	}
	return -1
}

// block finds the brace that closes the one at open.
func block(css string, open int) int {
	depth := 0
	for i := open; i < len(css); i++ {
		switch css[i] {
		case '"', '\'':
			j := strings.IndexByte(css[i+1:], css[i])
			if j < 0 {
				return len(css)
			}
			i += j + 1
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return len(css)
}

// parseSheet reads a style sheet's rules into rules, in order.
func parseSheet(css string, dark bool, rules *[]rule, depth int) error {
	for i := 0; ; {
		for i < len(css) && cssSpace(css[i]) {
			i++
		}
		if i >= len(css) {
			return nil
		}
		j := scanTo(css, i, "{;")
		if j < 0 {
			return nil
		}
		prelude := strings.TrimSpace(css[i:j])
		if css[j] == ';' {
			i = j + 1 // @charset, @namespace and stray text
			continue
		}
		end := block(css, j)
		body := css[j+1 : end]
		i = end + 1
		if strings.HasPrefix(prelude, "@") {
			end := ident(prelude, 1)
			name, query := prelude[:end], prelude[end:]
			switch strings.ToLower(name) {
			case "@media":
				ok, err := mediaMatches(query, dark)
				if err != nil {
					return err
				}
				if depth >= maxMediaDepth {
					return ErrTooComplex
				}
				if ok {
					if err := parseSheet(body, dark, rules, depth+1); err != nil {
						return err
					}
				}
			case "@supports", "@layer", "@container", "@scope", "@import":
				return &Unsupported{"style sheet rules beyond types, classes and ids"}
			}
			continue // @font-face, @keyframes and the like draw nothing here
		}
		sels, err := parseSelectors(prelude)
		if errors.Is(err, errSkipRule) {
			continue
		}
		if err != nil {
			return err
		}
		*rules = append(*rules, rule{selectors: sels, decls: parseDecls(body)})
	}
}

// mediaMatches decides a media query list about the color scheme.
func mediaMatches(query string, dark bool) (bool, error) {
	any := false
	for _, q := range strings.Split(query, ",") {
		all := true
		for _, part := range strings.Split(strings.ToLower(q), " and ") {
			part = strings.Join(strings.Fields(part), "")
			switch part {
			case "screen", "all", "onlyscreen", "onlyall":
			case "print", "speech", "onlyprint":
				all = false
			case "(prefers-color-scheme:dark)":
				all = all && dark
			case "(prefers-color-scheme:light)":
				all = all && !dark
			default:
				return false, &Unsupported{"media queries other than the color scheme"}
			}
		}
		any = any || all
	}
	return any, nil
}

// dynamic pseudo-classes and pseudo-elements never match in a still drawing.
var dynamic = map[string]bool{"hover": true, "active": true, "focus": true, "focus-visible": true,
	"focus-within": true, "visited": true, "link": true, "target": true, "any-link": true}

func identByte(b byte) bool {
	return b == '-' || b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80
}

func ident(s string, i int) int {
	for i < len(s) && identByte(s[i]) {
		i++
	}
	return i
}

// parseSelectors reads a group of selectors. It reports errSkipRule when
// none of them can ever match.
func parseSelectors(prelude string) ([]selector, error) {
	var out []selector
	for _, part := range strings.Split(prelude, ",") {
		s, err := parseSelector(strings.TrimSpace(part))
		if errors.Is(err, errSkipRule) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, errSkipRule
	}
	return out, nil
}

var errUnreadSelector = &Unsupported{"style sheet rules beyond types, classes and ids"}

func parseSelector(s string) (selector, error) {
	var sel selector
	never := false
	child := false
	for i := 0; ; {
		for i < len(s) && cssSpace(s[i]) {
			i++
		}
		if i < len(s) && s[i] == '>' {
			if len(sel.parts) == 0 || child {
				return sel, errSkipRule
			}
			child = true
			i++
			for i < len(s) && cssSpace(s[i]) {
				i++
			}
		}
		if i >= len(s) {
			break
		}
		c := compound{child: child}
		child = false
		start := i
		if s[i] == '*' {
			i++
		} else if j := ident(s, i); j > i {
			c.tag, i = s[i:j], j
			sel.spec++
		}
	steps:
		for i < len(s) {
			switch s[i] {
			case '#', '.':
				j := ident(s, i+1)
				if j == i+1 {
					return sel, errSkipRule
				}
				if s[i] == '#' {
					c.id = s[i+1 : j]
					sel.spec += 1_000_000
				} else {
					c.classes = append(c.classes, s[i+1:j])
					sel.spec += 1_000
				}
				i = j
			case ':':
				element := i+1 < len(s) && s[i+1] == ':'
				j := i + 1
				if element {
					j++
				}
				k := ident(s, j)
				switch {
				case k == j:
					return sel, errSkipRule
				case k < len(s) && s[k] == '(' || !element && !dynamic[strings.ToLower(s[j:k])]:
					return sel, errUnreadSelector
				}
				never = true // pseudo-elements and dynamic states never apply to a still drawing
				i = k
			case '[', '+', '~', '|':
				return sel, errUnreadSelector
			default:
				break steps
			}
		}
		if i == start || i < len(s) && !cssSpace(s[i]) && s[i] != '>' {
			return sel, errSkipRule
		}
		if sel.parts = append(sel.parts, c); len(sel.parts) > maxSelectorParts {
			return sel, ErrTooComplex
		}
	}
	if len(sel.parts) == 0 || child {
		return sel, errSkipRule
	}
	if never {
		return sel, errSkipRule
	}
	return sel, nil
}

// parseDecls reads a declaration block or a style attribute.
func parseDecls(body string) []declaration {
	var out []declaration
	for i := 0; i < len(body); {
		j := scanTo(body, i, ";")
		if j < 0 {
			j = len(body)
		}
		prop, value, ok := strings.Cut(body[i:j], ":")
		i = j + 1
		if !ok {
			continue
		}
		d := declaration{prop: strings.ToLower(strings.TrimSpace(prop)), value: strings.TrimSpace(value)}
		if bang := strings.LastIndexByte(d.value, '!'); bang >= 0 && strings.EqualFold(strings.TrimSpace(d.value[bang+1:]), "important") {
			d.value, d.important = strings.TrimSpace(d.value[:bang]), true
		}
		if d.prop != "" && d.value != "" {
			out = append(out, d)
		}
	}
	return out
}

func (c *compound) matches(n *node) bool {
	if c.tag != "" && c.tag != n.tag || c.id != "" && c.id != n.id {
		return false
	}
	for _, want := range c.classes {
		found := false
		for _, have := range n.classes {
			if have == want {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// matches reports whether the selector picks n, spending one of steps for
// each comparison so that no sheet can stall the reader.
func (s *selector) matches(n *node, steps *int) bool {
	return matchFrom(s.parts, len(s.parts)-1, n, steps)
}

func matchFrom(parts []compound, i int, n *node, steps *int) bool {
	if *steps--; *steps < 0 || !parts[i].matches(n) {
		return false
	}
	if i == 0 {
		return true
	}
	if parts[i].child {
		return n.parent != nil && matchFrom(parts, i-1, n.parent, steps)
	}
	for a := n.parent; a != nil; a = a.parent {
		if matchFrom(parts, i-1, a, steps) {
			return true
		}
	}
	return false
}

// ruleIndex files each rule under what its selectors' last step requires,
// so an element is compared only with rules that could pick it.
type ruleIndex struct {
	byID, byClass, byTag map[string][]int
	any                  []int
}

func indexRules(rules []rule) ruleIndex {
	ix := ruleIndex{byID: map[string][]int{}, byClass: map[string][]int{}, byTag: map[string][]int{}}
	for i, r := range rules {
		for _, s := range r.selectors {
			last := s.parts[len(s.parts)-1]
			switch {
			case last.id != "":
				ix.byID[last.id] = append(ix.byID[last.id], i)
			case len(last.classes) > 0:
				ix.byClass[last.classes[0]] = append(ix.byClass[last.classes[0]], i)
			case last.tag != "":
				ix.byTag[last.tag] = append(ix.byTag[last.tag], i)
			default:
				ix.any = append(ix.any, i)
			}
		}
	}
	return ix
}

// candidates lists, in order and once each, the rules that could pick n.
func (ix ruleIndex) candidates(n *node) []int {
	lists := [][]int{ix.any, ix.byTag[n.tag]}
	if n.id != "" {
		lists = append(lists, ix.byID[n.id])
	}
	for _, c := range n.classes {
		lists = append(lists, ix.byClass[c])
	}
	seen := map[int]bool{}
	var out []int
	for _, l := range lists {
		for _, i := range l {
			if !seen[i] {
				seen[i] = true
				out = append(out, i)
			}
		}
	}
	// Insertion sort keeps document order; the lists are short.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

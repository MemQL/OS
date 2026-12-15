package skin_test

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MemQL/OS/interface/web/app/build"
	"github.com/MemQL/OS/interface/web/app/build/skin"
)

// scoped is the body inside the block a skin of the look tidy must be.
func scoped(body string) string {
	return "@scope (.mi[data-look=\"tidy\"]) to (:scope .mi) {\n" + body + "\n}\n"
}

// good is a small skin that uses everything the rules allow.
const good = `/* A comment before the block. */
@scope (.mi[data-look="tidy"]) to (:scope .mi) {
  :scope { background-color: var(--mi-c-sunken); --sk-gap: var(--mi-space-4); }
  .mi-column {
    background: linear-gradient(to bottom, var(--mi-c-surface), color-mix(in srgb, var(--mi-c-background) 60%, transparent));
    border: var(--mi-line) solid color-mix(in srgb, var(--mi-c-line) 50%, var(--mi-c-lineStrong));
    box-shadow: 0 1px 2px color-mix(in srgb, var(--mi-c-shade) 14%, transparent);
    font-family: var(--mi-font-display);
  }
  .mi-action[data-weight="primary"] { background-color: var(--mi-c-accent); color: var(--mi-c-onAccent); }
  .mi-action { transition-property: background, border-color; }
  .mi-action[data-weight="quiet"] { color: var(--mi-c-accentText); background: transparent; }
  .mi-item::before { content: ""; background: none; color: currentColor; }
  .mi-item[aria-current="true"]::after { filter: drop-shadow(0 0 1px var(--mi-c-shade)); color: inherit; }
  .mi-field input { font: inherit; display: block; position: relative; content: "—"; }
  .mi-item::after { content: ""; position: absolute; opacity: 0.2; }
  .mi-tag { opacity: 0.8; text-decoration-color: transparent; caret-color: var(--mi-c-text); -webkit-text-fill-color: currentColor; }
  @media (prefers-reduced-motion: reduce) { .mi-action { transition-duration: 0ms; } }
  @container mi (width < 720px) { .mi-column { border: none; } }
  @supports (backdrop-filter: blur(4px)) { .mi-column { backdrop-filter: blur(4px); } }
  .mi-option { &:hover { background-color: var(--mi-c-wash); } }
  :scope [data-region="aside"], :scope [data-region=backdrop] { background-color: var(--mi-c-brand); color: var(--mi-c-onBrand); }
  :scope [data-region="aside"] [data-role="brand"] { border-color: var(--mi-c-onBrand); }
}
/* A comment after it. */
`

// symbols is a good skin that decorates with symbols, waits on no motion,
// folds by its container (after a tab), and uses what round 2 allows.
const symbols = "@scope (.mi[data-look=\"tidy\"]) to (:scope .mi) {\n" +
	"  .mi-item::before { content: \"→ — • ─ │ ✓ ★ ·\"; }\n" +
	"  .mi-notice::before { content: \"⟶\"; opacity: 0.1; }\n" +
	"  .mi-facts dd { font-feature-settings: \"tnum\" 1, \"ss01\"; font-variation-settings: \"wght\" 500; }\n" +
	"  .mi-field input { caret-color: var(--mi-c-accent); text-decoration-color: var(--mi-c-line); }\n" +
	"  .mi-action[data-weight=\"quiet\"] { text-decoration: underline var(--mi-c-accentEdge); }\n" +
	"  .mi-action[aria-disabled=\"true\"] { opacity: 0.38; }\n" +
	"  .mi-column { backdrop-filter: blur(8px) saturate(1.2); z-index: 1; font-size: var(--mi-size-body); }\n" +
	"  .mi-items { list-style: none; }\n" +
	"  .mi-tags { list-style-type: square; }\n" +
	"  .mi-action { transition-duration: var(--mi-fast); }\n" +
	"  @media (prefers-reduced-motion: reduce) { .mi-action { transition-duration: var(--mi-fast); } }\n" +
	"  @container\tmi (width < 720px) { .mi-column { border: none; } }\n" +
	"  @supports (backdrop-filter: blur(4px)) { .mi-column { border: none; } }\n" +
	"}\n"

// twins is a good skin that writes the prefixed forms a browser still needs,
// sizes in the plain forms, a symbol with an empty alternative text, and the
// global words where a property is held to a list.
const twins = "@scope (.mi[data-look=\"tidy\"]) to (:scope .mi) {\n" +
	"  .mi-column { backdrop-filter: blur(12px) saturate(1.4); -webkit-backdrop-filter: blur(12px) saturate(1.4); }\n" +
	"  .mi-item p { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }\n" +
	"  .mi-tag { display: -webkit-inline-box; }\n" +
	"  .mi-action { user-select: none; -webkit-user-select: none; -webkit-tap-highlight-color: transparent; }\n" +
	"  .mi-option { -webkit-tap-highlight-color: var(--mi-c-wash); }\n" +
	"  .mi-field input { appearance: none; -webkit-appearance: none; -moz-appearance: none; }\n" +
	"  :scope { -webkit-font-smoothing: antialiased; -moz-osx-font-smoothing: grayscale; --sk-gap: 12px; }\n" +
	"  .mi-column { width: -webkit-fill-available; max-width: -moz-available; gap: var(--sk-gap); }\n" +
	"  .mi-column { transition: -webkit-backdrop-filter 1s, box-shadow var(--mi-fast); }\n" +
	"  .mi-title { -webkit-text-stroke: 1px var(--mi-c-text); -webkit-text-stroke-width: 1px; -webkit-text-fill-color: var(--mi-c-text); }\n" +
	"  .mi-small { font-size: .875rem; line-height: 1.4; }\n" +
	"  .mi-a { font-size: 13px; line-height: 1.25em; }\n" +
	"  .mi-b { font-size: 90%; line-height: normal; }\n" +
	"  .mi-c { font-size: inherit; line-height: var(--mi-leading-tight); }\n" +
	"  .mi-d { font-size: var(--mi-name-size); }\n" +
	"  .mi-e { font-size: 0.5em; }\n" +
	"  .mi-f { font-size: 8px; }\n" +
	"  .mi-item::before { content: \"//\" / \"\"; }\n" +
	"  .mi-item::after { content: \"→ — • ✓ · « » ¶ § × ÷ ‰ ⌘ ■ ☐ ✦ ⟶ ⤴ ⬤ ‐\"; }\n" +
	"  .mi-quote { quotes: \"«\" \"»\"; }\n" +
	"  .mi-tag { z-index: inherit; opacity: unset; list-style: revert; position: initial; display: unset; mix-blend-mode: normal; }\n" +
	"  .mi-items { z-index: 0; line-height: initial; }\n" +
	"  .mi-icon { fill: currentColor; stroke: var(--mi-c-text); }\n" +
	"  .mi-mark { fill: none; stroke: none; }\n" +
	"  .mi-action[data-weight=\"quiet\"] { text-decoration: underline wavy var(--mi-c-accentEdge) 1px; text-underline-offset: 3px; }\n" +
	"}\n"

// Every good skin passes as written and as the build minifies it.
func TestGoodSkinsPassWrittenAndMinified(t *testing.T) {
	for name, css := range map[string]string{"good": good, "symbols": symbols, "twins": twins} {
		if problems := skin.Check("tidy", []byte(css)); len(problems) != 0 {
			t.Errorf("%s as written was refused: %v", name, problems)
		}
		tree := fstest.MapFS{build.SkinPath("tidy"): {Data: []byte(css)}}
		out, err := build.Skin(tree, "tidy", true)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if problems := skin.Check("tidy", out); len(problems) != 0 {
			t.Errorf("%s minified was refused: %v\n%s", name, problems, out)
		}
	}
}

func TestAGoodSkinPasses(t *testing.T) {
	if problems := skin.Check("tidy", []byte(good)); len(problems) != 0 {
		t.Fatalf("a good skin was refused: %v", problems)
	}
}

// Each bad skin breaks one rule on a line it names: the test finds the
// rule's number and the line in what Check says.
func TestEachRuleRefusesABadSkin(t *testing.T) {
	for _, tc := range []struct {
		name string
		rule int
		line int
		css  string
	}{
		// 1. One block, with the file's own id, holding only what is allowed.
		{"a rule outside the block", 1, 4, scoped(".mi-action { color: inherit; }") + ".x { color: inherit; }\n"},
		{"another look's id", 1, 1, strings.Replace(scoped(".a { color: inherit; }"), "tidy", "quiet", 1)},
		{"no upper bound", 1, 1, "@scope (.mi[data-look=\"tidy\"]) {\n.a { color: inherit; }\n}\n"},
		{"two blocks", 1, 4, scoped(".a { color: inherit; }") + scoped(".b { color: inherit; }")},
		{"no block at all", 1, 1, ".a { color: inherit; }\n"},
		{"an at-rule not allowed", 1, 2, scoped("@font-face { font-family: var(--mi-font-text); }")},
		{"a media query not about motion", 1, 2, scoped("@media print { .a { color: inherit; } }")},
		{"a container query of another container", 1, 2, scoped("@container other (width < 720px) { .a { color: inherit; } }")},
		{"an unclosed block", 1, 1, "@scope (.mi[data-look=\"tidy\"]) to (:scope .mi) {\n.a { color: inherit; }\n"},
		// 2. Nothing fetched.
		{"an import", 2, 1, "@import \"other.css\";\n" + scoped(".a { color: inherit; }")},
		{"an address", 2, 3, scoped(".a {\n  background-image: url(x.png);\n}")},
		// 3. No colour written out.
		{"a hex colour", 3, 2, scoped(".a { border-color: #fff; }")},
		{"rgb", 3, 2, scoped(".a { border-color: rgb(0 0 0); }")},
		{"hsl", 3, 2, scoped(".a { outline-color: hsl(0 0% 0%); }")},
		{"oklch", 3, 2, scoped(".a { border-color: oklch(50% 0.1 200); }")},
		{"a colour name", 3, 2, scoped(".a { border-color: red; }")},
		{"a system colour", 3, 2, scoped(".a { border-color: CanvasText; }")},
		{"a colour of no palette", 3, 2, scoped(".a { border-color: var(--mi-c-nope); }")},
		{"a colour of one mode", 3, 2, scoped(".a { border-color: var(--mi-l-line); }")},
		{"a palette colour set anew", 3, 2, scoped(":scope { --mi-c-text: var(--mi-c-accent); }")},
		{"a colour written in a mix", 3, 2, scoped(".a { border-color: color-mix(in srgb, var(--mi-c-line), black); }")},
		// 4. color is one ink.
		{"the accent as ink", 4, 2, scoped(".a { color: var(--mi-c-accent); }")},
		{"a line as ink", 4, 2, scoped(".a { color: var(--mi-c-lineStrong); }")},
		{"a mix as ink", 4, 2, scoped(".a { color: color-mix(in srgb, var(--mi-c-text) 50%, transparent); }")},
		{"onAccent not on the accent", 4, 2, scoped(".a { color: var(--mi-c-onAccent); background-color: var(--mi-c-surface); }")},
		{"onAccent with no background", 4, 3, scoped(".a {\n  color: var(--mi-c-onAccent);\n}")},
		{"the brand as ink", 4, 2, scoped(".a { color: var(--mi-c-brand); }")},
		{"onBrand not on the brand", 4, 2, scoped(".a { color: var(--mi-c-onBrand); background-color: var(--mi-c-surface); }")},
		{"onBrand on the accent", 4, 2, scoped(".a { color: var(--mi-c-onBrand); background-color: var(--mi-c-accent); }")},
		{"onAccent on the brand", 4, 2, scoped(".a { color: var(--mi-c-onAccent); background-color: var(--mi-c-brand); }")},
		// 5. A background is a surface.
		{"text as a background", 5, 2, scoped(".a { background: var(--mi-c-text); }")},
		{"a line as a background", 5, 2, scoped(".a { background-color: var(--mi-c-line); }")},
		{"a gradient into the accent", 5, 2, scoped(".a { background: linear-gradient(var(--mi-c-surface), var(--mi-c-accent)); }")},
		{"a mix with the text", 5, 2, scoped(".a { background-color: color-mix(in srgb, var(--mi-c-surface), var(--mi-c-text)); }")},
		{"the current colour as a background", 5, 2, scoped(".a { background-color: currentColor; }")},
		{"a property as a background", 5, 2, scoped(".a { background-color: var(--mine); }")},
		{"a gradient into the brand", 5, 2, scoped(".a { background: linear-gradient(var(--mi-c-surface), var(--mi-c-brand)); }")},
		{"the accent filling the aside", 5, 2, scoped(":scope [data-region=\"aside\"] { background-color: var(--mi-c-accent); }")},
		{"the accent filling the backdrop, minified", 5, 2, scoped(":scope [data-region=backdrop]{background:var(--mi-c-accent)}")},
		{"the accent filling one of a list of regions", 5, 4, scoped(".a,\n:scope[data-frame=\"split\"] [ data-region = 'aside' ] {\n  background-color: var(--mi-c-accent);\n}")},
		// 6. The shade is for shadows.
		{"the shade as a line", 6, 2, scoped(".a { border-color: var(--mi-c-shade); }")},
		{"the shade in a property", 6, 3, scoped(".a {\n  --edge: var(--mi-c-shade);\n}")},
		// 7. Nothing hidden, nothing pinned, nothing forced.
		{"important", 7, 2, scoped(".a { margin: 0 !important; }")},
		{"display none", 7, 2, scoped(".a { display: none; }")},
		{"visibility", 7, 2, scoped(".a { visibility: hidden; }")},
		{"pointer-events", 7, 2, scoped(".a { pointer-events: none; }")},
		{"position fixed", 7, 2, scoped(".a { position: fixed; }")},
		{"position sticky", 7, 2, scoped(".a { position: sticky; }")},
		// 8. No words added.
		{"a letter", 8, 2, scoped(".a::before { content: \"New\"; }")},
		{"a digit", 8, 2, scoped(".a::after { content: '1'; }")},
		{"an attribute", 8, 2, scoped(".a::after { content: attr(data-step); }")},
		{"a counter", 8, 2, scoped(".a::after { content: counter(item); }")},
		// Fix round 1: what the first checker let through.
		{"the shade with a space in var", 6, 2, scoped(".a { border-color: var( --mi-c-shade); }")},
		{"the shade in upper-case VAR", 6, 2, scoped(".a { outline: 2px solid VAR(--mi-c-shade); }")},
		{"the shade with a fallback", 6, 2, scoped(".a { border: 1px solid var(--mi-c-shade, transparent); }")},
		{"the accent in an upper-case gradient", 5, 2, scoped(".a { background: linear-gradient(VAR(--mi-c-surface), VAR(--mi-c-accent)); }")},
		{"display none through a property", 7, 3, scoped(":scope { --h: none; }\n.a { display: var(--h); }")},
		{"position through a property", 7, 3, scoped(":scope { --p: fixed; }\n.a { position: var(--p); }")},
		{"words in a property", 8, 2, scoped(":scope { --t: \"Buy now\"; }")},
		{"content through a property", 8, 3, scoped(":scope { --t: \"\"; }\n.a::before { content: var(--t); }")},
		{"words in quotes", 8, 2, scoped(".a { quotes: \"Buy now\" \"\"; }")},
		{"words in a list marker", 8, 2, scoped(".a { display: list-item; list-style: \"Click \" inside; }")},
		{"a backslash that hides a comment", 1, 2, scoped(".mi-action:not(:is(.z\\/*)) { display: inherit; } .q::before { content: \"*/\"; }")},
		{"a backslash in a string", 1, 2, scoped(".a::before { content: \"\\2014\"; }")},
		{"text filled with the accent", 4, 2, scoped(".a { -webkit-text-fill-color: var(--mi-c-accent); }")},
		{"text filled with nothing", 4, 2, scoped(".a { -webkit-text-fill-color: transparent; }")},
		{"a text stroke of a line", 4, 2, scoped(".a { -webkit-text-stroke-color: var(--mi-c-line); }")},
		{"an emphasis of the accent", 4, 2, scoped(".a { text-emphasis-color: var(--mi-c-accent); }")},
		{"a stroke of the line in the shorthand", 4, 2, scoped(".a { -webkit-text-stroke: 1px var(--mi-c-line); }")},
		{"all", 7, 2, scoped(".a { all: unset; }")},
		{"position -webkit-sticky", 7, 2, scoped(".a { position: -webkit-sticky; }")},
		{"position absolute on an element", 7, 2, scoped(".mi-action { position: absolute; }")},
		{"content-visibility", 7, 2, scoped(".a { content-visibility: hidden; }")},
		{"a control nearly transparent", 7, 2, scoped(".mi-action { opacity: 0.1; }")},
		{"a control transparent in percent", 7, 2, scoped(".mi-action::before, .mi-field input { opacity: 0%; }")},
		{"a control of unknown opacity", 7, 2, scoped(".mi-action { opacity: var(--o); }")},
		{"a control filtered transparent", 7, 2, scoped(".mi-action { filter: opacity(0); }")},
		{"a second container", 1, 2, scoped("@container mi (width < 720px), other (width > 1px) { .a { color: inherit; } }")},
		{"a container of two conditions", 1, 2, scoped("@container mi (width < 720px) or other (width > 1px) { .a { color: inherit; } }")},
		// Fix round 2.
		{"letters that are numbers", 8, 2, scoped(".a::before { content: \"Ⅻ\"; }")},
		{"an enclosed number", 8, 2, scoped(".a::before { content: \"①\"; }")},
		{"enclosed letters", 8, 2, scoped(".a::before { content: \"🅱🆄🆈\"; }")},
		{"a mark", 8, 2, scoped(".a::before { content: \"\u0301\"; }")},
		{"a font feature that is not a tag", 8, 2, scoped(".a { font-feature-settings: \"tabular\" 1; }")},
		{"a feature tag outside font settings", 8, 2, scoped(".a { quotes: \"tnum\" \"\"; }")},
		{"a fill of the line", 4, 2, scoped(".a { -webkit-text-fill-color: var(--mi-c-line); }")},
		{"a caret of no palette colour", 3, 2, scoped(".a { caret-color: var(--mine); }")},
		{"a webkit system colour", 7, 2, scoped(".a { outline-color: -webkit-focus-ring-color; }")},
		{"a moz system colour", 7, 2, scoped(".a { border-color: -moz-buttondefault; }")},
		{"a system colour in upper case", 3, 2, scoped(".a { border-color: FIELDTEXT; }")},
		{"a mask", 7, 2, scoped(".a { mask: linear-gradient(transparent, transparent); }")},
		{"a mask image", 7, 2, scoped(".a { mask-image: none; }")},
		{"a webkit mask", 7, 2, scoped(".a { -webkit-mask-box-image: none; }")},
		{"a clip path", 7, 2, scoped(".a { clip-path: inset(50%); }")},
		{"a clip", 7, 2, scoped(".a { clip: rect(0 0 0 0); }")},
		{"a border image", 7, 2, scoped(".a { border-image: linear-gradient(var(--mi-c-surface), var(--mi-c-surface)) 1; }")},
		{"a border image source", 7, 2, scoped(".a { border-image-source: none; }")},
		{"a text indent", 7, 2, scoped(".a { text-indent: -999px; }")},
		{"a z-index below", 7, 2, scoped(".mi-action { z-index: -1; }")},
		{"a z-index of a property", 7, 2, scoped(".mi-action { z-index: var(--z); }")},
		{"a font size of zero", 7, 2, scoped(".mi-action { font-size: 0; }")},
		{"a font size of zero rem", 7, 2, scoped(".mi-action { font-size: 0.0rem; }")},
		{"a font size of a property of its own", 7, 2, scoped(".mi-action { font-size: var(--tiny); }")},
		{"a look's size set anew", 7, 2, scoped(":scope { --mi-size-body: 0; }")},
		{"the control's height set anew", 7, 2, scoped(":scope { --mi-control: 1px; }")},
		{"display contents", 7, 2, scoped(".mi-action { display: contents; }")},
		{"a list counted in numbers", 7, 2, scoped(".mi-items { list-style-type: decimal; }")},
		{"a list counted in the shorthand", 7, 2, scoped(".mi-items { list-style: upper-roman inside; }")},
		{"a filter on an element", 7, 2, scoped(".mi-action { filter: drop-shadow(0 0 1px var(--mi-c-shade)); }")},
		{"a backdrop that is not a blur", 7, 2, scoped(".mi-column { backdrop-filter: opacity(0); }")},
		{"a backdrop of a property", 7, 2, scoped(".mi-column { backdrop-filter: var(--b); }")},
		{"attr outside content", 8, 2, scoped(".a { display: attr(data-x type(<custom-ident>)); }")},
		{"a placeholder made faint", 7, 2, scoped(".mi-field input::placeholder { opacity: 0.1; }")},
		{"below the new floor", 7, 2, scoped(".mi-action { opacity: 0.29; }")},
		// Fix round 3: a prefixed property is judged as its twin.
		{"a prefixed clip path", 7, 2, scoped(".mi-action { -webkit-clip-path: inset(50%); }")},
		{"a prefixed filter to nothing", 7, 2, scoped(".mi-action { -webkit-filter: opacity(0); }")},
		{"a prefixed blur", 7, 2, scoped(".mi-action { -webkit-filter: blur(30px); }")},
		{"a prefixed backdrop made black", 7, 2, scoped(".mi-column { -webkit-backdrop-filter: brightness(0); }")},
		{"a prefixed backdrop of a fetch", 7, 2, scoped(".mi-column { -webkit-backdrop-filter: opacity(0); }")},
		{"text hidden as a password", 7, 2, scoped(".mi-title { -webkit-text-security: disc; }")},
		{"text hidden as a password unprefixed", 7, 2, scoped(".mi-title { text-security: disc; }")},
		{"a reflection", 7, 2, scoped(".mi-action { -webkit-box-reflect: below 0; }")},
		{"a prefixed text indent", 7, 2, scoped(".mi-action { -webkit-text-indent: -999px; }")},
		{"a prefixed transform", 7, 2, scoped(".mi-action { -webkit-transform: scale(0); }")},
		{"an ms filter", 7, 2, scoped(".mi-action { -ms-filter: blur(1px); }")},
		{"a prefixed opacity", 7, 2, scoped(".mi-action { -moz-opacity: 0; }")},
		{"a tap highlight of no palette colour", 3, 2, scoped(".mi-action { -webkit-tap-highlight-color: var(--sk-x); }")},
		{"a tap highlight written out", 3, 2, scoped(".mi-action { -webkit-tap-highlight-color: red; }")},
		// A browser's own word.
		{"a prefixed display", 7, 2, scoped(".mi-action { display: -webkit-flex; }")},
		{"a prefixed none", 7, 2, scoped(".mi-action { display: -webkit-none; }")},
		{"a prefixed size word outside sizes", 7, 2, scoped(".mi-action { display: -webkit-fill-available; }")},
		{"a box outside display", 7, 2, scoped(".mi-action { width: -webkit-box; }")},
		{"a prefixed function", 7, 2, scoped(".mi-action { width: -webkit-calc(1px); }")},
		// A font size is a plain size or the look's.
		{"a font size by calc", 7, 2, scoped(".mi-action { font-size: calc(0px); }")},
		{"a font size by min", 7, 2, scoped(".mi-action { font-size: min(0px, 1px); }")},
		{"a font size by max", 7, 2, scoped(".mi-action { font-size: max(0px); }")},
		{"a font size by clamp", 7, 2, scoped(".mi-title { font-size: clamp(0px, 0px, 0px); }")},
		{"a reasonable clamp", 7, 2, scoped(".mi-title { font-size: clamp(1.25rem, 1rem + 1vw, 1.75rem); }")},
		{"a look's size times nothing", 7, 2, scoped(".mi-title { font-size: calc(var(--mi-size-body) * 0); }")},
		{"a font size with an exponent", 7, 2, scoped(".mi-action { font-size: 0e1px; }")},
		{"a tiny font size with an exponent", 7, 2, scoped(".mi-action { font-size: 1e-9px; }")},
		{"a font size of point nothing", 7, 2, scoped(".mi-action { font-size: .0; }")},
		{"a font size of nothing and a point", 7, 2, scoped(".mi-action { font-size: 0.px; }")},
		{"a font size of zero in capitals", 7, 2, scoped(".mi-action { font-size: 0PX; }")},
		{"a font size cut by a comment", 7, 2, scoped(".mi-action { font-size: 0/**/px; }")},
		{"a font size of a hundredth", 7, 2, scoped(".mi-action { font-size: 0.01px; }")},
		{"a font size of 7px", 7, 2, scoped(".mi-action { font-size: 7px; }")},
		{"a font size of 0.4em", 7, 2, scoped(".mi-action { font-size: 0.4em; }")},
		{"a font size of 49%", 7, 2, scoped(".mi-action { font-size: 49%; }")},
		{"a font size in points", 7, 2, scoped(".mi-action { font-size: 10pt; }")},
		{"a font size of the skin's own", 7, 2, scoped(".mi-action { font-size: var(--sk-x); }")},
		{"a font size of the gap", 7, 2, scoped(".mi-action { font-size: var(--mi-gap); }")},
		{"a font size with a fallback", 7, 2, scoped(".mi-action { font-size: var(--mi-size-body, 0); }")},
		{"a font size adjusted", 7, 2, scoped(".mi-title { font-size-adjust: 0; }")},
		{"a zoom", 7, 2, scoped(".mi-action { zoom: 0.01; }")},
		{"a line height of zero", 7, 2, scoped(".mi-action { line-height: 0; }")},
		{"a line height below zero", 7, 2, scoped(".mi-action { line-height: -1px; }")},
		{"a line height of the skin's own", 7, 2, scoped(".mi-action { line-height: var(--sk-x); }")},
		// A skin's own properties are --sk-.
		{"a property of the look's name", 7, 2, scoped(":scope { --mi-x: 0px; }")},
		{"the brand name's size set anew", 7, 2, scoped(":scope { --mi-name-size: 0; }")},
		{"the gap set anew", 7, 2, scoped(":scope { --mi-gap: 12px; }")},
		{"the tracking set anew", 7, 2, scoped(":scope { --mi-tracking-title: -1em; }")},
		{"the line set anew", 7, 2, scoped(":scope { --mi-line: 999px; }")},
		{"a look's size in capitals", 7, 2, scoped(":scope { --MI-SIZE-BODY: 0; }")},
		{"a property of no skin name", 7, 2, scoped(":scope { --x: 1px; }")},
		// Strings hold only what is allowed.
		{"circled katakana", 8, 2, scoped(".a::before { content: \"㋐㋑\"; }")},
		{"a circled ideograph", 8, 2, scoped(".a::before { content: \"㊙\"; }")},
		{"circled hangul", 8, 2, scoped(".a::before { content: \"㉠\"; }")},
		{"squared CJK", 8, 2, scoped(".a::before { content: \"㌀㍱㎏\"; }")},
		{"letterlike symbols", 8, 2, scoped(".a::before { content: \"™℡℻\"; }")},
		{"braille", 8, 2, scoped(".a::before { content: \"⠃⠥⠽\"; }")},
		{"regional indicators", 8, 2, scoped(".a::before { content: \"🇺🇸\"; }")},
		{"mathematical letters", 8, 2, scoped(".a::before { content: \"𝐁𝐮𝐲\"; }")},
		{"an emoji", 8, 2, scoped(".a::before { content: \"🙂\"; }")},
		{"a no-break space", 8, 2, scoped(".a::before { content: \"\u00a0\"; }")},
		{"a zero-width space", 8, 2, scoped(".a::before { content: \"\u200b\"; }")},
		{"a line separator", 8, 2, scoped(".a::before { content: \"\u2028\"; }")},
		{"a joiner", 8, 2, scoped(".a::before { content: \"\u200d\"; }")},
		{"a direction mark", 8, 2, scoped(".a::before { content: \"\u200e\"; }")},
		{"a soft hyphen", 8, 2, scoped(".a::before { content: \"\u00ad\"; }")},
		{"a tab", 8, 2, scoped(".a::before { content: \"\t\"; }")},
		{"a superscript one", 8, 2, scoped(".a::before { content: \"¹\"; }")},
		{"a feminine ordinal", 8, 2, scoped(".a::before { content: \"ª\"; }")},
		{"a dingbat digit", 8, 2, scoped(".a::before { content: \"❶\"; }")},
		// An alternative text is empty.
		{"an alternative text", 8, 2, scoped(".a::before { content: \"→\" / \"Hello\"; }")},
		{"an alternative text of a symbol", 8, 2, scoped(".a::before { content: \"→\" / \"→\"; }")},
		{"two alternative texts", 8, 2, scoped(".a::before { content: \"→\" / \"\" / \"\"; }")},
		// Small.
		{"a blend", 7, 2, scoped(".mi-action { mix-blend-mode: difference; }")},
		{"a fill of a surface", 4, 2, scoped(".mi-icon { fill: var(--mi-c-surface); }")},
		{"a stroke of a surface", 4, 2, scoped(".mi-icon { stroke: var(--mi-c-surface); }")},
		{"a fill of nothing seen", 4, 2, scoped(".mi-icon { fill: transparent; }")},
		{"an opacity of infinity", 7, 2, scoped(".mi-action { opacity: Inf; }")},
		{"an opacity of no number", 7, 2, scoped(".mi-action { opacity: NaN; }")},
		{"an opacity of plus infinity", 7, 2, scoped(".mi-action { opacity: +Inf; }")},
		{"an opacity in hexadecimal", 7, 2, scoped(".mi-action { opacity: 0x1p-2; }")},
		{"an opacity with an exponent", 7, 2, scoped(".mi-action { opacity: 1e0; }")},
		{"a z-index with a plus", 7, 2, scoped(".mi-action { z-index: +0; }")},
		{"a z-index of minus nothing", 7, 2, scoped(".mi-action { z-index: -0; }")},
		// 9. The look's fonts only.
		{"a font of its own", 9, 2, scoped(".a { font-family: Georgia, serif; }")},
		{"a font in the shorthand", 9, 2, scoped(".a { font: 16px serif; }")},
		{"two of the look's fonts", 9, 2, scoped(".a { font-family: var(--mi-font-text), var(--mi-font-display); }")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problems := skin.Check("tidy", []byte(tc.css))
			if len(problems) == 0 {
				t.Fatalf("not refused:\n%s", tc.css)
			}
			for _, p := range problems {
				if p.Rule == tc.rule && p.Line == tc.line {
					said := p.String()
					if !strings.Contains(said, fmt.Sprintf("rule %d", tc.rule)) || !strings.Contains(said, fmt.Sprintf("line %d", tc.line)) {
						t.Errorf("the message %q does not name rule %d and line %d", said, tc.rule, tc.line)
					}
					return
				}
			}
			t.Errorf("refused, but not by rule %d on line %d: %v", tc.rule, tc.line, problems)
		})
	}
}

// 10. At most 4096 bytes after gzip.
func TestABigSkinIsRefused(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	var body strings.Builder
	for i := range 1500 {
		fmt.Fprintf(&body, ".r%d { margin: %dpx %dpx; }\n", i, r.IntN(1000), r.IntN(1000))
	}
	problems := skin.Check("tidy", []byte(scoped(body.String())))
	for _, p := range problems {
		if p.Rule == 10 {
			if !strings.Contains(p.String(), "rule 10") {
				t.Errorf("the message %q does not name rule 10", p)
			}
			return
		}
	}
	t.Fatalf("a big skin was not refused by rule 10: %v", problems)
}

func TestCommentsAndStringsDoNotCount(t *testing.T) {
	css := scoped(`/* color: red; } .x { display: none; */
  .a::before { content: "{ } ;"; color: inherit; }`)
	if problems := skin.Check("tidy", []byte(css)); len(problems) != 0 {
		t.Fatalf("a comment or a string was read as CSS: %v", problems)
	}
}

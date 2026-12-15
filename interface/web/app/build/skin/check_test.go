package skin_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/evanw/esbuild/pkg/api"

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
  .mi-field input { font: inherit; display: block; position: relative; }
  .mi-field::after { content: "—"; }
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
	"  .mi-action { -webkit-tap-highlight-color: transparent; }\n" +
	"  .mi-item::before { user-select: none; -webkit-user-select: none; pointer-events: none; }\n" +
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

// served is a good skin that keeps its comments between rules and between
// declarations, its pairs one background each, and the sizes and lines
// round 4 allows.
const served = "/* before */\n@scope (.mi[data-look=\"tidy\"]) to (:scope .mi) { /* after the brace */\n" +
	"  /* before a rule */ .mi-action { color: var(--mi-c-text); /* after a declaration */ border: none; /* last */ }\n" +
	"  .mi-action[data-weight=\"primary\"] { background-color: var(--mi-c-accent); color: var(--mi-c-onAccent); }\n" +
	"  :scope [data-region=\"aside\"] { background: var(--mi-c-brand); color: var(--mi-c-onBrand); }\n" +
	"  .mi-a { line-height: 0.9; } .mi-b { line-height: 12px; } .mi-c { line-height: 90%; } .mi-d { line-height: 1; }\n" +
	"  .mi-e { line-height: 0.9em; } .mi-f { line-height: 1.1rem; } .mi-g { line-height: var(--mi-leading-body); } .mi-h { line-height: unset; }\n" +
	"  .mi-column { contain: layout paint; } .mi-items { contain: inline-size style; } .mi-tags { contain: none; content-visibility: visible; }\n" +
	"  .mi-title { word-spacing: 0.1em; text-decoration: underline 0.1em var(--mi-c-line); text-decoration-thickness: 4px; }\n" +
	"  .mi-tag { text-decoration-thickness: 0.25em; -webkit-text-stroke: 1px var(--mi-c-text); -webkit-text-stroke-width: 0.08em; }\n" +
	"  .mi-action:focus-visible { outline: 2px solid var(--mi-c-focus); outline-offset: -4px; }\n" +
	"  .mi-option:focus-visible { outline-offset: 2px; caret-color: var(--mi-c-accent); }\n" +
	"  .mi-item::after { content: \"\"; pointer-events: none; user-select: none; }\n" +
	"  .mi-item { pointer-events: auto; user-select: text; word-spacing: normal; }\n" +
	"} /* after the block */\n"

// brandAreas is a good skin that dresses the brand's areas within what
// keeps them the brand's: filled with the brand, a thin edge, a shade.
const brandAreas = "@scope (.mi[data-look=\"tidy\"]) to (:scope .mi) {\n" +
	"  [data-region=\"aside\"] { background: var(--mi-c-brand); border-radius: 8px; margin: 4px; padding: 8px; }\n" +
	"  [data-region=\"backdrop\"] { background-image: linear-gradient(135deg, var(--mi-c-brand), transparent); }\n" +
	"  :is([data-region=\"aside\"], [data-region=\"backdrop\"]) { box-shadow: 0 1px 2px var(--mi-c-shade); border: 1px solid var(--mi-c-accentEdge); }\n" +
	"  [data-region=\"aside\"] .mi-title { color: var(--mi-c-onBrand); }\n" +
	"  [data-region=\"aside\"] .mi-action:focus-visible { outline: 2px solid var(--mi-c-onBrand); }\n" +
	"  [data-region=\"aside\"] { & .mi-link { color: var(--mi-c-onBrand); text-decoration-color: var(--mi-c-onBrand); } }\n" +
	"}\n"

// Every good skin passes as written and as the build minifies it.
func TestGoodSkinsPassWrittenAndMinified(t *testing.T) {
	for name, css := range map[string]string{"good": good, "symbols": symbols, "twins": twins, "served": served, "brandAreas": brandAreas} {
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
		{"pointer-events of SVG", 7, 2, scoped(".a { pointer-events: visiblePainted; }")},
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
		{"a look's size set anew", 11, 2, scoped(":scope { --mi-size-body: 0; }")},
		{"the control's height set anew", 11, 2, scoped(":scope { --mi-control: 1px; }")},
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
		{"a property of the look's name", 11, 2, scoped(":scope { --mi-x: 0px; }")},
		{"the brand name's size set anew", 11, 2, scoped(":scope { --mi-name-size: 0; }")},
		{"the gap set anew", 11, 2, scoped(":scope { --mi-gap: 12px; }")},
		{"the tracking set anew", 11, 2, scoped(":scope { --mi-tracking-title: -1em; }")},
		{"the line set anew", 11, 2, scoped(":scope { --mi-line: 999px; }")},
		{"a look's size in capitals", 11, 2, scoped(":scope { --MI-SIZE-BODY: 0; }")},
		{"a property of no skin name", 11, 2, scoped(":scope { --x: 1px; }")},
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
		// Fix round 4: a comment only between rules and declarations.
		{"a comment in a property's name", 1, 2, scoped(".mi-action { opa/**/city: 0; }")},
		{"a comment in display", 1, 2, scoped(".mi-action { dis/**/play: none; }")},
		{"a comment in a value", 1, 2, scoped(".mi-action { display: no/**/ne; }")},
		{"a comment in visibility", 1, 2, scoped(".mi-action { visi/**/bility: hidden; }")},
		{"a comment in color", 1, 2, scoped(".mi-action { co/**/lor: var(--mi-c-surface); }")},
		{"a comment after a value", 1, 2, scoped(".mi-action { color: var(--mi-c-text) /* ink */; }")},
		{"a comment after the last value", 1, 2, scoped(".mi-action { color: var(--mi-c-text) /* ink */ }")},
		{"a comment before a value", 1, 2, scoped(".mi-action { color: /* ink */ var(--mi-c-text); }")},
		{"a comment in a selector", 1, 2, scoped(".mi-action /* x */ .mi-tag { color: var(--mi-c-text); }")},
		{"a comment in a prelude", 1, 2, scoped("@media /* x */ (prefers-reduced-motion) { .a { color: inherit; } }")},
		// A line height of its own.
		{"a line height of the line", 7, 2, scoped(".mi-action { line-height: var(--mi-line); }")},
		{"a line height of the inset", 7, 2, scoped(".mi-action { line-height: var(--mi-inset); }")},
		{"a line height of nearly nothing", 7, 2, scoped(".mi-action { line-height: 0.0001; }")},
		{"a line height of 0.8", 7, 2, scoped(".mi-action { line-height: 0.8; }")},
		{"a line height of 11px", 7, 2, scoped(".mi-action { line-height: 11px; }")},
		{"a line height of 0.8em", 7, 2, scoped(".mi-action { line-height: 0.8em; }")},
		{"a line height of 89%", 7, 2, scoped(".mi-action { line-height: 89%; }")},
		{"a line height by calc", 7, 2, scoped(".mi-action { line-height: calc(1em); }")},
		{"a line height in points", 7, 2, scoped(".mi-action { line-height: 14pt; }")},
		// One background beside onAccent or onBrand, and it is the pair's.
		{"the accent then a surface", 4, 2, scoped(".mi-action { background: var(--mi-c-accent); background: var(--mi-c-surface); color: var(--mi-c-onAccent); }")},
		{"the accent under a gradient", 4, 2, scoped(".mi-action { background-color: var(--mi-c-accent); background-image: linear-gradient(var(--mi-c-surface), var(--mi-c-surface)); color: var(--mi-c-onAccent); }")},
		{"the accent prefixed", 4, 2, scoped(".mi-action { -webkit-background: var(--mi-c-accent); color: var(--mi-c-onAccent); }")},
		{"the accent and a prefixed surface", 4, 2, scoped(".mi-action { background: var(--mi-c-accent); -webkit-background-color: var(--mi-c-surface); color: var(--mi-c-onAccent); }")},
		{"the accent twice", 4, 2, scoped(".mi-action { background-color: var(--mi-c-accent); background: var(--mi-c-accent); color: var(--mi-c-onAccent); }")},
		{"the brand then a surface", 5, 2, scoped(":scope [data-region=aside] { background: var(--mi-c-brand); background-color: var(--mi-c-surface); color: var(--mi-c-onBrand); }")},
		{"the brand under a gradient", 5, 2, scoped(":scope [data-region=aside] { background-color: var(--mi-c-brand); background-image: linear-gradient(var(--mi-c-wash), var(--mi-c-wash)); color: var(--mi-c-onBrand); }")},
		// Cheap refusals.
		{"content on an element", 8, 2, scoped(".mi-title { content: \"→\"; }")},
		{"content on a list with one element", 8, 2, scoped(".mi-title::before, .mi-title { content: \"\"; }")},
		{"unicode-bidi", 7, 2, scoped(".mi-title { unicode-bidi: bidi-override; }")},
		{"direction", 7, 2, scoped(".mi-title { direction: rtl; }")},
		{"writing-mode", 7, 2, scoped(".mi-title { writing-mode: vertical-rl; }")},
		{"text-orientation", 7, 2, scoped(".mi-title { text-orientation: upright; }")},
		{"contain size", 7, 2, scoped(".mi-column { contain: size; }")},
		{"contain strict", 7, 2, scoped(".mi-column { contain: strict; }")},
		{"contain with size", 7, 2, scoped(".mi-column { contain: layout size; }")},
		{"content-visibility auto", 7, 2, scoped(".mi-column { content-visibility: auto; }")},
		{"a word spacing below nothing", 7, 2, scoped(".mi-title { word-spacing: -0.5em; }")},
		{"a word spacing by calc", 7, 2, scoped(".mi-title { word-spacing: calc(-1em); }")},
		{"a thick decoration", 7, 2, scoped(".mi-title { text-decoration-thickness: 2em; }")},
		{"a thick decoration in pixels", 7, 2, scoped(".mi-title { text-decoration-thickness: 5px; }")},
		{"a thick decoration in the shorthand", 7, 2, scoped(".mi-title { text-decoration: line-through 1.2em var(--mi-c-line); }")},
		{"a decoration thickness by calc", 7, 2, scoped(".mi-title { text-decoration-thickness: calc(1em); }")},
		{"a thick stroke", 7, 2, scoped(".mi-title { -webkit-text-stroke-width: 1em; }")},
		{"a thick stroke in pixels", 7, 2, scoped(".mi-title { -webkit-text-stroke-width: 3px; }")},
		{"a medium stroke", 7, 2, scoped(".mi-title { -webkit-text-stroke-width: medium; }")},
		{"a thick stroke in the shorthand", 7, 2, scoped(".mi-title { -webkit-text-stroke: 0.6em var(--mi-c-text); }")},
		{"an outline drawn inward", 7, 2, scoped(".mi-action { outline-offset: -40px; }")},
		{"an outline drawn inward in em", 7, 2, scoped(".mi-action { outline-offset: -1em; }")},
		{"a caret of nothing", 7, 2, scoped(".mi-field input { caret-color: transparent; }")},
		{"interactivity", 7, 2, scoped(".mi-action { interactivity: inert; }")},
		{"no selecting an element", 7, 2, scoped(".mi-title { user-select: none; }")},
		{"no selecting an element, prefixed", 7, 2, scoped(".mi-title { -webkit-user-select: none; }")},
		{"no pointing at an element", 7, 2, scoped(".mi-action { pointer-events: none; }")},
		{"no pointing at a list with one element", 7, 2, scoped(".mi-action::after, .mi-action { pointer-events: none; }")},
		{"a khtml property", 7, 2, scoped(".mi-action { -khtml-opacity: 0; }")},
		{"a browser maker's own colour filter", 7, 2, scoped(".mi-action { -apple-color-filter: invert(1); }")},
		{"an epub property", 7, 2, scoped(".mi-title { -epub-writing-mode: vertical-rl; }")},
		{"an internal property", 7, 2, scoped(".mi-title { -internal-visited-color: var(--mi-c-text); }")},
		{"a property of a dash and a letter", 7, 2, scoped(".mi-title { -x-foo: 1; }")},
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

// minified is the skin as the build minifies it, without the build's check.
func minified(t *testing.T, css string) []byte {
	t.Helper()
	r := api.Transform(css, api.TransformOptions{
		Loader: api.LoaderCSS, MinifyWhitespace: true, MinifySyntax: true, Charset: api.CharsetUTF8, LogLevel: api.LogLevelSilent,
	})
	if len(r.Errors) > 0 {
		t.Fatalf("minify: %v", r.Errors)
	}
	return r.Code
}

// refusedBoth says whether the skin is refused by the rule, as written and as
// minified.
func refusedBoth(t *testing.T, name string, rule int, css string) {
	t.Helper()
	for form, b := range map[string][]byte{"as written": []byte(css), "minified": minified(t, css)} {
		if !slices.ContainsFunc(skin.Check("tidy", b), func(p skin.Problem) bool { return p.Rule == rule }) {
			t.Errorf("%s %s: not refused by rule %d: %v\n%s", name, form, rule, skin.Check("tidy", b), b)
		}
	}
}

// The brand's areas are always filled with the brand, however a selector
// names them.
func TestTheBrandsAreasAreFilledWithTheBrand(t *testing.T) {
	forms := []string{
		`:is([data-region="aside"]) { %s }`,
		`:where([data-region="aside"]) { %s }`,
		`:is([data-region="aside"], [data-region="backdrop"]) { %s }`,
		`[data-region="aside"]:not(.x) { %s }`,
		`[data-region="aside"]:hover { %s }`,
		`[data-region="aside" i] { %s }`,
		`[ DATA-REGION = 'Aside' s ] { %s }`,
		`[data-region^="as"] { %s }`,
		`[data-region*="ackdr"] { %s }`,
		`[data-region$="drop"] { %s }`,
		`[data-region~="aside"] { %s }`,
		`[data-region|=backdrop] { %s }`,
		`[data-region] { %s }`,
		`[data-region="aside"] > * { %s }`,
		`[data-region="aside"] .x { %s }`,
		`[data-region="aside"]::before { content: ""; position: absolute; inset: 0; %s }`,
		`[data-region="aside"] { & { %s } }`,
		`[data-region="aside"] { .mi-x { %s } }`,
		`[data-region="aside"] { @media (prefers-reduced-motion) { %s } }`,
		`:scope [data-region=backdrop], .mi-x { %s }`,
	}
	fills := []string{
		"background: var(--mi-c-accent);",
		"background-color: var(--mi-c-surface);",
		"background: transparent;",
		"background-image: linear-gradient(var(--mi-c-surface), var(--mi-c-wash));",
		"background: none;",
		"background-color: inherit;",
		"-webkit-background-color: var(--mi-c-surface);",
		"background: color-mix(in srgb, var(--mi-c-brand) 50%, var(--mi-c-surface));",
	}
	for _, form := range forms {
		for _, fill := range fills {
			refusedBoth(t, form+" with "+fill, 5, scoped(fmt.Sprintf(form, fill)))
		}
	}
	for _, tc := range []struct {
		name string
		rule int
		css  string
	}{
		{"the focus ring in an area", 7, `[data-region="aside"] .mi-action:focus-visible { outline-color: var(--mi-c-focus); }`},
		{"the focus ring in an area's outline", 7, `[data-region="aside"] .mi-action { outline: 2px solid var(--mi-c-focus); }`},
		{"a wide border on an area", 7, `[data-region="aside"] { border: 9px solid var(--mi-c-accentEdge); }`},
		{"a wide border side on an area", 7, `[data-region="backdrop"] { border-left-width: 1em; }`},
		{"a border width by calc on an area", 7, `[data-region="backdrop"] { border-width: calc(1px + 1em); }`},
		{"a wide outline on an area", 7, `[data-region="aside"] { outline: 12px solid var(--mi-c-onBrand); }`},
		{"an inset spread over an area", 7, `[data-region="aside"] { box-shadow: inset 0 0 0 20px var(--mi-c-line); }`},
		{"an inset blur over an area", 7, `[data-region="aside"] { box-shadow: 0 1px 2px var(--mi-c-shade), inset 0 0 40px var(--mi-c-line); }`},
		{"onBrand on no area", 4, `.mi-x { color: var(--mi-c-onBrand); }`},
		{"the brand as ink in an area", 4, `[data-region="aside"] .x { color: var(--mi-c-brand); }`},
	} {
		refusedBoth(t, tc.name, tc.rule, scoped(tc.css))
	}
}

// passesBoth says the skin passes, as written and as minified.
func passesBoth(t *testing.T, name, css string) {
	t.Helper()
	for form, b := range map[string][]byte{"as written": []byte(css), "minified": minified(t, css)} {
		if problems := skin.Check("tidy", b); len(problems) != 0 {
			t.Errorf("%s %s: refused: %v\n%s", name, form, problems, b)
		}
	}
}

// Fix round 5: onBrand only certainly inside an area, a skin's own lengths
// resolved where a cap applies, and the small roads closed.
func TestRoundFiveRefuses(t *testing.T) {
	onBrand := "color: var(--mi-c-onBrand);"
	for _, tc := range []struct {
		name string
		rule int
		css  string
	}{
		// 1. onBrand where a selector may reach main.
		{"onBrand on any region", 4, "[data-region] .mi-title { " + onBrand + " }"},
		{"onBrand under not the aside", 4, ":not([data-region=\"aside\"]) > .mi-title { " + onBrand + " }"},
		{"onBrand on a sibling's child", 4, "[data-region=\"aside\"] ~ * .mi-title { " + onBrand + " }"},
		{"onBrand on a sibling", 4, "[data-region=\"aside\"] + .mi-title { " + onBrand + " }"},
		{"onBrand beside a has", 4, ".mi:has([data-region=\"aside\"]) .mi-title { " + onBrand + " }"},
		{"onBrand in a list with main", 4, ".mi-title, [data-region=\"aside\"] .x { " + onBrand + " }"},
		{"onBrand by a prefix", 4, "[data-region^=\"as\"] .x { " + onBrand + " }"},
		{"onBrand by a nested sibling", 4, "[data-region=\"aside\"] { & ~ .x { " + onBrand + " } }"},
		{"onBrand named in a string of another attribute", 4, "[title='[data-region=\"aside\"]'] .x { " + onBrand + " }"},
		{"onBrand named in a double-quoted string of another attribute", 4, "[title=\"[data-region='aside']\"] .x { " + onBrand + " }"},
		{"onBrand by a nested next", 4, "[data-region=\"aside\"] { & + .x { " + onBrand + " } }"},
		// 2. A skin's own length where a cap applies.
		{"an inset shadow of the skin's own", 7, ":scope { --sk-big: 4000px; } [data-region=\"aside\"] { box-shadow: inset 0 0 0 var(--sk-big) var(--mi-c-surface); }"},
		{"a border of the skin's own", 7, ":scope { --sk-big: 40px solid var(--mi-c-line); } [data-region=\"aside\"] { border: var(--sk-big); }"},
		{"an outline of the skin's own", 7, ":scope { --sk-big: 40px; } [data-region=\"aside\"] { outline: var(--sk-big) solid var(--mi-c-line); }"},
		{"a stroke of the skin's own", 7, ":scope { --sk-big: 1em; } .mi-title { -webkit-text-stroke-width: var(--sk-big); }"},
		{"a decoration of the skin's own", 7, ":scope { --sk-big: 1em; } .mi-title { text-decoration-thickness: var(--sk-big); }"},
		{"one of two declarations too wide", 7, ":scope { --sk-w: 1px; } .mi-x { --sk-w: 20px; } [data-region=\"aside\"] { border-width: var(--sk-w); }"},
		{"a property never declared", 7, "[data-region=\"aside\"] { border-width: var(--sk-none); }"},
		{"a property with a fallback", 7, ":scope { --sk-w: 1px; } [data-region=\"aside\"] { border-width: var(--sk-w, 40px); }"},
		{"a property of a property", 7, ":scope { --sk-a: var(--sk-b); --sk-b: 1px; } [data-region=\"aside\"] { border-width: var(--sk-a); }"},
		{"a property of a calc", 7, ":scope { --sk-a: calc(1px + 1em); } [data-region=\"aside\"] { border-width: var(--sk-a); }"},
		{"a look's space on an area's edge", 7, "[data-region=\"aside\"] { border: var(--mi-space-8) solid var(--mi-c-line); }"},
		// 3. A namespace.
		{"any namespace", 1, "[*|data-region=\"aside\"] { background: var(--mi-c-surface); }"},
		{"a named namespace", 1, "[svg|data-x] { color: inherit; }"},
		// 4. A blend of the background.
		{"a background blended", 7, "[data-region=\"aside\"] { background-blend-mode: difference; }"},
		// 5. A background clipped.
		{"a background clipped to text", 7, ".mi-title { background-clip: text; }"},
		{"a background clipped to the content", 7, ".mi-title { background-clip: content-box; }"},
		{"a background clipped to text, prefixed", 7, ".mi-title { -webkit-background-clip: text; }"},
		// 6. A caret, and words of a property.
		{"a caret of a mix", 7, ".mi-field input { caret-color: color-mix(in srgb, var(--mi-c-text) 1%, transparent); }"},
		{"a caret of the skin's own", 7, ".mi-field input { caret-color: var(--sk-x); }"},
		{"the caret shorthand", 7, ".mi-field input { caret: auto; }"},
		{"user-select of a property", 7, ".mi-title { user-select: var(--sk-u); }"},
		{"pointer-events of a property", 7, ".mi-title { pointer-events: var(--sk-p); }"},
		// 7. Any region under :not(); a container of size.
		{"a surface under not main", 5, ":not([data-region=\"main\"]) { background: var(--mi-c-surface); }"},
		{"a container of size", 7, ".mi-column { container-type: size; }"},
		{"a container of size in the shorthand", 7, ".mi-column { container: mi / size; }"},
		// Animation: a skin does not animate.
		{"the animation shorthand", 7, ".mi-x { animation: fade 1s forwards; }"},
		{"an animation longhand", 7, ".mi-x { animation-fill-mode: forwards; }"},
		{"an animation name", 7, ".mi-x { animation-name: fade; }"},
		{"an animation, prefixed", 7, ".mi-x { -webkit-animation: fade 1s; }"},
		{"an animation longhand, prefixed", 7, ".mi-x { -webkit-animation-duration: 1s; }"},
		{"keyframes", 1, "@keyframes fade { from { opacity: 0; } to { opacity: 1; } }"},
		{"keyframes, prefixed", 1, "@-webkit-keyframes fade { from { opacity: 0; } }"},
		// 9. A stroke compared in em.
		{"a stroke of a tenth em", 7, ".mi-title { -webkit-text-stroke-width: 0.1em; }"},
	} {
		refusedBoth(t, tc.name, tc.rule, scoped(tc.css))
	}
	// No namespace: the minifier drops the bar, so only the source shows it.
	if !slices.ContainsFunc(skin.Check("tidy", []byte(scoped("[|data-region=\"aside\"] { color: inherit; }"))), func(p skin.Problem) bool { return p.Rule == 1 }) {
		t.Error("[|data-region] as written: not refused by rule 1")
	}
}

func TestRoundFivePasses(t *testing.T) {
	for name, css := range map[string]string{
		"onBrand inside the aside":        "[data-region=\"aside\"] .mi-title { color: var(--mi-c-onBrand); }",
		"onBrand inside the backdrop":     ":scope [data-region~=\"backdrop\"] > .x { color: var(--mi-c-onBrand); }",
		"onBrand inside either":           "[data-region=\"aside\"] .a, [data-region=\"backdrop\"] .b { color: var(--mi-c-onBrand); }",
		"onBrand nested inside":           "[data-region=\"aside\"] { .x { color: var(--mi-c-onBrand); } &:hover .y { color: var(--mi-c-onBrand); } }",
		"onBrand on the brand":            ".mi-x { background: var(--mi-c-brand); color: var(--mi-c-onBrand); }",
		"an edge of the skin's own":       ":scope { --sk-edge: var(--mi-line) solid var(--mi-c-text); } [data-region=\"aside\"] { border-inline-end: var(--sk-edge); }",
		"a decoration of the skin's own":  ":scope { --sk-thin: 2px; } .mi-x { text-decoration-thickness: var(--sk-thin); }",
		"an attribute of a language":      "[lang|=\"en\"] { color: inherit; }",
		"a background blended normally":   ".mi-x { background-blend-mode: normal; }",
		"a background clipped to padding": ".mi-x { background-clip: padding-box; -webkit-background-clip: border-box, padding-box; }",
		"a caret of the palette":          ".a { caret-color: var(--mi-c-accent); } .b { caret-color: auto; } .c { caret-color: currentColor; }",
		"contain content":                 ".mi-column { contain: content; }",
		"a container of inline size":      ".mi-column { container-type: inline-size; } .mi-items { container-type: normal; container: mi / inline-size; }",
		"a transition":                    ".mi-x { transition: color 150ms; } .mi-x:hover { color: var(--mi-c-text); }",
		"a stroke of 0.08em and 2px":      ".a { -webkit-text-stroke-width: 0.08em; } .b { -webkit-text-stroke-width: 2px; }",
	} {
		passesBoth(t, name, scoped(css))
	}
}

// The reasons say what is wrong.
func TestTheReasonsSayWhatIsWrong(t *testing.T) {
	for _, tc := range []struct{ css, rule, says string }{
		{".mi-title { font-size: 14pt; }", "rule 7", "not one of px, em, rem and %"},
		{":scope { --x: 1px; }", "rule 11 (a skin's own custom properties start with --sk-)", "--sk-"},
		{".mi-form { grid-template-areas: \"label\" \"field\"; }", "rule 8 (a skin adds no word)", "a string may hold no word"},
		{".mi-action { color: var(--mi-c-text) /* ink */; }", "rule 1", "a comment"},
		{".a { color: var(--mi-c-surface); }", "rule 4", "write var(--mi-c-text)"},
		{".a { border-color: #fff; }", "rule 3", "use a palette colour"},
		{".a { border-color: red; }", "rule 3", "use a palette colour"},
		{".a { -webkit-box-reflect: below; }", "rule 7", "a skin may not set; use the standard property if there is one"},
		{".a { -webkit-user-drag: none; }", "rule 7", "a skin may not set; use the standard property if there is one"},
		{".a { -apple-color-filter: none; }", "rule 7", "a skin may not set; use the standard property if there is one"},
		{".a { -moz-tab-size: 2; }", "rule 7", "write the unprefixed property tab-size"},
		{".a { visibility: hidden; }", "rule 7", "leave it out"},
		{".a { animation: fade 1s forwards; }", "rule 7", "a skin does not animate; a transition on hover or focus is enough"},
		{".a { animation-name: fade; }", "rule 7", "a skin does not animate; a transition on hover or focus is enough"},
		{".a { -webkit-animation-fill-mode: forwards; }", "rule 7", "a skin does not animate; a transition on hover or focus is enough"},
		{"@keyframes fade { from { color: inherit; } to { color: inherit; } }", "rule 1", "a skin does not animate; a transition on hover or focus is enough"},
		{"@-webkit-keyframes fade { from { color: inherit; } }", "rule 1", "a skin does not animate; a transition on hover or focus is enough"},
		{".a { margin: 0 !important; }", "rule 7", "drop it"},
		{".a::before { content: attr(title); }", "rule 8", "write the symbol as a string"},
		{".a::before { content: counter(x); }", "rule 8", "write the symbol as a string"},
		{"@media print { .a { color: inherit; } }", "rule 1", "@media (prefers-reduced-motion"},
	} {
		problems := skin.Check("tidy", []byte(scoped(tc.css)))
		if len(problems) != 1 || !strings.Contains(problems[0].String(), tc.rule) || !strings.Contains(problems[0].String(), tc.says) {
			t.Errorf("%s: %v, want one problem saying %q and %q", tc.css, problems, tc.rule, tc.says)
		}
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

// TestASkinMayNotPaintWithAColourForSeries: the colours for series are for
// the pieces' marks, which the pieces' own stylesheet paints; a skin restyles
// what is around them. Each of the eight is refused, by rule 3, as no colour
// of the palette a skin paints with, as a line, a fill or a property.
func TestASkinMayNotPaintWithAColourForSeries(t *testing.T) {
	for i := 1; i <= 8; i++ {
		name := fmt.Sprintf("--mi-c-series%d", i)
		for _, body := range []string{
			".a { border-color: var(" + name + "); }",
			".a { background-color: var(" + name + "); }",
			":scope { --sk-edge: var(" + name + "); }",
		} {
			problems := skin.Check("tidy", []byte(scoped(body)))
			if !slices.ContainsFunc(problems, func(p skin.Problem) bool {
				return p.Rule == 3 && p.Line == 2 && strings.Contains(p.Text, "("+name+" is no colour of the palette)")
			}) {
				t.Errorf("%s: %v, want line 2: rule 3: %s is no colour of the palette", body, problems, name)
			}
		}
	}
}

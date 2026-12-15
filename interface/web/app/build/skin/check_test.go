package skin_test

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/web/app/build/skin"
)

// scoped is the body inside the block a skin of the look tidy must be.
func scoped(body string) string {
	return "@scope (.mi[data-look=\"tidy\"]) to (:scope .mi) {\n" + body + "\n}\n"
}

// good is a small skin that uses everything the rules allow.
const good = `/* A comment before the block. */
@scope (.mi[data-look="tidy"]) to (:scope .mi) {
  :scope { background-color: var(--mi-c-sunken); --mi-gap: var(--mi-space-4); }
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
  .mi-item[aria-current="true"] { filter: drop-shadow(0 0 1px var(--mi-c-shade)); color: inherit; }
  .mi-field input { font: inherit; display: block; position: relative; content: "—"; }
  .mi-item::after { content: ""; position: absolute; opacity: 0.2; }
  .mi-tag { opacity: 0.8; text-decoration-color: transparent; caret-color: var(--mi-c-text); -webkit-text-fill-color: currentColor; }
  @media (prefers-reduced-motion: reduce) { .mi-action { transition-duration: 0ms; } }
  @container mi (width < 720px) { .mi-column { border: none; } }
  @supports (backdrop-filter: blur(4px)) { .mi-column { backdrop-filter: blur(4px); } }
  .mi-option { &:hover { background-color: var(--mi-c-wash); } }
}
/* A comment after it. */
`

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
		// 5. A background is a surface.
		{"text as a background", 5, 2, scoped(".a { background: var(--mi-c-text); }")},
		{"a line as a background", 5, 2, scoped(".a { background-color: var(--mi-c-line); }")},
		{"a gradient into the accent", 5, 2, scoped(".a { background: linear-gradient(var(--mi-c-surface), var(--mi-c-accent)); }")},
		{"a mix with the text", 5, 2, scoped(".a { background-color: color-mix(in srgb, var(--mi-c-surface), var(--mi-c-text)); }")},
		{"the current colour as a background", 5, 2, scoped(".a { background-color: currentColor; }")},
		{"a property as a background", 5, 2, scoped(".a { background-color: var(--mine); }")},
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
		{"a caret of a surface", 4, 2, scoped(".a { caret-color: var(--mi-c-surface); }")},
		{"an underline of the accent", 4, 2, scoped(".a { text-decoration-color: var(--mi-c-accent); }")},
		{"an underline of the accent in the shorthand", 4, 2, scoped(".a { text-decoration: underline var(--mi-c-accent); }")},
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

// The measuring functions of make test-looks, on small drawings made by hand
// with known colours and sizes, and on real screens made to fail. Each rule
// has a drawing that must fail and one that must pass near its threshold.
import { test, ok, same } from "./harness";
import { drawAt, itemsOf, stage, stateAt, supplied, unstage, viewOf } from "./fixtures";
import { contrastFindings, fitFindings, focusFindings, glareFindings, markFindings, readTexts, type Finding } from "./measure";
import { statesOf } from "./looks.states";
import { parseColour } from "./measure.colour";
import type { Palette } from "../src/view";

/** An element of the tag in the parent, with the styles and, when given, the text. */
function put<K extends keyof HTMLElementTagNameMap>(
  parent: HTMLElement,
  tag: K,
  styles: Record<string, string> = {},
  text?: string,
): HTMLElementTagNameMap[K] {
  const e = document.createElement(tag);
  for (const [name, value] of Object.entries(styles)) e.style.setProperty(name, value);
  if (text !== undefined) e.textContent = text;
  parent.append(e);
  return e;
}

/** A host of the width on a white page, in a plain font at 16 pixels. */
function host(width = 600, background = "#ffffff", colour = "#000000"): HTMLElement {
  const h = stage(width);
  h.style.setProperty("background-color", background);
  h.style.setProperty("color", colour);
  h.style.setProperty("font", "16px/1.5 sans-serif");
  return h;
}

/** Rules added to the page's own stylesheet for one test, for what an element's style cannot say: pseudo-elements and :focus-visible. */
const added: CSSStyleSheet[] = [];
function rules(...css: string[]): void {
  const sheet = [...document.styleSheets].find((s) => s.href?.endsWith("/test.css"));
  ok(sheet, "the page has no /test.css to add rules to");
  for (const r of css) sheet.insertRule(r, sheet.cssRules.length);
  for (let i = 0; i < css.length; i++) added.push(sheet);
}
function dropRules(): void {
  while (added.length) {
    const sheet = added.pop()!;
    sheet.deleteRule(sheet.cssRules.length - 1);
  }
}

/** The one reading of the text. */
function reading(h: HTMLElement, text: string) {
  const found = readTexts(h).readings.filter((r) => r.text === text);
  same(found.length, 1, `readings of "${text}"`);
  return found[0]!;
}

/** The findings of the kind. */
function ofKind(findings: Finding[], kind: Finding["kind"]): Finding[] {
  return findings.filter((f) => f.kind === kind);
}

/** The contrast findings of the kind, as their messages. */
function found(h: HTMLElement, kind: Finding["kind"]): string[] {
  return ofKind(contrastFindings(h).findings, kind).map((f) => f.message);
}

/** Runs the test body and takes its stage and rules down after it. */
function staged(body: () => void): () => void {
  return () => {
    try {
      body();
    } finally {
      unstage();
      dropRules();
    }
  };
}

function near(actual: number, want: number, within: number, what: string): void {
  ok(Math.abs(actual - want) <= within, `${what}: got ${actual.toFixed(3)}, want ${want} ± ${within}`);
}

// Colours

test("measure: parseColour reads every form Chrome gives, into sRGB", () => {
  const cases: [string, [number, number, number, number]][] = [
    ["color(srgb 1 0 0 / 0.5)", [1, 0, 0, 0.5]],
    ["rgb(255 0 0 / 50%)", [1, 0, 0, 0.5]],
    ["rgba(0, 0, 255, 0.25)", [0, 0, 1, 0.25]],
    ["rgb(100%, 0%, 0%)", [1, 0, 0, 1]],
    ["#00FF0080", [0, 1, 0, 128 / 255]],
    ["transparent", [0, 0, 0, 0]],
    ["oklab(0.627955 0.224863 0.125846)", [1, 0, 0, 1]],
    ["oklch(0.627955 0.257683 29.2339)", [1, 0, 0, 1]],
    ["oklch(62.7955% 0.257683 29.2339deg / 0.5)", [1, 0, 0, 0.5]],
    ["lab(54.2905 80.8049 69.891)", [1, 0, 0, 1]],
    ["lch(54.2905 106.8390 40.853)", [1, 0, 0, 1]],
    ["hsl(120 100% 25%)", [0, 128 / 255, 0, 1]],
    ["hsla(240, 100%, 50%, 0.5)", [0, 0, 1, 0.5]],
    ["hwb(0 0% 0%)", [1, 0, 0, 1]],
    ["color(srgb-linear 0.214041 0.214041 0.214041)", [0.5, 0.5, 0.5, 1]],
    ["color(display-p3 1 0 0)", [1, 0, 0, 1]],
    ["color(xyz-d65 0.95047 1 1.08883)", [1, 1, 1, 1]],
    ["oklab(none 0 0)", [0, 0, 0, 1]],
  ];
  for (const [css, want] of cases) {
    const got = parseColour(css);
    ok(got, `${css}: not read`);
    for (let i = 0; i < 4; i++) near(got[i]!, want[i]!, 0.01, `${css}, channel ${i}`);
  }
  for (const bad of ["", "red-ish", "color(rec2100-pq 1 0 0)", "rgb(1 2)", "light-dark(#fff, #000)"]) {
    same(parseColour(bad), null, `${bad} is read`);
  }
});

test("measure: a mix the browser resolves to oklab or oklch is read as the browser paints it", staged(() => {
  const h = host();
  for (const space of ["oklab", "oklch", "lab", "hsl", "srgb-linear", "display-p3"]) {
    const e = put(h, "div", { "background-color": `color-mix(in ${space}, #336699 40%, #ffcc00)` });
    const css = getComputedStyle(e).backgroundColor;
    ok(parseColour(css), `${space}: the computed colour ${css} is not read`);
  }
}));

// Text against what is behind it

test("measure: text of a known colour on a known background gives its ratio", staged(() => {
  const pairs: [string, string, number][] = [
    ["#000000", "#ffffff", 21],
    ["#767676", "#ffffff", 4.54],
    ["#777777", "#ffffff", 4.48],
    ["#ffffff", "#0000ff", 8.59],
  ];
  for (const [fg, bg, want] of pairs) {
    const h = host();
    put(h, "p", { color: fg, "background-color": bg }, "Words");
    const r = reading(h, "Words");
    same(r.ratio.toFixed(2), want.toFixed(2), `${fg} on ${bg}`);
    same(r.need, 4.5, `${fg} on ${bg}: the floor`);
    same([r.fg, r.bg], [fg.toUpperCase(), bg.toUpperCase()], `${fg} on ${bg}: the colours`);
    same(found(h, "contrast").length, want < 4.5 ? 1 : 0, `${fg} on ${bg}: findings`);
  }
}));

test("measure: a translucent layer is blended with what is under it", staged(() => {
  const h = host();
  const layer = put(h, "div", { "background-color": "rgba(0, 0, 0, 0.5)" });
  put(layer, "p", { color: "#000000" }, "Over half black");
  const r = reading(h, "Over half black");
  same(r.bg, "#808080", "the background");
  same(r.ratio.toFixed(2), "5.28", "the ratio");
}));

test("measure: the stop of a gradient that gives the lowest contrast is taken, and a gradient that holds passes", staged(() => {
  const h = host();
  const band = put(h, "div", { "background-image": "linear-gradient(#ffffff, #999999)" });
  put(band, "p", { color: "#555555" }, "On a gradient");
  const r = reading(h, "On a gradient");
  same(r.bg, "#999999", "the worst stop");
  same(r.ratio.toFixed(2), "2.62", "the ratio");
  const fine = host();
  put(put(fine, "div", { "background-image": "linear-gradient(#ffffff, #eeeeee)" }), "p", {}, "Holds");
  same(found(fine, "contrast"), [], "findings on a gradient that holds");
}));

test("measure: t1, a group's opacity blends the panel and its text together over the page", staged(() => {
  const h = host();
  const panel = put(h, "div", { opacity: "0.5", "background-color": "#000000" });
  put(panel, "p", { color: "#ffffff" }, "Group opacity");
  const r = reading(h, "Group opacity");
  near(r.ratio, 3.98, 0.03, "white on black at half opacity over white");
  same(found(h, "contrast").length, 1, "findings");
}));

test("measure: the opacity of an ancestor with no background of its own fades the text", staged(() => {
  const h = host();
  put(put(h, "div", { opacity: "0.5" }), "p", { color: "#000000" }, "Faded");
  const r = reading(h, "Faded");
  same(r.fg, "#808080", "the text's colour");
  same(r.ratio.toFixed(2), "3.98", "the ratio");
}));

test("measure: t2, a background mixed in oklab is read, not taken as transparent", staged(() => {
  const h = host();
  put(put(h, "div", { "background-color": "color-mix(in oklab, #000 90%, #fff)" }), "p", { color: "#222222" }, "On oklab mix");
  const r = reading(h, "On oklab mix");
  ok(r.ratio < 1.5, `ratio ${r.ratio}`);
  same(found(h, "contrast").length, 1, "findings");
}));

test("measure: t3, a background painted by ::before under the text counts", staged(() => {
  rules(".m-pse { position: relative; isolation: isolate; }",
    '.m-pse::before { content: ""; position: absolute; inset: 0; background: #111111; z-index: -1; }');
  const h = host();
  const box = put(h, "div");
  box.className = "m-pse";
  put(box, "p", { color: "#222222" }, "Over pseudo bg");
  const r = reading(h, "Over pseudo bg");
  ok(r.ratio < 1.5, `ratio ${r.ratio}, against ${r.bg}`);
}));

test("measure: q, a translucent panel over a backdrop that is its sibling is read against the backdrop", staged(() => {
  const h = host(600, "#ffffff", "#222222");
  const frame = put(h, "div", { display: "grid", "grid-template-rows": "20px auto 20px", "grid-template-columns": "20px 1fr 20px" });
  put(frame, "div", { "grid-row": "1 / -1", "grid-column": "1 / -1", "background-color": "#1d3b2a" });
  const main = put(frame, "main", { "grid-row": "2", "grid-column": "2" });
  const col = put(main, "div", { "background-color": "color-mix(in srgb, #fff 30%, transparent)", padding: "10px" });
  put(col, "p", {}, "Words on frosted glass");
  const r = reading(h, "Words on frosted glass");
  near(r.ratio, 3.25, 0.05, "the ratio against the backdrop");
}));

test("measure: t11, an inset shadow with no blur that fills the box is a background", staged(() => {
  const h = host();
  put(put(h, "div", { "box-shadow": "inset 0 0 0 200px #000000" }), "p", { color: "#222222" }, "Inset shadow fill");
  ok(reading(h, "Inset shadow fill").ratio < 1.5, "the shadow is not under the text");
}));

test("measure: t12, the layers of a background are painted on each other", staged(() => {
  const h = host();
  const pattern = put(h, "div", {
    background: "radial-gradient(color-mix(in srgb, #000 30%, transparent) 2px, transparent 2px) 0 0 / 8px 8px, linear-gradient(#777, #777)",
    "background-color": "#ffffff",
  });
  put(pattern, "p", { color: "#000000" }, "On pattern");
  near(reading(h, "On pattern").ratio, 2.74, 0.05, "black on a dot over grey");
}));

test("measure: t13, a gradient's stops in oklab are read", staged(() => {
  const h = host();
  put(put(h, "div", { "background-image": "linear-gradient(in oklab, color-mix(in oklab, #000 90%, #fff), #fff)" }), "p", { color: "#222222" }, "On oklab gradient");
  ok(reading(h, "On oklab gradient").ratio < 1.5, "the dark stop is not taken");
}));

test("measure: large text and bold text need 3, and just under 3 fails", staged(() => {
  // #949494 on white is 3.03; #959595 is 2.99.
  const cases: [string, string, string, number, boolean][] = [
    ["24px", "400", "#949494", 3, false],
    ["18.66px", "700", "#949494", 3, false],
    ["24px", "400", "#959595", 3, true],
    ["23px", "400", "#949494", 4.5, true],
    ["18px", "700", "#949494", 4.5, true],
  ];
  for (const [size, weight, colour, need, fails] of cases) {
    const h = host();
    put(h, "p", { color: colour, "font-size": size, "font-weight": weight }, "Big words");
    same(reading(h, "Big words").need, need, `${size} at ${weight}`);
    same(found(h, "contrast").length, fails ? 1 : 0, `${colour} at ${size}, ${weight}: findings`);
  }
}));

test("measure: gradient text with a transparent fill reads 1", staged(() => {
  const h = host();
  put(h, "p", { "background-image": "linear-gradient(#000, #333)", "background-clip": "text", color: "transparent" }, "Gradient words");
  same(reading(h, "Gradient words").ratio.toFixed(2), "1.00", "the ratio");
}));

test("measure: text in a disabled control is exempt, and in one that is not is measured", staged(() => {
  const h = host();
  const pale = { color: "#cccccc", "background-color": "#ffffff", border: "2px solid #000000" };
  put(h, "button", pale, "Off").disabled = true;
  put(h, "button", pale, "Held").setAttribute("aria-disabled", "true");
  const inner = put(h, "button", pale);
  inner.setAttribute("aria-disabled", "true");
  put(inner, "span", {}, "Held inside");
  same(found(h, "contrast"), [], "findings in disabled controls");
  put(h, "button", pale, "On");
  same(found(h, "contrast").length, 1, "findings with a control that is on");
}));

test("measure: the words in a field and its placeholder are read against the field", staged(() => {
  const h = host();
  const typed = put(h, "input", { color: "#777777", "background-color": "#ffffff" });
  typed.value = "Typed words";
  const empty = put(h, "input", { color: "#000000", "background-color": "#0000ff" });
  empty.placeholder = "Shown when empty";
  same(reading(h, "Typed words").ratio.toFixed(2), "4.48", "the typed words");
  same(reading(h, "placeholder Shown when empty").bg, "#0000FF", "the placeholder's background");
}));

test("measure: t4, the words shown in a select are read in the select's colour", staged(() => {
  const h = host();
  const s = put(h, "select", { color: "#eeeeee", "background-color": "#ffffff", border: "2px solid #000000", height: "44px" });
  put(s, "option", {}, "Chosen option words");
  ok(found(h, "contrast").some((m) => m.includes('"Chosen option words"')), "no finding for the select's words");
}));

test("measure: a layer paints only where it paints: the plain way's own select reads its words against the field, not its arrow", staged(() => {
  for (const mode of ["light", "dark"] as const) {
    const view = viewOf("os/look", 0, "quiet", "neutral");
    const given = supplied(view, "look");
    const options = Array.from({ length: 9 }, (_, i) => ({ id: `look-${i + 1}`, label: `Look number ${i + 1}` }));
    const state = { ...stateAt("look"), ...given, values: { look: "look-2" }, options: { ...given.options, look: options } };
    const { host: h } = drawAt(view, state, 1280, { mode });
    const select = h.querySelector<HTMLSelectElement>("select.mi-select");
    ok(select, "no select drawn");
    const fill = parseColour(getComputedStyle(select).backgroundColor);
    ok(fill, "the select's fill");
    const words = readTexts(h).readings.find((r) => r.text === "Look number 2");
    ok(words, "the select's words are not read");
    same(words.bg, "#" + fill.slice(0, 3).map((c) => Math.round(c * 255).toString(16).padStart(2, "0").toUpperCase()).join(""), `${mode}: the select's words are read against`);
    ok(words.ratio >= 4.5, `${mode}: the select's words read ${words.ratio.toFixed(2)}`);
    same(contrastFindings(h).findings.filter((f) => f.message.includes("Look number 2")).map((f) => f.message), [], `${mode}: findings for the select's words`);
  }
}));

test("measure: a tile that does not repeat counts where it covers the text, and only there; one that repeats or cannot be placed counts everywhere", staged(() => {
  // Words in #555555 on white (7.46) in a 300 by 40 box; a tile of the same grey.
  const tile = "linear-gradient(#555555, #555555)";
  const ratio = (styles: Record<string, string>) => {
    const h = host();
    const box = put(h, "div", { "inline-size": "300px", "block-size": "40px", "background-color": "#ffffff", "background-image": tile, ...styles });
    put(box, "span", { color: "#555555" }, "Words");
    const r = readTexts(h).readings.find((x) => x.text === "Words");
    ok(r, "the words are not read");
    return r.ratio;
  };
  const away = { "background-repeat": "no-repeat", "background-size": "20px 20px" };
  near(ratio({ ...away, "background-position": "right 4px center" }), 7.46, 0.05, "a tile at the far end, away from the words");
  near(ratio({ ...away, "background-position": "calc(100% - 4px) 50%" }), 7.46, 0.05, "a tile placed by calc()");
  near(ratio({ ...away, "background-position": "250px 10px" }), 7.46, 0.05, "a tile placed by lengths");
  near(ratio({ ...away, "background-position": "0 0" }), 1, 0.01, "a tile over the start of the words");
  near(ratio({ "background-repeat": "repeat", "background-size": "20px 20px", "background-position": "right 4px center" }), 1, 0.01, "a tile that repeats");
  near(ratio({ "background-repeat": "repeat-x", "background-size": "20px 20px", "background-position": "right 4px center" }), 1, 0.01, "a tile that repeats on one axis");
  near(ratio({ ...away, "background-position": "max(250px, 80%) 10px" }), 1, 0.01, "a tile whose place cannot be worked out");
  near(ratio({ "background-repeat": "no-repeat", "background-size": "auto", "background-position": "right 4px center" }), 1, 0.01, "a tile whose size is auto");
  near(ratio({ "background-repeat": "no-repeat", "background-size": "20px 20px", "background-position": "right 4px center", "background-origin": "content-box", padding: "0 0 0 290px" }), 7.46, 0.05, "a tile placed in the content box");
}));

test("measure: an element with a picture behind its text is not measured, and said once; so is a control in front of one", staged(() => {
  const h = host();
  const pictured = put(h, "div", { "background-image": 'url("data:image/gif;base64,R0lGODlhAQABAAAAACw=")' });
  put(pictured, "p", { color: "#ffffff" }, "On a picture");
  put(pictured, "p", { color: "#ffffff" }, "Also on it");
  put(pictured, "input", { border: "1px solid #eeeeee" });
  const { readings, notMeasured } = readTexts(h);
  same(readings.length, 0, "readings");
  const all = contrastFindings(h).notMeasured;
  same(all.length, 1, `not measured: ${all.join("; ")}`);
  ok(notMeasured.length === 1, "readTexts says it once");
}));

test("measure: t10, a filter and a blend mode are said as not measured", staged(() => {
  const h = host();
  put(put(h, "div", { filter: "brightness(4)" }), "p", { color: "#333333", "background-color": "#222222" }, "Filtered");
  put(put(h, "div", { "mix-blend-mode": "difference" }), "p", {}, "Blended");
  const n = contrastFindings(h).notMeasured;
  ok(n.some((x) => x.includes("filter")), `no filter in ${n.join("; ")}`);
  ok(n.some((x) => x.includes("mix-blend-mode")), `no blend mode in ${n.join("; ")}`);
}));

test("measure: a colour that cannot be read fails the drawing loudly", staged(() => {
  const h = host();
  put(h, "p", { color: "color(rec2020 0.2 0.2 0.2)" }, "Odd colour");
  const computed = getComputedStyle(h.querySelector("p")!).color;
  same(parseColour(computed), null, `${computed} is read`);
  ok(found(h, "cannot").some((m) => m.includes(computed) && m.includes("p")), `no "cannot measure" naming ${computed}`);
  same(found(h, "contrast"), [], "a contrast finding made up for a colour not read");
}));

test("measure: a symbol in ::before is measured as text", staged(() => {
  rules('.m-sym::before { content: "\\2192"; color: #eeeeee; }');
  const h = host();
  put(h, "p", {}, "Next").className = "m-sym";
  ok(found(h, "contrast").some((m) => m.includes("::before")), "no finding for the pale arrow");
}));

// Controls found by their shape

test("measure: a field is found by its bottom edge or by all four sides, and just under 3 fails", staged(() => {
  const field = (styles: Record<string, string>) => {
    const h = host();
    put(h, "input", { "background-color": "#ffffff", border: "none", "block-size": "44px", ...styles });
    return found(h, "edge").length;
  };
  same(field({ border: "1px solid #eeeeee" }), 1, "a hairline all round");
  same(field({ border: "1px solid #eeeeee", "border-bottom": "1px solid #949494" }), 0, "a bottom edge at 3.03");
  same(field({ border: "1px solid #eeeeee", "border-bottom": "1px solid #959595" }), 1, "a bottom edge at 2.99");
  same(field({ border: "1px solid #949494" }), 0, "all four sides at 3.03");
  same(field({ border: "none", "border-left": "2px solid #000000" }), 1, "t5: one side that is not the bottom");
  same(field({ border: "2px dotted #000000" }), 1, "a dotted edge");
  same(field({ border: "2px dashed #000000" }), 0, "a dashed edge");
  same(field({ "background-color": "#f5f5f5" }), 1, "a fill that barely differs");
  same(field({ "background-color": "#949494" }), 0, "a fill at 3.03");
  same(field({ "background-color": "#959595" }), 1, "a fill at 2.99");
  same(field({ "box-shadow": "inset 0 -1px 0 #767676" }), 0, "an inset shadow along the bottom");
  same(field({ "box-shadow": "0 0 4px #000000" }), 1, "a blurred shadow");
  same(field({ outline: "1px solid #767676" }), 0, "an outline");
  same(field({ border: "1px solid #949494", opacity: "0.5" }), 1, "an edge that holds, faded by the field's opacity");
}));

test("measure: t6, t7, t14: a faint fill, a faint gradient fill and a dotted edge are findings", staged(() => {
  const h = host();
  put(h, "button", { "background-color": "#fafafa", border: "none", color: "#000000", height: "44px" }, "Faint fill");
  put(h, "button", { background: "linear-gradient(#fff, #fafafa)", border: "none", color: "#000000", height: "44px" }, "Gradient fill");
  put(h, "button", { background: "transparent", border: "2px dotted #000000", height: "44px", color: "#000000" }, "Dotted");
  const edges = found(h, "edge");
  for (const words of ["Faint fill", "Gradient fill", "Dotted"]) ok(edges.some((m) => m.includes(`"${words}"`)), `no finding for ${words}: ${edges.join("; ")}`);
  const fine = host();
  put(fine, "button", { "background-color": "#949494", border: "none", color: "#000000", height: "44px" }, "Firm fill");
  same(found(fine, "edge"), [], "a fill at 3.03");
}));

test("measure: a radio button is found by its edge", staged(() => {
  const h = host();
  put(h, "input", { appearance: "none", border: "1px solid #eeeeee", "inline-size": "20px", "block-size": "20px" }).type = "radio";
  same(found(h, "edge").length, 1, "edge findings");
}));

test("measure: a quiet action needs a mark that is not colour: an underline, a bottom edge or a box", staged(() => {
  const quiet = (styles: Record<string, string>) => {
    const h = host();
    const b = put(h, "button", { "background-color": "transparent", border: "none", color: "#000000", height: "44px", ...styles }, "Quiet");
    b.dataset.weight = "quiet";
    return [...found(h, "mark"), ...found(h, "edge")].length;
  };
  same(quiet({ "text-decoration": "none" }), 1, "words alone");
  same(quiet({ "text-decoration": "underline" }), 0, "an underline");
  same(quiet({ "text-decoration": "underline dotted" }), 0, "a dotted underline");
  same(quiet({ "text-decoration": "underline", "text-decoration-color": "transparent" }), 1, "an underline nobody sees");
  same(quiet({ "border-bottom": "2px solid #000000" }), 0, "a bottom edge");
}));

test("measure: a quiet action's underline must be seen: 3 against what is behind it, and close to its words", staged(() => {
  const quiet = (styles: Record<string, string>) => {
    const h = host();
    const b = put(h, "button", { "background-color": "transparent", border: "none", color: "#000000", height: "44px", "text-decoration-line": "underline", ...styles }, "Quiet");
    b.dataset.weight = "quiet";
    return found(h, "mark");
  };
  same(quiet({ "text-decoration-color": "#949494" }), [], "an underline at 3.03");
  same(quiet({ "text-decoration-color": "#959595" }).length, 1, "an underline at 2.99");
  same(quiet({ "text-decoration-color": "#dddddd" }).length, 1, "a pale underline");
  same(quiet({ "text-underline-offset": "0.5em" }), [], "an underline half an em below");
  same(quiet({ "text-underline-offset": "0.6em" }).length, 1, "an underline pushed away from its words");
  same(quiet({ "text-underline-offset": "-2px" }).length, 1, "an underline pushed into its words");
}));

test("measure: one control over a picture or with a colour not read leaves every other control judged", staged(() => {
  const h = host();
  const pictured = put(h, "div", { "background-image": 'url("data:image/gif;base64,R0lGODlhAQABAAAAACw=")' });
  put(pictured, "input", { border: "1px solid #eeeeee", height: "44px" });
  put(h, "input", { border: "none", "background-color": "#ffffff", height: "44px" }).setAttribute("aria-label", "Second");
  const got = contrastFindings(h);
  ok(got.findings.some((f) => f.kind === "edge" && f.message.includes('field "Second"')), `the second field's finding is lost: ${JSON.stringify(got.findings)}`);
  same(got.notMeasured.length, 1, "notes for the field over a picture");
}));

// Pseudo-elements

test("measure: a pseudo-element the hit test would skip is still behind the text", staged(() => {
  rules('.m-veil::after { content: ""; position: absolute; left: 0; top: 0; width: 300px; height: 40px; background: #555555; pointer-events: none; }');
  const h = host();
  const box = put(h, "div", { position: "relative", "block-size": "40px" });
  put(box, "div", { position: "absolute", left: "0", top: "0", width: "4px", height: "4px", "z-index": "0" }).className = "m-veil";
  put(box, "span", { position: "relative", "z-index": "1", color: "#555555", "padding-inline-start": "20px" }, "Veiled words");
  near(reading(h, "Veiled words").ratio, 1, 0.01, "words on a pseudo-element with pointer-events none");
}));

test("measure: a fixed pseudo-element is placed in the viewport; a transformed one cannot be measured", staged(() => {
  // A fixed ::before at the viewport's corner, far from the words.
  rules('.m-fixed::before { content: ""; position: fixed; left: 0; top: 0; width: 30px; height: 30px; background: #555555; }',
    '.m-turned::before { content: ""; position: absolute; left: 0; top: 0; width: 300px; height: 40px; background: #eeeeee; transform: rotate(45deg); }');
  const h = host();
  put(h, "div", { "block-size": "200px" });
  const box = put(h, "div", { position: "relative" });
  box.className = "m-fixed";
  put(box, "span", { color: "#555555" }, "Far from the corner");
  near(reading(h, "Far from the corner").ratio, 7.46, 0.05, "words far from a fixed pseudo-element");
  const t = host();
  const turned = put(t, "div", { position: "relative" });
  turned.className = "m-turned";
  put(turned, "span", { color: "#555555" }, "Under a turned layer");
  ok(found(t, "cannot").some((m) => m.includes("transform")), "no cannot-measure for a transformed ::before");
}));

// The mark that shows

test("measure: the mark shown is the one for what is behind it", staged(() => {
  const svg = (fill: string) => `data:image/svg+xml;base64,${btoa(`<svg xmlns="http://www.w3.org/2000/svg" width="20" height="20"><rect width="20" height="20" fill="${fill}"/></svg>`)}`;
  const brand = (background: string, shown: ("light" | "dark")[], two = true) => {
    const h = host(400, background);
    const box = put(h, "div", { "background-color": background, padding: "8px" });
    box.dataset.role = "brand";
    const into = two ? put(box, "span") : box;
    if (two) into.className = "mi-marks";
    for (const mode of two ? (["light", "dark"] as const) : (["light"] as const)) {
      const img = put(into, "img", { width: "20px", height: "20px", display: shown.includes(mode) ? "inline-block" : "none" });
      img.className = "mi-mark";
      img.src = svg(mode === "light" ? "#000" : "#fff");
      if (two) img.dataset.for = mode;
    }
    return markFindings(h).map((f) => f.message);
  };
  same(brand("#111111", ["dark"]), [], "the dark surface's mark on a dark surface");
  const wrong = brand("#111111", ["light"]);
  same(wrong.length, 1, "the light surface's mark on a dark surface");
  ok(wrong[0]!.includes("#111111") && wrong[0]!.includes("dark surface"), wrong[0]!);
  same(brand("#ffffff", ["light"]), [], "the light surface's mark on a light surface");
  same(brand("#ffffff", ["dark"]).length, 1, "the dark surface's mark on a light surface");
  same(brand("#808080", ["light"]), [], "a mid surface takes either");
  same(brand("#808080", ["dark"]), [], "a mid surface takes either, the other");
  same(brand("#ffffff", ["light", "dark"]).length, 1, "both marks shown");
  same(brand("#ffffff", []).length, 1, "no mark shown");
  same(brand("#111111", ["light"], false), [], "a kit with one mark");
  // A mark whose picture has not loaded yet has no size and is still shown.
  const h = host(400, "#111111");
  const box = put(h, "div", { "background-color": "#111111", padding: "8px" });
  box.dataset.role = "brand";
  const marks = put(box, "span", { display: "inline-block", width: "20px", height: "20px" });
  marks.className = "mi-marks";
  for (const mode of ["light", "dark"] as const) {
    const img = put(marks, "img", { display: mode === "dark" ? "inline" : "none" });
    img.className = "mi-mark";
    img.dataset.for = mode;
  }
  same(markFindings(h).map((f) => f.message), [], "a dark surface's mark with no picture yet, on a dark surface");
}));

// States

test("measure: each step is drawn as first seen, filled, with each notice, busy, and as its sample", staged(() => {
  const view = viewOf("identity/sign-in", 0, "quiet", "neutral");
  const sample = { step: "start", values: {}, facts: {} };
  const states = statesOf(view, [], "light", sample);
  const names = states.map((s) => s.name);
  for (const step of view.contents.steps) {
    ok(names.includes(`step ${step.id}, as first seen`), `no state as first seen for ${step.id}`);
    ok(names.includes(`step ${step.id}, filled`), `no filled state for ${step.id}`);
    for (const n of step.notices ?? []) ok(names.includes(`step ${step.id}, notice ${n.id}`), `no state for notice ${n.id}`);
  }
  ok(names.includes(`step ${view.contents.steps[0]!.id}, busy`), "no busy state");
  ok(states.find((s) => s.name.endsWith(", busy"))!.state.busy, "the busy state is not busy");
  ok(names.includes("step start, sample"), "no sample state");
  const withFields = view.contents.steps.find((s) => s.fields?.length);
  if (withFields) {
    same(states.find((s) => s.name === `step ${withFields.id}, as first seen`)!.state.values, {}, "values as first seen");
    ok(Object.keys(states.find((s) => s.name === `step ${withFields.id}, filled`)!.state.values).length > 0, "no values when filled");
  }
}));

// Focus

test("measure: a ring that fades in is read as it ends, not as it starts", staged(() => {
  rules(".m-fade { outline: 2px solid transparent; outline-offset: 2px; transition: outline-color 10s linear; }",
    ".m-fade:focus-visible { outline-color: #000000; }");
  const h = host();
  put(h, "button", { border: "2px solid #000000", height: "44px", "background-color": "#ffffff" }, "Fades").className = "m-fade";
  same(focusFindings(h).map((f) => f.message), [], "a ring that fades in over ten seconds");
}));

test("measure: a focused control's ring holds 3 against what is behind it", staged(() => {
  rules(".m-ring:focus-visible { outline: 2px solid #949494; outline-offset: 2px; }",
    ".m-faint:focus-visible { outline: 2px solid #959595; outline-offset: 2px; }",
    ".m-none:focus-visible { outline: none; }",
    ".m-shadow:focus-visible { outline: none; box-shadow: 0 0 0 3px #000000; }");
  const ring = (cls: string) => {
    const h = host();
    put(h, "button", { border: "2px solid #000000", height: "44px", "background-color": "#ffffff" }, "Ring").className = cls;
    return focusFindings(h).map((f) => f.message);
  };
  same(ring("m-ring"), [], "a ring at 3.03");
  same(ring("m-faint").length, 1, "a ring at 2.99");
  ok(ring("m-none").some((m) => m.includes("no focus ring")), "no ring is not found");
  same(ring("m-shadow"), [], "a box-shadow ring");
}));

// A dark screen stays dark

test("measure: in dark, a large area brighter than 0.20 is glare; just under is not, nor a small one", staged(() => {
  const dark = (colour: string, height: number) => {
    const h = host(400, "#111111", "#eeeeee");
    h.style.setProperty("block-size", "400px");
    put(h, "div", { "background-color": colour, "block-size": `${height}px` });
    return glareFindings(h).map((f) => f.message);
  };
  same(dark("#7b7b7b", 40), [], "luminance 0.198 over 10%");
  const glare = dark("#7c7c7c", 40);
  same(glare.length, 1, "luminance 0.2016 over 10%");
  ok(glare[0]!.startsWith("glare: 10% of the screen is #7C7C7C (luminance 0.20"), glare[0]!);
  same(dark("#ffffff", 19), [], "white over 4.75%");
  same(dark("#ffffff", 20).length, 1, "white over 5%");
}));

test("measure: in dark, a control is not glare, whatever its share; a bar or a panel in the accent is", staged(() => {
  const accent = "#52dcac";
  const screen = () => {
    const h = host(320, "#111111", "#eeeeee");
    h.style.setProperty("block-size", "300px");
    return h;
  };
  // A full-width primary action, a link, a field, an option and a tag: each a fifth of the screen.
  const big = { display: "block", "inline-size": "320px", "block-size": "60px", "background-color": accent, border: "0", margin: "0" };
  for (const [tag, cls] of [["button", ""], ["a", ""], ["input", ""], ["label", "mi-option"], ["span", "mi-tag"]] as const) {
    const h = screen();
    const el = put(h, tag, big, tag === "input" ? "" : "Go");
    if (cls) el.classList.add(cls);
    if (tag === "a") el.setAttribute("href", "#");
    same(glareFindings(h).map((f) => f.message), [], `a ${tag}${cls ? "." + cls : ""} over a fifth of a 320 pixel dark screen`);
  }
  // A bar in the accent that holds an action: the bar is held, the action is not.
  const h = screen();
  const bar = put(h, "div", { "background-color": accent, "block-size": "60px", padding: "8px" });
  bar.classList.add("m-bar");
  put(bar, "button", { "background-color": accent, "inline-size": "100%", "block-size": "44px", border: "0" }, "Go");
  const found = glareFindings(h);
  same(found.length, 1, "glare findings for a bar in the accent with an action in it");
  ok(found[0]!.message.includes("div.m-bar"), found[0]!.message);
  // A panel in the accent.
  const p = screen();
  put(p, "section", { "background-color": accent, "block-size": "120px" }, "A panel");
  const panel = glareFindings(p);
  same(panel.length, 1, "glare findings for a panel in the accent");
  // The cause is said apart from its numbers, so a run counts it once.
  const g = panel[0]!.glare;
  ok(g, "the glare finding carries no cause");
  same(g.at, "section", "the element of the cause");
  same(g.colour, "#52DCAC", "the colour of the cause");
  near(g.share, 0.4, 0.01, "the share of the cause");
  near(g.luminance, 0.56, 0.01, "the luminance of the cause");
}));

test("measure: a pale pseudo-element laid over a dark screen is glare", staged(() => {
  rules('.m-glow::before { content: ""; position: absolute; inset: 0; background: #eeeeee; }');
  const h = host(400, "#111111", "#eeeeee");
  h.style.setProperty("block-size", "400px");
  const box = put(h, "div", { position: "relative", "block-size": "100px" });
  box.className = "m-glow";
  const got = glareFindings(h);
  same(got.length, 1, "glare findings for a pale ::before over a quarter of the screen");
  ok(got[0]!.message.includes("::before"), got[0]!.message);
}));

test("measure: a control is exempt from glare only while it is control-sized", staged(() => {
  const tall = (height: number) => {
    const h = host(320, "#111111", "#eeeeee");
    h.style.setProperty("block-size", "400px");
    h.style.setProperty("--mi-control", "44px");
    put(h, "button", { display: "block", "inline-size": "320px", "block-size": `${height}px`, "background-color": "#52dcac", border: "0" }, "Go");
    return glareFindings(h).length;
  };
  same(tall(88), 0, "a button twice the control's height");
  same(tall(89), 1, "a button taller than twice the control's height");
}));

// Fit

test("measure: a too-wide child scrolls the host sideways", staged(() => {
  const h = host(300);
  put(h, "div", { "inline-size": "400px" }, "Wide");
  same(ofKind(fitFindings(h), "sideways").length, 1, "sideways findings");
  const fits = host(300);
  put(fits, "div", { "inline-size": "300px" }, "Fits");
  same(fitFindings(fits), [], "findings for a child that fits");
}));

test("measure: a clipped label is found; an ellipsis on its own words and a line clamp are allowed", staged(() => {
  const box = { "inline-size": "60px", overflow: "hidden", "white-space": "nowrap" };
  const h = host();
  put(h, "p", box, "Averylongunbreakablelabel");
  same(ofKind(fitFindings(h), "clipped").length, 1, "clipped findings");
  const cut = host();
  put(cut, "p", { ...box, "text-overflow": "ellipsis" }, "Averylongunbreakablelabel");
  same(ofKind(fitFindings(cut), "clipped").length, 0, "clipped findings with an ellipsis");
  const clamped = host();
  put(clamped, "p", { display: "-webkit-box", "-webkit-box-orient": "vertical", "-webkit-line-clamp": "1", overflow: "hidden", "inline-size": "60px" },
    "Several words that need more than one line");
  same(ofKind(fitFindings(clamped), "clipped").length, 0, "clipped findings with a line clamp");
}));

test("measure: t8, an ellipsis does not excuse a block inside that is clipped", staged(() => {
  const h = host();
  const ell = put(h, "div", { overflow: "hidden", "text-overflow": "ellipsis", width: "80px", "white-space": "nowrap" });
  put(ell, "div", { display: "inline-block", width: "300px" }, "Hidden child block overflow text");
  same(ofKind(fitFindings(h), "clipped").length, 1, "clipped findings");
}));

test("measure: t9, text that spills out of a box that is drawn is found; inside it, it is not", staged(() => {
  const h = host();
  put(h, "div", { width: "60px", "white-space": "nowrap", border: "1px solid #000000" }, "Spills over its box visibly and overlaps");
  same(ofKind(fitFindings(h), "spill").length, 1, "spill findings for a bordered box");
  const tag = host();
  put(tag, "span", { display: "inline-block", width: "40px", "white-space": "nowrap" }, "A long tag").className = "mi-tag";
  same(ofKind(fitFindings(tag), "spill").length, 1, "spill findings for a tag");
  const inside = host();
  put(inside, "div", { width: "300px", border: "1px solid #000000" }, "Fits inside");
  same(fitFindings(inside), [], "findings inside");
}));

test("measure: a 40 pixel button is found, and a 44 pixel one is not; a select counts too", staged(() => {
  const h = host();
  put(h, "button", { "inline-size": "40px", "block-size": "40px", "font-size": "16px" }, "A");
  same(ofKind(fitFindings(h), "target").length, 1, "target findings at 40");
  const big = host();
  put(big, "button", { "inline-size": "44px", "block-size": "44px", "font-size": "16px" }, "A");
  same(ofKind(fitFindings(big), "target").length, 0, "target findings at 44");
  const s = host();
  put(put(s, "select", { "block-size": "30px" }), "option", {}, "One");
  same(ofKind(fitFindings(s), "target").length, 1, "target findings for a 30 pixel select");
}));

test("measure: text of 11 pixels is found, and of 12 is not; t15, text scaled to half is measured as drawn", staged(() => {
  const h = host();
  put(h, "p", { "font-size": "11px" }, "Small print");
  same(ofKind(fitFindings(h), "small").length, 1, "small findings at 11");
  const twelve = host();
  put(twelve, "p", { "font-size": "12px" }, "Small print");
  same(ofKind(fitFindings(twelve), "small").length, 0, "small findings at 12");
  const scaled = host();
  put(scaled, "span", { display: "inline-block", transform: "scale(0.5)" }, "Scaled small");
  same(ofKind(fitFindings(scaled), "small").length, 1, "small findings for 16 pixels scaled to half");
}));

test("measure: text at the floor in a box whose width falls between two pixels reads at the floor, as small text and as large", staged(() => {
  // 64.625 pixels wide, laid out and drawn alike: a width rounded to 65 would read a scale of 0.994, and 12 pixels as 11.93.
  const h = host();
  put(h, "span", { display: "inline-block", "font-size": "12px", "inline-size": "64.625px" }, "Editors");
  same(ofKind(fitFindings(h), "small").map((f) => f.message), [], "small findings for 12 pixels in a box 64.625 wide");
  const padded = host();
  put(padded, "span", { display: "inline-block", "font-size": "12px", "inline-size": "58.4px", "padding-inline": "3.3px", border: "1px solid" }, "Owners");
  same(ofKind(fitFindings(padded), "small").map((f) => f.message), [], "small findings for 12 pixels in a padded box 66.4 wide");
  const words = host();
  put(put(words, "p", { margin: "0", "inline-size": "100.5px" }), "span", { "font-size": "12px" }, "Viewers");
  same(ofKind(fitFindings(words), "small").map((f) => f.message), [], "small findings for 12 pixels inline in a box 100.5 wide");
  const large = host();
  put(large, "span", { display: "inline-block", "font-size": "24px", "inline-size": "100.625px" }, "Large");
  same(reading(large, "Large").need, 3, "the floor for 24 pixels in a box 100.625 wide");
}));

test("measure: text in a real scale of 0.98 reads under the floor and is found, in a narrow box and inline too", staged(() => {
  const scaled = host();
  put(scaled, "span", { display: "inline-block", "font-size": "12px", "inline-size": "64.625px", transform: "scale(0.98)" }, "Editors");
  same(ofKind(fitFindings(scaled), "small").length, 1, "small findings for 12 pixels scaled to 0.98");
  // Drawn 0.4 of a pixel narrower than laid out: no allowance of a pixel may hide it.
  const narrow = host();
  put(narrow, "span", { display: "inline-block", "font-size": "12px", "inline-size": "20px", transform: "scale(0.98)" }, "On");
  same(ofKind(fitFindings(narrow), "small").length, 1, "small findings for a box 20 pixels wide scaled to 0.98");
  // No transform reaches words inline; the box they are in is scaled.
  const words = host();
  put(put(words, "p", { margin: "0", transform: "scale(0.98)", "transform-origin": "0 0" }), "span", { "font-size": "12px" }, "Viewers");
  same(ofKind(fitFindings(words), "small").length, 1, "small findings for words inline in a box scaled to 0.98");
  const large = host();
  put(large, "span", { display: "inline-block", "font-size": "24px", transform: "scale(0.98)" }, "Large");
  same(reading(large, "Large").need, 4.5, "the floor for 24 pixels scaled to 0.98");
}));

// Real screens

test("measure: a real screen with a palette whose text is nearly its background fails", staged(() => {
  const view = viewOf("sign-in", 0, "quiet", "neutral");
  const pale: Palette = { ...view.colours.light, text: "#F2F2F2", textQuiet: "#F2F2F2", background: "#FFFFFF", surface: "#FFFFFF" };
  const bad = { ...view, colours: { ...view.colours, light: pale } };
  const good = drawAt(view, stateAt("start"), 1280, { mode: "light" }).host;
  same(found(good, "contrast"), [], "findings with the real palette");
  const { host: h } = drawAt(bad, stateAt("start"), 1280, { mode: "light" });
  ok(found(h, "contrast").some((m) => m.includes(`"${view.contents.steps[0]!.title}"`)), "no finding for the title");
}));

test("measure: text in an item's inert preview is measured as part of the screen", staged(() => {
  const signIn = viewOf("sign-in", 0, "quiet", "neutral");
  const pale = { ...signIn.colours.light, text: "#F2F2F2", background: "#FFFFFF", surface: "#FFFFFF" };
  const preview = { ...signIn, colours: { ...signIn.colours, light: pale } };
  const screens = viewOf("os/screens", 0, "quiet", "neutral");
  const step = screens.contents.steps.find((s) => s.collection)!;
  const items = itemsOf(step.collection!, 1).map((i) => ({ ...i, preview: { view: preview, state: stateAt("start"), mode: "light" as const } }));
  const { host: h } = drawAt(screens, { ...stateAt(step.id), ...supplied(screens, step.id), items }, 1280, { mode: "light" });
  const inPreview = found(h, "contrast").filter((m) => m.endsWith("in an item's preview"));
  ok(inPreview.some((m) => m.includes(`"${signIn.contents.steps[0]!.title}"`)), `no finding for the preview's title in ${inPreview.join("; ")}`);
}));

test("measure: a real screen in full frame is read against its backdrop, not the host", staged(() => {
  // Starter 6 of sign-in is the full frame with the brand on the backdrop.
  const view = viewOf("sign-in", 6, "quiet", "neutral");
  same(view.arrangement.frame, "full", "the starter's frame");
  // The backdrop is the brand's large area, painted in brand with onBrand on it.
  const brandColour = "#2B5DAA";
  const coloured = { ...view, colours: { ...view.colours, light: { ...view.colours.light, brand: brandColour, onBrand: "#FFFFFF" } } };
  const { host: h } = drawAt(coloured, stateAt("start"), 1280, { mode: "light" });
  const brand = readTexts(h).readings.find((r) => r.at.includes('[data-role="brand"]'));
  ok(brand, "the brand's name is not read");
  same(brand.bg, brandColour, "the brand's name is read against");
}));

// Pictures: the marks a piece draws in SVG, and no text inside one

const SVG = "http://www.w3.org/2000/svg";

/** An SVG element of the tag in the parent, with the attributes. */
function draw(parent: Element, tag: string, attributes: Record<string, string> = {}): SVGElement {
  const e = document.createElementNS(SVG, tag) as SVGElement;
  for (const [name, value] of Object.entries(attributes)) e.setAttribute(name, value);
  parent.append(e);
  return e;
}

/** The finding for a foreignObject, an image or a use in a picture. */
function unread(tag: string): string {
  return `cannot measure: the ${tag} paints what is not read; a picture draws with a path, line, polyline, polygon, rect, circle or ellipse at ${tag.toLowerCase()}`;
}

/** The path of a ring about (100, 50) between the radii, from 0 to 350 degrees. */
function ring(outer: number, inner: number): string {
  const at = (r: number, degrees: number) => {
    const a = (degrees * Math.PI) / 180;
    return `${(100 + r * Math.cos(a)).toFixed(3)} ${(50 + r * Math.sin(a)).toFixed(3)}`;
  };
  return `M${at(outer, 0)} A${outer} ${outer} 0 1 1 ${at(outer, 350)} L${at(inner, 350)} A${inner} ${inner} 0 1 0 ${at(inner, 0)} Z`;
}

/** A picture of 200 by 100 pixels in a panel of the background given, on a white host. */
function picture(background: string): { h: HTMLElement; svg: SVGElement } {
  const h = host();
  const panel = put(h, "div", { background, padding: "16px" });
  return { h, svg: draw(panel, "svg", { width: "200", height: "100", viewBox: "0 0 200 100" }) };
}

test("measure: a line in --mi-c-series1 on the surface holds, in each mode", staged(() => {
  const view = viewOf("sign-in", 0, "quiet", "marked");
  for (const mode of ["light", "dark"] as const) {
    const p: Palette = view.colours[mode];
    const { h, svg } = picture("var(--mi-c-surface)");
    h.style.setProperty("--mi-c-surface", p.surface);
    h.style.setProperty("--mi-c-series1", p.series1);
    const line = draw(svg, "polyline", { points: "0,90 100,10 200,50", fill: "none", "stroke-width": "2", "data-mark": "line" });
    line.style.setProperty("stroke", "var(--mi-c-series1)");
    const { findings } = contrastFindings(h);
    same(findings, [], `${mode}: a line in ${p.series1} on ${p.surface}`);
    unstage();
  }
}));

test("measure: a mark under 3 is faint, by its stroke, else by its fill; the period before too; and just over 3 holds", staged(() => {
  for (const [colour, faint] of [["#969696", true], ["#949494", false]] as const) {
    const { h, svg } = picture("#ffffff");
    // A rule drawn as a guide is held to no floor. It is drawn first, as a guide near the marks must be, and
    // clear of the bar, which would be judged against it where it lies on the rule.
    draw(svg, "line", { x1: "40", y1: "99", x2: "200", y2: "99", stroke: "#eeeeee", "stroke-width": "1", "data-guide": "" });
    draw(svg, "line", { x1: "0", y1: "50", x2: "200", y2: "50", stroke: colour, "stroke-width": "2", "data-mark": "line" });
    draw(svg, "rect", { x: "10", y: "60", width: "20", height: "40", fill: colour, "data-mark": "bar" });
    draw(svg, "line", { x1: "0", y1: "20", x2: "200", y2: "20", stroke: colour, "stroke-width": "2", "stroke-dasharray": "4 4", "data-mark": "ref" });
    same(found(h, "cannot"), [], `marks in ${colour}: nothing that cannot be read`);
    const messages = found(h, "faint");
    if (faint) {
      same(messages.length, 3, `marks in ${colour}: ${messages.join(" | ")}`);
      for (const name of ["line", "bar", "ref"]) {
        ok(messages.some((m) => m.startsWith(`mark "${name}" 2.95, needs 3 (${colour.toUpperCase()} on #FFFFFF)`)), `no finding for the ${name} in ${colour}: ${messages.join(" | ")}`);
      }
    } else {
      same(messages, [], `marks in ${colour}`);
    }
    unstage();
  }
}));

test("measure: a mark's translucent stroke over a gradient is judged where it is weakest", staged(() => {
  // Black at 0.6 is #666666 on white (5.74) and #303030 on #777777 (2.94).
  for (const [opacity, faint] of [["0.6", true], ["0.9", false]] as const) {
    const { h, svg } = picture("linear-gradient(#ffffff, #777777)");
    draw(svg, "path", { d: "M0 80 L200 20", stroke: "#000000", "stroke-opacity": opacity, "stroke-width": "3", fill: "none", "data-mark": "line" });
    const messages = found(h, "faint");
    if (faint) {
      same(messages.length, 1, `a stroke at ${opacity}: ${messages.join(" | ")}`);
      ok(messages[0]!.includes("(#303030 on #777777)"), `not judged at the gradient's dark end: ${messages[0]}`);
    } else {
      same(messages, [], `a stroke at ${opacity}`);
    }
    same(found(h, "cannot"), [], `a stroke at ${opacity}: nothing that cannot be read`);
    unstage();
  }
  // A group's opacity fades its marks as it fades text.
  const { h, svg } = picture("#ffffff");
  const g = draw(svg, "g", { opacity: "0.3" });
  draw(g, "circle", { cx: "50", cy: "50", r: "6", fill: "#000000", "data-mark": "dot" });
  same(found(h, "faint").length, 1, "a black dot in a group at 0.3");
}));

test("measure: a mark whose colour cannot be read fails the drawing loudly", staged(() => {
  const { h, svg } = picture("#ffffff");
  const defs = draw(svg, "defs");
  const gradient = draw(defs, "linearGradient", { id: "measure-paint" });
  draw(gradient, "stop", { offset: "0", "stop-color": "#000000" });
  draw(gradient, "stop", { offset: "1", "stop-color": "#ffffff" });
  draw(svg, "rect", { x: "0", y: "0", width: "100", height: "50", fill: "url(#measure-paint)", "data-mark": "bar" });
  const cannot = found(h, "cannot");
  same(cannot.length, 1, `findings: ${cannot.join(" | ")}`);
  ok(cannot[0]!.startsWith('cannot measure: the fill "url('), cannot[0]!);
}));

test("measure: text inside a picture is a finding, whatever its colour, and is not read as text", staged(() => {
  const { h, svg } = picture("#ffffff");
  const label = draw(svg, "text", { x: "10", y: "40", fill: "#000000" });
  label.textContent = "Q3 sales";
  const title = draw(svg, "title");
  title.textContent = "Sales by quarter";
  put(h, "p", {}, "Beside the picture");
  same(found(h, "picture"), [
    'text inside a picture: "Q3 sales" at text',
    'text inside a picture: "Sales by quarter" at title',
  ], "text in the svg");
  same(readTexts(h).readings.map((r) => r.text), ["Beside the picture"], "the text read");
}));

// What the svg paints under a mark

test("measure: a shape the svg paints under a mark is what the mark is judged against, both ways", staged(() => {
  // A dark line #333333 holds on the white page (12.63) and is 1.29 on a lane of #444444.
  // A light line #DDDDDD fails on the white page (1.35) and holds on a band of #222222 (11.7).
  const lane = (band: string, line: string) => {
    const { h, svg } = picture("#ffffff");
    draw(svg, "rect", { x: "0", y: "0", width: "200", height: "100", fill: band, "data-guide": "" });
    draw(svg, "line", { x1: "10", y1: "50", x2: "190", y2: "50", stroke: line, "stroke-width": "2", "data-mark": "line" });
    const got = { faint: found(h, "faint"), cannot: found(h, "cannot") };
    unstage();
    return got;
  };
  const dark = lane("#444444", "#333333");
  same(dark.faint.length, 1, `a dark line on a dark lane: ${dark.faint.join(" | ")}`);
  ok(dark.faint[0]!.startsWith('mark "line" 1.29, needs 3 (#333333 on #444444) by its stroke'), dark.faint[0]!);
  same(dark.cannot, [], "a dark line on a dark lane: nothing that cannot be read");
  same(lane("#222222", "#dddddd"), { faint: [], cannot: [] }, "a light line on a dark band");
  // A gridline under a mark paints no fill, though a line's computed fill is black: #555555 holds on white (7.46).
  {
    const { h, svg } = picture("#ffffff");
    for (const x of ["10", "100", "190"]) draw(svg, "line", { x1: x, y1: "0", x2: x, y2: "100", stroke: "#eeeeee", "stroke-width": "1", "data-guide": "" });
    draw(svg, "line", { x1: "10", y1: "50", x2: "190", y2: "50", stroke: "#555555", "stroke-width": "2", "data-mark": "line" });
    same(contrastFindings(h).findings, [], "a line across three gridlines");
    unstage();
  }
  // The opacity of the band's group and its fill-opacity count: #232323 at 0.5 over white is #919191, on
  // which #DDDDDD is 2.32; at 0.5 twice it is #C8C8C8.
  for (const [group, fillOpacity, under] of [["0.5", "1", "#919191"], ["0.5", "0.5", "#C8C8C8"]] as const) {
    const { h, svg } = picture("#ffffff");
    const g = draw(svg, "g", { opacity: group });
    draw(g, "rect", { x: "0", y: "0", width: "200", height: "100", fill: "#232323", "fill-opacity": fillOpacity, "data-guide": "" });
    draw(svg, "line", { x1: "10", y1: "50", x2: "190", y2: "50", stroke: "#dddddd", "stroke-width": "2", "data-mark": "line" });
    const faded = found(h, "faint");
    same(faded.length, 1, `a light line on a band at ${group} and ${fillOpacity}: ${faded.join(" | ")}`);
    ok(faded[0]!.includes(`(#DDDDDD on ${under})`), faded[0]!);
    unstage();
  }
}));

test("measure: a mark under a mark is left out: a dot on its own bar is judged against what is under the bar", staged(() => {
  const dotOn = (under: Record<string, string>) => {
    const { h, svg } = picture("#ffffff");
    draw(svg, "rect", { x: "40", y: "20", width: "40", height: "80", fill: "#555555", ...under });
    draw(svg, "circle", { cx: "60", cy: "20", r: "5", fill: "#555555", "data-mark": "dot" });
    const got = found(h, "faint");
    unstage();
    return got;
  };
  same(dotOn({ "data-mark": "bar" }), [], "a dot on its own bar, both #555555 on white");
  const onGuide = dotOn({ "data-guide": "" });
  same(onGuide.length, 1, `a dot on a guide of its own colour: ${onGuide.join(" | ")}`);
  ok(onGuide[0]!.startsWith('mark "dot" 1.00, needs 3 (#555555 on #555555) by its fill'), onGuide[0]!);
}));

test("measure: a shape under a mark painted with what cannot be read fails the drawing loudly", staged(() => {
  const { h, svg } = picture("#ffffff");
  const gradient = draw(draw(svg, "defs"), "linearGradient", { id: "measure-band" });
  draw(gradient, "stop", { offset: "0", "stop-color": "#000000" });
  draw(gradient, "stop", { offset: "1", "stop-color": "#ffffff" });
  draw(svg, "rect", { x: "0", y: "0", width: "200", height: "100", fill: "url(#measure-band)", "data-guide": "" });
  draw(svg, "line", { x1: "10", y1: "50", x2: "190", y2: "50", stroke: "#000000", "stroke-width": "2", "data-mark": "line" });
  const cannot = found(h, "cannot");
  same(cannot.length, 1, `findings: ${cannot.join(" | ")}`);
  ok(cannot[0]!.startsWith('cannot measure: the fill "url(') && cannot[0]!.endsWith(" at rect"), cannot[0]!);
}));

test("measure: a narrow band a line crosses is read where the line crosses it, both ways", staged(() => {
  // The band, x 60 to 80, lies between the points of the line's box. #333333 is 1.29 on #444444 and 11.49 on #F4F4F4.
  const across = (band: string) => {
    const { h, svg } = picture("#ffffff");
    draw(svg, "rect", { x: "60", y: "0", width: "20", height: "100", fill: band, "data-guide": "" });
    draw(svg, "line", { x1: "0", y1: "50", x2: "200", y2: "50", stroke: "#333333", "stroke-width": "2", "data-mark": "line" });
    const got = { faint: found(h, "faint"), cannot: found(h, "cannot") };
    unstage();
    return got;
  };
  const dark = across("#444444");
  same(dark.faint.length, 1, `a line across a narrow dark band: ${dark.faint.join(" | ")}`);
  ok(dark.faint[0]!.startsWith('mark "line" 1.29, needs 3 (#333333 on #444444) by its stroke'), dark.faint[0]!);
  same(dark.cannot, [], "a line across a narrow dark band: nothing that cannot be read");
  same(across("#f4f4f4"), { faint: [], cannot: [] }, "a line across a narrow band in a surface's colour");
  // A bar has no stroke to read along: the box it shares with the band is read.
  for (const [band, faint] of [["#444444", 1], ["#f4f4f4", 0]] as const) {
    const { h, svg } = picture("#ffffff");
    draw(svg, "rect", { x: "60", y: "0", width: "20", height: "100", fill: band, "data-guide": "" });
    draw(svg, "rect", { x: "0", y: "40", width: "200", height: "20", fill: "#333333", "data-mark": "bar" });
    const got = found(h, "faint");
    same(got.length, faint, `a bar across a narrow band of ${band}: ${got.join(" | ")}`);
    if (faint) ok(got[0]!.startsWith('mark "bar" 1.29, needs 3 (#333333 on #444444) by its fill'), got[0]!);
    unstage();
  }
}));

test("measure: a guide that crosses a line away from the points of either box is read at points along the line", staged(() => {
  // The guide from (0, 0) to (200, 100) meets the line from (0, 90) to (200, 30) at (112.5, 56.25).
  const across = (guide: string) => {
    const { h, svg } = picture("#ffffff");
    draw(svg, "line", { x1: "0", y1: "0", x2: "200", y2: "100", stroke: guide, "stroke-width": "2", "data-guide": "" });
    draw(svg, "path", { d: "M0 90 L200 30", stroke: "#333333", "stroke-width": "2", fill: "none", "data-mark": "line" });
    const got = { faint: found(h, "faint"), cannot: found(h, "cannot") };
    unstage();
    return got;
  };
  const dark = across("#444444");
  same(dark.faint.length, 1, `a line crossed by a dark guide: ${dark.faint.join(" | ")}`);
  ok(dark.faint[0]!.startsWith('mark "line" 1.29, needs 3 (#333333 on #444444) by its stroke'), dark.faint[0]!);
  same(across("#eeeeee"), { faint: [], cannot: [] }, "a line crossed by a light guide");
}));

test("measure: a guide's stroke under a mark is painted under it, both ways", staged(() => {
  // A band drawn as a stroke: 40 pixels wide along the line, or 20 across it.
  const under = (band: Record<string, string>, colour: string) => {
    const { h, svg } = picture("#ffffff");
    draw(svg, "line", { ...band, stroke: colour, fill: "none", "data-guide": "" });
    draw(svg, "line", { x1: "0", y1: "50", x2: "200", y2: "50", stroke: "#333333", "stroke-width": "2", "data-mark": "line" });
    const got = { faint: found(h, "faint"), cannot: found(h, "cannot") };
    unstage();
    return got;
  };
  const along = { x1: "0", y1: "50", x2: "200", y2: "50", "stroke-width": "40" };
  const crossing = { x1: "70", y1: "0", x2: "70", y2: "100", "stroke-width": "20" };
  for (const [name, band] of [["along", along], ["across", crossing]] as const) {
    const dark = under(band, "#444444");
    same(dark.faint.length, 1, `a dark band ${name} the line: ${dark.faint.join(" | ")}`);
    ok(dark.faint[0]!.startsWith('mark "line" 1.29, needs 3 (#333333 on #444444) by its stroke'), dark.faint[0]!);
    same(dark.cannot, [], `a dark band ${name} the line: nothing that cannot be read`);
    same(under(band, "#f4f4f4"), { faint: [], cannot: [] }, `a band in a surface's colour ${name} the line`);
  }
  // Where a guide's stroke and fill both lie, the one painted last is under the mark: the stroke, unless the
  // paint-order puts it first.
  for (const [order, faint] of [["normal", 1], ["stroke", 0]] as const) {
    const { h, svg } = picture("#ffffff");
    draw(svg, "rect", { x: "0", y: "40", width: "200", height: "20", fill: "#f4f4f4", stroke: "#444444", "stroke-width": "40", "paint-order": order, "data-guide": "" });
    draw(svg, "line", { x1: "10", y1: "50", x2: "190", y2: "50", stroke: "#333333", "stroke-width": "2", "data-mark": "line" });
    const got = found(h, "faint");
    same(got.length, faint, `a line on a guide whose paint-order is ${order}: ${got.join(" | ")}`);
    unstage();
  }
}));

test("measure: a guide drawn after a mark it lies over cannot be measured; drawn first it is read", staged(() => {
  // Black at 0.8 over white is #333333, the line's own colour.
  const drawn = (after: boolean, y: string) => {
    const { h, svg } = picture("#ffffff");
    const guide = () => draw(svg, "rect", { x: "0", y, width: "200", height: "20", fill: "#000000", "fill-opacity": "0.8", "data-guide": "" });
    if (!after) guide();
    draw(svg, "line", { x1: "0", y1: "50", x2: "200", y2: "50", stroke: "#333333", "stroke-width": "2", "data-mark": "line" });
    if (after) guide();
    const got = { faint: found(h, "faint"), cannot: found(h, "cannot") };
    unstage();
    return got;
  };
  same(drawn(true, "40").cannot, ['cannot measure: a guide drawn after the mark "line" it lies over, which is not read; draw guides first at rect'], "a guide drawn over the line");
  same(drawn(true, "70"), { faint: [], cannot: [] }, "a guide drawn after the line, away from it");
  const first = drawn(false, "40");
  same(first.cannot, [], "the guide drawn first");
  same(first.faint.length, 1, `the guide drawn first, under the line: ${first.faint.join(" | ")}`);
  ok(first.faint[0]!.includes("(#333333 on #333333)"), first.faint[0]!);
}));

// Nothing painted in a picture goes unmeasured

test("measure: a mark outside a picture cannot be measured", staged(() => {
  const h = host();
  put(h, "div", { "background-color": "#555555", "inline-size": "20px", "block-size": "40px" }).dataset.mark = "bar";
  same(found(h, "cannot"), ["cannot measure: a mark outside a picture at div"], "a bar drawn as a box of the page");
  unstage();
  const { h: drawn, svg } = picture("#ffffff");
  draw(svg, "rect", { x: "0", y: "0", width: "20", height: "40", fill: "#555555", "data-mark": "bar" });
  same(contrastFindings(drawn).findings, [], "the same bar drawn in a picture");
}));

test("measure: every shape a picture paints is a mark or a guide, else it cannot be measured", staged(() => {
  const neither = (tag: string) => `cannot measure: a shape in a picture that is neither a mark nor a guide at ${tag}`;
  const cannotOf = (tag: string, attributes: Record<string, string>) => {
    const { h, svg } = picture("#ffffff");
    draw(svg, tag, attributes);
    const got = found(h, "cannot");
    unstage();
    return got;
  };
  const shapes: [string, Record<string, string>][] = [
    ["path", { d: "M10 10 L190 90", stroke: "#000000" }],
    ["line", { x1: "10", y1: "10", x2: "190", y2: "90", stroke: "#000000" }],
    ["polyline", { points: "10,10 100,90 190,10", fill: "none", stroke: "#000000" }],
    ["polygon", { points: "10,10 100,90 190,10" }],
    ["rect", { x: "10", y: "10", width: "50", height: "50", fill: "#f4f4f4" }],
    ["circle", { cx: "50", cy: "50", r: "20" }],
    ["ellipse", { cx: "50", cy: "50", rx: "30", ry: "20" }],
  ];
  for (const [tag, attributes] of shapes) {
    same(cannotOf(tag, attributes), [neither(tag)], `a ${tag} that paints, neither a mark nor a guide`);
    same(cannotOf(tag, { ...attributes, "data-guide": "" }), [], `the ${tag} as a guide`);
  }
  same(cannotOf("rect", { x: "10", y: "10", width: "50", height: "50", fill: "none", stroke: "none" }), [], "a rect that paints nothing");
  same(cannotOf("rect", { x: "10", y: "10", width: "50", height: "50", fill: "none", stroke: "#000000", "stroke-width": "0" }), [], "a rect with no fill and a stroke of no width");
  // A use paints what it refers to, which is not read; a shape in defs paints only through a use.
  const { h, svg } = picture("#ffffff");
  draw(draw(svg, "defs"), "circle", { id: "measure-dot", r: "4" });
  draw(svg, "use", { href: "#measure-dot", x: "50", y: "50" });
  same(found(h, "cannot"), [unread("use")], "a use, and the circle in defs it refers to");
}));

test("measure: a shape with a marker cannot be measured; an arrowhead drawn as a marked shape is", staged(() => {
  const { h, svg } = picture("#ffffff");
  const marker = draw(draw(svg, "defs"), "marker", { id: "measure-arrow", markerWidth: "6", markerHeight: "6", refX: "3", refY: "3", orient: "auto" });
  draw(marker, "path", { d: "M0,0 L6,3 L0,6 z", fill: "#000000" });
  draw(svg, "line", { x1: "10", y1: "50", x2: "180", y2: "50", stroke: "#000000", "stroke-width": "2", "marker-end": "url(#measure-arrow)", "data-mark": "edge" });
  const cannot = found(h, "cannot");
  same(cannot.length, 1, `findings: ${cannot.join(" | ")}`);
  ok(cannot[0]!.startsWith('cannot measure: the marker-end "url(') && cannot[0]!.endsWith(" at line"), cannot[0]!);
  unstage();
  const { h: own, svg: drawn } = picture("#ffffff");
  draw(drawn, "line", { x1: "10", y1: "50", x2: "180", y2: "50", stroke: "#000000", "stroke-width": "2", "data-mark": "edge" });
  draw(drawn, "path", { d: "M180,44 L192,50 L180,56 z", fill: "#000000", "data-mark": "edge" });
  same(contrastFindings(own).findings, [], "an arrowhead drawn as a marked shape of its own");
}));

test("measure: a foreignObject, an image and a use in a picture cannot be measured, marked or not", staged(() => {
  const cannotOf = (build: (svg: SVGElement) => void) => {
    const { h, svg } = picture("#ffffff");
    build(svg);
    const got = { cannot: found(h, "cannot"), faint: found(h, "faint") };
    unstage();
    return got;
  };
  // A faint mark drawn as a box of the page inside a foreignObject, and an unmarked one.
  for (const marked of [true, false]) {
    const got = cannotOf((svg) => {
      const box = document.createElement("div");
      box.style.cssText = "inline-size: 20px; block-size: 40px; background-color: #eeeeee";
      if (marked) box.dataset.mark = "bar";
      draw(svg, "foreignObject", { x: "0", y: "0", width: "200", height: "100" }).append(box);
    });
    const markOn = "cannot measure: the div carries data-mark, but only a path, line, polyline, polygon, rect, circle or ellipse is read as a mark at div";
    same(got, { cannot: marked ? [markOn, unread("foreignObject")] : [unread("foreignObject")], faint: [] }, `a ${marked ? "marked" : "plain"} box in a foreignObject`);
  }
  same(cannotOf((svg) => draw(svg, "image", { x: "0", y: "0", width: "20", height: "20" })), { cannot: [unread("image")], faint: [] }, "an image");
  same(cannotOf((svg) => draw(svg, "image", { x: "0", y: "0", width: "20", height: "20", "data-mark": "photo" })), { cannot: [unread("image")], faint: [] }, "an image marked as a mark");
  // A use of a dark symbol under a light line would read as the use's own fill; a use marked as a mark as well.
  same(cannotOf((svg) => {
    draw(draw(svg, "defs"), "rect", { id: "measure-band", width: "200", height: "100", fill: "#222222" });
    draw(svg, "use", { href: "#measure-band", "data-guide": "" });
    draw(svg, "line", { x1: "0", y1: "50", x2: "200", y2: "50", stroke: "#dddddd", "stroke-width": "2", "data-mark": "line" });
  }).cannot, [unread("use")], "a use as a guide");
  same(cannotOf((svg) => {
    draw(draw(svg, "defs"), "circle", { id: "measure-node", r: "6", fill: "#eeeeee" });
    draw(svg, "use", { href: "#measure-node", x: "50", y: "50", "data-mark": "node" });
  }), { cannot: [unread("use")], faint: [] }, "a use as a mark");
}));

test("measure: data-mark and data-guide are read only on a path, line, polyline, polygon, rect, circle or ellipse", staged(() => {
  const on = (what: string, tag: string) => `cannot measure: the ${tag} carries data-${what}, but only a path, line, polyline, polygon, rect, circle or ellipse is read as a ${what} at ${tag}`;
  for (const [attribute, what] of [["data-mark", "mark"], ["data-guide", "guide"]] as const) {
    // A group marked around an unmarked shape: the group is not read, and the shape is neither.
    const { h, svg } = picture("#ffffff");
    draw(draw(svg, "g", { [attribute]: "" }), "rect", { x: "0", y: "0", width: "20", height: "40", fill: "#eeeeee" });
    same(found(h, "cannot"), [on(what, "g"), "cannot measure: a shape in a picture that is neither a mark nor a guide at rect"], `a ${attribute} on a g`);
    same(found(h, "faint"), [], `a ${attribute} on a g: no faint mark read`);
    unstage();
    const { h: whole, svg: marked } = picture("#ffffff");
    marked.setAttribute(attribute, "");
    same(found(whole, "cannot"), [on(what, "svg")], `a ${attribute} on the svg`);
    unstage();
  }
  const h = host();
  put(h, "div", { "inline-size": "20px", "block-size": "40px" }).dataset.guide = "";
  same(found(h, "cannot"), ["cannot measure: a guide outside a picture at div"], "a guide drawn as a box of the page");
}));

// A mark is judged by the part that identifies it

test("measure: a mark is judged by the stronger of its stroke and its fill, and a finding names it", staged(() => {
  // #00AA00 on white is 3.11; #AAAAAA 2.32; #CCCCCC 1.60; #DDDDDD 1.35.
  const slice = (fill: string, stroke: string, width = "1") => {
    const { h, svg } = picture("#ffffff");
    draw(svg, "path", { d: "M100,50 L100,0 A50,50 0 0 1 150,50 Z", fill, stroke, "stroke-width": width, "data-mark": "slice" });
    const got = found(h, "faint");
    unstage();
    return got;
  };
  same(slice("#00aa00", "#ffffff"), [], "a slice that holds by its fill, parted from the next by a pixel of the surface's white");
  same(slice("#ffffff", "#00aa00", "2"), [], "a slice that holds by its stroke, filled with the surface's white");
  const byStroke = slice("#cccccc", "#aaaaaa", "2");
  same(byStroke.length, 1, `stroke and fill both under 3: ${byStroke.join(" | ")}`);
  ok(byStroke[0]!.startsWith('mark "slice" 2.32, needs 3 (#AAAAAA on #FFFFFF) by its stroke'), byStroke[0]!);
  const byFill = slice("#aaaaaa", "#dddddd");
  same(byFill.length, 1, `stroke and fill both under 3: ${byFill.join(" | ")}`);
  ok(byFill[0]!.startsWith('mark "slice" 2.32, needs 3 (#AAAAAA on #FFFFFF) by its fill'), byFill[0]!);
  // A line and a path drawn straight have no fill to hold by, whatever their computed fill.
  const { h, svg } = picture("#ffffff");
  draw(svg, "path", { d: "M0 80 L200 20", stroke: "#969696", "stroke-width": "2", "data-mark": "line" });
  draw(svg, "line", { x1: "0", y1: "50", x2: "200", y2: "50", stroke: "#969696", "stroke-width": "2", "data-mark": "line" });
  same(found(h, "faint").length, 2, "a straight path and a line in #969696, each with the default black fill");
}));

test("measure: a fill too thin for the first points is still read: a faint ring 3 pixels wide, marked and unmarked", staged(() => {
  // #EEEEEE is 1.16 on white.
  const { h, svg } = picture("#ffffff");
  draw(svg, "path", { d: ring(50, 47), fill: "#eeeeee", "data-mark": "ring" });
  const faint = found(h, "faint");
  same(faint.length, 1, `a faint ring, marked: ${faint.join(" | ")}`);
  ok(faint[0]!.startsWith('mark "ring" 1.16, needs 3 (#EEEEEE on #FFFFFF) by its fill'), faint[0]!);
  same(found(h, "cannot"), [], "a faint ring, marked: nothing that cannot be read");
  unstage();
  const { h: plain, svg: drawn } = picture("#ffffff");
  draw(drawn, "path", { d: ring(50, 47), fill: "#eeeeee" });
  same(found(plain, "cannot"), ["cannot measure: a shape in a picture that is neither a mark nor a guide at path"], "a faint ring, unmarked");
}));

test("measure: a mark whose fill has no area to be found is judged by its stroke, else it cannot be measured", staged(() => {
  const { h, svg } = picture("#ffffff");
  draw(svg, "path", { d: "M0 80 L200 20", fill: "#000000", "data-mark": "line" });
  same(found(h, "cannot"), ["cannot measure: no point inside the mark's fill is found, and it has no stroke to judge it by at path"], "a straight path with a fill and no stroke");
  same(found(h, "faint"), [], "a straight path with a fill and no stroke: not judged");
  unstage();
  const { h: stroked, svg: drawn } = picture("#ffffff");
  draw(drawn, "path", { d: "M0 80 L200 20", fill: "#000000", stroke: "#969696", "stroke-width": "2", "data-mark": "line" });
  same(found(stroked, "cannot"), [], "the straight path with a stroke");
  same(found(stroked, "faint").length, 1, "the straight path judged by its stroke of #969696");
}));

test("measure: a stroke under a pixel wide on screen is not the part a mark holds by", staged(() => {
  // The slice's fill, #EEEEEE, is 1.16 on white; its black stroke would hold.
  // k is how many times the picture is drawn at its viewBox's size; the slice is the same on screen.
  const slice = (width: string, k = 1) => {
    const { h, svg } = picture("#ffffff");
    svg.setAttribute("viewBox", `0 0 ${200 / k} ${100 / k}`);
    const d = `M${100 / k},${50 / k} L${100 / k},0 A${50 / k},${50 / k} 0 0 1 ${150 / k},${50 / k} Z`;
    draw(svg, "path", { d, fill: "#eeeeee", stroke: "#000000", "stroke-width": width, "data-mark": "slice" });
    const got = found(h, "faint");
    unstage();
    return got;
  };
  const hair = slice("0.25");
  same(hair.length, 1, `a faint slice with a hairline stroke: ${hair.join(" | ")}`);
  ok(hair[0]!.startsWith('mark "slice" 1.16, needs 3 (#EEEEEE on #FFFFFF) by its fill'), hair[0]!);
  same(slice("1"), [], "a stroke of a pixel");
  // On screen: 0.5 in a picture drawn at twice its viewBox is a pixel; 2 at a quarter is half a pixel.
  same(slice("0.5", 2), [], "a stroke of 0.5 drawn at twice its size");
  same(slice("2", 0.25).length, 1, "a stroke of 2 drawn at a quarter of its size");
  // A mark drawn only by a stroke under a pixel is not seen.
  const { h, svg } = picture("#ffffff");
  draw(svg, "line", { x1: "0", y1: "50", x2: "200", y2: "50", stroke: "#000000", "stroke-width": "0.5", "data-mark": "line" });
  same(found(h, "faint"), ['mark "line" is not seen: its stroke is 0.50 pixels wide on screen, needs 1, and it has no fill at line'], "a black line half a pixel wide");
}));

// More cases of what a mark is judged against

test("measure: text in a foreignObject is text inside a picture, and is not read as text", staged(() => {
  const { h, svg } = picture("#ffffff");
  const words = document.createElement("p");
  words.textContent = "Held in a foreign object";
  draw(svg, "foreignObject", { x: "0", y: "0", width: "200", height: "50" }).append(words);
  same(found(h, "picture"), ['text inside a picture: "Held in a foreign object" at p'], "text in a foreignObject");
  same(readTexts(h).readings, [], "the text read");
  same(found(h, "cannot"), [unread("foreignObject")], "the foreignObject itself");
}));

test("measure: a mark in currentColor is measured in the colour it takes", staged(() => {
  for (const [colour, faint] of [["#969696", true], ["#949494", false]] as const) {
    const { h, svg } = picture("#ffffff");
    svg.style.setProperty("color", colour);
    draw(svg, "line", { x1: "0", y1: "50", x2: "200", y2: "50", stroke: "currentColor", "stroke-width": "2", "data-mark": "line" });
    const messages = found(h, "faint");
    same(messages.length, faint ? 1 : 0, `a line in currentColor ${colour}: ${messages.join(" | ")}`);
    if (faint) ok(messages[0]!.startsWith(`mark "line" 2.95, needs 3 (${colour} on #FFFFFF)`), messages[0]!);
    same(found(h, "cannot"), [], `a line in currentColor ${colour}: nothing that cannot be read`);
    unstage();
  }
}));

test("measure: a mark on the svg's own background is judged against it", staged(() => {
  const on = (line: string) => {
    const { h, svg } = picture("#ffffff");
    svg.style.setProperty("background-color", "#222222");
    draw(svg, "line", { x1: "0", y1: "50", x2: "200", y2: "50", stroke: line, "stroke-width": "2", "data-mark": "line" });
    const got = found(h, "faint");
    unstage();
    return got;
  };
  same(on("#dddddd"), [], "a light line on the svg's dark background");
  const dark = on("#333333");
  same(dark.length, 1, `a dark line on the svg's dark background: ${dark.join(" | ")}`);
  ok(dark[0]!.includes("(#333333 on #222222)"), dark[0]!);
}));

test("measure: a translucent layer of the page under the svg is blended into what a mark is judged against", staged(() => {
  // Black at half over white is #808080: #999999 on it is 1.38, black on it 5.32.
  const on = (line: string) => {
    const { h, svg } = picture("rgba(0, 0, 0, 0.5)");
    draw(svg, "line", { x1: "0", y1: "50", x2: "200", y2: "50", stroke: line, "stroke-width": "2", "data-mark": "line" });
    const got = found(h, "faint");
    unstage();
    return got;
  };
  const pale = on("#999999");
  same(pale.length, 1, `a pale line on the blend: ${pale.join(" | ")}`);
  ok(pale[0]!.includes("(#999999 on #808080)"), pale[0]!);
  same(on("#000000"), [], "a black line on the blend");
}));

test("measure: a drawing with no picture gives the findings it gave before", staged(() => {
  const h = host();
  put(h, "p", { color: "#999999" }, "Faint words");
  put(h, "input", { border: "1px solid #dddddd", "background-color": "#ffffff", height: "44px" });
  same(contrastFindings(h).findings.map((f) => f.kind), ["contrast", "edge"], "a faint text and a faint field");
  unstage();
  const view = viewOf("sign-in", 0, "quiet", "marked");
  const { host: real } = drawAt(view, stateAt("start"), 1280, { mode: "light" });
  ok(!real.querySelector("svg"), "the sign-in screen draws a picture");
  same(contrastFindings(real).findings, [], "the sign-in screen in quiet");
}));

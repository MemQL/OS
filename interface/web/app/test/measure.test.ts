// The measuring functions of make test-looks, on small drawings made by hand
// with known colours and sizes, and on a real screen made to fail.
import { test, ok, same } from "./harness";
import { drawAt, itemsOf, stage, stateAt, supplied, unstage, viewOf } from "./fixtures";
import { contrastFindings, fitFindings, readTexts, type Finding } from "./measure";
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
function host(width = 600): HTMLElement {
  const h = stage(width);
  h.style.setProperty("background-color", "#ffffff");
  h.style.setProperty("color", "#000000");
  h.style.setProperty("font", "16px/1.5 sans-serif");
  return h;
}

/** The reading of the text, which must have been read once. */
function reading(h: HTMLElement, text: string) {
  const found = readTexts(h).readings.filter((r) => r.text === text);
  same(found.length, 1, `readings of "${text}"`);
  return found[0]!;
}

/** The findings of the kind. */
function ofKind(findings: Finding[], kind: Finding["kind"]): Finding[] {
  return findings.filter((f) => f.kind === kind);
}

/** Runs the test body and takes its stage down after it. */
function staged(body: () => void): () => void {
  return () => {
    try {
      body();
    } finally {
      unstage();
    }
  };
}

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
    same(ofKind(contrastFindings(h).findings, "contrast").length, want < 4.5 ? 1 : 0, `${fg} on ${bg}: findings`);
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

test("measure: the stop of a gradient that gives the lowest contrast is taken", staged(() => {
  const h = host();
  const band = put(h, "div", { "background-image": "linear-gradient(#ffffff, #999999)" });
  put(band, "p", { color: "#555555" }, "On a gradient");
  const r = reading(h, "On a gradient");
  same(r.bg, "#999999", "the worst stop");
  same(r.ratio.toFixed(2), "2.62", "the ratio");
}));

test("measure: the opacity of an ancestor is applied to the text", staged(() => {
  const h = host();
  const faded = put(h, "div", { opacity: "0.5" });
  put(faded, "p", { color: "#000000" }, "Faded");
  const r = reading(h, "Faded");
  same(r.fg, "#808080", "the text's colour");
  same(r.ratio.toFixed(2), "3.98", "the ratio");
  same(ofKind(contrastFindings(h).findings, "contrast").length, 1, "findings");
}));

test("measure: large text and bold text need 3", staged(() => {
  // #949494 on white is 3.03.
  const cases: [string, string, number][] = [
    ["24px", "400", 3],
    ["18.66px", "700", 3],
    ["23px", "400", 4.5],
    ["18px", "700", 4.5],
  ];
  for (const [size, weight, need] of cases) {
    const h = host();
    put(h, "p", { color: "#949494", "font-size": size, "font-weight": weight }, "Big words");
    const r = reading(h, "Big words");
    same(r.need, need, `${size} at ${weight}`);
    same(ofKind(contrastFindings(h).findings, "contrast").length, need === 3 ? 0 : 1, `${size} at ${weight}: findings`);
  }
}));

test("measure: text in a disabled control is exempt, and in one that is not is measured", staged(() => {
  const h = host();
  const pale = { color: "#cccccc", "background-color": "#ffffff", border: "2px solid #000000" };
  put(h, "button", pale, "Off").disabled = true;
  put(h, "button", pale, "Held").setAttribute("aria-disabled", "true");
  const inner = put(h, "button", pale);
  inner.setAttribute("aria-disabled", "true");
  put(inner, "span", {}, "Held inside");
  const findings = ofKind(contrastFindings(h).findings, "contrast");
  same(findings.length, 0, `findings in disabled controls: ${findings.map((f) => f.message).join("; ")}`);
  put(h, "button", pale, "On");
  same(ofKind(contrastFindings(h).findings, "contrast").length, 1, "findings with a control that is on");
}));

test("measure: the words in a field and its placeholder are read against the field", staged(() => {
  const h = host();
  const typed = put(h, "input", { color: "#777777", "background-color": "#ffffff" });
  typed.value = "Typed words";
  const empty = put(h, "input", { color: "#000000", "background-color": "#0000ff" });
  empty.placeholder = "Shown when empty";
  const r = reading(h, "Typed words");
  same(r.ratio.toFixed(2), "4.48", "the typed words");
  const p = reading(h, "placeholder Shown when empty");
  same(p.bg, "#0000FF", "the placeholder's background");
}));

test("measure: an element with a picture behind its text is not measured, and said once", staged(() => {
  const h = host();
  const pictured = put(h, "div", { "background-image": 'url("data:image/gif;base64,R0lGODlhAQABAAAAACw=")' });
  put(pictured, "p", { color: "#ffffff" }, "On a picture");
  put(pictured, "p", { color: "#ffffff" }, "Also on it");
  const { readings, notMeasured } = readTexts(h);
  same(readings.length, 0, "readings");
  same(notMeasured.length, 1, `not measured: ${notMeasured.join("; ")}`);
}));

test("measure: a field's edges against what is behind it", staged(() => {
  const field = (styles: Record<string, string>) => {
    const h = host();
    put(h, "input", { "background-color": "#ffffff", border: "none", "block-size": "44px", ...styles });
    return ofKind(contrastFindings(h).findings, "edge").length;
  };
  same(field({ border: "1px solid #eeeeee" }), 1, "a hairline all round");
  same(field({ border: "1px solid #eeeeee", "border-bottom": "1px solid #767676" }), 0, "a strong bottom edge");
  same(field({ "background-color": "#f5f5f5" }), 1, "a fill that barely differs");
  same(field({ "background-color": "#767676" }), 0, "a fill that differs by 3 or more");
  same(field({ "box-shadow": "inset 0 -1px 0 #767676" }), 0, "an inset shadow of one pixel");
  same(field({ "box-shadow": "0 0 4px #000000" }), 1, "a blurred shadow");
  same(field({ outline: "1px solid #767676" }), 0, "an outline");
}));

test("measure: a radio button and a button with no fill are found by their edge; a quiet button by its words", staged(() => {
  const h = host();
  put(h, "input", { appearance: "none", border: "1px solid #eeeeee", "inline-size": "20px", "block-size": "20px" }).type = "radio";
  put(h, "button", { "background-color": "transparent", border: "1px solid #eeeeee" }, "Edge too pale");
  const quiet = put(h, "button", { "background-color": "transparent", border: "none" }, "A quiet action");
  quiet.dataset.weight = "quiet";
  same(ofKind(contrastFindings(h).findings, "edge").length, 2, "edge findings");
}));

test("measure: a too-wide child scrolls the host sideways", staged(() => {
  const h = host(300);
  put(h, "div", { "inline-size": "400px" }, "Wide");
  same(ofKind(fitFindings(h), "sideways").length, 1, "sideways findings");
  const fits = host(300);
  put(fits, "div", { "inline-size": "300px" }, "Fits");
  same(fitFindings(fits).length, 0, "findings for a child that fits");
}));

test("measure: a clipped label is found, and an ellipsis is allowed", staged(() => {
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

test("measure: a 40 pixel button is found, and a 44 pixel one is not", staged(() => {
  const h = host();
  put(h, "button", { "inline-size": "40px", "block-size": "40px", "font-size": "16px" }, "A");
  same(ofKind(fitFindings(h), "target").length, 1, "target findings at 40");
  const big = host();
  put(big, "button", { "inline-size": "44px", "block-size": "44px", "font-size": "16px" }, "A");
  same(ofKind(fitFindings(big), "target").length, 0, "target findings at 44");
}));

test("measure: text of 11 pixels is found, and of 12 is not", staged(() => {
  const h = host();
  put(h, "p", { "font-size": "11px" }, "Small print");
  same(ofKind(fitFindings(h), "small").length, 1, "small findings at 11");
  const twelve = host();
  put(twelve, "p", { "font-size": "12px" }, "Small print");
  same(ofKind(fitFindings(twelve), "small").length, 0, "small findings at 12");
}));

test("measure: a real screen with a palette whose text is nearly its background fails", staged(() => {
  const view = viewOf("sign-in", 0, "quiet", "neutral");
  const pale: Palette = { ...view.colours.light, text: "#F2F2F2", textQuiet: "#F2F2F2", background: "#FFFFFF", surface: "#FFFFFF" };
  const bad = { ...view, colours: { ...view.colours, light: pale } };
  const good = drawAt(view, stateAt("start"), 1280, { mode: "light" }).host;
  same(contrastFindings(good).findings.map((f) => f.message), [], "findings with the real palette");
  const { host: h } = drawAt(bad, stateAt("start"), 1280, { mode: "light" });
  const found = ofKind(contrastFindings(h).findings, "contrast");
  ok(found.some((f) => f.message.includes(`"${view.contents.steps[0]!.title}"`)), `no finding for the title in ${found.map((f) => f.message).join("; ")}`);
}));

test("measure: text in an item's inert preview is measured as part of the screen", staged(() => {
  const signIn = viewOf("sign-in", 0, "quiet", "neutral");
  const pale = { ...signIn.colours.light, text: "#F2F2F2", background: "#FFFFFF", surface: "#FFFFFF" };
  const preview = { ...signIn, colours: { ...signIn.colours, light: pale } };
  const screens = viewOf("os/screens", 0, "quiet", "neutral");
  const step = screens.contents.steps.find((s) => s.collection)!;
  const items = itemsOf(step.collection!, 1).map((i) => ({ ...i, preview: { view: preview, state: stateAt("start"), mode: "light" as const } }));
  const { host: h } = drawAt(screens, { ...stateAt(step.id), ...supplied(screens, step.id), items }, 1280, { mode: "light" });
  const found = ofKind(contrastFindings(h).findings, "contrast").filter((f) => f.message.endsWith("in an item's preview"));
  ok(found.some((f) => f.message.includes(`"${signIn.contents.steps[0]!.title}"`)), `no finding for the preview's title in ${found.map((f) => f.message).join("; ")}`);
}));

test("measure: a real screen at 200 pixels with a long unbreakable label in a clipping box fails", staged(() => {
  const view = viewOf("sign-in", 0, "quiet", "neutral");
  const { host: h } = drawAt(view, stateAt("start"), 200, { mode: "light" });
  const title = h.querySelector<HTMLElement>('[data-role="title"]')!;
  title.textContent = "Averyveryverylongunbreakablelabelthatcannotwrap";
  for (const [name, value] of [["overflow", "hidden"], ["overflow-wrap", "normal"], ["word-break", "normal"], ["white-space", "nowrap"]]) {
    title.style.setProperty(name!, value!);
  }
  const clipped = ofKind(fitFindings(h), "clipped");
  ok(clipped.some((f) => f.message.includes("Averyvery")), `no clipped finding for the title in ${fitFindings(h).map((f) => f.message).join("; ")}`);
}));

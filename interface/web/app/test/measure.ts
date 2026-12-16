// Measures a drawing as a browser paints it:
// - the contrast of every piece of text against what is really painted
//   behind it (measure.paint.ts), at 4.5, or 3 for large text;
// - each control a person finds by its shape: its bottom edge, all four of
//   its sides, or its fill holds 3 against what is behind it; a quiet action
//   carries a mark that is not colour;
// - each control's focus ring, at 3;
// - in dark, no large area that glares;
// - whether the drawing fits its host;
// - in a picture (an svg): each mark, by the stronger of its stroke and its
//   fill, at 3 against what is painted under it (what is under the svg, and
//   the guides the svg paints under the mark); every shape that paints is a
//   mark or a guide; no mark outside a picture; and no text at all.
// A colour or a case it cannot read fails the drawing ("cannot measure");
// what it does not measure is said ("not measured").
import { faded, hex, luminance, type RGBA } from "./measure.colour";
import { CannotMeasure, EDGE_STYLES, Painter, Picture, hitTestable, pagePoint, samplePoints, ways, weakest, type Builder, type Point, type Way } from "./measure.paint";

/** A piece of text and how it reads against what is behind it. */
export interface TextReading {
  /** The words, cut to 40 characters; a placeholder's are marked so. */
  text: string;
  /** The contrast against the worst of what may be behind it. */
  ratio: number;
  /** The floor: 4.5, or 3 for large text. */
  need: number;
  /** The text's colour as painted, and what is behind it, as #RRGGBB. */
  fg: string;
  bg: string;
  /** Where the text is in the drawing. */
  at: string;
}

/** A problem found in a drawing. */
export interface Finding {
  kind: "contrast" | "edge" | "mark" | "brand" | "focus" | "glare" | "cannot" | "sideways" | "clipped" | "spill" | "target" | "small" | "faint" | "picture";
  /** What is wrong and where, in words a person can act on. */
  message: string;
  /**
   * For glare, the cause apart from its numbers, so a run counts each cause
   * once: the element, and the share of the screen it covers, its colour and
   * its luminance in this drawing.
   */
  glare?: { at: string; share: number; colour: string; luminance: number };
}

/** The floors. */
const TEXT = 4.5;
const LARGE_TEXT = 3;
const EDGE = 3;
/** The floor of a mark a picture draws: a line, a bar, a slice, a dot, an edge. */
const MARK = 3;
const TARGET = 44;
const SMALLEST_TEXT = 12;
const GLARE_AREA = 0.05;
const GLARE_LUMINANCE = 0.2;

/** The ratio cut, never rounded up, to two decimals: 4.499 reads 4.49, not 4.50. */
function shown(ratio: number): string {
  return (Math.floor(ratio * 100) / 100).toFixed(2);
}

/** The words of a text, its spaces folded, cut to 40 characters. */
function words(text: string): string {
  const s = text.replace(/\s+/g, " ").trim();
  return s.length > 40 ? `${s.slice(0, 39)}…` : s;
}

/** Whether the element is inside the host, and not the host itself. */
function within(e: Element | null, host: Element): e is Element {
  return e !== null && e !== host && host.contains(e);
}

/**
 * Where the element is, as a selector a person can find it by: the role it is
 * in, the nearest element of the plain way's own around it, and the element,
 * with its weight when it is an action; and whether it is in an item's
 * preview.
 */
export function describe(el: Element, host: Element): string {
  const one = (e: Element) => {
    let s = e.tagName.toLowerCase();
    for (const c of e.classList) s += `.${c}`;
    for (const a of ["data-role", "data-region", "data-weight"]) {
      const v = e.getAttribute(a);
      if (v) s += `[${a}="${v}"]`;
    }
    return s;
  };
  if (el === host) return "the host";
  const parts = [one(el)];
  const classed = el.parentElement?.closest('[class*="mi-"]:not(.mi)') ?? null;
  const role = el.parentElement?.closest("[data-role], [data-region]") ?? null;
  if (within(classed, host) && (!role || role.contains(classed))) parts.unshift(one(classed));
  if (within(role, host)) parts.unshift(one(role).replace(/^[a-z0-9]+/, ""));
  const preview = el.closest(".mi-preview");
  return parts.join(" ") + (within(preview, host) ? " in an item's preview" : "");
}

/** Whether the element is in an item's preview inside the host, or is one. */
function inPreview(el: Element, host: Element): boolean {
  return within(el.closest(".mi-preview"), host);
}

/** Whether a person can see the element: displayed, not hidden, not wholly transparent, larger than a pixel. */
function seen(el: Element): boolean {
  if (!el.checkVisibility({ visibilityProperty: true, opacityProperty: true })) return false;
  const r = el.getBoundingClientRect();
  return r.width > 1 && r.height > 1;
}

/** Whether the element is, or is in, a control that is disabled. */
function disabled(el: Element): boolean {
  return el.closest(':disabled, [aria-disabled="true"]') !== null;
}

/**
 * How much the element is drawn larger or smaller than laid out: 0.5 for
 * scale(0.5). Its box's width as drawn (its client rect) over its width as
 * laid out (its used width, with padding and border unless the box is sized
 * by its border), both unrounded: offsetWidth is rounded to a whole pixel,
 * and a box 64.625 pixels wide, drawn as laid out, would read a scale of
 * 0.994. Words inline have no width of their own, and no transform reaches
 * them: they are drawn at the scale of the box they are in.
 */
function drawnScale(el: Element): number {
  for (let x: Element | null = el; x instanceof HTMLElement; x = x.parentElement) {
    const s = getComputedStyle(x);
    const width = parseFloat(s.width);
    if (Number.isNaN(width)) continue;
    const edges = ["paddingLeft", "paddingRight", "borderLeftWidth", "borderRightWidth"] as const;
    const laid = s.boxSizing === "border-box" ? width : edges.reduce((sum, edge) => sum + (parseFloat(s[edge]) || 0), width);
    return laid > 0 ? x.getBoundingClientRect().width / laid : 1;
  }
  return 1;
}

/** The size text is drawn at, in pixels, with every transform applied. */
function drawnSize(el: Element, s: CSSStyleDeclaration): number {
  return parseFloat(s.fontSize) * drawnScale(el);
}

/** The floor for text of the size and weight: 3 at 24 pixels, or 18.66 and bold; else 4.5. */
function floorFor(size: number, s: CSSStyleDeclaration): number {
  return size >= 24 || (size >= 18.66 && parseInt(s.fontWeight, 10) >= 700) ? LARGE_TEXT : TEXT;
}

/** The text nodes of the host that hold words, each with its element. */
function texts(host: HTMLElement): { node: Text; el: Element }[] {
  const out: { node: Text; el: Element }[] = [];
  const walker = document.createTreeWalker(host, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    const el = n.parentElement;
    if (el && n.nodeValue && n.nodeValue.trim() && !(el instanceof HTMLOptionElement) && !(el instanceof HTMLScriptElement)) {
      out.push({ node: n as Text, el });
    }
  }
  return out;
}

/** The boxes a run of text is drawn in, at most the first and the last, in the page's coordinates. */
function textRects(node: Text): DOMRect[] {
  const range = document.createRange();
  range.selectNodeContents(node);
  const rects = [...range.getClientRects()].filter((r) => r.width > 0.5 && r.height > 0.5);
  return rects.length <= 2 ? rects : [rects[0]!, rects[rects.length - 1]!];
}

/**
 * What is painted at the point under the element, it included: the elements
 * of the stack from it down, bottom first. When the element is not in the
 * stack (its text runs out of its box), from its nearest ancestor that is.
 * null when nothing of it is there.
 */
function under(p: Painter, el: Element, at: Point): Builder | null {
  const stack = p.stackAt(at);
  let i = stack.indexOf(el);
  if (i < 0) i = stack.findIndex((s) => s.contains(el));
  if (i < 0) return null;
  const b = p.builder();
  for (const e of stack.slice(i).reverse()) b.paint(e, at);
  return b;
}

/** What is painted at the point behind the element: the stack below it, it and what is in it left out. */
function behind(p: Painter, el: Element, at: Point): Builder | null {
  const stack = p.stackAt(at);
  const i = stack.indexOf(el);
  const from = i >= 0 ? i + 1 : stack.findIndex((s) => s !== el && s.contains(el));
  if (from < 0) return null;
  const b = p.builder();
  for (const e of stack.slice(from).reverse()) b.paint(e, at);
  return b;
}

/** The words a piece of text reads, with its colour, its element and the points to read it at. */
interface Piece {
  text: string;
  el: Element;
  colour: string;
  /** The style its size and weight come from. */
  s: CSSStyleDeclaration;
  points: Point[];
  /** Where it is, when not where its element is. */
  at?: string;
}

/** Every piece of text a person can see in the host: text, the words in text boxes and selects, placeholders and symbols in ::before and ::after. */
function pieces(host: HTMLElement, p: Painter): Piece[] {
  const out: Piece[] = [];
  for (const { node, el } of texts(host)) {
    // Text inside a picture is not read: it is a finding of its own (pictureFindings).
    if (disabled(el) || !seen(el) || el.closest("svg")) continue;
    const s = p.style(el);
    const fill = s.getPropertyValue("-webkit-text-fill-color");
    const points = textRects(node).flatMap(samplePoints);
    if (points.length) out.push({ text: words(node.nodeValue ?? ""), el, colour: fill || s.color, s, points });
  }
  const boxes = 'input:not([type="radio"], [type="checkbox"], [type="hidden"], [type="button"], [type="submit"]), textarea, select';
  for (const field of host.querySelectorAll<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>(boxes)) {
    if (disabled(field) || !seen(field)) continue;
    const r = field.getBoundingClientRect();
    const points = [pagePoint(r, 0.5, 0.5), pagePoint(r, 0.1, 0.5, 4)];
    if (field instanceof HTMLSelectElement) {
      const chosen = field.selectedOptions[0]?.text ?? "";
      if (chosen.trim()) out.push({ text: words(chosen), el: field, colour: p.style(field).color, s: p.style(field), points });
    } else if (field.value.trim()) {
      out.push({ text: words(field.value), el: field, colour: p.style(field).color, s: p.style(field), points });
    } else if (field.placeholder.trim()) {
      const ps = p.style(field, "::placeholder");
      out.push({ text: `placeholder ${words(field.placeholder)}`, el: field, colour: ps.color, s: ps, points });
    }
  }
  for (const el of host.querySelectorAll("*")) {
    for (const which of ["::before", "::after"]) {
      const ps = p.style(el, which);
      const symbol = /^"(.*)"$/.exec(ps.content)?.[1];
      if (!symbol?.trim() || ps.display === "none" || disabled(el) || !seen(el)) continue;
      const r = el.getBoundingClientRect();
      out.push({ text: words(symbol), el, colour: ps.color, s: ps, points: [pagePoint(r, 0.5, 0.5)], at: `${describe(el, host)}${which}` });
    }
  }
  return out;
}

/** What reading the host's text gave: each reading, what was not measured, and what could not be. */
interface Read {
  readings: TextReading[];
  notMeasured: string[];
  cannot: Finding[];
}

/** Reads every piece of text with a painter of its own, so nothing read of an earlier state is kept. */
function read(host: HTMLElement): Read & { painter: Painter } {
  return hitTestable(host, () => {
    const p = new Painter(host, (e) => describe(e, host));
    const readings: TextReading[] = [];
    const cannot = new Map<string, Finding>();
    for (const piece of pieces(host, p)) {
      try {
        const fg = p.colour(piece.colour, "text colour", piece.el);
        let worst: { ratio: number; under: RGBA; over: RGBA } | null = null;
        for (const at of piece.points) {
          const b = under(p, piece.el, at);
          if (!b) continue;
          const split = b.enter(piece.el).length;
          const w = weakest(b.colour(fg).ops, split, piece.el);
          if (!worst || w.ratio < worst.ratio) worst = w;
        }
        if (!worst) continue;
        const size = drawnSize(piece.el, piece.s);
        readings.push({
          text: piece.text, ratio: worst.ratio, need: floorFor(size, piece.s),
          fg: hex(worst.over), bg: hex(worst.under), at: piece.at ?? describe(piece.el, host),
        });
      } catch (e) {
        if (e instanceof Picture) p.note(`picture ${describe(e.at, host)}`, `text in front of a picture at ${describe(e.at, host)}`);
        else if (e instanceof CannotMeasure) {
          const message = `${e.message} at ${describe(e.at, host)}`;
          cannot.set(message, { kind: "cannot", message });
        } else throw e;
      }
    }
    return { readings, notMeasured: [...p.notMeasured.values()], cannot: [...cannot.values()], painter: p };
  });
}

/**
 * Reads every piece of text a person can see in the host against what is
 * painted behind it: text, the words in each text box and select, each empty
 * box's placeholder, and symbols in ::before and ::after. Text in a control
 * that is disabled is left out; text in an inert preview is read.
 */
export function readTexts(host: HTMLElement): Read {
  const { readings, notMeasured, cannot } = read(host);
  return { readings, notMeasured, cannot };
}

/** What a person calls the control: its kind and its words. */
function controlName(el: Element): string {
  if (el instanceof HTMLInputElement && (el.type === "radio" || el.type === "checkbox")) {
    return `${el.type} "${words(el.closest("label")?.textContent ?? el.value)}"`;
  }
  if (el instanceof HTMLButtonElement) return `button "${words(el.textContent ?? "")}"`;
  if (el instanceof HTMLAnchorElement) return `link "${words(el.textContent ?? "")}"`;
  if (el instanceof HTMLSelectElement) return `select "${words(el.labels?.[0]?.textContent ?? el.selectedOptions[0]?.text ?? "")}"`;
  const field = el as HTMLInputElement;
  const label = field.labels?.[0]?.textContent ?? field.getAttribute("aria-label") ?? field.name;
  return `field "${words(label ?? "")}"`;
}

/** The controls of the host a person uses: not in a preview, not disabled, seen. */
function controls(host: HTMLElement): HTMLElement[] {
  return [...host.querySelectorAll<HTMLElement>('input:not([type="hidden"]), textarea, select, button, a[href]')]
    .filter((el) => !inPreview(el, host) && !disabled(el) && seen(el));
}

/** Whether a control is a quiet action: an action drawn as words, or a link. */
function quiet(el: Element): boolean {
  return el instanceof HTMLAnchorElement || (el instanceof HTMLButtonElement && el.dataset.weight === "quiet");
}

type Side = "top" | "right" | "bottom" | "left";
const SIDES: Side[] = ["top", "right", "bottom", "left"];

/** An edge of a control: its colour, whether it is painted on the control's fill, and the sides it draws. */
interface Edge {
  colour: RGBA;
  onFill: boolean;
  sides: Side[];
}

/** The edges of a control: border sides, its outline, and box-shadows with no blur of a pixel or more. */
function edgesOf(p: Painter, el: Element, s: CSSStyleDeclaration): Edge[] {
  const out: Edge[] = [];
  for (const side of SIDES) {
    const width = parseFloat(s.getPropertyValue(`border-${side}-width`));
    const style = s.getPropertyValue(`border-${side}-style`);
    if (!(width > 0) || !EDGE_STYLES.has(style)) continue;
    const c = p.colour(s.getPropertyValue(`border-${side}-color`), `border-${side}-color`, el);
    if (c[3] > 0) out.push({ colour: c, onFill: true, sides: [side] });
  }
  if (EDGE_STYLES.has(s.outlineStyle) && parseFloat(s.outlineWidth) > 0) {
    const c = p.colour(s.outlineColor, "outline-color", el);
    if (c[3] > 0) out.push({ colour: c, onFill: false, sides: SIDES });
  }
  for (const sh of p.shadows(s.boxShadow, el)) {
    if (sh.blur !== 0 || sh.colour[3] === 0) continue;
    const sides = new Set<Side>();
    if (sh.spread >= 1) SIDES.forEach((x) => sides.add(x));
    const sign = sh.inset ? -1 : 1;
    if (sign * sh.y >= 1) sides.add("bottom");
    if (sign * sh.y <= -1) sides.add("top");
    if (sign * sh.x >= 1) sides.add("right");
    if (sign * sh.x <= -1) sides.add("left");
    if (sides.size) out.push({ colour: sh.colour, onFill: sh.inset, sides: [...sides] });
  }
  return out;
}

/** How a control stands out from what is behind it: its fill, its bottom edge and the weakest of its four sides, with the colours of the weakest case. */
interface Standing {
  fill: number;
  bottom: number;
  four: number;
  bg: RGBA;
  fillColour: RGBA;
}

function standing(p: Painter, el: HTMLElement): Standing | null {
  const at = pagePoint(el.getBoundingClientRect(), 0.5, 0.5);
  const base = behind(p, el, at);
  if (!base) return null;
  const split = base.length;
  /** The weakest way the control's fill, when asked, and then the colour, stand out from what is behind it. */
  const top = (fill: boolean, colour?: RGBA) => {
    const b = base.clone().enter(el);
    if (fill) b.ops.push(...p.layers(el, at));
    if (colour) b.colour(colour);
    return weakest(b.ops, split, el);
  };
  const fill = top(true);
  const best: Record<Side, number> = { top: 0, right: 0, bottom: 0, left: 0 };
  for (const e of edgesOf(p, el, p.style(el))) {
    const w = top(e.onFill, e.colour);
    for (const side of e.sides) best[side] = Math.max(best[side], w.ratio);
  }
  return { fill: fill.ratio, bottom: best.bottom, four: Math.min(...SIDES.map((x) => best[x])), bg: fill.under, fillColour: fill.over };
}

/**
 * Each control a person finds by its shape: its bottom edge, or all four of
 * its sides, hold 3 against what is behind it, or its fill differs from what
 * is behind it by 3. A quiet action that does not is found by a mark that is
 * not colour: an underline a person can see.
 */
function shapeFindings(host: HTMLElement, p: Painter): Finding[] {
  const out: Finding[] = [];
  for (const el of controls(host)) {
    // Each control on its own: a picture or a colour not read behind one leaves the others judged.
    try {
      const finding = shapeFinding(host, p, el);
      if (finding) out.push(finding);
    } catch (e) {
      if (e instanceof Picture) p.note(`picture ${describe(e.at, host)}`, `a control in front of a picture at ${describe(e.at, host)}`);
      else if (e instanceof CannotMeasure) out.push({ kind: "cannot", message: `${e.message} at ${describe(e.at, host)}` });
      else throw e;
    }
  }
  return out;
}

/** The finding of one control, if it is not found by its shape. */
function shapeFinding(host: HTMLElement, p: Painter, el: HTMLElement): Finding | null {
  const st = standing(p, el);
  if (!st || st.fill >= EDGE || st.bottom >= EDGE || st.four >= EDGE) return null;
  const at = describe(el, host);
  const how = `bottom edge ${st.bottom ? shown(st.bottom) : "none"}, weakest side ${st.four ? shown(st.four) : "none"}, fill ${shown(st.fill)} (${hex(st.fillColour)} on ${hex(st.bg)})`;
  if (!quiet(el)) {
    return { kind: "edge", message: `${controlName(el)} is not found by its shape: ${how}; needs a bottom edge, all four sides or a fill of ${EDGE} at ${at}` };
  }
  const why = underlineFault(p, el);
  if (!why) return null;
  return { kind: "mark", message: `quiet action ${controlName(el)} has no mark but colour: ${why}, ${how}; needs an underline, a bottom edge or a box at ${at}` };
}

/**
 * Why a quiet action's underline is not seen, or null when it is: it has an
 * underline, its colour holds 3 against what is behind the action, and it is
 * close to its words (an offset from 0 to half an em, or auto).
 */
function underlineFault(p: Painter, el: HTMLElement): string | null {
  const s = p.style(el);
  if (!s.textDecorationLine.includes("underline")) return "no underline";
  const colour = p.colour(s.textDecorationColor, "text-decoration-color", el);
  if (colour[3] === 0) return "its underline is transparent";
  const at = pagePoint(el.getBoundingClientRect(), 0.5, 0.5);
  const b = behind(p, el, at);
  if (b) {
    const split = b.length;
    b.enter(el).ops.push(...p.layers(el, at));
    const w = weakest(b.colour(colour).ops, split, el);
    if (w.ratio < EDGE) return `its underline is too faint, ${shown(w.ratio)} (${hex(w.over)} on ${hex(w.under)}), needs ${EDGE}`;
  }
  const offset = s.textUnderlineOffset;
  if (offset && offset !== "auto") {
    const px = parseFloat(offset);
    const em = parseFloat(s.fontSize);
    if (!Number.isFinite(px)) throw new CannotMeasure(`cannot measure: the text-underline-offset "${offset}"`, el);
    if (px < 0 || px > em / 2 + 0.01) return `its underline is ${px < 0 ? "pushed into its words" : "pushed away from its words"} (an offset of ${offset}, needs 0 to half an em)`;
  }
  return null;
}

/** The shapes a picture draws with, the only ones a mark or a guide may be: each is read by its geometry. */
const SHAPES = new Set(["path", "line", "polyline", "polygon", "rect", "circle", "ellipse"]);
/** The shapes as a finding names them. */
const SHAPE_WORDS = "a path, line, polyline, polygon, rect, circle or ellipse";
/** The shapes a marker may be set on. */
const MARKABLE = new Set(["path", "line", "polyline", "polygon"]);
/** What a picture may not hold, in lower case, as what it paints is not read: a page, a picture, a copy of shapes. */
const UNREAD = new Set(["foreignobject", "image", "use"]);
/** What holds shapes that are painted only where they are used, never where they are. */
const TEMPLATES = new Set(["defs", "symbol", "clippath", "mask", "pattern", "marker"]);

/** Whether the element is a shape an svg paints where it is: one of SHAPES, not held in defs, a symbol, a clip path, a mask, a pattern or a marker. */
function isShape(e: Element): e is SVGGeometryElement {
  if (!(e instanceof SVGGeometryElement) || !SHAPES.has(e.localName)) return false;
  for (let x = e.parentElement; x; x = x.parentElement) {
    if (TEMPLATES.has(x.localName.toLowerCase())) return false;
  }
  return true;
}

/** Whether the element is drawn: not hidden, and not at an opacity of 0. */
function drawn(e: Element): boolean {
  return e.checkVisibility({ visibilityProperty: true, opacityProperty: true });
}

/** The outermost svg the element is in. */
function outermostSvg(e: Element): SVGSVGElement {
  let svg = e.closest("svg")!;
  for (let up = svg.parentElement?.closest("svg"); up; up = up.parentElement?.closest("svg")) svg = up;
  return svg;
}

/** How the shape's own units map to the viewport's pixels; CannotMeasure when it is not drawn. */
function screenMatrix(shape: SVGGeometryElement): DOMMatrix {
  const m = shape.getScreenCTM();
  if (!m) throw new CannotMeasure("cannot measure: where the shape is drawn on screen is not known", shape);
  return m;
}

/** The least and the most a matrix stretches a length, in any direction: its singular values. */
function stretch(m: DOMMatrix): { least: number; most: number } {
  const sum = m.a * m.a + m.b * m.b + m.c * m.c + m.d * m.d;
  const det = m.a * m.d - m.b * m.c;
  const root = Math.sqrt(Math.max(0, sum * sum - 4 * det * det));
  return { least: Math.sqrt((sum - root) / 2), most: Math.sqrt((sum + root) / 2) };
}

/**
 * How wide the shape's stroke is on screen, in CSS pixels, at its narrowest
 * and at its widest (a picture may be drawn at one scale across and another
 * down); 0 when it has none. A width that cannot be placed, a percentage,
 * throws CannotMeasure.
 */
function strokeOnScreen(shape: SVGGeometryElement, s: CSSStyleDeclaration): { least: number; most: number } {
  if (s.stroke === "none") return { least: 0, most: 0 };
  const width = s.strokeWidth.endsWith("%") ? NaN : parseFloat(s.strokeWidth);
  if (!Number.isFinite(width)) throw new CannotMeasure(`cannot measure: the stroke-width "${s.strokeWidth}"`, shape);
  if (width <= 0) return { least: 0, most: 0 };
  if (s.getPropertyValue("vector-effect") === "non-scaling-stroke") return { least: width, most: width };
  const { least, most } = stretch(screenMatrix(shape));
  return { least: width * least, most: width * most };
}

/**
 * Whether a shape's fill has an area to read: "none" on a line, or when its
 * box has no width or no height; "found" when a point of a grid over its box
 * lies inside it, 5 by 5, then, for a fill too thin for that, a point for
 * each pixel on screen (at most 64 a side); else "not found", which a fill
 * with no area, as a path drawn straight has, and one too thin for the grid
 * both give.
 */
function fillArea(shape: SVGGeometryElement): "found" | "not found" | "none" {
  if (shape.localName === "line") return "none";
  const box = shape.getBBox();
  if (!(box.width > 0 && box.height > 0)) return "none";
  const r = shape.getBoundingClientRect();
  const fine = (pixels: number) => Math.min(64, Math.max(5, Math.ceil(pixels)));
  for (const [across, down] of [[5, 5], [fine(r.width), fine(r.height)]] as const) {
    for (let i = 0; i < across; i++) {
      for (let j = 0; j < down; j++) {
        if (shape.isPointInFill(new DOMPoint(box.x + ((i + 0.5) / across) * box.width, box.y + ((j + 0.5) / down) * box.height))) return "found";
      }
    }
  }
  return "not found";
}

/** Whether a shape paints: a stroke that is not none with a width above 0, or a fill that is not none and may have an area. */
function paints(shape: SVGGeometryElement, s: CSSStyleDeclaration): boolean {
  return (s.stroke !== "none" && parseFloat(s.strokeWidth) > 0) || (s.fill !== "none" && fillArea(shape) !== "none");
}

/** An opacity as computed, 1 when it cannot be read. */
function opacityOf(value: string): number {
  const o = parseFloat(value);
  return Number.isFinite(o) ? o : 1;
}

/** The name a finding gives a mark: its data-mark in quotes after a space, or nothing. */
function markName(mark: Element): string {
  const name = mark.getAttribute("data-mark");
  return name ? ` "${name}"` : "";
}

/** Where the shape paints on screen: its box, reaching half its stroke's width further. */
function reachOf(p: Painter, shape: SVGGeometryElement): DOMRect {
  const r = shape.getBoundingClientRect();
  const pad = strokeOnScreen(shape, p.style(shape)).most / 2;
  return new DOMRect(r.left - pad, r.top - pad, r.width + 2 * pad, r.height + 2 * pad);
}

/** The rect two rects share, or null when they share no area. */
function overlap(a: DOMRect, b: DOMRect): DOMRect | null {
  const left = Math.max(a.left, b.left);
  const top = Math.max(a.top, b.top);
  const right = Math.min(a.right, b.right);
  const bottom = Math.min(a.bottom, b.bottom);
  return right > left && bottom > top ? new DOMRect(left, top, right - left, bottom - top) : null;
}

/** The five points of a rect, its corners and its middle, a pixel in, or half its size in where it is narrower than two. */
function pointsOf(r: DOMRect): Point[] {
  const inset = Math.min(1, r.width / 2, r.height / 2);
  return [[0, 0], [1, 0], [0, 1], [1, 1], [0.5, 0.5]].map(([fx, fy]) => pagePoint(r, fx!, fy!, inset));
}

/** Points along the shape's outline a pixel apart on screen (at most 2,000), those inside the frame, in page coordinates. */
function alongOutline(shape: SVGGeometryElement, frame: DOMRect): Point[] {
  const total = shape.getTotalLength();
  if (!(total > 0)) return [];
  const m = screenMatrix(shape);
  const n = Math.min(2000, Math.ceil(total * stretch(m).most));
  const out: Point[] = [];
  for (let i = 0; i <= n; i++) {
    const at = shape.getPointAtLength((total * i) / n).matrixTransform(m);
    if (at.x > frame.left && at.x < frame.right && at.y > frame.top && at.y < frame.bottom) out.push({ x: at.x + scrollX, y: at.y + scrollY });
  }
  return out;
}

/**
 * The findings of the pictures in the host. A picture holds no text: any
 * text inside an svg, a title too, is a finding, whatever its colour.
 *
 * A picture draws with the seven shapes read by their geometry: a path,
 * line, polyline, polygon, rect, circle or ellipse. A foreignObject, an image
 * or a use in it cannot be measured, as what they paint is not read. Every
 * shape a picture paints (by a stroke wider than 0, or by a fill, unless the
 * shape is a line or its box is flat) carries one of two attributes, or it
 * cannot be measured; and either attribute on anything but the seven shapes
 * cannot be measured:
 * - data-mark: a mark that shows data, a line, a bar, a slice, a dot, an
 *   edge, and the period before ("ref"). It holds 3, by the stronger of its
 *   stroke and its fill, against what is painted under it (markFinding).
 * - data-guide: what a picture draws for its own frame, gridlines, axes,
 *   ticks, bands and backgrounds. A guide is held to no floor, but it is
 *   painted under the marks that come after it, by its fill and its stroke.
 *   Guides come first: one drawn after a mark it lies over cannot be
 *   measured.
 * A mark or a guide outside an svg cannot be measured, nor can a shape with
 * a marker (its arrowhead is painted but not read: a kind draws an arrowhead
 * as a marked shape of its own). A colour that cannot be read fails loudly.
 */
function pictureFindings(host: HTMLElement, p: Painter): Finding[] {
  const out: Finding[] = texts(host).filter(({ el }) => el.closest("svg")).map(({ node, el }) => ({
    kind: "picture",
    message: `text inside a picture: "${words(node.nodeValue ?? "")}" at ${describe(el, host)}`,
  }));
  const cannot = (what: string, at: Element) => out.push({ kind: "cannot", message: `cannot measure: ${what} at ${describe(at, host)}` });
  // What cannot be read fails loudly, and leaves the rest judged.
  const each = (fn: () => void) => {
    try {
      fn();
    } catch (e) {
      if (e instanceof Picture) p.note(`picture ${describe(e.at, host)}`, `a mark in front of a picture at ${describe(e.at, host)}`);
      else if (e instanceof CannotMeasure) out.push({ kind: "cannot", message: `${e.message} at ${describe(e.at, host)}` });
      else throw e;
    }
  };
  for (const e of host.querySelectorAll("[data-mark], [data-guide]")) {
    const what = e.hasAttribute("data-mark") ? "mark" : "guide";
    if (!e.closest("svg")) cannot(`a ${what} outside a picture`, e);
    else if (!SHAPES.has(e.localName) && !UNREAD.has(e.localName.toLowerCase())) {
      cannot(`the ${e.localName} carries data-${what}, but only ${SHAPE_WORDS} is read as a ${what}`, e);
    }
  }
  for (const shape of host.querySelectorAll("svg *")) {
    if (UNREAD.has(shape.localName.toLowerCase())) {
      cannot(`the ${shape.localName} paints what is not read; a picture draws with ${SHAPE_WORDS}`, shape);
      continue;
    }
    if (!isShape(shape) || !drawn(shape)) continue;
    const s = p.style(shape);
    if (MARKABLE.has(shape.localName)) {
      for (const which of ["marker-start", "marker-mid", "marker-end"]) {
        const marker = s.getPropertyValue(which);
        if (marker && marker !== "none") cannot(`the ${which} "${marker}" paints a marker, which is not read; draw it as a marked shape of its own`, shape);
      }
    }
    if (!shape.hasAttribute("data-mark") && !shape.hasAttribute("data-guide") && paints(shape, s)) {
      cannot("a shape in a picture that is neither a mark nor a guide", shape);
    }
  }
  const marks = [...host.querySelectorAll("svg [data-mark]")].filter((e): e is SVGGeometryElement => isShape(e) && drawn(e));
  for (const mark of marks) {
    // Each mark on its own, as each control: one that cannot be read leaves the others judged.
    each(() => {
      const finding = markFinding(host, p, mark);
      if (finding) out.push(finding);
    });
  }
  // A guide drawn over a mark is not read with it.
  for (const guide of host.querySelectorAll("svg [data-guide]")) {
    if (!isShape(guide) || guide.hasAttribute("data-mark") || !drawn(guide) || !paints(guide, p.style(guide))) continue;
    each(() => {
      const reach = reachOf(p, guide);
      const svg = outermostSvg(guide);
      const over = marks.find((m) => before(m, guide) && outermostSvg(m) === svg && overlap(reachOf(p, m), reach));
      if (over) cannot(`a guide drawn after the mark${markName(over)} it lies over, which is not read; draw guides first`, guide);
    });
  }
  return out;
}

/** A part of a mark that paints: its stroke or its fill, in its colour at its own opacity, and how far it reaches past the mark's box on screen. */
interface Part {
  name: "stroke" | "fill";
  colour: RGBA;
  pad: number;
}

/**
 * The parts a mark is seen by: its stroke, when it is not none and at least
 * a pixel wide on screen, and its fill, when it is not none and a point
 * inside it is found (fillArea). A thinner stroke is not seen by: thin is its
 * width. A fill with no point found leaves the mark to its stroke, and with
 * no stroke at all the mark cannot be measured. noFill says why the fill is
 * not a part.
 */
function partsOf(p: Painter, mark: SVGGeometryElement): { parts: Part[]; thin: number; noFill: string } {
  const s = p.style(mark);
  const parts: Part[] = [];
  const width = strokeOnScreen(mark, s);
  if (width.least >= 1) {
    parts.push({ name: "stroke", colour: faded(p.colour(s.stroke, "stroke", mark), opacityOf(s.strokeOpacity)), pad: width.most / 2 });
  }
  const thin = width.least < 1 ? width.least : 0;
  const area = s.fill === "none" ? "none" : fillArea(mark);
  if (area === "found") {
    parts.push({ name: "fill", colour: faded(p.colour(s.fill, "fill", mark), opacityOf(s.fillOpacity)), pad: 0 });
  } else if (area === "not found" && !parts.length && !thin) {
    throw new CannotMeasure("cannot measure: no point inside the mark's fill is found, and it has no stroke to judge it by", mark);
  }
  return { parts, thin, noFill: area === "not found" ? "no point inside its fill is found" : "it has no fill" };
}

/** Whether a comes before b in the document, and does not hold it. */
function before(a: Element, b: Element): boolean {
  const at = a.compareDocumentPosition(b);
  return (at & Node.DOCUMENT_POSITION_FOLLOWING) !== 0 && (at & Node.DOCUMENT_POSITION_CONTAINED_BY) === 0;
}

/** The order a shape paints its fill and its stroke in: the fill first, unless its paint-order puts the stroke first. */
function paintOrder(s: CSSStyleDeclaration): ("fill" | "stroke")[] {
  const order = s.getPropertyValue("paint-order").split(/\s+/);
  const stroke = order.indexOf("stroke");
  const fill = order.indexOf("fill");
  return stroke >= 0 && (fill < 0 || stroke < fill) ? ["stroke", "fill"] : ["fill", "stroke"];
}

/**
 * What is painted at the point under a mark: what is painted under its
 * outermost svg (the svg's own background included), then, bottom first,
 * each shape of the svg there that comes before the mark and is not itself a
 * mark, by its fill and its stroke where each covers the point (in its
 * paint-order), each at its own opacity, in every group it is in. A guide is
 * such a shape. A mark under a mark is left out, so a dot on its own line is
 * not judged against the line. A colour that cannot be read throws
 * CannotMeasure.
 */
function underMark(p: Painter, svg: Element, mark: Element, at: Point): Builder | null {
  const b = under(p, svg, at);
  if (!b) return null;
  // The stack again, now that the point is in view.
  const stack = p.stackAt(at);
  const x = at.x - scrollX;
  const y = at.y - scrollY;
  for (const shape of stack.reverse()) {
    if (shape === svg || !svg.contains(shape) || !isShape(shape) || shape.hasAttribute("data-mark") || !before(shape, mark)) continue;
    const s = p.style(shape);
    const here = new DOMPoint(x, y).matrixTransform(screenMatrix(shape).inverse());
    const fill = s.fill !== "none" && shape.localName !== "line" && shape.isPointInFill(here);
    const stroke = s.stroke !== "none" && parseFloat(s.strokeWidth) > 0 && shape.isPointInStroke(here);
    b.enter(shape);
    for (const part of paintOrder(s)) {
      if (part === "fill" && fill) b.colour(faded(p.colour(s.fill, "fill", shape), opacityOf(s.fillOpacity)));
      if (part === "stroke" && stroke) b.colour(faded(p.colour(s.stroke, "stroke", shape), opacityOf(s.strokeOpacity)));
    }
  }
  return b;
}

/**
 * The finding of one mark, if it is faint. Each part it is seen by, its
 * stroke and its fill, at its own opacity and in the groups it is in, is
 * judged against what is painted under the mark (underMark) wherever that
 * may change, the weakest point taken: at the points of its box inside the
 * outermost svg's (a stroke's box reaches half its width further), at the
 * points of each box it shares with a shape drawn before it, and, for a
 * stroke, at points a pixel apart along it. The mark holds by the stronger
 * part, the one that identifies it (WCAG 1.4.11): a slice whose fill holds
 * may be parted from the next by a stroke in the surface's colour. A finding
 * names that part. A mark seen by nothing, its only paint a stroke under a
 * pixel, is a finding too.
 */
function markFinding(host: HTMLElement, p: Painter, mark: SVGGeometryElement): Finding | null {
  const { parts, thin, noFill } = partsOf(p, mark);
  const at = describe(mark, host);
  if (!parts.length) {
    if (!thin) return null;
    return { kind: "faint", message: `mark${markName(mark)} is not seen: its stroke is ${thin.toFixed(2)} pixels wide on screen, needs 1, and ${noFill} at ${at}` };
  }
  const svg = outermostSvg(mark);
  const frame = svg.getBoundingClientRect();
  const r = mark.getBoundingClientRect();
  const beneath = [...svg.querySelectorAll("*")]
    .filter((e): e is SVGGeometryElement => isShape(e) && !e.hasAttribute("data-mark") && before(e, mark) && drawn(e))
    .map((e) => reachOf(p, e));
  // Every point is placed before any is read: reading one may scroll the page.
  const judged = parts.map((part) => {
    const box = overlap(new DOMRect(r.left - part.pad, r.top - part.pad, r.width + 2 * part.pad, r.height + 2 * part.pad), frame);
    const points = box ? pointsOf(box) : [];
    for (const reach of beneath) {
      const shared = box && overlap(reach, box);
      if (shared) points.push(...pointsOf(shared));
    }
    if (box && part.name === "stroke") points.push(...alongOutline(mark, frame));
    return { part, points };
  });
  let best: ({ ratio: number; part: Part } & Way) | null = null;
  for (const { part, points } of judged) {
    let worst: ({ ratio: number } & Way) | null = null;
    for (const point of points) {
      const b = underMark(p, svg, mark, point);
      if (!b) continue;
      const split = b.length;
      const w = weakest(b.enter(mark).colour(part.colour).ops, split, mark);
      if (!worst || w.ratio < worst.ratio) worst = w;
    }
    if (worst && (!best || worst.ratio > best.ratio)) best = { ...worst, part };
  }
  if (!best || best.ratio >= MARK) return null;
  return {
    kind: "faint",
    message: `mark${markName(mark)} ${shown(best.ratio)}, needs ${MARK} (${hex(best.over)} on ${hex(best.under)}) by its ${best.part.name} at ${at}`,
  };
}

/**
 * The contrast findings of the host: every piece of text under its floor,
 * every colour or case that could not be read, every control not found by
 * its shape, and in its pictures every mark under its floor and any text.
 * texts is how many pieces of text were read.
 */
export function contrastFindings(host: HTMLElement): { findings: Finding[]; notMeasured: string[]; texts: number } {
  const { readings, notMeasured, cannot, painter } = read(host);
  const findings: Finding[] = readings
    .filter((r) => r.ratio < r.need)
    .map((r) => ({ kind: "contrast", message: `"${r.text}" ${shown(r.ratio)}, needs ${r.need} (${r.fg} on ${r.bg}) at ${r.at}` }));
  findings.push(...cannot);
  hitTestable(host, () => findings.push(...shapeFindings(host, painter), ...pictureFindings(host, painter)));
  return { findings, notMeasured: [...new Set([...notMeasured, ...painter.notMeasured.values()])], texts: readings.length };
}

/**
 * Focuses each control in turn, as the keyboard would (it must then match
 * :focus-visible), and finds a ring that does not hold 3 against what is
 * behind the control: its outline, or a box-shadow of a pixel or more. A
 * control with no ring is a finding.
 */
export function focusFindings(host: HTMLElement): Finding[] {
  return hitTestable(host, () => focusUnderMeasuring(host));
}

/** focusFindings, with transitions off so a ring that fades in is read where it ends. */
function focusUnderMeasuring(host: HTMLElement): Finding[] {
  const out: Finding[] = [];
  const was = document.activeElement;
  for (const el of controls(host)) {
    el.focus({ focusVisible: true } as FocusOptions);
    try {
      const at = describe(el, host);
      if (!el.matches(":focus-visible")) {
        out.push({ kind: "cannot", message: `cannot measure: ${controlName(el)} does not show :focus-visible when focused at ${at}` });
        continue;
      }
      hitTestable(host, () => {
        const p = new Painter(host, (e) => describe(e, host));
        const s = p.style(el);
        const point = pagePoint(el.getBoundingClientRect(), 0.5, 0.5);
        const rings: RGBA[] = [];
        if (s.outlineStyle !== "none" && parseFloat(s.outlineWidth) >= 1) rings.push(p.colour(s.outlineColor, "outline-color", el));
        for (const sh of p.shadows(s.boxShadow, el)) {
          if (!sh.inset && sh.colour[3] > 0 && (sh.spread >= 1 || Math.abs(sh.x) >= 1 || Math.abs(sh.y) >= 1)) rings.push(sh.colour);
        }
        if (!rings.length) {
          out.push({ kind: "focus", message: `${controlName(el)} has no focus ring: no outline and no box-shadow when focused; needs one of ${EDGE} at ${at}` });
          return;
        }
        let best: { ratio: number; under: RGBA; over: RGBA } | null = null;
        for (const ring of rings) {
          const b = behind(p, el, point);
          if (!b) return;
          const split = b.length;
          const w = weakest(b.enter(el).colour(ring).ops, split, el);
          if (!best || w.ratio > best.ratio) best = w;
        }
        if (best && best.ratio < EDGE) {
          out.push({ kind: "focus", message: `focus ring of ${controlName(el)} ${shown(best.ratio)}, needs ${EDGE} (${hex(best.over)} on ${hex(best.under)}) at ${at}` });
        }
      });
    } catch (e) {
      if (e instanceof CannotMeasure) out.push({ kind: "cannot", message: `${e.message} at ${describe(e.at, host)}` });
      else if (!(e instanceof Picture)) throw e;
    } finally {
      el.blur();
    }
  }
  if (was instanceof HTMLElement) was.focus({ preventScroll: true });
  return out;
}

/**
 * What a person is meant to find, and so is not held to stay dark: an action,
 * a link, a field, a select, an option and a tag. What holds them (a bar, a
 * panel, a list of options) is held.
 */
const NOT_GLARE = 'input, textarea, select, button, a[href], .mi-option, .mi-tag';

/**
 * In dark, a screen stays dark: each element the screen is made of (a region,
 * a panel, a sheet, a card, a notice, a bar, the page itself) whose own
 * background covers 5% or more of the host must be painted, after everything
 * under it, at a luminance of 0.20 or less. The weakest way a gradient lies
 * is taken: its brightest. Controls and tags are not held, whatever share of
 * a small screen they cover.
 */
export function glareFindings(host: HTMLElement): Finding[] {
  return hitTestable(host, () => {
    const out: Finding[] = [];
    const p = new Painter(host, (e) => describe(e, host));
    const hr = host.getBoundingClientRect();
    const area = hr.width * hr.height;
    if (area <= 0) return out;
    const control = controlHeight(host);
    /** Judges a piece of paint in the box, viewport coordinates, and named so. */
    const judge = (el: Element, r: { left: number; top: number; right: number; bottom: number }, at: string) => {
      const w = Math.min(r.right, hr.right) - Math.max(r.left, hr.left);
      const h = Math.min(r.bottom, hr.bottom) - Math.max(r.top, hr.top);
      if (w <= 0 || h <= 0 || (w * h) / area < GLARE_AREA - 1e-9) return;
      const box = new DOMRect(Math.max(r.left, hr.left), Math.max(r.top, hr.top), w, h);
      const b = under(p, el, pagePoint(box, 0.5, 0.5));
      if (!b) return;
      let brightest: RGBA | null = null;
      for (const way of ways(b.ops, b.length, el)) {
        if (!brightest || luminance(way.over) > luminance(brightest)) brightest = way.over;
      }
      if (brightest && luminance(brightest) > GLARE_LUMINANCE) {
        const share = (w * h) / area;
        out.push({
          kind: "glare",
          message: `glare: ${Math.round(share * 100)}% of the screen is ${hex(brightest)} (luminance ${luminance(brightest).toFixed(3)}) in dark; needs ${GLARE_LUMINANCE.toFixed(2)} or less at ${at}`,
          glare: { at, share, colour: hex(brightest), luminance: luminance(brightest) },
        });
      }
    };
    for (const el of [host, ...host.querySelectorAll("*")]) {
      try {
        if (!seen(el)) continue;
        const r = el.getBoundingClientRect();
        // A control is what a person is meant to find, while it is control-sized.
        if (el.matches(NOT_GLARE) && r.height <= 2 * control + 0.5) continue;
        const s = p.style(el);
        const colour = p.colour(s.backgroundColor, "background-color", el);
        if (colour[3] > 0 || (s.backgroundImage && s.backgroundImage !== "none")) judge(el, r, describe(el, host));
        // A placed ::before or ::after is paint of its own, with its own share.
        for (const which of ["::before", "::after"] as const) {
          const box = pseudoBox(p, el, which);
          if (box) judge(el, box, `${describe(el, host)}${which}`);
        }
      } catch (e) {
        if (e instanceof CannotMeasure) out.push({ kind: "cannot", message: `${e.message} at ${describe(e.at, host)}` });
        else if (!(e instanceof Picture)) throw e;
      }
    }
    return out;
  });
}

/**
 * The box a ::before or ::after with a background paints, in viewport
 * coordinates, when it is placed: absolute in its positioned element, or
 * fixed in the viewport. null when it paints no background or is not placed
 * (such a pseudo-element is in the flow of its element, inside its box).
 */
function pseudoBox(p: Painter, el: Element, which: "::before" | "::after"): { left: number; top: number; right: number; bottom: number } | null {
  const ps = p.style(el, which);
  if (ps.content === "none" || ps.content === "normal" || ps.display === "none") return null;
  const bg = p.colour(ps.backgroundColor, `${which} background-color`, el);
  if (bg[3] === 0 && (!ps.backgroundImage || ps.backgroundImage === "none")) return null;
  const s = p.style(el);
  const fixed = ps.position === "fixed";
  if (!fixed && !(ps.position === "absolute" && s.position !== "static")) return null;
  if (ps.transform && ps.transform !== "none") {
    throw new CannotMeasure(`cannot measure: ${which} has a background and a transform (${ps.transform}), so where it paints is not known`, el);
  }
  const [left, top, width, height] = [ps.left, ps.top, ps.width, ps.height].map(parseFloat) as [number, number, number, number];
  if (![left, top, width, height].every(Number.isFinite)) return null;
  const r = el.getBoundingClientRect();
  const x0 = fixed ? left : r.left + parseFloat(s.borderLeftWidth) + left;
  const y0 = fixed ? top : r.top + parseFloat(s.borderTopWidth) + top;
  return { left: x0, top: y0, right: x0 + width, bottom: y0 + height };
}

/** The look's control height in the host, in pixels: --mi-control as drawn, 44 if the host has none. */
function controlHeight(host: HTMLElement): number {
  const into = host.querySelector(".mi") ?? host;
  const probe = document.createElement("div");
  probe.style.setProperty("block-size", "var(--mi-control, 44px)");
  probe.style.setProperty("position", "absolute");
  probe.style.setProperty("visibility", "hidden");
  into.append(probe);
  const h = probe.getBoundingClientRect().height;
  probe.remove();
  return h > 0 ? h : 44;
}

/**
 * The mark shown in each brand that has a mark for a light surface and one
 * for a dark surface: what is painted behind the middle of the mark shown
 * must agree with it. With a luminance below 0.10 the mark must be the one
 * for a dark surface, above 0.30 the one for a light surface; between, either.
 * Both marks shown, or none, is a finding too.
 */
export function markFindings(host: HTMLElement): Finding[] {
  return hitTestable(host, () => {
    const out: Finding[] = [];
    const p = new Painter(host, (e) => describe(e, host));
    for (const marks of host.querySelectorAll(".mi-marks")) {
      const all = [...marks.querySelectorAll<HTMLImageElement>(".mi-mark[data-for]")];
      if (all.length < 2) continue;
      const at = describe(marks, host);
      // Shown is displayed and visible: a mark whose picture has not loaded yet has no size, and is still the one shown.
      const shownMarks = all.filter((m) => m.checkVisibility({ visibilityProperty: true, opacityProperty: true }));
      if (shownMarks.length !== 1) {
        out.push({ kind: "brand", message: `brand marks: ${shownMarks.length === 0 ? "no mark" : "both marks"} shown; needs the one for the surface behind it at ${at}` });
        continue;
      }
      const mark = shownMarks[0]!;
      try {
        const own = mark.getBoundingClientRect();
        const point = pagePoint(own.width > 1 && own.height > 1 ? own : marks.getBoundingClientRect(), 0.5, 0.5);
        const b = behind(p, mark, point);
        if (!b) continue;
        const lums = ways(b.ops, b.length, mark).map((w) => w.over);
        const dark = lums.every((c) => luminance(c) < 0.1);
        const light = lums.every((c) => luminance(c) > 0.3);
        const forDark = mark.dataset.for === "dark";
        if ((dark && !forDark) || (light && forDark)) {
          const c = lums[0]!;
          out.push({
            kind: "brand",
            message: `brand mark for a ${forDark ? "dark" : "light"} surface shown on ${hex(c)} (luminance ${luminance(c).toFixed(3)}); needs the one for a ${forDark ? "light" : "dark"} surface at ${at}`,
          });
        }
      } catch (e) {
        if (e instanceof CannotMeasure) out.push({ kind: "cannot", message: `${e.message} at ${describe(e.at, host)}` });
        else if (e instanceof Picture) p.note(`picture ${at}`, `a brand mark in front of a picture at ${at}`);
        else throw e;
      }
    }
    return out;
  });
}

/** A size in pixels to a tenth. */
function px(n: number): string {
  return String(Math.round(n * 10) / 10);
}

/** The elements that stick out of the host's sides and hold none that does: where a sideways scroll comes from. */
function stickingOut(host: HTMLElement): Element[] {
  const box = host.getBoundingClientRect();
  const out = (e: Element) => {
    const r = e.getBoundingClientRect();
    return r.right > box.right + 1 || r.left < box.left - 1;
  };
  const all = [...host.querySelectorAll("*")].filter((e) => !inPreview(e, host) && out(e));
  return all.filter((e) => !all.some((o) => o !== e && e.contains(o)));
}

/** Whether the element hides or clips what overflows it, along either axis. */
function clips(s: CSSStyleDeclaration): { x: boolean; y: boolean } {
  return { x: /hidden|clip/.test(s.overflowX), y: /hidden|clip/.test(s.overflowY) };
}

/** The boxes words must stay inside: controls, tags, notices, items, a panel, and any element that draws a box of its own (a border or a background). */
function drawsBox(el: Element, s: CSSStyleDeclaration, host: HTMLElement): boolean {
  if (el.matches("button, a[href], select, .mi-tag, .mi-notice, .mi-item")) return true;
  if (el.matches(".mi-column") && host.dataset.surface === "panel") return true;
  const bg = s.backgroundColor;
  if (bg && !/^(transparent|rgba\(0, 0, 0, 0\))$/.test(bg)) return true;
  return SIDES.some((side) => parseFloat(s.getPropertyValue(`border-${side}-width`)) > 0 && s.getPropertyValue(`border-${side}-style`) !== "none");
}

/**
 * The fit findings of the host, as drawn at its width:
 * - sideways: the host scrolls sideways;
 * - clipped: an element that holds text and hides or clips its overflow is
 *   larger inside than its box, unless it cuts its own words on purpose with
 *   an ellipsis, or with a line clamp;
 * - spill: words run out of the box they are in (a control, a tag, a notice,
 *   an item, a panel, or an element with a border or a background of its
 *   own), by more than a pixel;
 * - target: a button, link, field, select, or the label of a radio button or
 *   checkbox, is under 44 by 44 pixels;
 * - small: text drawn under 12 pixels, transforms included.
 * An item's preview is a picture of a screen, inert and scaled down: nothing
 * in it is held to fit.
 */
export function fitFindings(host: HTMLElement): Finding[] {
  const out: Finding[] = [];
  if (host.scrollWidth > host.clientWidth) {
    const culprits = stickingOut(host).slice(0, 3).map((e) => describe(e, host));
    out.push({
      kind: "sideways",
      message: `scrolls sideways: ${host.scrollWidth} pixels wide in ${host.clientWidth}${culprits.length ? `, sticking out: ${culprits.join(", ")}` : ""}`,
    });
  }
  for (const el of host.querySelectorAll<HTMLElement>("*")) {
    if (inPreview(el, host)) continue;
    const s = getComputedStyle(el);
    const c = clips(s);
    const control = el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement || el instanceof HTMLSelectElement;
    if ((c.x || c.y) && !control && el.textContent?.trim() && seen(el)) {
      const wide = c.x && el.scrollWidth > el.clientWidth + 1;
      const tall = c.y && el.scrollHeight > el.clientHeight + 1;
      const clamp = s.getPropertyValue("-webkit-line-clamp");
      const clamped = (clamp !== "" && clamp !== "none") || ((s.getPropertyValue("line-clamp") || "none") !== "none");
      const right = el.getBoundingClientRect().right;
      const blockOut = [...el.children].some((child) => getComputedStyle(child).display !== "inline" && child.getBoundingClientRect().right > right + 1);
      const ellipsis = s.textOverflow === "ellipsis" && !blockOut;
      if ((wide && !ellipsis && !clamped) || (tall && !clamped)) {
        out.push({
          kind: "clipped",
          message: `text clipped: "${words(el.textContent)}" needs ${el.scrollWidth} by ${el.scrollHeight} pixels in a box of ${el.clientWidth} by ${el.clientHeight} at ${describe(el, host)}`,
        });
      }
    }
    if (el.matches('button, a[href], input:not([type="hidden"]), textarea, select') && seen(el)) {
      const choice = el instanceof HTMLInputElement && (el.type === "radio" || el.type === "checkbox");
      const target = (choice ? el.closest("label") : null) ?? el;
      const r = target.getBoundingClientRect();
      if (r.width < TARGET - 0.05 || r.height < TARGET - 0.05) {
        out.push({
          kind: "target",
          message: `target ${controlName(el)} is ${px(r.width)} by ${px(r.height)} pixels, needs ${TARGET} by ${TARGET}, at ${describe(target, host)}`,
        });
      }
    }
  }
  for (const { node, el } of texts(host)) {
    if (inPreview(el, host) || !seen(el)) continue;
    const s = getComputedStyle(el);
    const size = drawnSize(el, s);
    if (size < SMALLEST_TEXT - 0.05) {
      out.push({ kind: "small", message: `text of ${px(size)} pixels, needs ${SMALLEST_TEXT}: "${words(node.nodeValue ?? "")}" at ${describe(el, host)}` });
    }
    // The box the words are in, and whether anything on the way clips them.
    let box: Element | null = null;
    let clipped = false;
    for (let x: Element | null = el; x && x !== host; x = x.parentElement) {
      const xs = getComputedStyle(x);
      const xc = clips(xs);
      if (xc.x || xc.y) clipped = true;
      if (drawsBox(x, xs, host)) {
        box = x;
        break;
      }
    }
    if (!box || clipped) continue;
    const b = box.getBoundingClientRect();
    let past = 0;
    for (const r of textRects(node)) {
      past = Math.max(past, r.right - b.right, b.left - r.left, r.bottom - b.bottom, b.top - r.top);
    }
    if (past > 1) {
      out.push({ kind: "spill", message: `text spills out of its box: "${words(node.nodeValue ?? "")}" runs ${px(past)} pixels past the edge of ${describe(box, host)}` });
    }
  }
  return out;
}



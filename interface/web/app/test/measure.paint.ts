// What is painted at a point of a drawing, worked out from the page's own
// paint order: the browser's hit test (elementsFromPoint) gives every element
// whose box covers the point, top first. Each element's own layers (its
// background colour, each layer of its background image, an inset shadow
// with no blur that covers the point, and a positioned ::before or ::after
// with a background) are painted bottom-up; an element whose opacity is below
// 1 is painted as a group and blended at that opacity over what is under it.
import { CLEAR, WHITE, coloursIn, contrast, faded, over, parseColour, splitTop, type RGBA } from "./measure.colour";

/** A step of painting: open a group of the opacity, close the last group, or paint one of the colours. */
export type Op = { push: number } | { pop: true } | { paint: RGBA[] };

/** Thrown when what is behind is a picture: it is not measured. */
export class Picture {
  constructor(readonly at: Element) {}
}

/** Thrown when a colour or a case cannot be read: the drawing fails with it. */
export class CannotMeasure extends Error {
  constructor(message: string, readonly at: Element) {
    super(message);
  }
}

/** The most ways one point may be painted, every stop of every gradient taken in turn. */
const MAX_WAYS = 256;

/** The border styles that draw a whole edge a person can follow. */
export const EDGE_STYLES = new Set(["solid", "double", "dashed"]);

/** One shadow of a box-shadow, in pixels. */
export interface Shadow {
  colour: RGBA;
  x: number;
  y: number;
  blur: number;
  spread: number;
  inset: boolean;
}

let hitRule: CSSStyleSheet | undefined;
let measuring = 0;

/**
 * Runs fn with every element of the host hit-testable: an inert preview and
 * an element or a pseudo-element with pointer-events: none are skipped by the
 * browser's hit test, though they are painted. Transitions and animations are
 * off meanwhile, so what is read is where they end.
 */
export function hitTestable<T>(host: HTMLElement, fn: () => T): T {
  if (!hitRule) {
    hitRule = new CSSStyleSheet();
    // Everything, pseudo-elements too, is hit-testable while measuring, and
    // nothing moves: a transition or an animation is read at its end.
    hitRule.replaceSync(`[data-measuring], [data-measuring] *, [data-measuring] *::before, [data-measuring] *::after {
      pointer-events: auto !important; transition: none !important; animation: none !important;
    }`);
    document.adoptedStyleSheets = [...document.adoptedStyleSheets, hitRule];
  }
  const inert = [host, ...host.querySelectorAll<HTMLElement>("[inert]")].filter((e) => e.inert);
  for (const e of inert) e.inert = false;
  host.setAttribute("data-measuring", "");
  measuring++;
  try {
    return fn();
  } finally {
    measuring--;
    if (measuring === 0) host.removeAttribute("data-measuring");
    for (const e of inert) e.inert = true;
  }
}

/** A point of the page, in page coordinates. */
export interface Point {
  x: number;
  y: number;
}

/** The point of a rect, inset from its edges, in page coordinates. */
export function pagePoint(r: DOMRect, fx: number, fy: number, inset = 1): Point {
  const x = Math.min(Math.max(r.left + r.width * fx, r.left + inset), r.right - inset);
  const y = Math.min(Math.max(r.top + r.height * fy, r.top + inset), r.bottom - inset);
  return { x: x + scrollX, y: y + scrollY };
}

/** The five points of a rect: its corners, a pixel in, and its middle. */
export function samplePoints(r: DOMRect): Point[] {
  return [pagePoint(r, 0, 0), pagePoint(r, 1, 0), pagePoint(r, 0, 1), pagePoint(r, 1, 1), pagePoint(r, 0.5, 0.5)];
}

/** Paints one drawing: it keeps what it reads of each element while the drawing does not change. */
export class Painter {
  /** What could not be measured, each said once: by a key, the words. */
  readonly notMeasured = new Map<string, string>();
  private readonly styles = new Map<string, CSSStyleDeclaration>();
  private readonly ids = new WeakMap<Element, number>();
  private readonly fixedLayers = new Map<Element, Op[]>();
  private next = 0;

  constructor(
    readonly host: HTMLElement,
    private readonly describe: (e: Element) => string,
  ) {}

  /** The element's computed style, or its pseudo-element's. */
  style(e: Element, pseudo = ""): CSSStyleDeclaration {
    const id = `${this.id(e)}${pseudo}`;
    let s = this.styles.get(id);
    if (!s) {
      s = getComputedStyle(e, pseudo || null);
      this.styles.set(id, s);
    }
    return s;
  }

  /** A number for the element, the same each time it is asked within this drawing. */
  id(e: Element): number {
    let n = this.ids.get(e);
    if (n === undefined) {
      n = this.next++;
      this.ids.set(e, n);
    }
    return n;
  }

  /** The colour the property gives, or a CannotMeasure naming the element and the colour's text. */
  colour(text: string, property: string, at: Element): RGBA {
    const c = parseColour(text);
    if (!c) throw new CannotMeasure(`cannot measure: the ${property} "${text}"`, at);
    return c;
  }

  /** Says once that something is not measured. */
  note(key: string, words: string): void {
    if (!this.notMeasured.has(key)) this.notMeasured.set(key, words);
  }

  /** The elements of the host whose box covers the point, top first. The page scrolls to the point when it is out of view. */
  stackAt(p: Point): Element[] {
    let vx = p.x - scrollX;
    let vy = p.y - scrollY;
    if (vx < 0 || vy < 0 || vx >= innerWidth || vy >= innerHeight) {
      scrollTo(Math.max(0, p.x - innerWidth / 2), Math.max(0, p.y - innerHeight / 2));
      vx = p.x - scrollX;
      vy = p.y - scrollY;
    }
    return document.elementsFromPoint(vx, vy).filter((e) => this.host.contains(e));
  }

  /** The shadows of a computed box-shadow. */
  shadows(value: string, at: Element): Shadow[] {
    if (!value || value === "none") return [];
    const out: Shadow[] = [];
    for (const part of splitTop(value)) {
      const found = coloursIn(part)[0];
      if (!found) continue;
      const colour = found.colour ?? this.colour(found.text, "box-shadow colour", at);
      const rest = part.replace(found.text, " ");
      const [x = 0, y = 0, blur = 0, spread = 0] = (rest.match(/-?[\d.]+px/g) ?? []).map(parseFloat);
      out.push({ colour, x, y, blur, spread, inset: /\binset\b/.test(rest) });
    }
    return out;
  }

  /**
   * The colours of each layer of a background, bottom first: the colour, then
   * each image layer, a gradient as the choice of its stops (and of nothing
   * where it does not repeat). A picture throws Picture.
   */
  private backgroundOps(s: CSSStyleDeclaration, at: Element, what: string, here?: Point): { ops: Op[]; byPoint: boolean } {
    const out: Op[] = [];
    let byPoint = false;
    if (/\btext\b/.test(s.backgroundClip)) return { ops: out, byPoint };
    const c = this.colour(s.backgroundColor, `${what}background-color`, at);
    if (c[3] > 0) out.push({ paint: [c] });
    const image = s.backgroundImage;
    if (!image || image === "none") return { ops: out, byPoint };
    const layers = splitTop(image);
    const repeats = splitTop(s.backgroundRepeat || "repeat");
    for (let i = layers.length - 1; i >= 0; i--) {
      const layer = layers[i]!;
      if (layer === "none") continue;
      const tile = here ? layerRect(at, s, i) : null;
      if (tile) {
        byPoint = true;
        if (here!.x < tile.left - 1 || here!.x > tile.right + 1 || here!.y < tile.top - 1 || here!.y > tile.bottom + 1) continue;
      }
      if (!/gradient\(/.test(layer) || /\b(url|image-set|image|element|cross-fade|paint)\(/.test(layer)) throw new Picture(at);
      const stops: RGBA[] = [];
      for (const f of coloursIn(layer)) stops.push(f.colour ?? this.colour(f.text, `${what}background-image colour`, at));
      if (!stops.length) throw new CannotMeasure(`cannot measure: a gradient with no colour I can read, "${layer}"`, at);
      if (!tile && /no-repeat/.test(repeats[i % repeats.length] ?? "")) stops.push(CLEAR);
      out.push({ paint: distinct(stops) });
    }
    return { ops: out, byPoint };
  }

  /**
   * The element's own layers at the point. It notes what it cannot measure
   * there: a filter, a blend mode, a backdrop filter other than a blur, a
   * blurred inset shadow, and a background on ::before or ::after whose box
   * it cannot place.
   */
  layers(e: Element, p: Point): Op[] {
    const fixed = this.fixedLayers.get(e);
    if (fixed) return fixed;
    const s = this.style(e);
    const name = this.describe(e);
    if (s.filter && s.filter !== "none") this.note(`filter ${name}`, `filter ${s.filter} at ${name}`);
    if (s.mixBlendMode && s.mixBlendMode !== "normal") this.note(`blend ${name}`, `mix-blend-mode ${s.mixBlendMode} at ${name}`);
    const backdrop = s.getPropertyValue("backdrop-filter");
    if (backdrop && backdrop !== "none" && !/^blur\([^)]*\)$/.test(backdrop)) this.note(`backdrop ${name}`, `backdrop-filter ${backdrop} at ${name}`);
    const own = this.backgroundOps(s, e, "", p);
    const out = own.ops;
    let byPoint = own.byPoint;
    const r = e.getBoundingClientRect();
    const box = {
      left: r.left + scrollX + parseFloat(s.borderLeftWidth),
      top: r.top + scrollY + parseFloat(s.borderTopWidth),
      right: r.right + scrollX - parseFloat(s.borderRightWidth),
      bottom: r.bottom + scrollY - parseFloat(s.borderBottomWidth),
    };
    for (const sh of this.shadows(s.boxShadow, e)) {
      if (!sh.inset || sh.colour[3] === 0) continue;
      if (sh.blur > 0) {
        this.note(`inset ${name}`, `a blurred inset box-shadow at ${name}`);
        continue;
      }
      byPoint = true;
      const inBox = p.x >= box.left && p.x <= box.right && p.y >= box.top && p.y <= box.bottom;
      const inner = {
        left: box.left + sh.x + sh.spread, right: box.right + sh.x - sh.spread,
        top: box.top + sh.y + sh.spread, bottom: box.bottom + sh.y - sh.spread,
      };
      const inInner = inner.left < inner.right && inner.top < inner.bottom && p.x > inner.left && p.x < inner.right && p.y > inner.top && p.y < inner.bottom;
      if (inBox && !inInner) out.push({ paint: [sh.colour] });
    }
    for (const which of ["::before", "::after"]) {
      const ps = this.style(e, which);
      if (ps.content === "none" || ps.content === "normal" || ps.display === "none") continue;
      const bg = this.backgroundOps(ps, e, `${which} `).ops;
      if (!bg.length) continue;
      const fixed = ps.position === "fixed";
      const positioned = fixed || (ps.position === "absolute" && s.position !== "static");
      const left = parseFloat(ps.left);
      const top = parseFloat(ps.top);
      const width = parseFloat(ps.width);
      const height = parseFloat(ps.height);
      if (!positioned || ![left, top, width, height].every(Number.isFinite)) {
        this.note(`${which} ${name}`, `a background on ${which} of ${name}, whose box is not placed`);
        continue;
      }
      if (ps.transform && ps.transform !== "none") {
        throw new CannotMeasure(`cannot measure: ${which} of ${name} has a background and a transform (${ps.transform}), so where it paints is not known`, e);
      }
      byPoint = true;
      // A fixed pseudo-element is placed in the viewport; an absolute one in its element's padding box.
      const x0 = fixed ? scrollX + left : box.left + left;
      const y0 = fixed ? scrollY + top : box.top + top;
      if (p.x >= x0 && p.x <= x0 + width && p.y >= y0 && p.y <= y0 + height) out.push(...bg);
    }
    if (!byPoint) this.fixedLayers.set(e, out);
    return out;
  }

  /** A way to build what is painted at a point, element by element, bottom first. */
  builder(): Builder {
    return new Builder(this);
  }

  /** The opacity of the element itself. */
  opacity(e: Element): number {
    const o = parseFloat(this.style(e).opacity);
    return Number.isFinite(o) ? o : 1;
  }
}

/** The steps of painting a point, built element by element, bottom first. */
export class Builder {
  readonly ops: Op[] = [];
  private readonly open: Element[] = [];

  constructor(private readonly p: Painter) {}

  /** A copy to paint more on, this one left as it is. */
  clone(): Builder {
    const b = new Builder(this.p);
    b.ops.push(...this.ops);
    b.open.push(...this.open);
    return b;
  }

  /** The groups the element is painted in: itself and its ancestors up to the host whose opacity is below 1, outermost first. */
  private groups(e: Element): Element[] {
    const out: Element[] = [];
    for (let x: Element | null = e; x; x = x === this.p.host ? null : x.parentElement) {
      if (this.p.opacity(x) < 1) out.unshift(x);
    }
    return out;
  }

  /** Closes the groups the element is not in and opens the ones it is in. */
  enter(e: Element): this {
    const want = this.groups(e);
    while (this.open.length && !(this.open.length <= want.length && this.open.every((g, i) => want[i] === g))) {
      this.ops.push({ pop: true });
      this.open.pop();
    }
    for (let i = this.open.length; i < want.length; i++) {
      this.ops.push({ push: this.p.opacity(want[i]!) });
      this.open.push(want[i]!);
    }
    return this;
  }

  /** Paints the element's own layers at the point, in its groups. */
  paint(e: Element, at: Point): this {
    this.enter(e);
    this.ops.push(...this.p.layers(e, at));
    return this;
  }

  /** Paints one colour, in the groups open. */
  colour(c: RGBA): this {
    this.ops.push({ paint: [c] });
    return this;
  }

  /** How many steps there are so far: where what is behind ends. */
  get length(): number {
    return this.ops.length;
  }
}

/** A position on one axis, as a share of the room left and a length: right 4px is 100% and -4px. */
interface Place {
  share: number;
  length: number;
}

/**
 * One axis of a computed background-position: a length, a percentage, a
 * keyword, a keyword and an offset, or calc() of one percentage and one
 * length. null for anything else.
 */
function placeOf(text: string, far: string, near: string): Place | null {
  const t = text.trim().split(/\s+(?![^(]*\))/);
  const one = (v: string): Place | null => {
    if (v === near) return { share: 0, length: 0 };
    if (v === "center") return { share: 0.5, length: 0 };
    if (v === far) return { share: 1, length: 0 };
    let m = /^(-?[\d.]+)px$/.exec(v);
    if (m) return { share: 0, length: parseFloat(m[1]!) };
    m = /^(-?[\d.]+)%$/.exec(v);
    if (m) return { share: parseFloat(m[1]!) / 100, length: 0 };
    m = /^calc\((-?[\d.]+)%\s*([+-])\s*(-?[\d.]+)px\)$/.exec(v);
    if (m) return { share: parseFloat(m[1]!) / 100, length: (m[2] === "-" ? -1 : 1) * parseFloat(m[3]!) };
    m = /^calc\((-?[\d.]+)px\s*([+-])\s*(-?[\d.]+)%\)$/.exec(v);
    if (m) return { share: (m[2] === "-" ? -1 : 1) * parseFloat(m[3]!) / 100, length: parseFloat(m[1]!) };
    return null;
  };
  if (t.length === 1) return one(t[0]!);
  if (t.length === 2 && (t[0] === far || t[0] === near)) {
    const off = one(t[1]!);
    if (!off || off.share !== 0) return null;
    return t[0] === far ? { share: 1, length: -off.length } : { share: 0, length: off.length };
  }
  return null;
}

/**
 * Where the i-th background layer of the element paints, in page
 * coordinates, when that can be worked out: the layer does not repeat on
 * either axis, its size is two lengths, and its position can be evaluated.
 * null otherwise: the layer is then taken to cover its whole element.
 */
function layerRect(e: Element, s: CSSStyleDeclaration, i: number): { left: number; top: number; right: number; bottom: number } | null {
  const pick = (list: string) => {
    const parts = splitTop(list);
    return parts.length ? parts[i % parts.length]! : "";
  };
  if (!pick(s.backgroundRepeat).split(/\s+/).every((x) => x === "no-repeat")) return null;
  const size = /^(-?[\d.]+)px\s+(-?[\d.]+)px$/.exec(pick(s.backgroundSize));
  if (!size) return null;
  const w = parseFloat(size[1]!);
  const h = parseFloat(size[2]!);
  const x = placeOf(pick(s.backgroundPositionX), "right", "left");
  const y = placeOf(pick(s.backgroundPositionY), "bottom", "top");
  if (!x || !y) return null;
  const r = e.getBoundingClientRect();
  const px = (v: string) => parseFloat(v) || 0;
  const origin = pick(s.backgroundOrigin) || "padding-box";
  let left = r.left + scrollX;
  let top = r.top + scrollY;
  let right = r.right + scrollX;
  let bottom = r.bottom + scrollY;
  if (origin !== "border-box") {
    left += px(s.borderLeftWidth);
    top += px(s.borderTopWidth);
    right -= px(s.borderRightWidth);
    bottom -= px(s.borderBottomWidth);
  }
  if (origin === "content-box") {
    left += px(s.paddingLeft);
    top += px(s.paddingTop);
    right -= px(s.paddingRight);
    bottom -= px(s.paddingBottom);
  }
  const x0 = left + x.share * (right - left - w) + x.length;
  const y0 = top + y.share * (bottom - top - h) + y.length;
  return { left: x0, top: y0, right: x0 + w, bottom: y0 + h };
}

/** The colours, without one that is another to a 255th in each channel. */
function distinct(colours: RGBA[]): RGBA[] {
  const seen = new Set<string>();
  return colours.filter((c) => {
    const key = c.map((v) => Math.round(v * 255)).join(",");
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

/** One way the point may be painted: what is behind (the steps up to split) and the whole, each blended down to an opaque colour. */
export interface Way {
  under: RGBA;
  over: RGBA;
}

/**
 * Every way the steps may paint the point, a gradient's stops taken in turn:
 * the colour after the steps before split, and after all of them, each with
 * the groups still open closed onto what is under them, over white.
 */
export function ways(ops: readonly Op[], split: number, at: Element): Way[] {
  const choices = ops.flatMap((o, i) => ("paint" in o && o.paint.length > 1 ? [i] : []));
  let total = 1;
  for (const i of choices) total *= (ops[i] as { paint: RGBA[] }).paint.length;
  if (total > MAX_WAYS) throw new CannotMeasure(`cannot measure: more than ${MAX_WAYS} ways the gradients here may lie on one another`, at);
  const out: Way[] = [];
  for (let k = 0; k < total; k++) {
    const pick = new Map<number, number>();
    let rest = k;
    for (const i of choices) {
      const n = (ops[i] as { paint: RGBA[] }).paint.length;
      pick.set(i, rest % n);
      rest = Math.floor(rest / n);
    }
    let cur: RGBA = WHITE;
    const frames: { o: number; under: RGBA }[] = [];
    const close = (c: RGBA) => frames.reduceRight((acc, f) => over(faded(acc, f.o), f.under), c);
    let under: RGBA = WHITE;
    ops.forEach((op, i) => {
      if (i === split) under = close(cur);
      if ("push" in op) {
        frames.push({ o: op.push, under: cur });
        cur = CLEAR;
      } else if ("pop" in op) {
        const f = frames.pop()!;
        cur = over(faded(cur, f.o), f.under);
      } else {
        cur = over(op.paint[pick.get(i) ?? 0]!, cur);
      }
    });
    if (split >= ops.length) under = close(cur);
    out.push({ under, over: close(cur) });
  }
  return out;
}

/** The way the steps above split stand out least from what is behind them. */
export function weakest(ops: readonly Op[], split: number, at: Element): { ratio: number } & Way {
  let worst = { ratio: Infinity, under: WHITE, over: WHITE };
  for (const w of ways(ops, split, at)) {
    const ratio = contrast(w.over, w.under);
    if (ratio < worst.ratio) worst = { ratio, ...w };
  }
  return worst;
}

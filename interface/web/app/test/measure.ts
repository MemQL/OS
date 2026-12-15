// Measures a drawing as a browser paints it: the contrast of every piece of
// text against what is behind it, the edges of the controls a person finds by
// their shape, and whether the drawing fits its host. Everything is read from
// the page with the DOM's own APIs: computed styles and boxes.

/** A colour, each channel and the alpha from 0 to 1. */
export type RGBA = readonly [number, number, number, number];

/** A piece of text and how it reads against what is behind it. */
export interface TextReading {
  /** The words, cut to 40 characters; a placeholder's are marked so. */
  text: string;
  /** The contrast against the worst of what may be behind it. */
  ratio: number;
  /** The floor: 4.5, or 3 for large text. */
  need: number;
  /** The text's colour with every opacity applied, and the background, as #RRGGBB. */
  fg: string;
  bg: string;
  /** Where the text is in the drawing. */
  at: string;
}

/** A problem found in a drawing. */
export interface Finding {
  kind: "contrast" | "edge" | "sideways" | "clipped" | "target" | "small";
  /** What is wrong and where, in words a person can act on. */
  message: string;
}

/** The floors. */
const TEXT = 4.5;
const LARGE_TEXT = 3;
const EDGE = 3;
const TARGET = 44;
const SMALLEST_TEXT = 12;

const WHITE: RGBA = [1, 1, 1, 1];

/**
 * Reads a colour as getComputedStyle gives it: rgb(), rgba(), color(srgb …),
 * #RRGGBB or transparent. null for anything else.
 */
export function parseColour(css: string): RGBA | null {
  const s = css.trim().toLowerCase();
  if (s === "transparent") return [0, 0, 0, 0];
  const h = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})?$/.exec(s);
  if (h) {
    const n = (x: string) => parseInt(x, 16) / 255;
    return [n(h[1]!), n(h[2]!), n(h[3]!), h[4] ? n(h[4]) : 1];
  }
  const alpha = (a: string | undefined) => (a === undefined ? 1 : a.endsWith("%") ? parseFloat(a) / 100 : parseFloat(a));
  const rgb = /^rgba?\(([^)]*)\)$/.exec(s);
  if (rgb) {
    const p = rgb[1]!.split(/[\s,/]+/).filter(Boolean);
    if (p.length < 3) return null;
    const c = (x: string) => (x.endsWith("%") ? parseFloat(x) / 100 : parseFloat(x) / 255);
    const out: RGBA = [c(p[0]!), c(p[1]!), c(p[2]!), alpha(p[3])];
    return out.every(Number.isFinite) ? out : null;
  }
  const srgb = /^color\(srgb\s+([^)]*)\)$/.exec(s);
  if (srgb) {
    const p = srgb[1]!.split(/[\s/]+/).filter(Boolean);
    if (p.length < 3) return null;
    const out: RGBA = [parseFloat(p[0]!), parseFloat(p[1]!), parseFloat(p[2]!), alpha(p[3])];
    return out.every(Number.isFinite) ? out : null;
  }
  return null;
}

/** The colour on top painted over the one under it. */
function over(top: RGBA, under: RGBA): RGBA {
  const a = top[3] + under[3] * (1 - top[3]);
  if (a === 0) return [0, 0, 0, 0];
  const ch = (i: 0 | 1 | 2) => (top[i] * top[3] + under[i] * under[3] * (1 - top[3])) / a;
  return [ch(0), ch(1), ch(2), a];
}

function luminance(c: RGBA): number {
  const lin = (v: number) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
  return 0.2126 * lin(c[0]) + 0.7152 * lin(c[1]) + 0.0722 * lin(c[2]);
}

/** The WCAG contrast ratio of two opaque colours, from 1 to 21. */
export function contrast(a: RGBA, b: RGBA): number {
  const la = luminance(a);
  const lb = luminance(b);
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05);
}

/** The colour as #RRGGBB, its alpha left out. */
export function hex(c: RGBA): string {
  const byte = (v: number) => Math.round(Math.min(1, Math.max(0, v)) * 255).toString(16).toUpperCase().padStart(2, "0");
  return `#${byte(c[0])}${byte(c[1])}${byte(c[2])}`;
}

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
    const role = e.getAttribute("data-role");
    if (role) s += `[data-role="${role}"]`;
    const weight = e.getAttribute("data-weight");
    if (weight) s += `[data-weight="${weight}"]`;
    return s;
  };
  const parts = [one(el)];
  const classed = el.parentElement?.closest('[class*="mi-"]:not(.mi)') ?? null;
  const role = el.parentElement?.closest("[data-role]") ?? null;
  if (within(classed, host) && (!role || role.contains(classed))) parts.unshift(one(classed));
  if (within(role, host)) parts.unshift(`[data-role="${role.getAttribute("data-role")}"]`);
  const preview = el.closest(".mi-preview");
  return parts.join(" ") + (within(preview, host) ? " in an item's preview" : "");
}

/** Whether the element is in an item's preview inside the host, or is one. */
function inPreview(el: Element, host: Element): boolean {
  return within(el.closest(".mi-preview"), host);
}

/** Whether a person can see the element: displayed, not hidden, not wholly transparent. */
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
 * Every colour of each gradient of a background image, or null when the
 * image is anything but gradients: a picture, which is not measured.
 */
function gradientStops(image: string): RGBA[] | null {
  if (!image.includes("gradient(") || /\b(url|image-set|image|element|cross-fade|paint)\(/.test(image) || image.includes("color-mix(")) {
    return null;
  }
  const stops = (image.match(/rgba?\([^)]*\)|color\(srgb[^)]*\)|\btransparent\b|#[0-9a-f]{6,8}\b/gi) ?? []).map(parseColour);
  if (!stops.length || stops.some((s) => s === null)) return null;
  return stops as RGBA[];
}

/** What may be behind an element: each colour it may be, or the element that holds a picture. */
type Behind = { colours: RGBA[] } | { picture: Element };

/** The colours, without one that differs from another by less than a 255th in each channel. */
function distinct(colours: RGBA[]): RGBA[] {
  const seenKeys = new Set<string>();
  return colours.filter((c) => {
    const key = c.map((v) => Math.round(v * 255)).join(",");
    if (seenKeys.has(key)) return false;
    seenKeys.add(key);
    return true;
  });
}

/**
 * Works out, and keeps for the drawing, what is behind each element: from the
 * element up to the host, every background colour and every stop of every
 * background gradient, painted over one another, down to the host's
 * background, and white under a host that is not opaque.
 */
function backdrop(host: Element): (e: Element) => Behind {
  const known = new Map<Element, Behind>();
  const of = (e: Element): Behind => {
    const got = known.get(e);
    if (got) return got;
    const cs = getComputedStyle(e);
    let stops: RGBA[] | null = null;
    if (cs.backgroundImage !== "none") {
      stops = gradientStops(cs.backgroundImage);
      if (!stops) {
        const b = { picture: e };
        known.set(e, b);
        return b;
      }
    }
    const colour = parseColour(cs.backgroundColor) ?? [0, 0, 0, 0];
    let under: RGBA[];
    if (colour[3] >= 1) {
      under = [colour];
    } else {
      const parent = e === host ? null : e.parentElement;
      if (parent) {
        const pb = of(parent);
        if ("picture" in pb) {
          known.set(e, pb);
          return pb;
        }
        under = pb.colours;
      } else {
        under = [WHITE];
      }
      if (colour[3] > 0) under = under.map((u) => over(colour, u));
    }
    if (stops) {
      const s = stops;
      under = distinct(under.flatMap((u) => s.map((stop) => over(stop, u))));
    }
    const b = { colours: under };
    known.set(e, b);
    return b;
  };
  return of;
}

/** The opacity of the element and every ancestor up to the host, multiplied, kept for the drawing. */
function opacities(host: Element): (e: Element) => number {
  const known = new Map<Element, number>();
  const of = (e: Element): number => {
    const got = known.get(e);
    if (got !== undefined) return got;
    const own = parseFloat(getComputedStyle(e).opacity);
    const parent = e === host ? null : e.parentElement;
    const value = (Number.isFinite(own) ? own : 1) * (parent ? of(parent) : 1);
    known.set(e, value);
    return value;
  };
  return of;
}

/** The worst contrast of the colour over each of the backgrounds, with the background that gives it. */
function worst(fg: RGBA, backgrounds: RGBA[]): { ratio: number; fg: RGBA; bg: RGBA } {
  let out = { ratio: Infinity, fg, bg: WHITE };
  for (const bg of backgrounds) {
    const painted = over(fg, bg);
    const ratio = contrast(painted, bg);
    if (ratio < out.ratio) out = { ratio, fg: painted, bg };
  }
  return out;
}

/** The floor for text of the size and weight: 3 at 24 pixels, or 18.66 and bold; else 4.5. */
function floorFor(cs: CSSStyleDeclaration): number {
  const size = parseFloat(cs.fontSize);
  const weight = parseInt(cs.fontWeight, 10);
  return size >= 24 || (size >= 18.66 && weight >= 700) ? LARGE_TEXT : TEXT;
}

/** The text nodes of the host that hold words, each with its element. */
function texts(host: HTMLElement): { node: Text; el: Element }[] {
  const out: { node: Text; el: Element }[] = [];
  const walker = document.createTreeWalker(host, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    const el = n.parentElement;
    if (el && n.nodeValue && n.nodeValue.trim()) out.push({ node: n as Text, el });
  }
  return out;
}

/**
 * Reads every piece of text a person can see in the host, the words in each
 * text box, and the placeholder of each empty one, against what is behind it. Text
 * in a control that is disabled is left out. Text in front of a picture is
 * not measured: notMeasured says where, once for each element with the
 * picture.
 */
export function readTexts(host: HTMLElement): { readings: TextReading[]; notMeasured: string[] } {
  const behind = backdrop(host);
  const opacity = opacities(host);
  const readings: TextReading[] = [];
  const pictures = new Set<Element>();
  const read = (el: Element, text: string, cs: CSSStyleDeclaration, colour: string) => {
    const b = behind(el);
    if ("picture" in b) {
      pictures.add(b.picture);
      return;
    }
    const fg = parseColour(colour);
    if (!fg) return;
    const faded: RGBA = [fg[0], fg[1], fg[2], fg[3] * opacity(el)];
    const w = worst(faded, b.colours);
    readings.push({ text, ratio: w.ratio, need: floorFor(cs), fg: hex(w.fg), bg: hex(w.bg), at: describe(el, host) });
  };
  for (const { node, el } of texts(host)) {
    if (disabled(el) || !seen(el)) continue;
    const cs = getComputedStyle(el);
    const fill = cs.getPropertyValue("-webkit-text-fill-color");
    read(el, words(node.nodeValue ?? ""), cs, fill && parseColour(fill) ? fill : cs.color);
  }
  const boxes = 'input:not([type="radio"], [type="checkbox"], [type="hidden"], [type="button"], [type="submit"]), textarea';
  for (const field of host.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>(boxes)) {
    if (disabled(field) || !seen(field)) continue;
    if (field.value.trim()) {
      read(field, words(field.value), getComputedStyle(field), getComputedStyle(field).color);
    } else if (field.placeholder.trim()) {
      const cs = getComputedStyle(field, "::placeholder");
      read(field, `placeholder ${words(field.placeholder)}`, cs, cs.color);
    }
  }
  return { readings, notMeasured: [...pictures].map((p) => `text in front of a picture at ${describe(p, host)}`) };
}

/** One shadow of a box-shadow, in pixels. */
interface Shadow {
  colour: RGBA;
  x: number;
  y: number;
  blur: number;
  spread: number;
  inset: boolean;
}

/** The shadows of a computed box-shadow. */
function shadows(value: string): Shadow[] {
  if (!value || value === "none") return [];
  const parts: string[] = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < value.length; i++) {
    const c = value[i];
    if (c === "(") depth++;
    else if (c === ")") depth--;
    else if (c === "," && depth === 0) {
      parts.push(value.slice(start, i));
      start = i + 1;
    }
  }
  parts.push(value.slice(start));
  const out: Shadow[] = [];
  for (const part of parts) {
    const m = /rgba?\([^)]*\)|color\(srgb[^)]*\)/.exec(part);
    const colour = m ? parseColour(m[0]) : null;
    if (!colour) continue;
    const rest = part.replace(m![0], " ");
    const [x = 0, y = 0, blur = 0, spread = 0] = (rest.match(/-?[\d.]+px/g) ?? []).map(parseFloat);
    out.push({ colour, x, y, blur, spread, inset: /\binset\b/.test(rest) });
  }
  return out;
}

/** What a person calls the control: its kind and its words. */
function controlName(el: HTMLElement): string {
  if (el instanceof HTMLInputElement && (el.type === "radio" || el.type === "checkbox")) {
    return `${el.type} "${words(el.closest("label")?.textContent ?? el.value)}"`;
  }
  if (el instanceof HTMLButtonElement) return `button "${words(el.textContent ?? "")}"`;
  const field = el as HTMLInputElement;
  const label = field.labels?.[0]?.textContent ?? field.getAttribute("aria-label") ?? field.name;
  return `field "${words(label ?? "")}"`;
}

/**
 * The controls a person finds by their shape: every field, every radio
 * button and checkbox, and every button with no fill of its own that is not
 * quiet (a quiet action is found by its words, which are measured as text).
 */
function shapedControls(host: HTMLElement): HTMLElement[] {
  return [...host.querySelectorAll<HTMLElement>("input, textarea, select, button")].filter((el) => {
    if (el instanceof HTMLInputElement && el.type === "hidden") return false;
    if (disabled(el) || !seen(el)) return false;
    if (!(el instanceof HTMLButtonElement)) return true;
    const cs = getComputedStyle(el);
    const fill = parseColour(cs.backgroundColor);
    const unfilled = (!fill || fill[3] === 0) && cs.backgroundImage === "none";
    return unfilled && el.dataset.weight !== "quiet";
  });
}

/**
 * Measures each control a person finds by its shape against what is behind
 * it: at least one whole edge holds 3, or its own fill differs from what is
 * behind it by 3. An edge is a side of its border with a width and a visible
 * colour, its outline, or a box-shadow with no blur and a spread or offset of
 * a pixel or more. A finding names the strongest edge and the fill.
 */
function edgeFindings(host: HTMLElement, behind: (e: Element) => Behind): { findings: Finding[]; notMeasured: string[] } {
  const findings: Finding[] = [];
  const notMeasured: string[] = [];
  for (const el of shapedControls(host)) {
    const outside = el.parentElement && el !== host ? behind(el.parentElement) : { colours: [WHITE] };
    if ("picture" in outside) {
      notMeasured.push(`a control in front of a picture at ${describe(outside.picture, host)}`);
      continue;
    }
    const cs = getComputedStyle(el);
    const fill = parseColour(cs.backgroundColor) ?? [0, 0, 0, 0];
    const edges: { colour: RGBA; onFill: boolean }[] = [];
    for (const side of ["top", "right", "bottom", "left"]) {
      const width = parseFloat(cs.getPropertyValue(`border-${side}-width`));
      const style = cs.getPropertyValue(`border-${side}-style`);
      const colour = parseColour(cs.getPropertyValue(`border-${side}-color`));
      if (width > 0 && style !== "none" && style !== "hidden" && colour && colour[3] > 0) edges.push({ colour, onFill: true });
    }
    const outline = parseColour(cs.outlineColor);
    if (cs.outlineStyle !== "none" && parseFloat(cs.outlineWidth) > 0 && outline && outline[3] > 0) edges.push({ colour: outline, onFill: false });
    for (const s of shadows(cs.boxShadow)) {
      if (s.blur === 0 && s.colour[3] > 0 && (s.spread >= 1 || Math.abs(s.x) >= 1 || Math.abs(s.y) >= 1)) {
        edges.push({ colour: s.colour, onFill: s.inset });
      }
    }
    let worstCase: { edge: number; edgeColour: RGBA | null; fill: number; bg: RGBA } | null = null;
    for (const bg of outside.colours) {
      const filled = over(fill, bg);
      const fillRatio = contrast(filled, bg);
      let edge = 0;
      let edgeColour: RGBA | null = null;
      for (const e of edges) {
        const painted = over(e.colour, e.onFill ? filled : bg);
        const r = contrast(painted, bg);
        if (r > edge) {
          edge = r;
          edgeColour = painted;
        }
      }
      if (fillRatio >= EDGE || edge >= EDGE) continue;
      if (!worstCase || Math.max(edge, fillRatio) < Math.max(worstCase.edge, worstCase.fill)) {
        worstCase = { edge, edgeColour, fill: fillRatio, bg };
      }
    }
    if (worstCase) {
      const edge = worstCase.edgeColour ? `strongest edge ${shown(worstCase.edge)} (${hex(worstCase.edgeColour)} on ${hex(worstCase.bg)})` : `no edge (on ${hex(worstCase.bg)})`;
      findings.push({
        kind: "edge",
        message: `${controlName(el)} ${edge}, fill ${shown(worstCase.fill)}; needs an edge or a fill of ${EDGE} at ${describe(el, host)}`,
      });
    }
  }
  return { findings, notMeasured };
}

/**
 * The contrast findings of the host: every piece of text under its floor
 * (readTexts), and every control a person finds by its shape whose edges and
 * fill are all under 3 against what is behind it.
 */
export function contrastFindings(host: HTMLElement): { findings: Finding[]; notMeasured: string[] } {
  const { readings, notMeasured } = readTexts(host);
  const findings: Finding[] = readings
    .filter((r) => r.ratio < r.need)
    .map((r) => ({ kind: "contrast", message: `"${r.text}" ${shown(r.ratio)}, needs ${r.need} (${r.fg} on ${r.bg}) at ${r.at}` }));
  const edges = edgeFindings(host, backdrop(host));
  return { findings: [...findings, ...edges.findings], notMeasured: [...notMeasured, ...edges.notMeasured] };
}

/** A size in pixels to a tenth. */
function px(n: number): string {
  return String(Math.round(n * 10) / 10);
}

/**
 * The elements that stick out of the host's sides and hold none that does:
 * where a sideways scroll comes from.
 */
function stickingOut(host: HTMLElement): Element[] {
  const box = host.getBoundingClientRect();
  const out = (e: Element) => {
    const r = e.getBoundingClientRect();
    return r.right > box.right + 1 || r.left < box.left - 1;
  };
  const all = [...host.querySelectorAll("*")].filter((e) => !inPreview(e, host) && out(e));
  return all.filter((e) => !all.some((o) => o !== e && e.contains(o)));
}

/**
 * The fit findings of the host, as drawn at its width:
 * - sideways: the host scrolls sideways;
 * - clipped: an element that holds text and hides or clips its overflow is
 *   larger inside than its box, unless it cuts its text on purpose with an
 *   ellipsis or a line clamp;
 * - target: a button, link, field, or the label of a radio button or
 *   checkbox, is under 44 by 44 pixels;
 * - small: text under 12 pixels.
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
    const cs = getComputedStyle(el);
    const clipsX = /hidden|clip/.test(cs.overflowX);
    const clipsY = /hidden|clip/.test(cs.overflowY);
    const control = el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement || el instanceof HTMLSelectElement;
    if ((clipsX || clipsY) && !control && el.textContent?.trim() && seen(el)) {
      const wide = clipsX && el.scrollWidth > el.clientWidth + 1;
      const tall = clipsY && el.scrollHeight > el.clientHeight + 1;
      const clamp = cs.getPropertyValue("-webkit-line-clamp");
      const clamped = (clamp !== "" && clamp !== "none") || ((cs.getPropertyValue("line-clamp") || "none") !== "none");
      const ellipsis = cs.textOverflow === "ellipsis";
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
        const name = choice || !(el instanceof HTMLButtonElement || el instanceof HTMLAnchorElement)
          ? controlName(el)
          : `"${words(el.textContent ?? "")}"`;
        out.push({
          kind: "target",
          message: `target ${name} is ${px(r.width)} by ${px(r.height)} pixels, needs ${TARGET} by ${TARGET}, at ${describe(target, host)}`,
        });
      }
    }
  }
  for (const { node, el } of texts(host)) {
    if (inPreview(el, host) || !seen(el)) continue;
    const size = parseFloat(getComputedStyle(el).fontSize);
    if (size < SMALLEST_TEXT) {
      out.push({ kind: "small", message: `text of ${px(size)} pixels, needs ${SMALLEST_TEXT}: "${words(node.nodeValue ?? "")}" at ${describe(el, host)}` });
    }
  }
  return out;
}

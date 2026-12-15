// Reads a colour the way getComputedStyle writes it, in any of the forms
// Chrome gives (rgb, hsl, hwb, lab, lch, oklab, oklch and color() in the
// common spaces), into sRGB clipped to its gamut, and works out contrast.

/** A colour in sRGB, each channel and the alpha from 0 to 1. */
export type RGBA = readonly [number, number, number, number];

export const WHITE: RGBA = [1, 1, 1, 1];
export const CLEAR: RGBA = [0, 0, 0, 0];

type M3 = readonly [readonly [number, number, number], readonly [number, number, number], readonly [number, number, number]];
type V3 = [number, number, number];

function times(m: M3, v: V3): V3 {
  return [
    m[0][0] * v[0] + m[0][1] * v[1] + m[0][2] * v[2],
    m[1][0] * v[0] + m[1][1] * v[1] + m[1][2] * v[2],
    m[2][0] * v[0] + m[2][1] * v[1] + m[2][2] * v[2],
  ];
}

/** XYZ (D65) to linear sRGB. */
const XYZ_TO_SRGB: M3 = [
  [3.2409699419045226, -1.537383177570094, -0.4986107602930034],
  [-0.9692436362808796, 1.8759675015077202, 0.04155505740717559],
  [0.05563007969699366, -0.20397695888897652, 1.0569715142428786],
];
/** Linear display-p3 to XYZ (D65). */
const P3_TO_XYZ: M3 = [
  [0.4865709486482162, 0.26566769316909306, 0.1982172852343625],
  [0.2289745640697488, 0.6917385218365064, 0.079286914093745],
  [0, 0.04511338185890264, 1.043944368900976],
];
/** XYZ D50 to XYZ D65, Bradford. */
const D50_TO_D65: M3 = [
  [0.9554734527042182, -0.023098536874261423, 0.0632593086610217],
  [-0.028369706963208136, 1.0099954580058226, 0.021041398966943008],
  [0.012314001688319899, -0.020507696433477912, 1.3303659366080753],
];
const D50: V3 = [0.3457 / 0.3585, 1, (1 - 0.3457 - 0.3585) / 0.3585];

/** The sRGB transfer, both ways, keeping the sign. */
function toLinear(c: number): number {
  const a = Math.abs(c);
  return Math.sign(c) * (a <= 0.04045 ? a / 12.92 : ((a + 0.055) / 1.055) ** 2.4);
}
function fromLinear(c: number): number {
  const a = Math.abs(c);
  return Math.sign(c) * (a <= 0.0031308 ? 12.92 * a : 1.055 * a ** (1 / 2.4) - 0.055);
}

const clip = (v: number) => Math.min(1, Math.max(0, v));

/** Linear sRGB to sRGB, clipped to the gamut. */
function fromLinearRGB(v: V3): V3 {
  return [clip(fromLinear(v[0])), clip(fromLinear(v[1])), clip(fromLinear(v[2]))];
}

function labToXYZd50(l: number, a: number, b: number): V3 {
  const k = 24389 / 27;
  const e = 216 / 24389;
  const fy = (l + 16) / 116;
  const fx = a / 500 + fy;
  const fz = fy - b / 200;
  const x = fx ** 3 > e ? fx ** 3 : (116 * fx - 16) / k;
  const y = l > k * e ? fy ** 3 : l / k;
  const z = fz ** 3 > e ? fz ** 3 : (116 * fz - 16) / k;
  return [x * D50[0], y * D50[1], z * D50[2]];
}

function oklabToLinear(l: number, a: number, b: number): V3 {
  const l_ = (l + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m_ = (l - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s_ = (l - 0.0894841775 * a - 1.291485548 * b) ** 3;
  return [
    4.0767416621 * l_ - 3.3077115913 * m_ + 0.2309699292 * s_,
    -1.2684380046 * l_ + 2.6097574011 * m_ - 0.3413193965 * s_,
    -0.0041960863 * l_ - 0.7034186147 * m_ + 1.707614701 * s_,
  ];
}

function hslToRGB(h: number, s: number, l: number): V3 {
  const f = (n: number) => {
    const k = (n + h / 30) % 12;
    const a = s * Math.min(l, 1 - l);
    return l - a * Math.max(-1, Math.min(k - 3, 9 - k, 1));
  };
  return [f(0), f(8), f(4)];
}

/** One argument: its number, and whether it was a percentage. "none" is 0. */
interface Arg {
  n: number;
  pct: boolean;
  text: string;
}

function arg(text: string): Arg | null {
  if (text === "none") return { n: 0, pct: false, text };
  const m = /^(-?[\d.]+(?:e[-+]?\d+)?)(%|deg|rad|grad|turn)?$/.exec(text);
  if (!m) return null;
  const n = parseFloat(m[1]!);
  if (!Number.isFinite(n)) return null;
  switch (m[2]) {
    case "%":
      return { n, pct: true, text };
    case "rad":
      return { n: (n * 180) / Math.PI, pct: false, text };
    case "grad":
      return { n: n * 0.9, pct: false, text };
    case "turn":
      return { n: n * 360, pct: false, text };
    default:
      return { n, pct: false, text };
  }
}

/** A percentage or a number scaled so 100% is full. */
const scaled = (a: Arg, full: number) => (a.pct ? (a.n / 100) * full : a.n);

/**
 * Reads a colour as getComputedStyle gives it, into sRGB clipped to the
 * gamut: #RRGGBB(AA), transparent, rgb(), rgba(), hsl(), hsla(), hwb(),
 * lab(), lch(), oklab(), oklch(), and color() in srgb, srgb-linear,
 * display-p3, xyz, xyz-d65 and xyz-d50. null for anything else: a caller
 * must then say it cannot measure, never guess.
 */
export function parseColour(css: string): RGBA | null {
  const s = css.trim().toLowerCase();
  if (s === "transparent") return CLEAR;
  const h = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})?$/.exec(s);
  if (h) {
    const n = (x: string) => parseInt(x, 16) / 255;
    return [n(h[1]!), n(h[2]!), n(h[3]!), h[4] ? n(h[4]) : 1];
  }
  const f = /^([a-z-]+)\(([^()]*)\)$/.exec(s);
  if (!f) return null;
  const name = f[1]!;
  let body = f[2]!.trim();
  let space = "";
  if (name === "color") {
    const sp = /^([a-z0-9-]+)\s+(.*)$/.exec(body);
    if (!sp) return null;
    space = sp[1]!;
    body = sp[2]!;
  }
  const [main, slash] = body.split("/");
  let parts = main!.trim().split(/[\s,]+/).filter(Boolean);
  let alphaText = slash?.trim();
  if (alphaText === undefined && parts.length === 4 && /^(rgba?|hsla?)$/.test(name)) {
    alphaText = parts[3];
    parts = parts.slice(0, 3);
  }
  if (parts.length !== 3) return null;
  const a = parts.map(arg);
  if (a.some((x) => x === null)) return null;
  const [p0, p1, p2] = a as [Arg, Arg, Arg];
  let alpha = 1;
  if (alphaText !== undefined) {
    const al = arg(alphaText);
    if (!al) return null;
    alpha = clip(scaled(al, 1));
  }
  let rgb: V3;
  switch (name) {
    case "rgb":
    case "rgba":
      rgb = [scaled(p0, 255) / 255, scaled(p1, 255) / 255, scaled(p2, 255) / 255];
      break;
    case "hsl":
    case "hsla":
      rgb = hslToRGB(((p0.n % 360) + 360) % 360, scaled(p1, 100) / 100, scaled(p2, 100) / 100);
      break;
    case "hwb": {
      const w = scaled(p1, 100) / 100;
      const b = scaled(p2, 100) / 100;
      if (w + b >= 1) {
        const g = w / (w + b);
        rgb = [g, g, g];
      } else {
        rgb = hslToRGB(((p0.n % 360) + 360) % 360, 1, 0.5).map((c) => c * (1 - w - b) + w) as V3;
      }
      break;
    }
    case "lab":
      rgb = fromLinearRGB(times(XYZ_TO_SRGB, times(D50_TO_D65, labToXYZd50(scaled(p0, 100), scaled(p1, 125), scaled(p2, 125)))));
      break;
    case "lch": {
      const c = scaled(p1, 150);
      const hue = (p2.n * Math.PI) / 180;
      rgb = fromLinearRGB(times(XYZ_TO_SRGB, times(D50_TO_D65, labToXYZd50(scaled(p0, 100), c * Math.cos(hue), c * Math.sin(hue)))));
      break;
    }
    case "oklab":
      rgb = fromLinearRGB(oklabToLinear(scaled(p0, 1), scaled(p1, 0.4), scaled(p2, 0.4)));
      break;
    case "oklch": {
      const c = scaled(p1, 0.4);
      const hue = (p2.n * Math.PI) / 180;
      rgb = fromLinearRGB(oklabToLinear(scaled(p0, 1), c * Math.cos(hue), c * Math.sin(hue)));
      break;
    }
    case "color": {
      const v: V3 = [scaled(p0, 1), scaled(p1, 1), scaled(p2, 1)];
      switch (space) {
        case "srgb":
          rgb = v;
          break;
        case "srgb-linear":
          rgb = fromLinearRGB(v);
          break;
        case "display-p3":
          rgb = fromLinearRGB(times(XYZ_TO_SRGB, times(P3_TO_XYZ, v.map(toLinear) as V3)));
          break;
        case "xyz":
        case "xyz-d65":
          rgb = fromLinearRGB(times(XYZ_TO_SRGB, v));
          break;
        case "xyz-d50":
          rgb = fromLinearRGB(times(XYZ_TO_SRGB, times(D50_TO_D65, v)));
          break;
        default:
          return null;
      }
      break;
    }
    default:
      return null;
  }
  const out: RGBA = [clip(rgb[0]), clip(rgb[1]), clip(rgb[2]), alpha];
  return out.every(Number.isFinite) ? out : null;
}

/** The colour on top painted over the one under it. */
export function over(top: RGBA, under: RGBA): RGBA {
  const a = top[3] + under[3] * (1 - top[3]);
  if (a === 0) return CLEAR;
  const ch = (i: 0 | 1 | 2) => (top[i] * top[3] + under[i] * under[3] * (1 - top[3])) / a;
  return [ch(0), ch(1), ch(2), a];
}

/** The colour with its alpha multiplied. */
export function faded(c: RGBA, by: number): RGBA {
  return [c[0], c[1], c[2], c[3] * by];
}

/** The relative luminance of a colour, its alpha left out. */
export function luminance(c: RGBA): number {
  return 0.2126 * toLinear(c[0]) + 0.7152 * toLinear(c[1]) + 0.0722 * toLinear(c[2]);
}

/** The WCAG contrast ratio of two opaque colours, from 1 to 21. */
export function contrast(a: RGBA, b: RGBA): number {
  const la = luminance(a);
  const lb = luminance(b);
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05);
}

/** The colour as #RRGGBB, its alpha left out. */
export function hex(c: RGBA): string {
  const byte = (v: number) => Math.round(clip(v) * 255).toString(16).toUpperCase().padStart(2, "0");
  return `#${byte(c[0])}${byte(c[1])}${byte(c[2])}`;
}

/**
 * Every colour written in a value such as a background-image or a
 * box-shadow, in order, each with where it is in the value. A colour that
 * cannot be read is returned as text, so the caller can name it.
 */
export function coloursIn(value: string): { colour: RGBA | null; text: string; at: number }[] {
  const out: { colour: RGBA | null; text: string; at: number }[] = [];
  const re = /\b(rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(|#[0-9a-f]{3,8}\b|\btransparent\b|\bcurrentcolor\b/gi;
  for (let m = re.exec(value); m; m = re.exec(value)) {
    let text = m[0];
    if (text.endsWith("(")) {
      let depth = 1;
      let i = re.lastIndex;
      while (i < value.length && depth > 0) {
        if (value[i] === "(") depth++;
        else if (value[i] === ")") depth--;
        i++;
      }
      text = value.slice(m.index, i);
      re.lastIndex = i;
    }
    out.push({ colour: parseColour(text), text, at: m.index });
  }
  return out;
}

/** The value split at its commas that are not inside brackets. */
export function splitTop(value: string): string[] {
  const parts: string[] = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < value.length; i++) {
    const c = value[i];
    if (c === "(") depth++;
    else if (c === ")") depth--;
    else if (c === "," && depth === 0) {
      parts.push(value.slice(start, i).trim());
      start = i + 1;
    }
  }
  parts.push(value.slice(start).trim());
  return parts.filter(Boolean);
}

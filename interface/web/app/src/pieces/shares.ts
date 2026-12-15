// Shares: how a whole divides, as a pie, bars, one bar in parts, or a
// table. At most eight parts are drawn: past eight, the seven largest and
// other, which holds the rest and whatever of the whole no slice names. The
// share of the period before is drawn only when the data holds it for the
// whole and for every slice.
import "./shares.css";
import { attr, el, picture, svg } from "./dom";
import { fit } from "./fit";
import { number, share } from "./format";
import { SPARE } from "./labels";
import { legend, swatch } from "./legend";
import { alone, empty, table, withPlain, type Column } from "./plainform";
import { isObject, isText } from "./read";
import type { DrawPiece, PieceInput } from "./types";

/** One part drawn: a slice, or other. */
interface Part {
  label: string;
  value: number;
  /** Its share of the whole, 0 to 1. */
  share: number;
  /** Its share of the whole before, when that is drawn. */
  before: number;
  /** Its series colour, 1 to 8; 0 for other, drawn in lineStrong. */
  series: number;
}

interface Shares {
  total: number;
  unit: string;
  parts: Part[];
  /** Whether the share of the period before is drawn. */
  before: boolean;
}

/** The most parts drawn, other among them. */
const MOST = 8;

/** How far, relative to the sum, a whole may fall short of its slices: the error of adding them. */
const SLACK = 1e-9;

/** The least width of each picture: under it the table is drawn alone. */
const LEAST: Record<string, number> = { pie: 240, bars: 280, parts: 280 };

/** The gap between two parts, in pixels: in the bar, and at the pie's rim. */
const GAP = 2;

const isAmount = (v: unknown): v is number => typeof v === "number" && Number.isFinite(v) && v >= 0;

/**
 * The shares, read defensively, with other named by the word given: null
 * when they cannot be read, or when the whole is nothing or less than its
 * slices. A value before that cannot be read, or a whole before less than
 * the slices' values before, leaves the share before undrawn.
 */
function read(data: unknown, other: string): Shares | null {
  if (!isObject(data) || !isAmount(data.total) || !Array.isArray(data.slices) || !data.slices.length) return null;
  if (data.unit !== undefined && typeof data.unit !== "string") return null;
  const slices: { label: string; value: number; before: number | null }[] = [];
  for (const s of data.slices) {
    if (!isObject(s) || !isText(s.label) || !isAmount(s.value)) return null;
    slices.push({ label: s.label, value: s.value, before: isAmount(s.before) ? s.before : null });
  }
  const total = data.total;
  const sum = slices.reduce((a, s) => a + s.value, 0);
  if (total <= 0 || sum - total > SLACK * sum) return null;
  const was = data.before;
  const sumBefore = slices.reduce((a, s) => a + (s.before ?? 0), 0);
  const before = isAmount(was) && was > 0 && slices.every((s) => s.before !== null) && sumBefore - was <= SLACK * sumBefore;
  // What the whole holds beyond its slices, now or in the period before, is
  // other's: other is drawn even when it has nothing now.
  const rest = total - sum > SLACK * total || (before && was - sumBefore > SLACK * was);
  // Past eight, or eight with a rest: the seven largest, in the data's order
  // (of two alike, the first), then other.
  let kept = slices.map((_, i) => i);
  const fold = slices.length > MOST || (slices.length === MOST && rest);
  if (fold) {
    kept = kept.slice().sort((a, b) => slices[b]!.value - slices[a]!.value || a - b).slice(0, MOST - 1).sort((a, b) => a - b);
  }
  const parts: Part[] = kept.map((i, k) => ({ label: slices[i]!.label, value: slices[i]!.value, share: slices[i]!.value / total, before: 0, series: k + 1 }));
  if (fold || rest) {
    const value = Math.max(0, total - parts.reduce((a, p) => a + p.value, 0));
    parts.push({ label: other, value, share: value / total, before: 0, series: 0 });
  }
  if (before) {
    kept.forEach((i, k) => (parts[k]!.before = slices[i]!.before! / was));
    // Other's share before is what the named parts leave.
    if (parts.length > kept.length) parts.at(-1)!.before = Math.max(0, 1 - parts.slice(0, kept.length).reduce((a, p) => a + p.before, 0));
  }
  return { total, unit: typeof data.unit === "string" ? data.unit : "", parts, before };
}

/** A part's colour: its series, or lineStrong for other. */
const colourOf = (p: Part) => (p.series ? `mi-series${p.series}` : "mi-other");


export const shares: DrawPiece = (input: PieceInput) => {
  const { words, piece, option } = input;
  const word = (w: string) => words[w] ?? w;
  const root = el("div", "mi-shares");
  let data = read(input.data, word("other"));
  /** Whether the picture is drawn: null until fit tells. */
  let on: boolean | null = null;
  let width = 0;
  /** What is kept from one drawing to the next: the picture's box, and the box of the table, in its details or alone. */
  let frame: { on: boolean; drawn: HTMLElement | null; plain: HTMLElement } | null = null;
  /** The data the table was last built from: a new width keeps the table. */
  let tabled: Shares | null = null;

  /** The root's font size, in pixels: sizes grow with the text. */
  const rem = () => parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;

  const was = (p: Part) => `${word("before")}: ${share(p.before)}`;

  /** The plain form: a row a part, other last; the share before when it is drawn. */
  const tableOf = (d: Shares) => {
    const columns: Column[] = [{ label: word("part") }, { label: d.unit || piece.label, numeric: true }, { label: word("share"), numeric: true }];
    if (d.before) columns.push({ label: word("before"), numeric: true });
    return table(columns, d.parts.map((p) => {
      const row = [p.label, number(p.value, undefined, true), share(p.share)];
      if (d.before) row.push(share(p.before));
      return row;
    }));
  };

  /** The legend: a part's swatch, label, value and share, and its share before; flat, the entries side by side. */
  const legendOf = (d: Shares, flat: boolean) => {
    const key = el("div", "mi-shares-legend-box");
    const list = el("ul", flat ? "mi-shares-legend mi-shares-flat" : "mi-shares-legend");
    for (const p of d.parts) {
      const entry = el("li", "mi-shares-entry");
      const figures = el("span", "mi-shares-figures");
      figures.append(el("span", "mi-shares-value", number(p.value, undefined, true)), el("span", "mi-shares-share", share(p.share)));
      entry.append(swatch(p.series ? { label: p.label, series: p.series } : { label: p.label, other: true }), el("span", "mi-shares-name", p.label), figures);
      if (d.before) entry.append(el("span", "mi-shares-was", was(p)));
      list.append(entry);
    }
    key.append(list);
    return key;
  };

  /** A full pie from twelve o'clock clockwise, a sliver of nothing between parts; the whole under it, the legend beside it or under it. */
  const pie = (box: HTMLElement, d: Shares) => {
    const most = Math.round(12.5 * rem());
    const size = Math.max(1, width >= 480 ? Math.min(most, Math.round(0.4 * width)) : Math.min(width, most));
    const r = size / 2;
    const pic = picture(size, size, "mi-pie");
    const drawn = d.parts.filter((p) => p.value > 0);
    if (drawn.length === 1) {
      pic.append(svg("circle", { cx: r, cy: r, r, "data-mark": "slice", class: colourOf(drawn[0]!) }));
    } else {
      const gap = GAP / r;
      const turn = 2 * Math.PI - gap * drawn.length;
      const sum = drawn.reduce((a, p) => a + p.value, 0);
      const at = (angle: number) => `${attr(r + r * Math.cos(angle))} ${attr(r + r * Math.sin(angle))}`;
      let a = -Math.PI / 2;
      for (const p of drawn) {
        const sweep = (turn * p.value) / sum;
        pic.append(svg("path", {
          d: `M${attr(r)} ${attr(r)}L${at(a)}A${attr(r)} ${attr(r)} 0 ${sweep > Math.PI ? 1 : 0} 1 ${at(a + sweep)}Z`,
          "data-mark": "slice", class: colourOf(p),
        }));
        a += sweep + gap;
      }
    }
    const whole = el("div", "mi-shares-whole");
    const total = el("p", "mi-shares-total");
    total.append(el("span", "mi-shares-total-number", number(d.total, undefined, true)));
    if (d.unit) total.append("\u00a0", el("span", "mi-shares-total-unit", d.unit));
    whole.append(pic, total);
    box.replaceChildren(whole, legendOf(d, false));
    oneLine(total);
  };

  /**
   * The whole on one line: its type steps down to fit its box, never under
   * the body size (the stylesheet's clamp); only a whole too long even then
   * wraps, between its number and its unit, never inside the number.
   */
  const oneLine = (figure: HTMLElement) => {
    figure.style.removeProperty("--mi-fit");
    figure.removeAttribute("data-wrap");
    const room = figure.clientWidth;
    const wide = figure.scrollWidth;
    if (wide <= room) return;
    const size = parseFloat(getComputedStyle(figure).fontSize);
    // The share of the size that fits, less 2%, to the half pixel.
    figure.style.setProperty("--mi-fit", `${Math.floor(((size * room) / wide) * 0.98 * 2) / 2}px`);
    if (figure.scrollWidth > figure.clientWidth) figure.setAttribute("data-wrap", "");
  };

  /** A bar a part, from zero on one scale: its name first, its value and share at its end, the share before a thin marker across it. */
  const bars = (box: HTMLElement, d: Shares) => {
    const thick = Math.max(16, Math.round(rem()));
    const over = 4;
    const height = thick + 2 * over;
    const rows = d.parts.map((p) => {
      const row = el("div", "mi-shares-row");
      const track = el("div", "mi-shares-track");
      const end = el("span", "mi-shares-end");
      const figure = el("span", "mi-shares-figure");
      figure.append(el("span", "mi-shares-end-number", number(p.value, undefined, true)), " · ", el("span", "mi-shares-end-number", share(p.share)));
      end.append(figure);
      const later = d.before ? el("span", "mi-shares-was", was(p)) : null;
      if (later) end.append(" ", later);
      track.append(end);
      row.append(el("span", "mi-shares-name", p.label), track);
      return { row, track, end, figure, later };
    });
    const list = el("div", "mi-shares-rows");
    list.style.setProperty("--mi-shares-bar", `${height}px`);
    list.append(...rows.map((r) => r.row));
    const key = d.before ? [legend([{ label: piece.label, series: 1 }, { label: word("before"), marker: true }])] : [];
    box.replaceChildren(...key, list);
    // One read of every end's widths, on one line and with the share before
    // under the figure; then the bars on a scale that leaves the widest end
    // its line, or half the width when that is less.
    const ends = rows.map(({ figure, later }) => {
      const f = figure.getBoundingClientRect();
      const w = later?.getBoundingClientRect();
      // On one line when the two boxes share a line: they overlap from top to bottom (their tops differ with the font).
      const line = !w ? f.width : w.top < f.bottom && f.top < w.bottom ? Math.max(w.right, f.right) - Math.min(w.left, f.left) : Infinity;
      return { line: Math.ceil(line) + SPARE, stack: Math.ceil(Math.max(f.width, w?.width ?? 0)) + SPARE };
    });
    const gap = parseFloat(getComputedStyle(rows[0]!.track).columnGap) || 8;
    const room = Math.max(1, width - Math.min(Math.max(...ends.map((e) => e.line)), Math.round(width / 2)) - gap - 1);
    const most = Math.max(...d.parts.map((p) => Math.max(p.value, d.before ? p.before * d.total : 0)));
    const at = (v: number) => (most > 0 ? (v / most) * room : 0);
    rows.forEach(({ track, end }, i) => {
      const p = d.parts[i]!;
      end.style.setProperty("--mi-end", String(ends[i]!.stack));
      const length = at(p.value);
      const mark = d.before ? Math.max(1, at(p.before * d.total)) : 0;
      const w = Math.ceil(Math.max(length, d.before ? mark + 1 : 0));
      if (w < 1) return;
      const pic = picture(w, height, "mi-shares-bar");
      // Where the marker crosses the bar, the bar leaves a pixel of nothing
      // either side of it, so the marker shows on any bar, other's too; a
      // piece of bar under a pixel wide beside the gap is left out.
      const crossed = d.before && mark - 2 < length;
      const spans = crossed ? [[0, mark - 2], [mark + 2, length]].filter(([a, b]) => b! - a! >= 1) : length > 0 ? [[0, length]] : [];
      if (spans.length) {
        pic.append(svg("path", { d: spans.map(([a, b]) => `M${attr(a!)} ${over}H${attr(b!)}V${over + thick}H${attr(a!)}Z`).join(""), "data-mark": "bar", class: colourOf(p) }));
      }
      if (d.before) pic.append(svg("line", { x1: attr(mark), x2: attr(mark), y1: 1, y2: height - 1, "data-mark": "ref", class: "mi-marker" }));
      track.prepend(pic);
    });
  };

  /** A bar in parts at the width, each part as wide as its share, two pixels apart. */
  const strip = (d: Shares, of: (p: Part) => number, height: number, className: string) => {
    const pic = picture(width, height, className);
    const drawn = d.parts.filter((p) => of(p) > 0);
    const room = Math.max(0, width - GAP * (drawn.length - 1));
    let x = 0;
    for (const p of drawn) {
      const w = room * of(p);
      pic.append(svg("rect", { x: attr(x), y: 0, width: attr(w), height, "data-mark": "slice", class: colourOf(p) }));
      x += w + GAP;
    }
    return pic;
  };

  /** One bar in parts, the bar before thinner under it, the legend under both. */
  const parts = (box: HTMLElement, d: Shares) => {
    const tall = Math.max(24, Math.round(1.75 * rem()));
    const sum = d.parts.reduce((a, p) => a + p.value, 0);
    const out: Element[] = [strip(d, (p) => p.value / sum, tall, "mi-shares-strip")];
    if (d.before) {
      out.push(el("p", "mi-shares-strip-label", word("before")), strip(d, (p) => p.before, Math.round(tall / 2), "mi-shares-strip mi-shares-strip-before"));
    }
    out.push(legendOf(d, true));
    box.replaceChildren(...out);
  };

  const render = () => {
    if (!data) {
      frame = null;
      root.replaceChildren(empty(piece.empty));
      return;
    }
    if (on === null) return;
    if (!frame || frame.on !== on) {
      const plain = el("div", "mi-shares-table");
      if (on) {
        const drawn = el("div", `mi-shares-chart mi-shares-${option}`);
        root.replaceChildren(withPlain(drawn, plain, word("table")));
        frame = { on, drawn, plain };
      } else {
        root.replaceChildren(alone(plain));
        frame = { on, drawn: null, plain };
      }
      tabled = null;
    }
    if (tabled !== data) {
      frame.plain.replaceChildren(tableOf(data));
      tabled = data;
    }
    if (frame.drawn) (option === "bars" ? bars : option === "parts" ? parts : pie)(frame.drawn, data);
  };

  const fitted = fit(root, LEAST[option] ?? LEAST.bars!, (picture, w) => {
    on = picture;
    width = w;
    render();
  }, !(option in LEAST));
  render();

  return {
    element: root,
    update(next) {
      data = read(next, word("other"));
      render();
    },
    destroy() {
      fitted.destroy();
    },
  };
};


// Figures: counters and small charts of one period, as tiles and a chart,
// one big number, small charts, or a table. The change from the period
// before, its dashed line and the choice of period are drawn only when the
// data holds them.
import "./figures.css";
import { el, picture, svg } from "./dom";
import { fit } from "./fit";
import { numbers } from "./format";
import { SPARE, apart, labelLayer, place, ring, writeLabels } from "./labels";
import { legend, type LegendEntry } from "./legend";
import { alone, empty, table, withPlain, type Column } from "./plainform";
import { readout, type Point as Spot, type Readout } from "./readout";
import { ticks, type Scale } from "./scale";
import type { DrawPiece, PieceInput } from "./types";

type Value = number | null;

interface Point {
  at: string;
  value: Value;
}

interface Counter {
  label: string;
  value: Value;
  unit: string;
  before: Value;
  better: string;
}

interface Series {
  id: string;
  label: string;
  unit: string;
  points: Point[];
  before: Point[] | null;
}

interface Period {
  id: string;
  counters: (Counter & { id: string })[];
  series: Series[];
}

interface Figures {
  language:string;
  rememberPeriod: boolean;
  first: string;
  periods: Period[];
}

/** The periods, in the order a flow lists them. */
const PERIODS = ["day", "week", "month", "quarter", "twelve-months"];

/** The least width of a picture: under it the tables are drawn alone. */
const LEAST = 280;

/** The space between a plot and its labels, and the radius of a line's last dot, in pixels. */
const GAP = 8;
const DOT = 4;

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);
const isText = (v: unknown): v is string => typeof v === "string" && v !== "";

/** A value: a finite number, or null for a missing one (absent too). Undefined when it cannot be read. */
function valueOf(v: unknown): Value | undefined {
  if (v === undefined || v === null) return null;
  return typeof v === "number" && Number.isFinite(v) ? v : undefined;
}

/** A unit: none, or words. Undefined when it cannot be read. */
function unitOf(v: unknown): string | undefined {
  if (v === undefined) return "";
  return typeof v === "string" ? v : undefined;
}

/** Each entry read, or null when any cannot be; none when absent. */
function each<T>(v: unknown, read: (x: unknown) => T | null): T[] | null {
  if (v === undefined) return [];
  if (!Array.isArray(v)) return null;
  const out: T[] = [];
  for (const x of v) {
    const got = read(x);
    if (got === null) return null;
    out.push(got);
  }
  return out;
}

function readPoint(v: unknown): Point | null {
  if (!isObject(v) || typeof v.at !== "string") return null;
  const value = valueOf(v.value);
  return value === undefined ? null : { at: v.at, value };
}

function readCounter(v: unknown): Period["counters"][number] | null {
  if (!isObject(v) || !isText(v.id) || !isText(v.label)) return null;
  const value = valueOf(v.value);
  const before = valueOf(v.before);
  const unit = unitOf(v.unit);
  const better = v.better === undefined ? "" : v.better;
  if (value === undefined || before === undefined || unit === undefined || (better !== "" && better !== "up" && better !== "down")) return null;
  return { id: v.id, label: v.label, value, unit, before, better };
}

function readSeries(v: unknown): Series | null {
  if (!isObject(v) || !isText(v.id) || !isText(v.label)) return null;
  const unit = unitOf(v.unit);
  const points = each(v.points, readPoint);
  const before = v.before === undefined ? [] : each(v.before, readPoint);
  if (unit === undefined || !points || !points.length || !before) return null;
  return { id: v.id, label: v.label, unit, points, before: before.length === points.length && hasValue(before) ? before : null };
}

/** The figures, read defensively: null when they cannot be read. */
function read(data: unknown): Figures | null {
  if (!isObject(data) || !Array.isArray(data.periods)) return null;
  const periods: Period[] = [];
  for (const p of data.periods) {
    if (!isObject(p) || typeof p.id !== "string" || !PERIODS.includes(p.id) || periods.some((q) => q.id === p.id)) return null;
    const counters = each(p.counters, readCounter);
    const series = each(p.series, readSeries);
    if (!counters || !series) return null;
    periods.push({ id: p.id, counters, series });
  }
  if (!periods.length) return null;
  const first = periods.some((p) => p.id === data.period) ? (data.period as string) : periods[0]!.id;
  let language="en";
  if(typeof data.language==="string"&&data.language.length<=64) {
    try{language=Intl.NumberFormat.supportedLocalesOf(data.language)[0]??language}catch{}
  }
  return { language,first, periods, rememberPeriod: data.rememberPeriod === true };
}

/** The change from the period before, as a whole percentage of it, and its tone; null when it cannot be told. */
function changeOf(c: Counter,change:ReturnType<typeof numbers>["change"]): { text: string; tone: string } | null {
  if (c.value === null || c.before === null || c.before <= 0) return null;
  const by = Math.round(((c.value - c.before) / Math.abs(c.before)) * 100);
  const tone = by === 0 || !c.better ? "quiet" : (by > 0) === (c.better === "up") ? "success" : "problem";
  return { text: change(by, "%"), tone };
}

/** The change as an element, or nothing when there is none. */
function changeElement(c: Counter,change:ReturnType<typeof numbers>["change"]): HTMLElement[] {
  const got = changeOf(c,change);
  if (!got) return [];
  const e = el("span", "mi-change", got.text);
  e.dataset.tone = got.tone;
  return [e];
}

/**
 * The series one axis holds: the first, then each of the same unit as those
 * held whose largest value is neither under a fifth of theirs nor theirs
 * under a fifth of its.
 */
function oneAxis(series: readonly Series[]): number[] {
  const most = (s: Series) => Math.max(0, ...s.points.map((p) => Math.abs(p.value ?? 0)));
  const held: number[] = [];
  series.forEach((s, i) => {
    if (held.every((j) => series[j]!.unit === s.unit && most(s) * 5 >= most(series[j]!) && most(series[j]!) * 5 >= most(s))) held.push(i);
  });
  return held;
}

/** The last point that has a value, by its index, or -1. */
function lastKnown(points: readonly Point[]): number {
  for (let i = points.length - 1; i >= 0; i--) if (points[i]!.value !== null) return i;
  return -1;
}

/** Whether a period before has a value to draw. */
const hasValue = (points: readonly Point[] | null) => !!points?.some((p) => p.value !== null);

/** The points with no neighbour: alone between missing ones, a path would not show them. */
function lone(points: readonly Spot[]): number[] {
  return points.flatMap((p, i) => (p && !points[i - 1] && !points[i + 1] ? [i] : []));
}

/** A path through the points, broken where one is missing. */
function pathOf(points: readonly Spot[]): string {
  let d = "";
  let drawing = false;
  for (const p of points) {
    if (!p) {
      drawing = false;
      continue;
    }
    d += `${drawing ? "L" : "M"}${Math.round(p.x * 100) / 100} ${Math.round(p.y * 100) / 100}`;
    drawing = true;
  }
  return d;
}

/** One chart: its series by their index in the period, and the elements kept from one drawing to the next. */
interface Chart {
  root: HTMLElement;
  series: number[];
  small: boolean;
  label: HTMLElement | null;
  figure: HTMLElement | null;
  legend: HTMLElement;
  plot: HTMLElement;
  ticks: HTMLElement;
  ends: HTMLElement;
  times: HTMLElement;
  labelledBy: string;
  readout: Readout | null;
  picture: SVGSVGElement | null;
  scale: Scale;
  /** The series drawn, for the readout's words. */
  drawn: Series[];
}

/** One tile, or one row of the hero's: its label, figure and change. */
interface Shown {
  figure: HTMLElement;
  change: HTMLElement;
}

export const figures: DrawPiece = (input: PieceInput) => {
  const { words, piece, idPrefix } = input;
  const word = (w: string) => words[w] ?? w;
  const root = el("div", "mi-figures");
  const body = el("div", "mi-figures-body");
  root.append(body);
  let data = read(input.data);
  let {number,change,moneyTick}=numbers(data?.language);
  let chosen = data?.first ?? "";
  let control: HTMLFieldSetElement | null = null;
  /** Whether the picture is drawn: null until fit tells. */
  let pictureOn: boolean | null = null;
  let width = 0;
  /** What was built, for which period's shape, and its parts. */
  let built: { key: string; charts: Chart[]; shown: Shown[]; tables: HTMLElement } | null = null;
  /** The period whose words are in what was built: a new width alone draws the pictures again, not the words. */
  let filled: Period | null = null;
  let charts = 0;

  /** The root's font size, in pixels: the heights grow with the text. */
  const rem = () => parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;

  const periodNow = (): Period | null => data?.periods.find((p) => p.id === chosen) ?? null;

  const onChoose = (e: Event) => {
    const t = e.target as HTMLInputElement;
    if (!t.checked || !data?.periods.some((p) => p.id === t.value)) return;
    chosen = t.value;
    render();
    if (!input.inert && data.rememberPeriod) input.act("selectPeriod", {period:chosen});
  };

  /** The choice of period: drawn for two periods or more, kept while they stay the same. */
  const syncControl = () => {
    const ids = data && (periodNow()?.counters.length || periodNow()?.series.length) ? data.periods.map((p) => p.id) : [];
    if (ids.length < 2) {
      control?.remove();
      control = null;
      return;
    }
    const had = control ? [...control.querySelectorAll("input")].map((i) => i.value) : [];
    if (!control || had.join() !== ids.join()) {
      const focused = control?.contains(document.activeElement) ? (document.activeElement as HTMLInputElement).value : null;
      const next = el("fieldset", "mi-choice mi-figures-period");
      const options = el("div", "mi-options");
      for (const id of ids) {
        const option = el("label", "mi-option");
        const radio = el("input");
        radio.type = "radio";
        radio.name = `${idPrefix}period`;
        radio.value = id;
        option.append(radio, el("span", undefined, word(id)));
        options.append(option);
      }
      next.append(el("legend", undefined, word("period")), options);
      if (!input.inert) next.addEventListener("change", onChoose);
      if (control) control.replaceWith(next);
      else root.prepend(next);
      control = next;
      // The radio that had the focus keeps it; if its period went, the one now chosen takes it.
      if (focused) (next.querySelector<HTMLInputElement>(`input[value="${focused}"]`) ?? next.querySelector<HTMLInputElement>(`input[value="${chosen}"]`))?.focus();
    }
    for (const radio of control.querySelectorAll("input")) radio.checked = radio.value === chosen;
  };

  /** A chart of the series, by their index in the period; small in a card. */
  const makeChart = (series: number[], small: boolean, head: boolean, figure: boolean): Chart => {
    const id = `${idPrefix}chart${charts++}`;
    const chart = el("div", small ? "mi-chart mi-chart-small" : "mi-chart");
    const label = head ? el("p", "mi-chart-label") : null;
    if (label) {
      label.id = `${id}-label`;
      chart.append(label);
    }
    const figureEl = figure ? el("span", "mi-figure") : null;
    if (figureEl) chart.append(figureEl);
    const legendBox = el("div", "mi-chart-legend");
    legendBox.id = `${id}-legend`;
    const plot = el("div", "mi-plot");
    const tickBox = labelLayer("mi-chart-ticks");
    const ends = labelLayer("mi-chart-ends");
    const times = el("div", "mi-chart-times");
    times.setAttribute("aria-hidden", "true");
    plot.append(tickBox, ends);
    chart.append(legendBox, plot, times);
    return {
      root: chart, series, small, label, figure: figureEl, legend: legendBox, plot, ticks: tickBox, ends, times,
      labelledBy: label ? label.id : `${idPrefix}heading ${legendBox.id}`,
      readout: null, picture: null, scale: ticks([]), drawn: [],
    };
  };

  /** A counter's tile: its label, figure and change. */
  const makeTile = (counter: string, selected?: string): [HTMLElement, Shown] => {
    const tile = el("li", "mi-tile");
    const shown = { figure: el("span", "mi-figure"), change: el("span", "mi-tile-change") };
    const label = el("span", "mi-tile-label");
    if (selected) {
      const button = el("button", "mi-counter-button");
      button.type = "button";
      button.setAttribute("aria-pressed", String(selected === counter));
      button.addEventListener("click", () => {
        if (selected !== counter) input.act("selectCounter", { counter });
      });
      button.append(label, shown.figure, shown.change);
      tile.append(button);
    } else tile.append(label, shown.figure, shown.change);
    return [tile, shown];
  };

  /** Builds the drawing for the period's shape: its tiles, charts and tables, empty. */
  const build = (period: Period, key: string, onAxis: number[]) => {
    for (const c of built?.charts ?? []) c.readout?.destroy();
    const tablesBox = el("div", "mi-figures-tables");
    const made: Chart[] = [];
    const shown: Shown[] = [];
    const option = input.option;
    if (!pictureOn) {
      body.replaceChildren(alone(tablesBox));
      built = { key, charts: made, shown, tables: tablesBox };
      return;
    }
    // No class here holds the word "picture": the measurement sorts a note
    // it cannot measure by the words in it, the element's classes among them.
    const pictureBox = el("div", `mi-figures-drawn mi-figures-${option}`);
    const counters = period.counters;
    const tiles = (list: number[]) => {
      if (!list.length) return;
      const ul = el("ul", "mi-tiles");
      const active = period.series.length === 1 ? period.series[0]?.id : undefined;
      const selectable = !input.inert && data?.rememberPeriod && counters.length > 1 && counters.some((c) => c.id === active);
      for (const index of list) {
        const [tile, s] = makeTile(counters[index]!.id, selectable ? active : undefined);
        ul.append(tile);
        shown.push(s);
      }
      pictureBox.append(ul);
    };
    if (option === "hero") {
      const hero = el("div", "mi-hero");
      if (counters.length) {
        const big = el("div", "mi-hero-figure");
        const s = { figure: el("span", "mi-figure"), change: el("span", "mi-tile-change") };
        big.append(el("span", "mi-hero-label"), s.figure, s.change);
        hero.append(big);
        shown.push(s);
      }
      if (period.series.length) {
        const c = makeChart([0], false, true, false);
        made.push(c);
        hero.append(c.root);
      }
      pictureBox.append(hero);
      if (counters.length > 1) {
        const rows = el("dl", "mi-facts mi-figures-rows");
        for (let i = 1; i < counters.length; i++) {
          const row = el("div", "mi-fact");
          const s = { figure: el("span", "mi-figure"), change: el("span", "mi-tile-change") };
          const dd = el("dd");
          dd.append(s.figure, s.change);
          row.append(el("dt"), dd);
          rows.append(row);
          shown.push(s);
        }
        pictureBox.append(rows);
      }
    } else if (option === "grid") {
      tiles(counters.map((_, i) => i));
      if (period.series.length) {
        const cards = el("div", "mi-cards");
        for (const i of period.series.keys()) {
          const c = makeChart([i], true, true, true);
          const card = el("div", "mi-card");
          card.append(c.root);
          cards.append(card);
          made.push(c);
        }
        pictureBox.append(cards);
      }
    } else {
      tiles(counters.map((_, i) => i));
      if (period.series.length) {
        // One axis: the first series and those of its unit and a like scale;
        // the others are in the tables, and a card each in small charts.
        const c = makeChart(onAxis, false, onAxis.length === 1, false);
        made.push(c);
        pictureBox.append(c.root);
      }
    }
    body.replaceChildren(withPlain(pictureBox, tablesBox, word("table")));
    built = { key, charts: made, shown, tables: tablesBox };
  };

  /** The tables of the period: its counters, then its series. */
  const tablesOf = (period: Period): HTMLElement[] => {
    const out: HTMLElement[] = [];
    if (period.counters.length) {
      const before = period.counters.some((c) => c.before !== null);
      const columns: Column[] = [{ label: piece.label }, { label: word(period.id), numeric: true }];
      if (before) columns.push({ label: word("before"), numeric: true }, { label: word("change"), numeric: true });
      out.push(table(columns, period.counters.map((c) => {
        const row = [c.label, number(c.value, c.unit, true)];
        if (before) row.push(c.before === null ? "" : number(c.before, c.unit, true), changeOf(c,change)?.text ?? "");
        return row;
      })));
    }
    if (period.series.length) {
      const columns: Column[] = [{ label: word("when") }];
      for (const s of period.series) {
        columns.push({ label: s.label, numeric: true });
        if (s.before) columns.push({ label: `${s.label} · ${word("before")}`, numeric: true });
      }
      const length = Math.max(...period.series.map((s) => s.points.length));
      const rows: string[][] = [];
      for (let i = 0; i < length; i++) {
        const row = [period.series.find((s) => s.points[i])?.points[i]?.at ?? ""];
        for (const s of period.series) {
          const at = (p: Point[]) => (p[i] ? number(p[i]!.value, s.unit, true) : "");
          row.push(at(s.points));
          if (s.before) {
            const label = s.before[i]?.at;
            row.push(label && label !== s.points[i]?.at ? label + " · " + at(s.before) : at(s.before));
          }
        }
        rows.push(row);
      }
      out.push(table(columns, rows));
    }
    return out;
  };

  /** Puts the period's words in what was built: figures, changes, labels, legends, times and tables. */
  const fill = (period: Period) => {
    if (!built) return;
    const counters = period.counters;
    const labels = built.shown.length ? counters : [];
    built.shown.forEach((s, i) => {
      const c = labels[i]!;
      s.figure.textContent = number(c.value, c.unit);
      s.change.replaceChildren(...changeElement(c,change));
      if (data?.rememberPeriod && c.before !== null) {
        const previous = el("span", "mi-prior-total", word("before") + " " + number(c.before,c.unit));
        s.change.append(previous);
      }
      const label = s.figure.previousElementSibling ?? s.figure.closest(".mi-fact")?.querySelector("dt");
      if (label) label.textContent = c.label;
    });
    for (const c of built.charts) {
      const drawn = c.series.map((i) => period.series[i]!).filter(Boolean);
      c.drawn = drawn;
      if (c.label) {
        c.label.textContent = drawn[0]?.label ?? "";
        // Beside a big number of the same name the heading would say it
        // twice: it is hidden, and still names the plot.
        c.label.hidden = input.option === "hero" && counters[0]?.label === drawn[0]?.label;
      }
      if (c.figure) {
        // The newest value known, with its time: the newest time may have none.
        const s = drawn[0]!;
        const last = lastKnown(s.points);
        c.figure.replaceChildren(number(last < 0 ? null : s.points[last]!.value, s.unit));
        if (last >= 0) c.figure.append(el("span", "mi-figure-at", ` · ${s.points[last]!.at}`));
      }
      const entries: LegendEntry[] = drawn.length > 1 || (data?.rememberPeriod && drawn.some(s => hasValue(s.before))) ? drawn.map((s, k) => ({ label: s.label, series: (c.series[k]! % 8) + 1, line: true })) : [];
      if (drawn.some((s) => hasValue(s.before))) entries.push({ label: word("before"), before: true });
      c.legend.replaceChildren(...(entries.length ? [legend(entries)] : []));
      const values = drawn.flatMap((s) => [...s.points, ...(s.before ?? [])].map((p) => p.value));
      const tall = c.small ? 6 : 10.5;
      const height = Math.max(c.small ? 96 : 168, Math.round(tall * rem()));
      const lineHeight = 1.5 * rem() * 0.875;
      c.scale = ticks(values, { count: Math.min(5, Math.max(3, 1 + Math.floor(height / (2 * lineHeight)))) });
      writeLabels(c.ticks, c.scale.ticks.map((t) => moneyTick(t,drawn[0]?.unit ?? "") ?? number(t)));
      writeLabels(c.ends, drawn.flatMap((s) => {
        const last = lastKnown(s.points);
        return last < 0 ? [] : [number(s.points[last]!.value, s.unit)];
      }));
      const length = Math.max(0, ...drawn.map((s) => s.points.length));
      const longest = drawn.find((s) => s.points.length === length);
      const at = (i: number) => el("span", undefined, longest?.points[i]?.at ?? "");
      const marks = length > 2 ? [0, Math.floor((length - 1) / 2), length - 1] : length === 2 ? [0, 1] : [0];
      c.times.replaceChildren(...(longest ? marks.map(at) : []));
    }
    built.tables.replaceChildren(...tablesOf(period));
  };

  /**
   * Steps the figures' type down to fit their boxes, the tiles, the rows and
   * the cards each together: measured all at once, then sized. A figure too
   * long even at the body's size may wrap.
   */
  const fitFigures = () => {
    const figures = [...root.querySelectorAll<HTMLElement>(".mi-figure")];
    for (const f of figures) {
      f.style.removeProperty("--mi-fit");
      f.removeAttribute("data-wrap");
    }
    const sizes = figures.map((f) => ({
      f,
      group: f.parentElement?.closest(".mi-tiles, .mi-figures-rows, .mi-cards") ?? f,
      share: f.scrollWidth > f.clientWidth ? f.clientWidth / f.scrollWidth : 1,
      size: parseFloat(getComputedStyle(f).fontSize),
    }));
    const least = new Map<Element, number>();
    for (const s of sizes) least.set(s.group, Math.min(least.get(s.group) ?? 1, s.share));
    const stepped = sizes.filter((s) => least.get(s.group)! < 1);
    for (const s of stepped) s.f.style.setProperty("--mi-fit", `${Math.floor(s.size * least.get(s.group)! * 0.98 * 2) / 2}px`);
    for (const s of stepped) if (s.f.scrollWidth > s.f.clientWidth) s.f.setAttribute("data-wrap", "");
  };

  /** Draws each chart's picture at its width: measured all at once, then drawn. */
  const drawCharts = () => {
    if (!built?.charts.length) return;
    for (const c of built.charts) ring(c.plot);
    const unit = rem();
    const pad = Math.round(0.75 * unit);
    // The chart of the tiles is as wide as the piece: it takes the width
    // handed. One beside the big number, or in a card, takes its own box's.
    const own = input.option === "hero" || input.option === "grid";
    const widths = built.charts.map((c) => Math.max(1, own ? c.root.clientWidth : width));
    // The end labels where they are measured, as wide as they may be; then
    // one read of every size.
    built.charts.forEach((c, k) => {
      c.root.style.setProperty("--mi-end-most", String(Math.round(0.35 * widths[k]!)));
      for (const e of c.ends.children) (e as HTMLElement).style.setProperty("--mi-x", "0");
    });
    const sizes = built.charts.map((c) => ({
      ticks: Math.max(0, ...[...c.ticks.children].map((e) => (e as HTMLElement).offsetWidth)),
      ends: [...c.ends.children].map((e) => [(e as HTMLElement).offsetWidth, (e as HTMLElement).offsetHeight] as const),
    }));
    built.charts.forEach((c, k) => {
      const size = sizes[k]!;
      const w = widths[k]!;
      const height = Math.max(c.small ? 96 : 168, Math.round((c.small ? 6 : 10.5) * unit));
      const endWidth = size.ends.length ? Math.max(...size.ends.map(([x]) => x)) + SPARE : 0;
      const left = size.ticks + GAP;
      const right = Math.max(left + 1, w - (endWidth ? endWidth + GAP : DOT));
      const top = pad;
      const bottom = height - pad;
      const length = Math.max(0, ...c.drawn.map((s) => s.points.length));
      const x = (i: number) => (length <= 1 ? (left + right) / 2 : left + ((right - left) * i) / (length - 1));
      const y = (v: number) => top + (1 - c.scale.at(v)) * (bottom - top);
      const spots = (points: readonly Point[]): Spot[] => points.map((p, i) => (p.value === null ? null : { x: x(i), y: y(p.value) }));
      const pic = picture(w, height, "mi-chart-lines");
      for (const t of c.scale.ticks) {
        pic.append(svg("line", { x1: left, x2: right, y1: y(t), y2: y(t), "data-guide": "grid", class: "mi-grid" }));
      }
      // The period before, under every line: dashed where it has two values
      // side by side, a dot where a value is alone; nothing with none.
      for (const s of c.drawn) {
        if (!hasValue(s.before)) continue;
        const before = spots(s.before!);
        const d = pathOf(before);
        if (d.includes("L")) pic.append(svg("path", { d, "data-mark": "ref", class: "mi-before" }));
        for (const i of lone(before)) pic.append(svg("circle", { cx: before[i]!.x, cy: before[i]!.y, r: 2, "data-mark": "dot", class: "mi-before" }));
      }
      const lines = c.drawn.map((s) => spots(s.points));
      const ys: number[] = [];
      const xs: number[] = [];
      c.drawn.forEach((s, j) => {
        const colour = `mi-series${(c.series[j]! % 8) + 1}`;
        const last = lastKnown(s.points);
        if (last < 0) return;
        pic.append(svg("path", { d: pathOf(lines[j]!), "data-mark": "line", class: colour }));
        // A point with no neighbour is a dot, so it shows.
        for (const i of lone(lines[j]!)) {
          if (i !== last) pic.append(svg("circle", { cx: lines[j]![i]!.x, cy: lines[j]![i]!.y, r: 2, "data-mark": "dot", class: colour }));
        }
        const end = lines[j]![last]!;
        pic.append(svg("circle", { cx: end.x, cy: end.y, r: DOT - 0.5, "data-mark": "dot", class: `mi-end ${colour}` }));
        ys.push(end.y);
        xs.push(end.x);
      });
      // Each line's last value beside its own dot, the labels kept apart.
      const placed = apart(ys, size.ends.map(([, h]) => h), 0, height);
      [...c.ends.children].forEach((e, j) => place(e as HTMLElement, (xs[j] ?? right) + GAP, placed[j] ?? 0));
      [...c.ticks.children].forEach((e, j) => place(e as HTMLElement, size.ticks, y(c.scale.ticks[j]!), "end"));
      c.times.style.setProperty("--mi-l", String(Math.round(left)));
      c.times.style.setProperty("--mi-r", String(Math.round(w - right)));
      c.picture?.remove();
      c.plot.prepend(pic);
      c.picture = pic;
      if (c.readout) {
        c.readout.update(lines, pic);
      } else {
        c.readout = readout({
          plot: c.plot, picture: pic, labelledBy: c.labelledBy, series: lines, top, bottom,
          colours: c.series.map((i) => (i % 8) + 1),
          says: (s, i) => {
            const series = c.drawn[s]!;
            const p = series.points[i]!;
            const said = `${p.at} · ${series.label} ${number(p.value, series.unit, true)}`;
            const prior = series.before?.[i];
            if (!prior) return said;
            const date = prior.at && prior.at !== p.at ? prior.at + " · " : "";
            return `${said} · ${word("before")} ${date}${number(prior.value, series.unit, true)}`;
          },
        });
        c.plot.before(c.readout.element);
      }
    });
  };

  const render = () => {
    syncControl();
    const period = periodNow();
    if (!data || !period || (!period.counters.length && !period.series.length)) {
      for (const c of built?.charts ?? []) c.readout?.destroy();
      built = null;
      body.replaceChildren(empty(piece.empty));
      return;
    }
    if (pictureOn === null) return;
    const onAxis = oneAxis(period.series);
    const key = [pictureOn, data?.rememberPeriod, period.counters.map((c) => c.id).join(" "), period.series.map((s) => s.id).join(" "), onAxis.join(" ")].join("|");
    // What a person had in what is built again: the focus on a chart's plot
    // or on the tables' summary, and the tables open.
    let had: { chart: number; summary: boolean; open: boolean } | null = null;
    if (built?.key !== key) {
      const focused = document.activeElement;
      const details = body.querySelector("details");
      had = {
        chart: built?.charts.findIndex((c) => c.plot === focused) ?? -1,
        summary: !!details?.querySelector("summary")?.isSameNode(focused),
        open: !!details?.open,
      };
      build(period, key, onAxis);
      filled = null;
    }
    if (filled !== period) fill(period);
    filled = period;
    if (pictureOn) {
      fitFigures();
      drawCharts();
    }
    if (had) {
      const details = body.querySelector("details");
      if (details && had.open) details.open = true;
      const plot = had.chart < 0 ? null : built?.charts[Math.min(had.chart, built.charts.length - 1)]?.plot;
      if (plot) {
        // A plot with no point takes the focus out of the tab order (readout.ts).
        if (!plot.hasAttribute("tabindex")) plot.tabIndex = -1;
        plot.focus();
      } else if (had.summary) details?.querySelector("summary")?.focus();
    }
  };

  const fitted = fit(root, LEAST, (on, w) => {
    pictureOn = on;
    width = w;
    render();
  }, input.option === "table");
  render();

  return {
    element: root,
    update(next) {
      const priorLanguage=data?.language;
      data = read(next);
      if(priorLanguage!==data?.language)({number,change,moneyTick}=numbers(data?.language));
      if (data && (data.rememberPeriod || !data.periods.some((p) => p.id === chosen))) chosen = data.first;
      render();
    },
    destroy() {
      fitted.destroy();
      for (const c of built?.charts ?? []) c.readout?.destroy();
      control?.removeEventListener("change", onChoose);
    },
  };
};

// The figures piece: counters and charts, in its four ways, with the three
// extras drawn only when their data is there.
import { test, ok, same } from "./harness";
import { LOOKS, drawAt, exampleState, noSideways, parts, piecesSettled, targets, unstage, viewWith, type ExampleKind, type LookId } from "./fixtures";
import type { View } from "../src/view";
import type { FlowState } from "../src/state";
import { MISSING } from "../src/pieces/format";

interface Point { at: string; value: number | null }
interface Counter { id: string; label: string; value: number | null; unit?: string; before?: number; better?: "up" | "down" }
interface Series { id: string; label: string; unit?: string; points: Point[]; before?: Point[] }
interface Period { id: "day" | "week" | "month"; counters?: Counter[]; series?: Series[] }
interface Figures { period?: string; periods: Period[] }

const kind = (): ExampleKind => {
  const k = parts.examples.find((x) => x.id === "figures");
  if (!k) throw new Error("no example figures in parts.json");
  return k;
};

/** The sample's data, a fresh copy. */
const sample = (): Figures => JSON.parse(JSON.stringify((kind().state as FlowState).pieces!.figures)) as Figures;

/** The example in the way, in the look. */
function figuresView(way: string, look: LookId = "quiet"): View {
  const k = kind();
  const w = k.ways.find((x) => x.id === way)!;
  return viewWith(w.arrangement, w.id, look, "neutral", `example figures ${way}`, "normal", k.contents);
}

/** The state with the data given, or the sample's. */
function stateWith(data?: unknown): FlowState {
  const s = exampleState(kind());
  return data === undefined ? s : { ...s, pieces: { figures: data } };
}

/** Draws the example in the way at the width, with the data, and returns its host and its piece. */
function drawFigures(way: string, width: number, data?: unknown, look?: LookId, mode?: "light" | "dark") {
  const drawn = drawAt(figuresView(way, look), stateWith(data), width, mode ? { mode } : undefined);
  const box = drawn.host.querySelector<HTMLElement>('.mi-piece[data-role="figures"]');
  ok(box, `${way}: no figures piece`);
  return { ...drawn, box };
}

const texts = (root: ParentNode, selector: string) => [...root.querySelectorAll(selector)].map((e) => e.textContent ?? "");

/** One period of two counters and one series, for the cases. */
function small(change: (p: Period) => void = () => {}): Figures {
  const p: Period = {
    id: "week",
    counters: [
      { id: "visits", label: "Visits", value: 1100, before: 1000, better: "up" },
      { id: "time", label: "Response time", value: 180, unit: "ms", before: 200, better: "down" },
    ],
    series: [{
      id: "visits", label: "Visits",
      points: [{ at: "Mon", value: 100 }, { at: "Tue", value: 200 }, { at: "Wed", value: 300 }],
      before: [{ at: "Mon", value: 90 }, { at: "Tue", value: 150 }, { at: "Wed", value: 250 }],
    }],
  };
  change(p);
  return { periods: [p] };
}

/** The colour the palette's name has in the piece, as the page computes it. */
function colour(box: HTMLElement, name: string): string {
  const probe = document.createElement("span");
  probe.style.setProperty("color", `var(--mi-c-${name})`);
  box.append(probe);
  const c = getComputedStyle(probe).color;
  probe.remove();
  return c;
}

const lines = (root: ParentNode) => [...root.querySelectorAll<SVGPathElement>('path[data-mark="line"]')];
const dashed = (root: ParentNode) => [...root.querySelectorAll<SVGPathElement>('path[data-mark="ref"]')];
const plots = (root: ParentNode) => [...root.querySelectorAll<HTMLElement>(".mi-plot")];

test("figures: the example is in parts.json with its four ways", () => {
  same(kind().ways.map((w) => [w.id, w.label]), [["tiles", "Counters, then a chart"], ["hero", "One big number"], ["grid", "Small charts"], ["table", "A table"]], "the ways");
});

test("figures: tiles draws a tile for each counter, then one chart of the series that share the first's unit and scale, the tables closed under them", () => {
  try {
    const { box } = drawFigures("tiles", 1280);
    same(texts(box, ".mi-tile .mi-tile-label"), ["Visits", "Sign-ins", "Response time", "Errors"], "the tiles' labels");
    same(texts(box, ".mi-tile .mi-figure"), ["12.2K", "260", "182\u00a0ms", "4"], "the figures");
    same(texts(box, ".mi-tile .mi-change"), ["+7%", "−6%", "−6%", "+100%"], "the changes");
    const charts = box.querySelectorAll(".mi-chart");
    same(charts.length, 1, "charts");
    same(lines(charts[0]!).length, 1, "a line for each series on the axis: sign-ins, under a fifth of visits, is not");
    same(dashed(charts[0]!).length, 1, "a dashed line for each of them with a period before");
    same(charts[0]!.querySelector(".mi-chart-label")?.textContent, "Visits", "the heading of a chart of one series");
    same(texts(charts[0]!, ".mi-legend-label"), ["The period before"], "the legend");
    same(texts(box, ".mi-chart-times span"), ["Mon", "Thu", "Sun"], "the first, middle and last times");
    const ticks = texts(box, ".mi-chart-ticks span");
    ok(ticks.length >= 3 && ticks.length <= 5, `${ticks.length} ticks`);
    const details = box.querySelector<HTMLDetailsElement>("details.mi-plain")!;
    ok(details && !details.open, "the tables are not closed under the picture");
    same(details.querySelector("summary")?.textContent, "Show the figures as a table", "the summary");
    same(details.querySelectorAll("table").length, 2, "the tables under the picture");
  } finally {
    unstage();
  }
});

test("figures: hero draws the first counter large beside its chart when wide, under it when not, the others as rows", () => {
  try {
    for (const width of [1280, 420]) {
      const { box } = drawFigures("hero", width);
      const hero = box.querySelector<HTMLElement>(".mi-hero")!;
      ok(hero, `${width}: no hero`);
      same(hero.querySelector(".mi-hero-label")?.textContent, "Visits", `${width}: the hero's label`);
      same(hero.querySelector(".mi-figure")?.textContent, "12.2K", `${width}: the hero's figure`);
      same(hero.querySelector(".mi-change")?.textContent, "+7%", `${width}: the hero's change`);
      const chart = hero.querySelector<HTMLElement>(".mi-chart")!;
      same(chart.querySelector(".mi-chart-label")?.textContent, "Visits", `${width}: the chart's heading`);
      same(lines(chart).length, 1, `${width}: one series`);
      same(texts(chart, ".mi-legend-label"), ["The period before"], `${width}: the legend of one series`);
      const figure = hero.querySelector<HTMLElement>(".mi-hero-figure")!.getBoundingClientRect();
      const plot = chart.getBoundingClientRect();
      const beside = box.clientWidth >= 560;
      same(beside, width === 1280, `${width}: the piece is ${box.clientWidth} wide`);
      ok(beside ? plot.left >= figure.right - 1 && plot.top < figure.bottom : plot.top >= figure.bottom - 1, `${width}: the chart is not ${beside ? "beside" : "under"} the figure`);
      same(texts(box, ".mi-facts dt"), ["Sign-ins", "Response time", "Errors"], `${width}: the rows' labels`);
      same(texts(box, ".mi-facts .mi-figure"), ["260", "182\u00a0ms", "4"], `${width}: the rows' figures`);
      same(texts(box, ".mi-facts .mi-change"), ["−6%", "−6%", "+100%"], `${width}: the rows' changes`);
      noSideways(`hero at ${width}`, box, box.clientWidth);
      ok(chart.querySelector<HTMLElement>(".mi-chart-label")!.hidden, `${width}: the chart's heading repeats the big number's label`);
    }
    const other = drawFigures("hero", 1280, small((p) => (p.series![0]!.label = "Visits by day"))).box;
    const heading = other.querySelector<HTMLElement>(".mi-hero .mi-chart-label")!;
    ok(!heading.hidden && heading.textContent === "Visits by day", "a chart's heading of its own is not shown");
    same(other.querySelector(".mi-plot")!.getAttribute("aria-labelledby"), heading.id, "the plot's label");
  } finally {
    unstage();
  }
});

test("figures: grid draws the counters as tiles, then a card for each series with its newest value and its own chart", () => {
  try {
    const { box } = drawFigures("grid", 1280);
    same(texts(box, ".mi-tile .mi-tile-label"), ["Visits", "Sign-ins", "Response time", "Errors"], "the tiles");
    const cards = [...box.querySelectorAll<HTMLElement>(".mi-card")];
    same(cards.map((c) => c.querySelector(".mi-chart-label")?.textContent), ["Visits", "Sign-ins"], "the cards' labels");
    same(cards.map((c) => c.querySelector(".mi-figure")?.textContent), ["1,438 · Sun", "37 · Sun"], "the cards' newest values, with their time");
    for (const c of cards) {
      same(c.querySelectorAll(".mi-chart").length, 1, "a chart in each card");
      same(lines(c).length, 1, "one series in each card's chart");
      same(texts(c, ".mi-legend-label"), ["The period before"], "each card's legend");
    }
    same(box.querySelectorAll("details.mi-plain table").length, 2, "the tables under the picture");
  } finally {
    unstage();
  }
});

test("figures: table draws the plain form alone, open: the counters, then the series, in the contents' words", () => {
  try {
    const { box } = drawFigures("table", 1280);
    same(box.querySelectorAll("svg, details, .mi-tile, .mi-chart").length, 0, "pictures or a closed table");
    const tables = [...box.querySelectorAll<HTMLTableElement>(".mi-alone table")];
    same(tables.length, 2, "the tables");
    const head = (t: HTMLTableElement) => [...t.tHead!.rows[0]!.cells].map((c) => c.textContent);
    const row = (t: HTMLTableElement, i: number) => [...t.tBodies[0]!.rows[i]!.cells].map((c) => c.querySelector(".mi-cell-value")?.textContent);
    same(head(tables[0]!), ["How the sites did", "7 days", "The period before", "Change"], "the counters' columns");
    same(row(tables[0]!, 0), ["Visits", "12,202", "11,394", "+7%"], "the visits' row");
    same(row(tables[0]!, 2), ["Response time", "182\u00a0ms", "194\u00a0ms", "−6%"], "the response time's row");
    same(head(tables[1]!), ["When", "Visits", "Visits · The period before", "Sign-ins", "Sign-ins · The period before"], "the series' columns");
    same(row(tables[1]!, 0), ["Mon", "1,947", "1,712", "49", "38"], "Monday's row");
    same(row(tables[1]!, 3)[3], MISSING, "a missing point's cell");
    same(tables[1]!.tBodies[0]!.rows.length, 7, "a row for each time");
    const names = [...tables[1]!.tBodies[0]!.rows[0]!.querySelectorAll(".mi-cell-name")].map((e) => e.textContent);
    same(names, ["When", "Visits", "Visits · The period before", "Sign-ins", "Sign-ins · The period before"], "the names of the cells");
    // As blocks, a row is headed by its name alone; each value keeps its column's name.
    const narrow = drawFigures("table", 320).box;
    const shown = (e: Element) => getComputedStyle(e).display !== "none";
    for (const t of narrow.querySelectorAll("table")) {
      const row = t.tBodies[0]!.rows[0]!;
      same([...row.querySelectorAll(".mi-cell-name")].map(shown), [...row.cells].map((_, i) => i > 0), "the names shown in a block");
    }
  } finally {
    unstage();
  }
});

test("figures: a counter with a missing value shows a dash and no change; one with no value before shows no change", () => {
  try {
    const data = small((p) => {
      p.counters![0]!.value = null;
      delete p.counters![1]!.before;
    });
    for (const way of ["tiles", "grid"]) {
      const { box } = drawFigures(way, 1280, data);
      same(texts(box, ".mi-tile .mi-figure"), [MISSING, "180\u00a0ms"], `${way}: the figures`);
      same(box.querySelectorAll(".mi-tile .mi-change").length, 0, `${way}: changes`);
    }
    const { box } = drawFigures("table", 1280, data);
    const rows = [...box.querySelector("table")!.tBodies[0]!.rows].map((r) => [...r.cells].map((c) => c.querySelector(".mi-cell-value")?.textContent));
    same(rows, [["Visits", MISSING, "1,000", ""], ["Response time", "180\u00a0ms", "", ""]], "the counters' table");
    const none = small((p) => {
      for (const c of p.counters!) delete c.before;
    });
    const plainOnly = drawFigures("table", 1280, none).box;
    same(texts(plainOnly, "table:first-of-type thead th"), ["How the sites did", "7 days"], "the columns with no value before");
    const zero = drawFigures("tiles", 1280, small((p) => (p.counters![0]!.before = 0))).box;
    same(texts(zero, ".mi-tile .mi-change"), ["−10%"], "a value before of 0 shows no change");
  } finally {
    unstage();
  }
});

test("figures: better colours a change by its ink, and its sign is in its words", () => {
  try {
    const data = small((p) => {
      p.counters!.push(
        { id: "worse", label: "Errors", value: 12, before: 10, better: "down" },
        { id: "neither", label: "Builds", value: 9, before: 10 },
        { id: "same", label: "Pages", value: 1001, before: 1000, better: "up" },
      );
    });
    const { box } = drawFigures("tiles", 1280, data);
    const changes = [...box.querySelectorAll<HTMLElement>(".mi-tile .mi-change")];
    same(changes.map((c) => c.textContent), ["+10%", "−10%", "+20%", "−10%", "0%"], "the changes");
    const want = ["success", "success", "problem", "textQuiet", "textQuiet"];
    changes.forEach((c, i) => {
      same(getComputedStyle(c).color, colour(box, want[i]!), `${c.textContent}: its ink`);
      ok(/^[+−]|^0%$/.test(c.textContent ?? ""), `${c.textContent}: no sign`);
    });
    same(changes.map((c) => c.dataset.tone), ["success", "success", "problem", "quiet", "quiet"], "the tones");
  } finally {
    unstage();
  }
});

test("figures: a series with no period before has no dashed line and no swatch for it", () => {
  try {
    const data = small((p) => delete p.series![0]!.before);
    for (const way of ["tiles", "hero", "grid"]) {
      const { box } = drawFigures(way, 1280, data);
      same(dashed(box).length, 0, `${way}: dashed lines`);
      same(box.querySelectorAll(".mi-legend").length, 0, `${way}: a legend of one series and nothing before`);
      same(lines(box).length, 1, `${way}: the line`);
    }
    // Of the first's scale, so the two share an axis.
    const two = small((p) => p.series!.push({ id: "sign-ins", label: "Sign-ins", points: [{ at: "Mon", value: 120 }, { at: "Tue", value: 150 }, { at: "Wed", value: 90 }] }));
    const { box } = drawFigures("tiles", 1280, two);
    same(dashed(box).length, 1, "one dashed line of two series");
    same(texts(box, ".mi-legend-label"), ["Visits", "Sign-ins", "The period before"], "the legend");
    const swatches = [...box.querySelectorAll(".mi-legend [data-mark]")].map((m) => m.getAttribute("data-mark"));
    same(swatches, ["line", "line", "ref"], "the swatches");
  } finally {
    unstage();
  }
});

test("figures: one period draws no control; two draw it, the data's period chosen", () => {
  try {
    same(drawFigures("tiles", 1280, small()).box.querySelectorAll("fieldset").length, 0, "a control for one period");
    const { box } = drawFigures("tiles", 1280);
    const set = box.querySelector<HTMLFieldSetElement>("fieldset.mi-choice")!;
    ok(set, "no control for three periods");
    same(set.querySelector("legend")?.textContent, "Period", "its label");
    const radios = [...set.querySelectorAll<HTMLInputElement>('.mi-option input[type="radio"]')];
    same(radios.map((r) => r.closest("label")?.textContent), ["24 hours", "7 days", "30 days"], "its options");
    same(radios.map((r) => r.checked), [false, true, false], "the data's period chosen");
    const data = sample();
    data.periods = data.periods.filter((p) => p.id !== "day");
    delete data.period;
    const firstListed = drawFigures("tiles", 1280, data).box;
    same([...firstListed.querySelectorAll<HTMLInputElement>("input[type=radio]")].map((r) => [r.closest("label")?.textContent, r.checked]),
      [["7 days", true], ["30 days", false]], "the first listed when the data names none");
  } finally {
    unstage();
  }
});

test("figures: choosing a period draws its figures, lines and dashed lines in place, and keeps the focus", () => {
  try {
    const { box, host } = drawFigures("tiles", 1280);
    const chart = box.querySelector(".mi-chart")!;
    const plot = plots(box)[0]!;
    const before = [lines(box).map((p) => p.getAttribute("d")), dashed(box).map((p) => p.getAttribute("d"))];
    const day = box.querySelector<HTMLInputElement>('input[type=radio][value="day"]')!;
    day.focus();
    day.click();
    ok(document.activeElement === day, "the focus is not on the day's radio");
    ok(day.checked, "the day is not chosen");
    ok(box.querySelector(".mi-chart") === chart, "the chart is not drawn in place");
    ok(plots(box)[0] === plot, "the plot is not kept");
    same(texts(box, ".mi-tile .mi-figure"), ["2,139", "50", "178\u00a0ms", "1"], "the day's figures");
    same(texts(box, ".mi-tile .mi-change"), ["+7%", "+2%", "−3%"], "the day's changes: none from a value before of 0");
    same(texts(box, ".mi-chart-times span"), ["00:00", "11:00", "23:00"], "the day's times");
    const after = [lines(box).map((p) => p.getAttribute("d")), dashed(box).map((p) => p.getAttribute("d"))];
    same([after[0]!.length, after[1]!.length], [1, 1], "the lines and dashed lines: visits alone on the axis, sign-ins under a fifth of it");
    ok(after[0]![0] !== before[0]![0] && after[1]![0] !== before[1]![0], "the lines are the week's still");
    same(texts(box, "details table:first-of-type thead th")[1], "24 hours", "the table's period");
    same(host.dataset.pieces, undefined, "data-pieces");
  } finally {
    unstage();
  }
});

test("figures: new data in the same step keeps the chosen period, and falls back when the period is gone", async () => {
  try {
    const { box, drawing, host } = drawFigures("tiles", 1280);
    await piecesSettled(host);
    box.querySelector<HTMLInputElement>('input[type=radio][value="month"]')!.click();
    const data = sample();
    data.periods[2]!.counters![0]!.value = 99;
    drawing.update(stateWith(data));
    same(box.querySelector<HTMLInputElement>("input[type=radio]:checked")?.value, "month", "the period after new data");
    same(texts(box, ".mi-tile .mi-figure")[0], "99", "the new data drawn");
    const without = sample();
    without.periods = without.periods.filter((p) => p.id !== "month");
    drawing.update(stateWith(without));
    same(box.querySelector<HTMLInputElement>("input[type=radio]:checked")?.value, "week", "the data's period when the chosen one is gone");
    same(box.querySelectorAll("input[type=radio]").length, 2, "the options of the new data");
  } finally {
    unstage();
  }
});

test("figures: in an inert drawing the control is drawn and does nothing", () => {
  try {
    const drawn = drawAt(figuresView("tiles"), stateWith(), 1280, { inert: true });
    const box = drawn.host.querySelector<HTMLElement>(".mi-piece")!;
    const radios = [...box.querySelectorAll<HTMLInputElement>("input[type=radio]")];
    same(radios.length, 3, "the control");
    const figures = texts(box, ".mi-tile .mi-figure");
    radios[0]!.checked = true;
    radios[0]!.dispatchEvent(new Event("change", { bubbles: true }));
    same(texts(box, ".mi-tile .mi-figure"), figures, "the figures after a change");
  } finally {
    unstage();
  }
});

test("figures: a missing point breaks the line", () => {
  try {
    const { box } = drawFigures("grid", 1280);
    const signins = lines(box)[1]!;
    same((signins.getAttribute("d")!.match(/M/g) ?? []).length, 2, "the pieces of the line with a missing point");
    same((lines(box)[0]!.getAttribute("d")!.match(/M/g) ?? []).length, 1, "the pieces of a whole line");
  } finally {
    unstage();
  }
});

test("figures: the readout gives the time, the value and its unit, and the value before, by keyboard and by hover", () => {
  try {
    const data = small((p) => (p.series![0]!.unit = "ms"));
    const { box } = drawFigures("tiles", 1280, data);
    const plot = plots(box)[0]!;
    const readout = box.querySelector(".mi-readout")!;
    plot.focus();
    same(readout.textContent, "Mon · Visits 100\u00a0ms · The period before 90\u00a0ms", "on focus");
    plot.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true, cancelable: true }));
    same(readout.textContent, "Tue · Visits 200\u00a0ms · The period before 150\u00a0ms", "after Right");
    plot.blur();
    const pic = plot.querySelector("svg")!.getBoundingClientRect();
    plot.dispatchEvent(new PointerEvent("pointermove", { clientX: pic.right - 2, clientY: pic.top + 2, bubbles: true }));
    same(readout.textContent, "Wed · Visits 300\u00a0ms · The period before 250\u00a0ms", "on hover");
  } finally {
    unstage();
  }
});

test("figures: each plot is one tab stop, and nothing else in a chart takes the focus", () => {
  try {
    for (const way of ["tiles", "hero", "grid"]) {
      const { box } = drawFigures(way, 1280);
      const charts = box.querySelectorAll(".mi-chart");
      ok(charts.length > 0, `${way}: no chart drawn`);
      for (const chart of charts) {
        const stops = [...chart.querySelectorAll<HTMLElement>("[tabindex], button, input, select, a, summary")];
        same(stops.map((s) => s.className), ["mi-plot"], `${way}: the stops in a chart`);
        same(stops[0]!.tabIndex, 0, `${way}: the plot's tabindex`);
        const ids = (stops[0]!.getAttribute("aria-labelledby") ?? "").split(" ").filter(Boolean);
        ok(ids.length > 0 && ids.every((id) => document.getElementById(id)?.textContent), `${way}: the plot's label ${ids.join(" ")}`);
      }
    }
  } finally {
    unstage();
  }
});

test("figures: every line, dot and swatch is a mark, no text is in an svg, and the ends' labels do not overlap", () => {
  try {
    const crowded = small((p) => p.series!.push({ id: "again", label: "Again", points: [{ at: "Mon", value: 110 }, { at: "Tue", value: 210 }, { at: "Wed", value: 301 }] }));
    for (const [way, data] of [["tiles", undefined], ["hero", undefined], ["grid", undefined], ["tiles", crowded]] as const) {
      const { box } = drawFigures(way, 1280, data);
      for (const svg of box.querySelectorAll("svg")) {
        same(svg.getAttribute("aria-hidden"), "true", `${way}: an svg not hidden`);
        same(svg.textContent, "", `${way}: text in an svg`);
        for (const shape of svg.querySelectorAll("*")) {
          ok(shape.hasAttribute("data-mark") !== shape.hasAttribute("data-guide"), `${way}: a ${shape.tagName} is not one of a mark or a guide`);
        }
        same(svg.getAttribute("viewBox"), `0 0 ${svg.getAttribute("width")} ${svg.getAttribute("height")}`, `${way}: drawn at its own scale`);
      }
      for (const chart of box.querySelectorAll(".mi-chart")) {
        const ends = [...chart.querySelectorAll<HTMLElement>(".mi-chart-ends span")].map((e) => e.getBoundingClientRect());
        same(ends.length, chart.querySelectorAll('path[data-mark="line"]').length, `${way}: an end's label for each line`);
        for (const e of chart.querySelectorAll<HTMLElement>(".mi-chart-ends span")) {
          ok(e.offsetHeight < 1.5 * parseFloat(getComputedStyle(e).lineHeight), `${way}: the end's label ${e.textContent} breaks: ${e.offsetHeight} high`);
        }
        ends.sort((a, b) => a.top - b.top);
        for (let i = 1; i < ends.length; i++) ok(ends[i]!.top >= ends[i - 1]!.bottom - 0.5, `${way}: the ends' labels overlap`);
        same(chart.querySelectorAll('circle.mi-end[data-mark="dot"]').length, ends.length, `${way}: a dot at each line's end`);
      }
    }
    const { box } = drawFigures("tiles", 1280, crowded);
    same(texts(box, ".mi-chart-ends span"), ["300", "301"], "the ends' values");
  } finally {
    unstage();
  }
});

test("figures: a card's cursor is drawn in its own series' colour", () => {
  try {
    const { box } = drawFigures("grid", 1280);
    const cards = [...box.querySelectorAll<HTMLElement>(".mi-card")];
    plots(cards[1]!)[0]!.focus();
    const dot = cards[1]!.querySelector<SVGElement>(".mi-cursor-dot");
    ok(dot, "no cursor in the second card");
    same(dot!.getAttribute("class"), "mi-cursor-dot mi-series2", "the second card's cursor");
    same(getComputedStyle(dot!).fill, colour(box, "series2"), "its colour");
  } finally {
    unstage();
  }
});

test("figures: a line whose last point is missing ends at its last known point, its value beside it; a card gives that value with its time", () => {
  try {
    const data = small((p) => {
      p.series![0]!.points[2]!.value = null;
      p.series!.push({ id: "again", label: "Again", points: [{ at: "Mon", value: 110 }, { at: "Tue", value: 210 }, { at: "Wed", value: 301 }] });
    });
    const { box } = drawFigures("tiles", 1280, data);
    const svg = box.querySelector<SVGSVGElement>("svg.mi-chart-lines")!.getBoundingClientRect();
    const dots = [...box.querySelectorAll<SVGCircleElement>("circle.mi-end")].map((d) => Number(d.getAttribute("cx")));
    const ends = [...box.querySelectorAll<HTMLElement>(".mi-chart-ends span")];
    same(ends.map((e) => e.textContent), ["200", "301"], "the ends' values");
    ends.forEach((e, j) => {
      const left = e.getBoundingClientRect().left - svg.left;
      ok(Math.abs(left - (dots[j]! + 8)) <= 1.5, `${e.textContent}: at ${left}, its dot at ${dots[j]}`);
    });
    ok(dots[0]! < dots[1]!, "the dot of the line whose last point is missing is at its last known point");
    unstage();
    const grid = drawFigures("grid", 1280, data).box;
    same(texts(grid, ".mi-card .mi-figure"), ["200 · Tue", "301 · Wed"], "the cards' newest values");
  } finally {
    unstage();
  }
});

test("figures: a period before with no value draws no mark and no swatch; a lone value before is a dot, measured as a mark", () => {
  try {
    const none = small((p) => (p.series![0]!.before = p.series![0]!.before!.map((q) => ({ ...q, value: null }))));
    const empty = drawFigures("tiles", 1280, none).box;
    same(empty.querySelectorAll("svg.mi-chart-lines .mi-before").length, 0, "the marks of a period before with no value");
    same(texts(empty, ".mi-legend-label"), [], "the legend");
    unstage();
    const lone = small((p) => (p.series![0]!.before = [{ at: "Mon", value: null }, { at: "Tue", value: 150 }, { at: "Wed", value: null }]));
    const box = drawFigures("tiles", 1280, lone).box;
    const marks = [...box.querySelectorAll<SVGElement>("svg.mi-chart-lines .mi-before")];
    same(marks.map((m) => [m.tagName, m.getAttribute("data-mark")]), [["circle", "dot"]], "a lone value before");
    same(getComputedStyle(marks[0]!).fill, colour(box, "lineStrong"), "its colour");
    same(texts(box, ".mi-legend-label"), ["The period before"], "its swatch");
  } finally {
    unstage();
  }
});

test("figures: a chart with no value has no tab stop", () => {
  try {
    const none = small((p) => {
      p.series![0]!.points = p.series![0]!.points.map((q) => ({ ...q, value: null }));
      delete p.series![0]!.before;
    });
    const { box } = drawFigures("tiles", 1280, none);
    same(plots(box).length, 1, "the plot");
    same(box.querySelectorAll(".mi-chart [tabindex]").length, 0, "the stops in the chart");
  } finally {
    unstage();
  }
});

test("figures: when new data drops the chosen period while its radio has the focus, the focus moves to the period now chosen", async () => {
  try {
    const { box, drawing, host } = drawFigures("tiles", 1280);
    await piecesSettled(host);
    const month = box.querySelector<HTMLInputElement>('input[type=radio][value="month"]')!;
    month.focus();
    month.click();
    const without = sample();
    without.periods = without.periods.filter((p) => p.id !== "month");
    drawing.update(stateWith(without));
    const focused = document.activeElement as HTMLInputElement | null;
    same([focused?.type, focused?.value, focused?.checked], ["radio", "week", true], "the focus after its period went");
  } finally {
    unstage();
  }
});

/** Whether the element's words lie on one line: each piece of its text in one box, each box after the one before. */
function oneLine(e: Element): boolean {
  const boxes: DOMRect[] = [];
  const walk = document.createTreeWalker(e, NodeFilter.SHOW_TEXT);
  for (let n = walk.nextNode(); n; n = walk.nextNode()) {
    const range = document.createRange();
    range.selectNodeContents(n);
    boxes.push(...[...range.getClientRects()].filter((r) => r.width > 0));
  }
  return boxes.every((r, i) => i === 0 || r.left >= boxes[i - 1]!.right - 1);
}

test("figures: every figure is on one line, in every look, at 1280 and at 390", () => {
  try {
    for (const look of LOOKS) {
      for (const width of [1280, 390]) {
        for (const way of ["tiles", "hero", "grid", "table"]) {
          const { host, box } = drawFigures(way, width, undefined, look);
          const n = `${look} ${way} at ${width}`;
          noSideways(n, host, width);
          box.querySelector<HTMLDetailsElement>("details.mi-plain")?.setAttribute("open", "");
          const figures = [...box.querySelectorAll<HTMLElement>(".mi-figure, .mi-chart-ends > span, .mi-table .mi-number .mi-cell-value")];
          ok(figures.length > 0, `${n}: no figure`);
          for (const e of figures) {
            ok(oneLine(e), `${n}: ${e.className || e.tagName} "${e.textContent}" breaks`);
            if (e.matches(".mi-figure")) ok(e.scrollWidth <= e.clientWidth + 1, `${n}: "${e.textContent}" overflows: ${e.scrollWidth} > ${e.clientWidth}`);
          }
          unstage();
        }
      }
    }
  } finally {
    unstage();
  }
});

test("figures: a figure's type steps down to fit its box, the tiles' together, never under the look's body size", () => {
  try {
    const sizes = (box: HTMLElement) => [...box.querySelectorAll<HTMLElement>(".mi-tile .mi-figure")].map((e) => parseFloat(getComputedStyle(e).fontSize));
    const fits = drawFigures("tiles", 390, small(), "swiss").box;
    const body = (() => {
      const probe = document.createElement("span");
      probe.style.setProperty("font-size", "var(--mi-size-body)");
      fits.append(probe);
      const size = parseFloat(getComputedStyle(probe).fontSize);
      probe.remove();
      return size;
    })();
    const [visits, time] = sizes(fits);
    same(visits, time, "two figures that fit, at the look's size");
    unstage();
    const longer = drawFigures("tiles", 390, small((p) => (p.counters![1]!.unit = "requests")), "swiss").box;
    const stepped = sizes(longer);
    ok(stepped[1]! < time!, `a longer figure in a box as wide steps down: ${stepped[1]} against ${time}`);
    same(stepped[0], stepped[1], "the tiles' figures step down together");
    ok(stepped[1]! >= body - 0.01, `and not under the body size: ${stepped[1]} against ${body}`);
    for (const e of longer.querySelectorAll<HTMLElement>(".mi-tile .mi-figure")) ok(oneLine(e) && e.scrollWidth <= e.clientWidth, `"${e.textContent}" on one line, in its box`);
    unstage();
    const longest = drawFigures("tiles", 390, small((p) => (p.counters![1]!.unit = "requests in all, a day")), "swiss").box;
    const floor = sizes(longest);
    ok(floor.every((s) => s >= body - 0.01), `a figure too long even at the body size stays at it: ${floor}`);
    noSideways("too long a figure", longest, 390);
  } finally {
    unstage();
  }
});

test("figures: one axis holds only series of one unit and a like scale, and the legend follows", () => {
  try {
    const points = (values: number[]) => values.map((value, i) => ({ at: ["Mon", "Tue", "Wed"][i]!, value }));
    const cases: [string, Series, string[]][] = [
      ["a series like the first", { id: "again", label: "Again", points: points([110, 210, 301]) }, ["Visits", "Again", "The period before"]],
      ["a series of another unit", { id: "time", label: "Response time", unit: "ms", points: points([120, 210, 300]) }, ["The period before"]],
      ["a series under a fifth of the first", { id: "few", label: "Few", points: points([10, 20, 59]) }, ["The period before"]],
      ["a series at a fifth of the first", { id: "some", label: "Some", points: points([10, 20, 60]) }, ["Visits", "Some", "The period before"]],
      ["a series five times the first", { id: "more", label: "More", points: points([500, 1000, 1500]) }, ["Visits", "More", "The period before"]],
      ["a series over five times the first", { id: "most", label: "Most", points: points([500, 1000, 1501]) }, ["The period before"]],
    ];
    for (const [name, series, legend] of cases) {
      const { box } = drawFigures("tiles", 1280, small((p) => p.series!.push(series)));
      const chart = box.querySelector<HTMLElement>(".mi-chart")!;
      same(texts(chart, ".mi-legend-label"), legend, `${name}: the legend`);
      same(lines(chart).length, legend.length - 1 || 1, `${name}: the lines`);
      same(box.querySelectorAll("details.mi-plain table")[1]?.querySelectorAll("thead th").length, 4, `${name}: every series is still in the table`);
      unstage();
    }
  } finally {
    unstage();
  }
});

/** A pixel to read colours through. */
const pen = document.createElement("canvas").getContext("2d", { willReadFrequently: true })!;

/** A colour the page computes, as its sRGB bytes and alpha, read through a pixel of a canvas. */
function rgba(colour: string): number[] {
  pen.clearRect(0, 0, 1, 1);
  pen.fillStyle = "rgba(0, 0, 0, 0)";
  pen.fillStyle = colour;
  pen.fillRect(0, 0, 1, 1);
  return [...pen.getImageData(0, 0, 1, 1).data];
}

/** The colour that paints behind an element: its ancestors' background colours, each over those beyond it, down to the first opaque one. */
function paintedBehind(e: Element): number[] {
  const layers: number[][] = [];
  for (let a = e.parentElement; a; a = a.parentElement) {
    const c = rgba(getComputedStyle(a).backgroundColor);
    if (c[3]! > 0) layers.unshift(c);
    if (c[3] === 255) break;
  }
  return layers.reduce((under, [r, g, b, a]) => [r!, g!, b!].map((v, i) => Math.round(under[i]! * (1 - a! / 255) + v * (a! / 255))), [255, 255, 255]);
}

/** Whether two colours' bytes are the same, within the rounding of a pixel. */
const alike = (a: number[], b: number[]) => a.slice(0, 3).every((v, i) => Math.abs(v - b[i]!) <= 2);

for (const mode of ["light", "dark"] as const) {
  test(`figures: the labels and the cursor's dot are ringed in the colour that paints behind the chart, in every look, ${mode}`, () => {
    try {
      for (const look of LOOKS) {
        for (const way of ["tiles", "hero", "grid"]) {
          const { box } = drawFigures(way, 1280, undefined, look, mode);
          const n = `${look} ${mode} ${way}`;
          ok(plots(box).length > 0, `${n}: no chart`);
          for (const plot of plots(box)) {
            const labels = [...plot.querySelectorAll<HTMLElement>(".mi-labels > *")];
            ok(labels.length > 0, `${n}: no label`);
            for (const label of labels) {
              const want = paintedBehind(label);
              const halo = rgba(getComputedStyle(label).textShadow.replace(/\)\s.*$/, ")"));
              ok(alike(halo, want), `${n}: the halo of "${label.textContent}" is ${halo.slice(0, 3)}, behind it ${want}`);
            }
            plot.focus();
            const dot = plot.querySelector<SVGElement>(".mi-cursor-dot");
            ok(dot, `${n}: no cursor dot on focus`);
            const want = paintedBehind(dot!);
            const ringOf = rgba(getComputedStyle(dot!).stroke);
            ok(alike(ringOf, want), `${n}: the cursor dot's ring is ${ringOf.slice(0, 3)}, behind it ${want}`);
            plot.blur();
          }
          unstage();
        }
      }
    } finally {
      unstage();
    }
  });
}

/** The sample with sign-ins forty times over: of visits' scale, so on its axis. */
function signinsLikeVisits(): Figures {
  const data = sample();
  for (const p of data.periods) for (const pt of p.series![1]!.points) if (pt.value !== null) pt.value *= 40;
  return data;
}

test("figures: new data that brings a series onto the axis draws it there, and data that takes it off draws it no more", async () => {
  try {
    const { box, drawing, host } = drawFigures("tiles", 1280);
    await piecesSettled(host);
    const chart = () => box.querySelector<HTMLElement>(".mi-chart")!;
    same([lines(chart()).length, texts(chart(), ".mi-legend-label")], [1, ["The period before"]], "visits alone at first");
    drawing.update(stateWith(signinsLikeVisits()));
    same([lines(chart()).length, texts(chart(), ".mi-legend-label")], [2, ["Visits", "Sign-ins", "The period before"]], "sign-ins brought onto the axis");
    drawing.update(stateWith(sample()));
    same([lines(chart()).length, texts(chart(), ".mi-legend-label")], [1, ["The period before"]], "sign-ins taken off it again");
  } finally {
    unstage();
  }
});

test("figures: new data that changes the series on the axis keeps the focus where it was, and the tables open", async () => {
  try {
    const { box, drawing, host } = drawFigures("tiles", 1280);
    await piecesSettled(host);
    const details = () => box.querySelector<HTMLDetailsElement>("details.mi-plain")!;
    details().open = true;
    plots(box)[0]!.focus();
    drawing.update(stateWith(signinsLikeVisits()));
    same(lines(box.querySelector(".mi-chart")!).length, 2, "the chart built again, for two series");
    ok(document.activeElement === plots(box)[0], `the focus is not on the new chart's plot but on ${document.activeElement?.tagName}`);
    same(plots(box)[0]!.tabIndex, 0, "that plot a stop");
    ok(details().open, "the tables are not open still");
    details().querySelector("summary")!.focus();
    drawing.update(stateWith(sample()));
    same(lines(box.querySelector(".mi-chart")!).length, 1, "the chart built again, for one");
    ok(document.activeElement === details().querySelector("summary"), `the focus is not on the new summary but on ${document.activeElement?.tagName}`);
    ok(details().open, "the tables are not open still, after the second");
  } finally {
    unstage();
  }
});

test("figures: under 280 pixels only the tables are drawn; from 280, the picture", () => {
  try {
    for (const way of ["tiles", "hero", "grid"]) {
      for (const width of [280, 340, 1280]) {
        const { box, host } = drawFigures(way, width);
        const picture = box.querySelector(".mi-figures")!.clientWidth >= 280;
        same(box.querySelectorAll("svg.mi-chart-lines").length > 0, picture, `${way} at ${width} (${box.clientWidth}): a picture`);
        same(box.querySelectorAll(".mi-alone table").length, picture ? 0 : 2, `${way} at ${width}: the tables alone`);
        noSideways(`${way} at ${width}`, host, width);
        targets(`${way} at ${width}`, host);
      }
    }
  } finally {
    unstage();
  }
});

test("figures: data that cannot be read draws the piece's empty sentence", () => {
  try {
    const bad: unknown[] = [undefined, null, 3, "week", {}, { periods: [] }, { periods: [{ id: "year" }] }, { periods: [{ id: "week", counters: [{ id: "a", value: 1 }] }] },
      { periods: [{ id: "week", series: [{ id: "a", label: "A", points: "many" }] }] }, { periods: [{ id: "week", counters: [{ id: "a", label: "A", value: "12" }] }] }];
    for (const data of bad) {
      for (const way of ["tiles", "table"]) {
        const state = data === undefined ? { ...stateWith(), pieces: {} } : stateWith(data);
        const drawn = drawAt(figuresView(way), state, 1280);
        const box = drawn.host.querySelector<HTMLElement>(".mi-piece")!;
        same(texts(box, ".mi-empty"), ["No figures yet."], `${way}, ${JSON.stringify(data)}: the empty sentence`);
        same(box.querySelectorAll("svg, table, fieldset").length, 0, `${way}, ${JSON.stringify(data)}: drawn`);
      }
    }
  } finally {
    unstage();
  }
});

test("figures: the longest words allowed fit at 320 pixels, and at twice the text size", () => {
  const w = (n: number) => "W".repeat(n);
  const root = document.documentElement;
  try {
    const data = sample();
    for (const p of data.periods) {
      for (const c of p.counters ?? []) {
        c.label = w(40);
        c.unit = w(12);
      }
      for (const s of p.series ?? []) {
        s.label = w(40);
        s.unit = w(12);
        for (const pt of [...s.points, ...(s.before ?? [])]) pt.at = w(16);
      }
    }
    for (const size of ["", "200%"]) {
      if (size) root.style.setProperty("font-size", size);
      for (const way of ["tiles", "hero", "grid", "table"]) {
        for (const width of [320, 1280]) {
          const { host, box } = drawFigures(way, width, data);
          const n = `${way} at ${width}${size ? ", text at 200%" : ""}`;
          noSideways(n, host, width);
          targets(n, host);
          for (const e of box.querySelectorAll<HTMLElement>(".mi-tile, .mi-card, .mi-hero, .mi-fact, .mi-chart, td, th")) {
            ok(e.scrollWidth <= e.clientWidth + 1, `${n}: ${e.className || e.tagName} clips sideways: ${e.scrollWidth} > ${e.clientWidth}`);
          }
        }
      }
    }
  } finally {
    root.style.removeProperty("font-size");
    unstage();
  }
});

test("figures: five short totals share a row in a full desktop collection",()=>{
 try {
   const data: Figures={periods:[{id:"day",counters:["Visitors","Visits","Page views","Views per visit","Bounce rate"].map((label,i)=>({id:"k"+i,label,value:17}))}]};
   const {box}=drawFigures("tiles",1280,data);
   const tiles=[...box.querySelectorAll<HTMLElement>(".mi-tile")];
   same(tiles.length,5,"five counters");
   ok(tiles.every(el=>el.offsetTop===tiles[0]!.offsetTop && el.scrollWidth<=el.clientWidth),"fit all five at "+box.clientWidth);
 } finally { unstage(); }
});

test("a comparison names the previous date in the keyboard readout and table and refuses unequal series",()=>{
 try{
 const data=small(p=>{p.series![0]!.before![0]!.at="12 Dec";});
 const {box}=drawFigures("tiles",1280,data);
 plots(box)[0]!.focus();
 ok(box.querySelector(".mi-readout")!.textContent!.includes("12 Dec"),"comparison date missing");
 ok(box.querySelectorAll("table")[1]!.textContent!.includes("12 Dec"),"table date missing");
 const wrong=small(p=>{p.series![0]!.before!.pop();});
 same(drawFigures("tiles",1280,wrong).box.querySelectorAll("svg .mi-before").length,0,"misaligned history");
 }finally{unstage();}
});

test("figures: currency axes show the same monetary scale as the endpoint and table",()=>{
  try{
    const data=small(p=>{
      const s=p.series![0]!;
      s.unit="currency:USD:2";
      s.points=[{at:"Mon",value:10000},{at:"Tue",value:20000},{at:"Wed",value:30000}];
      delete s.before;
    });
    const {box}=drawFigures("tiles",375,data);
    const labels=texts(box,".mi-chart-ticks span");
    ok(labels.includes("200") && labels.every(t=>!t.includes("K")), "currency axis in dollars "+labels.join(","));
  } finally {unstage()}
});

for (const width of [390, 1160])
  test("MI6 numeric choices apply to counters, exact figures and previous values at " + width, () => {
    try {
      const data = small((p) => {
        p.counters![1] = { id: "sales", label: "Total", unit: "currency:EUR:2", value: 123456, before: 101111 };
      });
      const view = drawFigures("table", width, { ...data, language: "de-DE" });
      const cells = texts(view.box, ".mi-cell-value");
      ok(
        cells.includes("1.100") && cells.includes("EUR 1.234,56") && cells.includes("EUR 1.011,11"),
        "localized counters",
      );
      const other = drawFigures("table", width, { ...data, language: "not a locale" });
      ok(texts(other.box, ".mi-cell-value").includes("EUR 1,234.56"), "safe fallback");
      ok(texts(view.box, ".mi-cell-value").includes("1.100"), "isolated formatting");
    } finally {
      unstage();
    }
  });

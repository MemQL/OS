// The shares piece: how a whole divides, as a pie, bars, one bar in parts or
// a table, with at most eight parts and the share of the period before drawn
// only when its data is there.
import { test, ok, same } from "./harness";
import { drawAt, exampleState, noSideways, parts, piecesSettled, targets, unstage, viewWith, type ExampleKind, type LookId } from "./fixtures";
import { PLACED } from "../src/pieces/fit";
import type { View } from "../src/view";
import type { FlowState } from "../src/state";

interface Slice { id: string; label: string; value: number; before?: number }
interface Shares { total: number; before?: number; unit?: string; slices: Slice[] }

const kind = (): ExampleKind => {
  const k = parts.examples.find((x) => x.id === "shares");
  if (!k) throw new Error("no example shares in parts.json");
  return k;
};

/** The sample's data, a fresh copy. */
const sample = (): Shares => JSON.parse(JSON.stringify((kind().state as FlowState).pieces!.shares)) as Shares;

/** The example in the way, in the look. */
function sharesView(way: string, look: LookId = "quiet"): View {
  const k = kind();
  const w = k.ways.find((x) => x.id === way)!;
  return viewWith(w.arrangement, w.id, look, "neutral", `example shares ${way}`, "normal", k.contents);
}

/** The state with the data given, or the sample's. */
function stateWith(data?: unknown): FlowState {
  const s = exampleState(kind());
  return data === undefined ? s : { ...s, pieces: { shares: data } };
}

/** Draws the example in the way at the width, with the data, in the look, and returns its host and its piece. */
function drawShares(way: string, width: number, data?: unknown, look?: LookId) {
  const drawn = drawAt(sharesView(way, look), stateWith(data), width);
  const box = drawn.host.querySelector<HTMLElement>('.mi-piece[data-role="shares"]');
  ok(box, `${way}: no shares piece`);
  return { ...drawn, box };
}

const texts = (root: ParentNode, selector: string) => [...root.querySelectorAll(selector)].map((e) => e.textContent ?? "");
const PICTURES = ["pie", "bars", "parts"] as const;

/** Slices of the values, labelled A, B, …, each with its value before when befores are given. */
function of(values: number[], total: number, befores?: number[], before?: number): Shares {
  return {
    total,
    ...(before === undefined ? {} : { before }),
    slices: values.map((value, i) => ({
      id: `s${i}`, label: String.fromCharCode(65 + i), value,
      ...(befores ? { before: befores[i]! } : {}),
    })),
  };
}

/** The rows of the piece's table: each row's cells, as written. */
function rows(box: HTMLElement): string[][] {
  const t = box.querySelector<HTMLTableElement>("table.mi-table");
  ok(t, "no table");
  return [...t.tBodies[0]!.rows].map((r) => [...r.cells].map((c) => c.querySelector(".mi-cell-value")?.textContent ?? ""));
}

/** The columns of the piece's table. */
function columns(box: HTMLElement): string[] {
  const t = box.querySelector<HTMLTableElement>("table.mi-table")!;
  return [...t.tHead!.rows[0]!.cells].map((c) => c.textContent ?? "");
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

/** The marks that draw the parts: the pie's slices, the bars, or the bar in parts (the first, not the one before). */
function partMarks(box: HTMLElement, way: string): SVGElement[] {
  const at = way === "pie" ? "svg.mi-pie" : way === "bars" ? ".mi-shares-row svg" : "svg.mi-shares-strip:not(.mi-shares-strip-before)";
  return [...box.querySelectorAll<SVGElement>(`${at} [data-mark="${way === "bars" ? "bar" : "slice"}"]`)];
}

/** The pie's slices as angles: each start and end, in radians clockwise from twelve o'clock, and its centre and radius. */
function wedges(box: HTMLElement): { start: number; end: number }[] {
  return [...box.querySelectorAll<SVGPathElement>('svg.mi-pie path[data-mark="slice"]')].map((p) => {
    const n = (p.getAttribute("d")!.match(/-?\d+(\.\d+)?/g) ?? []).map(Number);
    // M cx cy L x0 y0 A r r 0 large 1 x1 y1 Z
    const [cx, cy, x0, y0, , , , large, , x1, y1] = n as [number, number, number, number, number, number, number, number, number, number, number];
    const angle = (x: number, y: number) => {
      const a = Math.atan2(x - cx, cy - y);
      return a < 0 ? a + 2 * Math.PI : a;
    };
    const start = angle(x0, y0);
    let end = angle(x1, y1);
    if (end < start || (large === 1 && end - start < Math.PI)) end += 2 * Math.PI;
    return { start, end };
  });
}

test("shares: the example is in parts.json with its four ways", () => {
  same(kind().ways.map((w) => [w.id, w.label]), [["pie", "A pie"], ["bars", "Bars"], ["parts", "One bar in parts"], ["table", "A table"]], "the ways");
});

test("shares: at most eight parts: the seven largest and other past eight, in the data's order, other last in lineStrong", () => {
  try {
    // Nine slices, out of order: the seven largest are drawn in the data's order, then other.
    const nine = of([5, 40, 3, 30, 20, 2, 60, 10, 8], 205);
    const { box } = drawShares("table", 1280, nine);
    same(rows(box).map((r) => r[0]), ["A", "B", "D", "E", "G", "H", "I", "Other"], "nine slices");
    same(rows(box).at(-1), ["Other", "32", "16%"], "other holds the two smallest and what no slice names");
    // Exactly eight, the whole their sum: eight parts, no other.
    const eight = of([10, 20, 30, 40, 50, 60, 70, 20], 300);
    same(rows(drawShares("table", 1280, eight).box).map((r) => r[0]), ["A", "B", "C", "D", "E", "F", "G", "H"], "eight slices and no more");
    // Eight with more in the whole: seven and other.
    const eightMore = of([10, 20, 30, 40, 50, 60, 70, 20], 310);
    same(rows(drawShares("table", 1280, eightMore).box).map((r) => r[0]), ["B", "C", "D", "E", "F", "G", "H", "Other"], "eight slices and a remainder");
    same(rows(drawShares("table", 1280, eightMore).box).at(-1)![1], "20", "other: the smallest and the remainder");
    // Three with more in the whole: three and other.
    const three = of([50, 30, 10], 100);
    same(rows(drawShares("table", 1280, three).box), [["A", "50", "50%"], ["B", "30", "30%"], ["C", "10", "10%"], ["Other", "10", "10%"]], "three slices and a remainder");
    // The sample: ten slices fold into seven and other.
    same(rows(drawShares("table", 1280).box).map((r) => r[0]),
      ["Search", "Typed in or bookmarked", "Newsletter", "A partner's page", "Social posts", "Adverts", "Links on other sites", "Other"], "the sample");
    for (const way of PICTURES) {
      const { box } = drawShares(way, 1280, nine);
      const marks = partMarks(box, way);
      same(marks.length, 8, `${way}: the parts drawn`);
      same(marks.map((m) => m.getAttribute("class")), [1, 2, 3, 4, 5, 6, 7].map((i) => `mi-series${i}`).concat("mi-other"), `${way}: the parts' colours`);
      same(getComputedStyle(marks.at(-1)!).fill, colour(box, "lineStrong"), `${way}: other's colour`);
      same(getComputedStyle(marks[0]!).fill, colour(box, "series1"), `${way}: the first part's colour`);
      same(getComputedStyle(marks[0]!).stroke, "none", `${way}: a part's stroke`);
    }
  } finally {
    unstage();
  }
});

test("shares: the parts add up to the whole, and the pie goes round once", () => {
  try {
    const data = sample();
    const { box } = drawShares("table", 1280, data);
    const values = rows(box).map((r) => Number(r[1]!.replace(/,/g, "")));
    same(values.reduce((a, b) => a + b, 0), data.total, "the parts' values");
    const pie = drawShares("pie", 1280, data).box;
    const w = wedges(pie);
    same(w.length, 8, "the slices");
    const sweeps = w.map((x) => x.end - x.start);
    const gaps = w.map((x, i) => {
      const next = w[(i + 1) % w.length]!.start + (i + 1 === w.length ? 2 * Math.PI : 0);
      return next - x.end;
    });
    ok(Math.abs(sweeps.reduce((a, b) => a + b, 0) + gaps.reduce((a, b) => a + b, 0) - 2 * Math.PI) < 1e-3, `the slices and gaps make ${sweeps.reduce((a, b) => a + b, 0) + gaps.reduce((a, b) => a + b, 0)}`);
    const whole = sweeps.reduce((a, b) => a + b, 0);
    values.forEach((v, i) => ok(Math.abs(sweeps[i]! / whole - v / data.total) < 0.002, `slice ${i}: ${sweeps[i]! / whole} of the pie, ${v / data.total} of the whole`));
  } finally {
    unstage();
  }
});

test("shares: the pie's slices are marks from twelve o'clock clockwise, each parted from the next by a gap", () => {
  try {
    const { box } = drawShares("pie", 1280);
    const svg = box.querySelector<SVGSVGElement>("svg.mi-pie")!;
    ok(svg, "no pie");
    const w = wedges(box);
    ok(Math.abs(w[0]!.start) < 1e-3, `the first slice starts at ${w[0]!.start} radians from twelve o'clock`);
    for (let i = 1; i < w.length; i++) {
      const gap = w[i]!.start - w[i - 1]!.end;
      ok(gap > 0.005 && gap < 0.1, `between slices ${i - 1} and ${i}: a gap of ${gap} radians`);
    }
    const last = 2 * Math.PI - w.at(-1)!.end;
    ok(last > 0.005 && last < 0.1, `between the last slice and the first: ${last}`);
    for (const p of svg.querySelectorAll("path")) {
      same(p.getAttribute("data-mark"), "slice", "a slice's mark");
      same(getComputedStyle(p).stroke, "none", "a slice's stroke: the gap is nothing, not a colour");
    }
  } finally {
    unstage();
  }
});

test("shares: a slice of nothing is in the legend and the table, with no mark of its own", () => {
  try {
    const data = of([60, 0, 40], 100);
    for (const way of PICTURES) {
      const { box } = drawShares(way, 1280, data);
      same(partMarks(box, way).length, 2, `${way}: the parts drawn`);
      const names = way === "bars" ? texts(box, ".mi-shares-row .mi-shares-name") : texts(box, ".mi-shares-legend .mi-shares-name");
      same(names, ["A", "B", "C"], `${way}: the parts named`);
      same(rows(box)[1], ["B", "0", "0%"], `${way}: the table's row of nothing`);
    }
    same(wedges(drawShares("pie", 1280, data).box).length, 2, "the pie's slices");
  } finally {
    unstage();
  }
});

test("shares: one part draws a whole circle", () => {
  try {
    for (const data of [of([10], 10), of([0, 10, 0], 10)]) {
      const { box } = drawShares("pie", 1280, data);
      const marks = [...box.querySelectorAll("svg.mi-pie [data-mark]")];
      same(marks.map((m) => [m.tagName, m.getAttribute("data-mark")]), [["circle", "slice"]], `${data.slices.length} slices: the pie`);
      const c = marks[0] as SVGCircleElement;
      const svg = box.querySelector<SVGSVGElement>("svg.mi-pie")!;
      same([Number(c.getAttribute("cx")) * 2, Number(c.getAttribute("cy")) * 2, Number(c.getAttribute("r")) * 2], [svg.width.baseVal.value, svg.height.baseVal.value, svg.width.baseVal.value], "a circle filling the picture");
    }
  } finally {
    unstage();
  }
});

test("shares: a share is whole, with one decimal under 1%", () => {
  try {
    const data = of([600, 391, 4, 0.4, 0, 4.6], 1000);
    const { box } = drawShares("table", 1280, data);
    same(rows(box).map((r) => r[2]), ["60%", "39%", "0.4%", "<0.1%", "0%", "0.5%"], "the shares");
    same(rows(box).map((r) => r[1]), ["600", "391", "4", "0.4", "0", "4.6"], "the values");
  } finally {
    unstage();
  }
});

test("shares: the share before is drawn only when the whole and every slice have a value before", () => {
  try {
    const was = (box: HTMLElement) => ({
      words: box.querySelectorAll(".mi-shares-was").length,
      marks: box.querySelectorAll('[data-mark="ref"]').length,
      strips: box.querySelectorAll("svg.mi-shares-strip-before").length,
      legend: box.querySelectorAll(".mi-legend").length,
      column: columns(box).includes("The week before"),
    });
    const all = sample();
    for (const way of PICTURES) {
      const got = was(drawShares(way, 1280, all).box);
      ok(got.words === 8 && got.column, `${way}: the share before is not written for every part: ${JSON.stringify(got)}`);
    }
    same(was(drawShares("bars", 1280, all).box).marks, 8 + 1, "bars: a marker on each bar, and its swatch");
    same(was(drawShares("parts", 1280, all).box).strips, 1, "parts: the bar in parts before");
    const one = sample();
    delete one.slices[3]!.before;
    const none = sample();
    delete none.before;
    for (const [name, data] of [["one slice without it", one], ["no whole before", none]] as const) {
      for (const way of [...PICTURES, "table"]) {
        same(was(drawShares(way, 1280, data).box), { words: 0, marks: 0, strips: 0, legend: 0, column: false }, `${way}, ${name}: the share before`);
      }
    }
  } finally {
    unstage();
  }
});

test("shares: the pie writes the whole and its unit under it, its legend beside it when wide and under it when not", () => {
  try {
    for (const width of [1280, 420]) {
      const { box } = drawShares("pie", width);
      const pie = box.querySelector<SVGSVGElement>("svg.mi-pie")!;
      ok(pie, `${width}: no pie`);
      same(box.querySelector(".mi-shares-total")?.textContent, "12,510 visits", `${width}: the whole`);
      const total = box.querySelector(".mi-shares-total")!.getBoundingClientRect();
      const p = pie.getBoundingClientRect();
      ok(total.top >= p.bottom - 0.5, `${width}: the whole is not under the pie`);
      const entries = [...box.querySelectorAll<HTMLElement>(".mi-shares-legend .mi-shares-entry")];
      same(entries.length, 8, `${width}: the legend's entries`);
      same([".mi-shares-name", ".mi-shares-value", ".mi-shares-share", ".mi-shares-was"].map((s) => entries[0]!.querySelector(s)?.textContent),
        ["Search", "4,210", "34%", "The week before: 33%"], `${width}: the first entry`);
      same([".mi-shares-name", ".mi-shares-value", ".mi-shares-share", ".mi-shares-was"].map((s) => entries[7]!.querySelector(s)?.textContent),
        ["Other", "810", "6%", "The week before: 5%"], `${width}: the last entry`);
      same(entries.map((e) => e.querySelector("svg [data-mark]")?.getAttribute("class")), [1, 2, 3, 4, 5, 6, 7].map((i) => `mi-series${i}`).concat("mi-other"), `${width}: the swatches`);
      const legend = box.querySelector(".mi-shares-legend")!.getBoundingClientRect();
      const beside = box.clientWidth >= 480;
      same(beside, width === 1280, `${width}: the piece is ${box.clientWidth} wide`);
      ok(beside ? legend.left >= p.right - 0.5 : legend.top >= total.bottom - 0.5, `${width}: the legend is not ${beside ? "beside" : "under"} the pie`);
      const details = box.querySelector<HTMLDetailsElement>("details.mi-plain")!;
      ok(details && !details.open, `${width}: the table is not closed under the picture`);
      same(details.querySelector("summary")?.textContent, "Show the shares as a table", `${width}: the summary`);
      noSideways(`pie at ${width}`, box, box.clientWidth);
    }
  } finally {
    unstage();
  }
});

test("shares: bars draws a bar a part, its name first and its value and share at its end, all from zero on one scale", () => {
  try {
    const { box } = drawShares("bars", 1280);
    const rowsDrawn = [...box.querySelectorAll<HTMLElement>(".mi-shares-row")];
    same(rowsDrawn.length, 8, "the rows");
    same(rowsDrawn.map((r) => r.querySelector(".mi-shares-name")?.textContent), ["Search", "Typed in or bookmarked", "Newsletter", "A partner's page", "Social posts", "Adverts", "Links on other sites", "Other"], "the names");
    same(texts(box, ".mi-shares-row .mi-shares-figure"), ["4,210 · 34%", "2,630 · 21%", "1,480 · 12%", "1,120 · 9%", "960 · 8%", "780 · 6%", "520 · 4%", "810 · 6%"], "the ends");
    same(texts(box, ".mi-shares-row .mi-shares-was")[0], "The week before: 33%", "the first share before");
    const bars = rowsDrawn.map((r) => r.querySelector<SVGGraphicsElement>('[data-mark="bar"]')!);
    const starts = bars.map((b) => b.getBoundingClientRect().left);
    ok(starts.every((x) => Math.abs(x - starts[0]!) < 0.5), `the bars start at ${starts}`);
    const lengths = bars.map((b) => b.getBoundingClientRect().width);
    const values = [4210, 2630, 1480, 1120, 960, 780, 520, 810];
    values.forEach((v, i) => ok(Math.abs(lengths[i]! / lengths[0]! - v / values[0]!) < 0.01, `bar ${i}: ${lengths[i]} long, the first ${lengths[0]}`));
    rowsDrawn.forEach((r, i) => {
      const name = r.querySelector(".mi-shares-name")!.getBoundingClientRect();
      const bar = bars[i]!.getBoundingClientRect();
      const end = r.querySelector(".mi-shares-end")!.getBoundingClientRect();
      const marker = r.querySelector('[data-mark="ref"]')!.getBoundingClientRect();
      ok(name.bottom <= bar.top + 0.5, `row ${i}: the name is not first`);
      ok(end.left >= Math.max(bar.right, marker.right) - 0.5, `row ${i}: the end is not after the bar and its marker`);
    });
    const markers = [...box.querySelectorAll<SVGElement>('.mi-shares-row [data-mark="ref"]')];
    same(markers.length, 8, "a marker of the share before on each bar");
    same(getComputedStyle(markers[0]!).stroke, colour(box, "lineStrong"), "the marker's colour");
    // The marker of the share before lies where the bar would end at that share of this whole.
    const scale = lengths[0]! / 4210;
    const at = (i: number) => markers[i]!.getBoundingClientRect().left + markers[i]!.getBoundingClientRect().width / 2 - starts[0]!;
    ok(Math.abs(at(0) - (3980 / 12020) * 12510 * scale) < 1.5, `the first marker at ${at(0)}`);
    same(texts(box, ".mi-legend .mi-legend-label"), ["Visits by source", "The week before"], "the legend");
    same([...box.querySelectorAll(".mi-legend [data-mark]")].map((m) => m.getAttribute("data-mark")), ["bar", "ref"], "the legend's swatches");
    noSideways("bars", box, box.clientWidth);
  } finally {
    unstage();
  }
});

test("shares: the marker of the share before is parted from its bar by a gap of nothing, so it shows on any bar", () => {
  try {
    for (const width of [1280, 390]) {
      const { box } = drawShares("bars", width);
      const rowsDrawn = [...box.querySelectorAll<HTMLElement>(".mi-shares-row")];
      let inside = 0;
      rowsDrawn.forEach((r, i) => {
        const bar = r.querySelector<SVGGeometryElement>('[data-mark="bar"]')!;
        const marker = r.querySelector<SVGLineElement>('[data-mark="ref"]')!;
        const x = Number(marker.getAttribute("x1"));
        const half = parseFloat(getComputedStyle(marker).strokeWidth) / 2;
        const box = bar.getBBox();
        const y = box.y + box.height / 2;
        // Where the marker crosses the bar, and a pixel either side of it, the bar draws nothing.
        for (const dx of [-half - 0.75, 0, half + 0.75]) {
          ok(!bar.isPointInFill(new DOMPoint(x + dx, y)), `${width}, row ${i}: the bar is drawn under its marker, ${dx} from it`);
        }
        const end = box.x + box.width;
        const after = x + half + 1;
        if (end > after) {
          inside++;
          ok(end - after >= 1, `${width}, row ${i}: a piece of bar under a pixel wide after the gap`);
          ok(bar.isPointInFill(new DOMPoint((after + end) / 2, y)), `${width}, row ${i}: no bar after the gap`);
        }
        const left = x - half - 2.5;
        if (left > 0 && left < box.x + box.width) ok(bar.isPointInFill(new DOMPoint(left, y)), `${width}, row ${i}: no bar before the gap`);
      });
      ok(inside >= 2, `${width}: ${inside} markers inside their bars, other's among them`);
    }
  } finally {
    unstage();
  }
});

test("shares: one bar in parts, two pixels apart, the bar before thinner under it, and the legend under both", () => {
  try {
    const { box } = drawShares("parts", 1280);
    const strip = box.querySelector<SVGSVGElement>("svg.mi-shares-strip:not(.mi-shares-strip-before)")!;
    ok(strip, "no bar in parts");
    const marks = [...strip.querySelectorAll<SVGRectElement>('[data-mark="slice"]')];
    same(marks.length, 8, "the parts");
    for (let i = 1; i < marks.length; i++) {
      const gap = Number(marks[i]!.getAttribute("x")) - (Number(marks[i - 1]!.getAttribute("x")) + Number(marks[i - 1]!.getAttribute("width")));
      ok(Math.abs(gap - 2) < 0.02, `between parts ${i - 1} and ${i}: ${gap}`);
    }
    const end = Number(marks.at(-1)!.getAttribute("x")) + Number(marks.at(-1)!.getAttribute("width"));
    ok(Math.abs(end - strip.width.baseVal.value) < 0.02 && Number(marks[0]!.getAttribute("x")) === 0, "the parts do not fill the bar");
    const before = box.querySelector<SVGSVGElement>("svg.mi-shares-strip-before")!;
    ok(before, "no bar before");
    ok(before.height.baseVal.value < strip.height.baseVal.value, "the bar before is not thinner");
    same(before.querySelectorAll('[data-mark="slice"]').length, 8, "the parts before");
    const label = box.querySelector(".mi-shares-strip-label")!;
    same(label?.textContent, "The week before", "the bar before's label");
    const r = (e: Element) => e.getBoundingClientRect();
    ok(r(label).top >= r(strip).bottom - 0.5 && r(before).top >= r(label).bottom - 0.5, "the bar before and its label are not under the bar");
    const legend = box.querySelector(".mi-shares-legend")!;
    ok(r(legend).top >= r(before).bottom - 0.5, "the legend is not under the bars");
    same(texts(legend, ".mi-shares-entry .mi-shares-name").length, 8, "the legend's entries");
    same([".mi-shares-value", ".mi-shares-share"].map((s) => legend.querySelector(s)?.textContent), ["4,210", "34%"], "the first entry's value and share");
    noSideways("parts", box, box.clientWidth);
  } finally {
    unstage();
  }
});

test("shares: table draws the plain form alone, open, its columns the contents' words, other last", () => {
  try {
    const { box } = drawShares("table", 1280);
    same(box.querySelectorAll("svg, details").length, 0, "a picture or a closed table");
    ok(box.querySelector(".mi-alone table"), "the table is not alone");
    same(columns(box), ["Source", "visits", "Share", "The week before"], "the columns");
    const got = rows(box);
    same(got[0], ["Search", "4,210", "34%", "33%"], "the first row");
    same(got.at(-1), ["Other", "810", "6%", "5%"], "other's row");
    const plain = sample();
    delete plain.unit;
    delete plain.before;
    same(columns(drawShares("table", 1280, plain).box), ["Source", "Visits by source", "Share"], "the columns with no unit and no period before");
    // As blocks, a row is headed by its name alone; each value keeps its column's name.
    const narrow = drawShares("table", 320).box;
    const row = narrow.querySelector("table")!.tBodies[0]!.rows[0]!;
    same([...row.querySelectorAll(".mi-cell-name")].map((e) => getComputedStyle(e).display !== "none"), [false, true, true, true], "the names shown in a block");
  } finally {
    unstage();
  }
});

test("shares: under its least width a picture gives way to the table alone", () => {
  try {
    for (const [way, least] of [["pie", 240], ["bars", 280], ["parts", 280]] as const) {
      for (const width of [least - 20, least, 1280]) {
        const { box, host } = drawShares(way, width);
        const shown = box.querySelector(".mi-shares")!.clientWidth >= least;
        same(box.querySelectorAll(".mi-shares-chart svg").length > 0, shown, `${way} at ${width} (${box.clientWidth}): a picture`);
        same(box.querySelectorAll(".mi-alone table").length, shown ? 0 : 1, `${way} at ${width}: the table alone`);
        same(box.querySelectorAll("details.mi-plain table").length, shown ? 1 : 0, `${way} at ${width}: the table under the picture`);
        noSideways(`${way} at ${width}`, host, width);
        targets(`${way} at ${width}`, host);
      }
    }
  } finally {
    unstage();
  }
});

test("shares: data that cannot be read draws the piece's empty sentence", () => {
  try {
    const bad: unknown[] = [undefined, null, 3, "all", {}, { total: 10 }, { total: 10, slices: [] }, { total: "10", slices: [{ id: "a", label: "A", value: 1 }] },
      { total: 10, slices: [{ id: "a", label: "A", value: -1 }] }, { total: 10, slices: [{ id: "a", value: 1 }] }, { total: 10, slices: [{ id: "a", label: "A", value: "1" }] },
      { total: 1, slices: [{ id: "a", label: "A", value: 2 }] }, { total: 0, slices: [{ id: "a", label: "A", value: 0 }] }];
    for (const data of bad) {
      for (const way of ["pie", "table"]) {
        const state = data === undefined ? { ...stateWith(), pieces: {} } : stateWith(data);
        const drawn = drawAt(sharesView(way), state, 1280);
        const box = drawn.host.querySelector<HTMLElement>(".mi-piece")!;
        same(texts(box, ".mi-empty"), ["No visits yet."], `${way}, ${JSON.stringify(data)}: the empty sentence`);
        same(box.querySelectorAll("svg, table").length, 0, `${way}, ${JSON.stringify(data)}: drawn`);
      }
    }
  } finally {
    unstage();
  }
});

test("shares: no text is in an svg or on a part, every shape is a mark or a guide, and each picture is at its own scale", () => {
  try {
    for (const way of PICTURES) {
      const { box } = drawShares(way, 1280);
      const svgs = [...box.querySelectorAll("svg")];
      ok(svgs.length > 0, `${way}: no picture`);
      for (const svg of svgs) {
        same(svg.getAttribute("aria-hidden"), "true", `${way}: an svg not hidden`);
        same(svg.textContent, "", `${way}: text in an svg`);
        for (const shape of svg.querySelectorAll("*")) {
          ok(shape.hasAttribute("data-mark") !== shape.hasAttribute("data-guide"), `${way}: a ${shape.tagName} is not one of a mark or a guide`);
        }
        same(svg.getAttribute("viewBox"), `0 0 ${svg.getAttribute("width")} ${svg.getAttribute("height")}`, `${way}: drawn at its own scale`);
      }
      // No words lie on a part: every text's box is clear of every picture but a legend's swatch.
      const pictures = svgs.filter((s) => !s.classList.contains("mi-swatch")).map((s) => s.getBoundingClientRect());
      const walker = document.createTreeWalker(box, NodeFilter.SHOW_TEXT);
      for (let n = walker.nextNode(); n; n = walker.nextNode()) {
        if (!n.nodeValue?.trim() || n.parentElement!.closest("details:not([open])")) continue;
        const range = document.createRange();
        range.selectNodeContents(n);
        for (const t of range.getClientRects()) {
          for (const p of pictures) {
            const over = Math.min(t.right, p.right) - Math.max(t.left, p.left) > 0.5 && Math.min(t.bottom, p.bottom) - Math.max(t.top, p.top) > 0.5;
            ok(!over, `${way}: "${n.nodeValue}" lies on a picture`);
          }
        }
      }
    }
  } finally {
    unstage();
  }
});

test("shares: new data in the same step is drawn in place, the table kept open and its summary focused", async () => {
  try {
    const { box, drawing, host } = drawShares("pie", 1280);
    await piecesSettled(host);
    const details = box.querySelector<HTMLDetailsElement>("details.mi-plain")!;
    details.open = true;
    const summary = details.querySelector<HTMLElement>("summary")!;
    summary.focus();
    const data = sample();
    data.slices[0]!.value = 4310;
    data.total = 12610;
    drawing.update(stateWith(data));
    same(box.querySelector("details.mi-plain"), details, "the table's details is drawn anew");
    ok(details.open, "the table closed");
    same(document.activeElement, summary, "the focus");
    same(rows(box)[0]![1], "4,310", "the new data in the table");
    same(box.querySelector(".mi-shares-total")?.textContent, "12,610 visits", "the new whole");
  } finally {
    unstage();
  }
});

test("shares: a legend keeps each part's value and share on one line, beside its name or under it when narrow", () => {
  const root = document.documentElement;
  const drawn: string[] = [];
  try {
    for (const size of ["", "200%"]) {
      if (size) root.style.setProperty("font-size", size);
      for (const way of ["pie", "parts"]) {
        for (const width of [320, 390, 1280]) {
          const { box } = drawShares(way, width);
          const n = `${way} at ${width}${size ? ", text at 200%" : ""}`;
          // Under its least width the picture, and its legend, give way to the table.
          if (!box.querySelector(".mi-shares-chart svg")) continue;
          drawn.push(n);
          const entries = [...box.querySelectorAll<HTMLElement>(".mi-shares-entry")];
          ok(entries.length === 8, `${n}: ${entries.length} entries`);
          for (const e of entries) {
            const name = e.querySelector(".mi-shares-name")!.getBoundingClientRect();
            const value = e.querySelector(".mi-shares-value")!.getBoundingClientRect();
            const part = e.querySelector(".mi-shares-share")!.getBoundingClientRect();
            const label = e.querySelector(".mi-shares-name")!.textContent;
            ok(Math.abs(value.top - part.top) < 1, `${n}, ${label}: the value at ${value.top} and the share at ${part.top}`);
            ok(value.top >= name.top - 0.5, `${n}, ${label}: the value is above the name`);
            ok(part.right <= e.getBoundingClientRect().right + 0.5, `${n}, ${label}: the share goes past the entry`);
          }
        }
      }
    }
    for (const n of ["pie at 320", "pie at 390, text at 200%", "parts at 390", "parts at 1280, text at 200%"]) ok(drawn.includes(n), `${n} has no picture: ${drawn}`);
  } finally {
    root.style.removeProperty("font-size");
    unstage();
  }
});

test("shares: bars leave the widest end its line and give the bars the rest of the width, in looks of different type", () => {
  try {
    for (const look of ["quiet", "swiss"] as const) {
      const { box } = drawShares("bars", 1280, undefined, look);
      const width = box.querySelector<HTMLElement>(".mi-shares-chart")!.getBoundingClientRect().width;
      const rowsDrawn = [...box.querySelectorAll<HTMLElement>(".mi-shares-row")];
      const ends = rowsDrawn.map((r) => {
        const f = r.querySelector(".mi-shares-figure")!.getBoundingClientRect();
        const w = r.querySelector(".mi-shares-was")!.getBoundingClientRect();
        ok(w.top < f.bottom && f.top < w.bottom, `${look}, ${r.querySelector(".mi-shares-name")!.textContent}: the end is not on one line`);
        return Math.max(w.right, f.right) - Math.min(w.left, f.left);
      });
      const gap = parseFloat(getComputedStyle(rowsDrawn[0]!.querySelector(".mi-shares-track")!).columnGap);
      // The first bar is the longest of the sample: its value is the most on the scale.
      const longest = rowsDrawn[0]!.querySelector<SVGGraphicsElement>('[data-mark="bar"]')!.getBoundingClientRect().width;
      const room = width - Math.max(...ends) - gap;
      ok(Math.abs(longest - room) <= 4, `${look}: the longest bar is ${longest} long in ${width}, the room ${room}`);
    }
  } finally {
    unstage();
  }
});

test("shares: the pie's whole is written on one line, its type stepping down to fit, never under the body size", () => {
  const root = document.documentElement;
  /** The size the look gives text of the name, in pixels, in the piece. */
  const size = (box: HTMLElement, name: string) => {
    const probe = document.createElement("span");
    probe.style.setProperty("font-size", `var(--mi-size-${name})`);
    box.querySelector(".mi-shares-whole")!.append(probe);
    const px = parseFloat(getComputedStyle(probe).fontSize);
    probe.remove();
    return px;
  };
  /** The tops of the lines the element's words take. */
  const lines = (e: Element) => {
    const r = document.createRange();
    r.selectNodeContents(e);
    return new Set([...r.getClientRects()].filter((c) => c.width > 0).map((c) => Math.round(c.top))).size;
  };
  try {
    const longest = sample();
    longest.unit = "W".repeat(12);
    longest.total = 98_765_432.1;
    longest.slices[0]!.value = 12_345_678.91;
    let drawn = 0;
    for (const text of ["", "200%"]) {
      if (text) root.style.setProperty("font-size", text);
      for (const width of [320, 390, 1280]) {
        for (const [name, data] of [["the sample", sample()], ["the longest", longest]] as const) {
          const { box } = drawShares("pie", width, data);
          const total = box.querySelector<HTMLElement>(".mi-shares-total");
          // Under the pie's least width the table is drawn alone.
          if (!total) continue;
          drawn++;
          const n = `${name} at ${width}${text ? ", text at 200%" : ""}`;
          const number = total.querySelector(".mi-shares-total-number");
          ok(number, `${n}: no number in the whole`);
          if (!number) continue;
          same(lines(number), 1, `${n}: the lines of the number`);
          const px = parseFloat(getComputedStyle(total).fontSize);
          const body = size(box, "body");
          ok(px >= body - 0.01 && px <= size(box, "lead") + 0.01, `${n}: written at ${px}, the body ${body}`);
          if (total.hasAttribute("data-wrap")) {
            ok(Math.abs(px - body) < 0.01, `${n}: the whole wraps at ${px}, above the body size`);
          } else {
            same(lines(total), 1, `${n}: the lines of the whole`);
            ok(total.scrollWidth <= total.clientWidth + 1, `${n}: the whole runs past its box, ${total.scrollWidth} > ${total.clientWidth}`);
          }
          if (name === "the sample" && !text && width >= 390) same(px, size(box, "lead"), `${n}: the whole is not at its full size`);
        }
      }
    }
    ok(drawn >= 8, `${drawn} pies drawn`);
  } finally {
    root.style.removeProperty("font-size");
    unstage();
  }
});

test("shares: what the whole before holds beyond its slices is other's share before, though other has nothing now", () => {
  try {
    const three = of([50, 30, 20], 100, [40, 30, 20], 100);
    same(rows(drawShares("table", 1280, three).box), [["A", "50", "50%", "40%"], ["B", "30", "30%", "30%"], ["C", "20", "20%", "20%"], ["Other", "0", "0%", "10%"]], "three: the table");
    const pie = drawShares("pie", 1280, three).box;
    same(partMarks(pie, "pie").length, 3, "three: the wedges");
    same(texts(pie, ".mi-shares-legend .mi-shares-name"), ["A", "B", "C", "Other"], "three: the legend");
    same(texts(pie, ".mi-shares-legend .mi-shares-was").at(-1), "The week before: 10%", "three: other's share before");
    const strip = drawShares("parts", 1280, three).box.querySelector<SVGSVGElement>("svg.mi-shares-strip-before")!;
    const slices = [...strip.querySelectorAll<SVGRectElement>('rect[data-mark="slice"]')];
    same(slices.length, 4, "three: the parts before");
    const end = Number(slices.at(-1)!.getAttribute("x")) + Number(slices.at(-1)!.getAttribute("width"));
    ok(Math.abs(end - Number(strip.getAttribute("width"))) < 0.5, `three: the bar before ends at ${end} of ${strip.getAttribute("width")}`);
    // Eight slices that add up to the whole, with more in the whole before: the seven largest and other.
    const eight = of([10, 20, 30, 40, 50, 60, 70, 80], 360, [10, 20, 30, 40, 50, 60, 70, 80], 400);
    const table = rows(drawShares("table", 1280, eight).box);
    same(table.map((r) => r[0]), ["B", "C", "D", "E", "F", "G", "H", "Other"], "eight: the parts");
    same(table.at(-1), ["Other", "10", "3%", "13%"], "eight: other");
  } finally {
    unstage();
  }
});

test("shares: a new width draws the picture anew and keeps the table, open as it was", () => {
  try {
    for (const way of PICTURES) {
      const { host, box } = drawShares(way, 1280);
      const details = box.querySelector<HTMLDetailsElement>("details.mi-plain")!;
      details.open = true;
      const table = details.querySelector("table");
      const before = box.querySelector(".mi-shares-chart svg");
      host.style.setProperty("inline-size", "700px");
      box.querySelector(".mi-shares")!.dispatchEvent(new Event(PLACED));
      ok(box.querySelector(".mi-shares-chart svg") !== before, `${way}: the picture is not drawn anew at the new width`);
      ok(box.querySelector("details.mi-plain table") === table, `${way}: the table is built anew at a new width`);
      ok(details.open, `${way}: the table closed`);
    }
  } finally {
    unstage();
  }
});

test("shares: its parts are named for what they are", () => {
  try {
    for (const way of PICTURES) {
      const { box } = drawShares(way, 1280);
      ok(box.querySelector(".mi-shares-chart svg"), `${way}: no chart`);
      for (const old of ["mi-shares-drawn", "mi-shares-key", "mi-shares-n", "mi-shares-mark"]) same(box.querySelectorAll(`.${old}`).length, 0, `${way}: .${old}`);
    }
    ok(drawShares("pie", 1280).box.querySelector(".mi-shares-legend-box > ul.mi-shares-legend"), "the pie's legend in its box");
    const bars = drawShares("bars", 1280).box;
    same(bars.querySelectorAll(".mi-shares-figure .mi-shares-end-number").length, 16, "the numbers at the bars' ends");
    same(bars.querySelectorAll('.mi-shares-row line.mi-marker[data-mark="ref"]').length, 8, "the markers of the share before");
  } finally {
    unstage();
  }
});

test("shares: the longest words allowed fit at 320 pixels, and at twice the text size", () => {
  const w = (n: number) => "W".repeat(n);
  const root = document.documentElement;
  try {
    const data = sample();
    data.unit = w(12);
    for (const s of data.slices) s.label = w(40);
    data.total = 98_765_432.1;
    data.slices[0]!.value = 12_345_678.91;
    for (const size of ["", "200%"]) {
      if (size) root.style.setProperty("font-size", size);
      for (const way of [...PICTURES, "table"]) {
        for (const width of [320, 1280]) {
          const { host, box } = drawShares(way, width, data);
          const n = `${way} at ${width}${size ? ", text at 200%" : ""}`;
          noSideways(n, host, width);
          targets(n, host);
          for (const e of box.querySelectorAll<HTMLElement>(".mi-shares-entry, .mi-shares-row, .mi-shares-total, .mi-shares-end, td, th")) {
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

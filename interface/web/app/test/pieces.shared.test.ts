// The pieces' bundle as the plain way loads it, and the parts every kind of
// piece is drawn from.
import { test, ok, same } from "./harness";
import { contentsOf, drawAt, own, piecesFailure, piecesSettled, stage, stateAt, unstage, viewOf, viewWith } from "./fixtures";
import type { View } from "../src/view";
import type { FlowState } from "../src/state";
import { plain } from "../src/draw/plain/plain";
import { pieces, type PieceLoads } from "../src/draw/plain/pieces";
import { wearSkin } from "../src/draw/plain/skin";
import type { DrawPiece, PieceInput } from "../src/pieces/types";
import { arrowhead, el, picture, svg } from "../src/pieces/dom";
import { ticks } from "../src/pieces/scale";
import { MISSING, change, number, share } from "../src/pieces/format";
import { legend } from "../src/pieces/legend";
import { readout } from "../src/pieces/readout";
import { alone, empty, list, table, withPlain } from "../src/pieces/plainform";
import { GIVE, PLACED, fit } from "../src/pieces/fit";

/** add-passkey's first starter in quiet, with a figures piece before the fields in its steps start and done. */
function withFigures(look: "quiet" | "grouped" | "square" = "quiet"): View {
  const base = viewOf("add-passkey", 0, look, "neutral");
  const contents = JSON.parse(JSON.stringify(contentsOf("add-passkey")));
  for (const step of contents.steps) {
    if (step.id === "start" || step.id === "done") step.figures = { id: "visits", label: "Visits", empty: "No visits yet." };
  }
  const arrangement = JSON.parse(JSON.stringify(base.arrangement));
  const main: string[] = arrangement.regions.main;
  const at = main.findIndex((r) => r === "fields" || r === "actions");
  main.splice(at < 0 ? main.length : at, 0, "figures");
  return viewWith(arrangement, base.version, look, "neutral", "add-passkey with figures", "normal", contents);
}

/**
 * Puts the loads given in the page's place, with nothing loaded, coming or
 * reported, until the call returned puts the page's back.
 */
function standInForPieces(stand: PieceLoads): () => void {
  const was = { ...pieces };
  Object.assign(pieces, { loads: stand, loaded: undefined, loading: undefined, reported: new WeakSet(), missing: {} });
  return () => {
    Object.assign(pieces, was, { loading: undefined });
  };
}

/** A promise and the calls that settle it. */
function later<T>(): { promise: Promise<T>; resolve(v: T): void; reject(e: unknown): void } {
  let resolve!: (v: T) => void;
  let reject!: (e: unknown) => void;
  const promise = new Promise<T>((a, b) => {
    resolve = a;
    reject = b;
  });
  return { promise, resolve, reject };
}

/** Stand-in loads that count each ask, the module coming when the test says. */
function standIn(module: () => Promise<unknown>): PieceLoads & { asked: { module: number; styles: number } } {
  const asked = { module: 0, styles: 0 };
  return {
    asked,
    module: () => (asked.module++, module()),
    styles: () => (asked.styles++, Promise.resolve()),
  };
}

/** A stand-in figures: it keeps each input, update and destroy, and draws a button. */
function standInKind(): { draw: DrawPiece; inputs: PieceInput[]; updates: unknown[]; destroyed: number } {
  const kind = {
    inputs: [] as PieceInput[],
    updates: [] as unknown[],
    destroyed: 0,
    draw: (input: PieceInput) => {
      kind.inputs.push(input);
      const element = el("div", "stand-in");
      const button = () => {
        const b = el("button", "mi-action", "Next week");
        b.dataset.weight = "secondary";
        b.type = "button";
        return b;
      };
      element.append(button());
      return {
        element,
        update(data: unknown) {
          kind.updates.push(data);
        },
        destroy() {
          kind.destroyed++;
        },
      };
    },
  };
  return kind;
}

/** Hears each error reported on the page, and keeps it from the console. */
function heard(): { count(): number; stop(): void } {
  let n = 0;
  const seen = (e: ErrorEvent) => {
    n++;
    e.preventDefault();
  };
  window.addEventListener("error", seen);
  return { count: () => n, stop: () => window.removeEventListener("error", seen) };
}

const piece = (host: HTMLElement) => own<HTMLElement>(host, '.mi-piece[data-role="figures"]')[0];

test("pieces: the bundle came for the tests", () => {
  same(piecesFailure, undefined, "the bundle's failure");
});

test("pieces: a screen draws every other role at once, then the piece's kind when the bundle comes", async () => {
  const kind = standInKind();
  const coming = later<unknown>();
  const back = standInForPieces(standIn(() => coming.promise));
  try {
    const view = withFigures();
    const state: FlowState = { ...stateAt("start"), pieces: { figures: { visits: [1, 2] } } };
    const { host } = drawAt(view, state, 1280);
    ok(own(host, '[data-role="title"]').length === 1, "no title at once");
    ok(own(host, '[data-role="fields"] input').length === 1, "no field at once");
    ok(own(host, '[data-role="actions"] button').length > 0, "no action at once");
    const box = piece(host);
    ok(box, "no piece");
    same(box.tagName, "SECTION", "the piece's element");
    const heading = box.querySelector("h2");
    same(heading?.textContent, "Visits", "the heading");
    same(heading?.id, "visits.heading", "the heading's id");
    same(box.getAttribute("aria-labelledby"), "visits.heading", "labelled by");
    same(box.getAttribute("aria-busy"), "true", "aria-busy while the bundle comes");
    same(host.dataset.pieces, "loading", "data-pieces while the bundle comes");
    same(box.querySelector(".stand-in"), null, "the kind before the bundle came");
    coming.resolve({ draw: { figures: kind.draw } });
    await piecesSettled(host);
    same(host.dataset.pieces, undefined, "data-pieces once drawn");
    same(box.hasAttribute("aria-busy"), false, "aria-busy once drawn");
    same([...box.children].map((c) => c.className), ["mi-piece-heading", "stand-in"], "the heading, then the kind");
    same(kind.inputs.length, 1, "drawings");
    const input = kind.inputs[0]!;
    same([input.role, input.piece.id, input.option, input.idPrefix, input.inert], ["figures", "visits", "tiles", "visits.", false], "the input");
    same(input.data, { visits: [1, 2] }, "the data");
    same(input.words, view.contents.words ?? {}, "the words");
  } finally {
    back();
    unstage();
  }
});

test("pieces: the bundle is asked for once for two screens", async () => {
  const kind = standInKind();
  const coming = later<unknown>();
  const loads = standIn(() => coming.promise);
  const back = standInForPieces(loads);
  const other = document.createElement("div");
  try {
    const { host } = drawAt(withFigures(), stateAt("start"), 1280);
    document.getElementById("stage")!.append(other);
    const second = plain.mount(other, withFigures(), stateAt("start"), () => {}, { inert: true });
    same(loads.asked, { module: 1, styles: 1 }, "asked for while both wait");
    coming.resolve({ draw: { figures: kind.draw } });
    await piecesSettled(host);
    await piecesSettled(other);
    same(kind.inputs.length, 2, "both drawn");
    second.destroy();
    drawAt(withFigures(), stateAt("done"), 1280);
    same(loads.asked, { module: 1, styles: 1 }, "asked for after it came");
    same(kind.inputs.length, 3, "drawn at once once it came");
  } finally {
    other.remove();
    back();
    unstage();
  }
});

test("pieces: a bundle that fails leaves the heading, clears data-pieces, reports once, and a later screen tries again", async () => {
  const kind = standInKind();
  let fail = true;
  const loads = standIn(() => (fail ? Promise.reject(new Error("refused")) : Promise.resolve({ draw: { figures: kind.draw } })));
  const back = standInForPieces(loads);
  const errors = heard();
  const other = document.createElement("div");
  try {
    const { host } = drawAt(withFigures(), stateAt("start"), 1280);
    document.getElementById("stage")!.append(other);
    const second = plain.mount(other, withFigures(), stateAt("start"), () => {}, { inert: true });
    await piecesSettled(host);
    await piecesSettled(other);
    for (const [name, h] of [["first", host], ["second", other]] as const) {
      const box = piece(h)!;
      same(box.querySelector("h2")?.textContent, "Visits", `${name}: the heading`);
      same(box.hasAttribute("aria-busy"), false, `${name}: aria-busy`);
      same(h.dataset.pieces, undefined, `${name}: data-pieces`);
    }
    same(errors.count(), 1, "reports");
    second.destroy();
    fail = false;
    const again = drawAt(withFigures(), stateAt("start"), 1280);
    await piecesSettled(again.host);
    same(loads.asked.module, 2, "asked for again");
    ok(piece(again.host)!.querySelector(".stand-in"), "drawn once it came");
    same(errors.count(), 1, "reports after it came");
  } finally {
    errors.stop();
    other.remove();
    back();
    unstage();
  }
});

test("pieces: a kind the bundle lacks leaves the heading, reported once", async () => {
  const back = standInForPieces(standIn(() => Promise.resolve({ draw: {} })));
  const errors = heard();
  try {
    const { host } = drawAt(withFigures(), stateAt("start"), 1280);
    await piecesSettled(host);
    const box = piece(host)!;
    same([...box.children].map((c) => c.tagName), ["H2"], "what the piece holds");
    same(box.hasAttribute("aria-busy"), false, "aria-busy");
    drawAt(withFigures(), stateAt("done"), 1280);
    same(errors.count(), 1, "reports");
  } finally {
    errors.stop();
    back();
    unstage();
  }
});

test("pieces: new data in a step is handed to the kind and the focus stays in the piece; nothing else is", async () => {
  const kind = standInKind();
  const back = standInForPieces(standIn(() => Promise.resolve({ draw: { figures: kind.draw } })));
  try {
    const first: FlowState = { ...stateAt("start"), pieces: { figures: { n: 1 } } };
    const { host, drawing } = drawAt(withFigures(), first, 1280);
    await piecesSettled(host);
    const button = piece(host)!.querySelector<HTMLButtonElement>(".stand-in button")!;
    button.focus();
    drawing.update({ ...first, pieces: { figures: { n: 2 } } });
    same(kind.updates, [{ n: 2 }], "updates after new data");
    same(document.activeElement, button, "the focus after new data");
    drawing.update({ ...first, pieces: { figures: { n: 2 } } });
    drawing.update({ ...first, pieces: { figures: { n: 2 } }, notice: { id: "nope" }, values: { a: "b" } });
    same(kind.updates.length, 1, "updates after the same data, a notice and values");
    same(document.activeElement, button, "the focus after a notice");
    same(kind.inputs.length, 1, "drawings");
  } finally {
    back();
    unstage();
  }
});

test("pieces: a change of step destroys the kind's drawing and draws it anew", async () => {
  const kind = standInKind();
  const back = standInForPieces(standIn(() => Promise.resolve({ draw: { figures: kind.draw } })));
  try {
    const { host, drawing } = drawAt(withFigures(), stateAt("start"), 1280);
    await piecesSettled(host);
    const was = piece(host)!.querySelector(".stand-in");
    drawing.update({ ...stateAt("done"), pieces: { figures: { n: 5 } } });
    same(kind.destroyed, 1, "destroyed");
    same(kind.inputs.length, 2, "drawings");
    same(kind.inputs[1]!.data, { n: 5 }, "the new step's data");
    const now = piece(host)!.querySelector(".stand-in");
    ok(now && now !== was, "drawn anew");
    drawing.destroy();
    same(kind.destroyed, 2, "destroyed with the drawing");
    same(host.dataset.pieces, undefined, "data-pieces after destroy");
  } finally {
    back();
    unstage();
  }
});

test("pieces: an inert drawing hands inert, its id prefix and an act that does nothing", async () => {
  const kind = standInKind();
  const back = standInForPieces(standIn(() => Promise.resolve({ draw: { figures: kind.draw } })));
  try {
    const { host, acts } = drawAt(withFigures(), stateAt("start"), 1280, { inert: true });
    await piecesSettled(host);
    const input = kind.inputs[0]!;
    same(input.inert, true, "inert");
    ok(/^mi\d+-visits\.$/.test(input.idPrefix), `the prefix ${input.idPrefix}`);
    same(piece(host)!.querySelector("h2")?.id, `${input.idPrefix}heading`, "the heading's id");
    input.act("move", { visits: "a" }, "p1");
    same(acts.length, 0, "acts");
  } finally {
    back();
    unstage();
  }
});

test("pieces: act carries what was typed in the step's fields, and is not reported while the step is busy or held", async () => {
  const kind = standInKind();
  const back = standInForPieces(standIn(() => Promise.resolve({ draw: { figures: kind.draw } })));
  try {
    const view = withFigures();
    const start = stateAt("start");
    const { host, drawing, acts } = drawAt(view, start, 1280);
    await piecesSettled(host);
    const field = own<HTMLInputElement>(host, '[data-role="fields"] input')[0]!;
    field.value = "Laptop";
    const input = kind.inputs[0]!;
    input.act("move", { visits: "a" }, "p1");
    input.act("pick", { visits: "b" });
    same(acts, [
      { does: "move", values: { visits: "a", [field.name]: "Laptop" }, item: "p1" },
      { does: "pick", values: { visits: "b", [field.name]: "Laptop" } },
    ], "acts");
    drawing.update({ ...start, busy: true });
    input.act("move", { visits: "a" }, "p1");
    drawing.update({ ...start, held: true });
    input.act("move", { visits: "a" }, "p1");
    same(acts.length, 2, "acts while busy or held");
  } finally {
    back();
    unstage();
  }
});

test("pieces: with the bundle here a screen draws its pieces at once", () => {
  const errors = heard();
  try {
    const { host } = drawAt(withFigures(), stateAt("start"), 1280);
    same(host.dataset.pieces, undefined, "data-pieces");
    same(piece(host)!.hasAttribute("aria-busy"), false, "aria-busy");
  } finally {
    errors.stop();
    unstage();
  }
});

// The parts.

test("pieces: ticks are three to five round steps covering the values", () => {
  same(ticks([12, 47, 33]).ticks, [10, 20, 30, 40, 50], "counts");
  same(ticks([12, 47, 33], { zero: true }).ticks, [0, 20, 40, 60], "counts from zero");
  same(ticks([0.12, 0.47, 0.33]).ticks, [0.1, 0.2, 0.3, 0.4, 0.5], "decimals");
  same(ticks([1.2, 2.9]).ticks, [1, 1.5, 2, 2.5, 3], "decimals in halves");
  same(ticks([1250, 1980, 2210]).ticks, [1250, 1500, 1750, 2000, 2250], "thousands");
  same(ticks([50]).ticks, [0, 20, 40, 60], "one value");
  same(ticks([7, 7, 7]).ticks, [0, 2, 4, 6, 8], "equal values");
  same(ticks([0, 0]).ticks, [0, 1, 2], "all zero, whole");
  same(ticks([null, 3, null, 9]).ticks, [2, 4, 6, 8, 10], "missing values");
  same(ticks([]).ticks, [0, 0.25, 0.5, 0.75, 1], "no value");
  same(ticks([-5, 12]).ticks, [-5, 0, 5, 10, 15], "below zero");
  same(ticks([3, 8], { count: 3 }).ticks, [0, 5, 10], "three at most");
  same(ticks([1, 3]).ticks.every(Number.isInteger), true, "whole for counts");
  for (const values of [[12, 47, 33], [0.12, 0.47], [50], [7, 7], [1, 2, 3, 4, 5, 6, 7, 8, 9, 1000], [0.001, 0.0042], [-3, -1]]) {
    const t = ticks(values).ticks;
    ok(t.length >= 3 && t.length <= 5, `${values}: ${t.length} ticks`);
    ok(t[0]! <= Math.min(...values) && t[t.length - 1]! >= Math.max(...values), `${values}: ${t} do not cover`);
    const step = t[1]! - t[0]!;
    const m = step / 10 ** Math.floor(Math.log10(step));
    ok([1, 2, 2.5, 5].some((x) => Math.abs(x - m) < 1e-9), `${values}: a step of ${step}`);
  }
  const s = ticks([0, 50], { zero: true });
  same([s.at(0), s.at(30), s.at(60), s.at(100)], [0, 0.5, 1, 1], "at");
});

test("pieces: numbers are written for people", () => {
  same([number(3), number(3.14), number(9.96), number(182), number(1234.5), number(9999), number(12900), number(1_234_567)],
    ["3", "3.1", "10", "182", "1,235", "9,999", "12.9K", "1.2M"], "numbers");
  same([number(182, "ms"), number(46, "%"), number(-4), number(-0.01)], ["182 ms", "46%", "−4", "0"], "units and signs");
  same([share(0.46), share(0.046), share(1)], ["46%", "4.6%", "100%"], "shares");
  same([change(12, "%"), change(-3), change(0), change(-12900)], ["+12%", "−3", "0", "−12.9K"], "changes");
  same([number(null), number(undefined), number(NaN), share(null), change(Infinity)], [MISSING, MISSING, MISSING, MISSING, MISSING], "missing");
  same(MISSING, "—", "missing");
});

/** Sign-in's first starter in quiet, in the wide column a screen with a piece takes. */
function wide(): View {
  const view = viewOf("sign-in", 0, "quiet", "neutral");
  return { ...view, arrangement: { ...view.arrangement, options: { ...view.arrangement.options, width: "wide" } } };
}

/** A box in the host's column, as a piece's: what a part is drawn in to be measured. */
function pieceBox(host: HTMLElement): HTMLElement {
  const box = el("section", "mi-piece");
  own<HTMLElement>(host, ".mi-column")[0]!.append(box);
  return box;
}

test("pieces: a picture is hidden, drawn at its own scale and holds no text; an arrowhead is a mark of its own", () => {
  const p = picture(120.4, 40);
  same([p.getAttribute("aria-hidden"), p.getAttribute("focusable"), p.getAttribute("viewBox"), p.getAttribute("width"), p.getAttribute("height")],
    ["true", "false", "0 0 120 40", "120", "40"], "the picture");
  const g = svg("g", { "data-guide": "" });
  same(g.namespaceURI, "http://www.w3.org/2000/svg", "the namespace");
  const head = arrowhead(10, 20, 0, 8, "mi-series1");
  same(head.getAttribute("data-mark"), "edge", "the arrowhead's mark");
  same(head.getAttribute("points")!.split(" ")[0], "10,20", "the arrowhead's tip");
  same(head.getAttribute("class"), "mi-series1", "the arrowhead's class");
});

test("pieces: a legend has a swatch mark and a label for each series, the period before dashed", () => {
  try {
    const { host } = drawAt(wide(), stateAt("start"), 1280);
    const box = pieceBox(host);
    const l = legend([{ label: "Last 7 days", series: 1, line: true }, { label: "Previous 7 days", before: true }, { label: "Docs", series: 2 }]);
    box.append(l);
    same([...l.querySelectorAll(".mi-legend-label")].map((e) => e.textContent), ["Last 7 days", "Previous 7 days", "Docs"], "the labels");
    const marks = [...l.querySelectorAll<SVGElement>("[data-mark]")];
    same(marks.map((m) => [m.tagName, m.getAttribute("data-mark"), m.getAttribute("class")]),
      [["line", "line", "mi-series1"], ["line", "ref", "mi-before"], ["rect", "bar", "mi-series2"]], "the swatches");
    for (const m of marks) ok(m.closest("svg")?.getAttribute("aria-hidden") === "true", "a swatch outside a hidden svg");
    const css = (m: Element) => getComputedStyle(m);
    /** The palette's colour as the page computes it. */
    const colour = (name: string) => {
      const probe = el("span");
      probe.style.setProperty("color", `var(--mi-c-${name})`);
      box.append(probe);
      const c = getComputedStyle(probe).color;
      probe.remove();
      return c;
    };
    ok(css(marks[1]!).strokeDasharray !== "none", "the period before is not dashed");
    same(css(marks[1]!).stroke, colour("lineStrong"), "the period before's stroke");
    same([css(marks[0]!).stroke, css(marks[0]!).fill], [colour("series1"), "none"], "a line's stroke and fill");
    same([css(marks[2]!).stroke, css(marks[2]!).fill], [colour("series2"), colour("series2")], "a box's stroke and fill");
  } finally {
    unstage();
  }
});

test("pieces: the readout moves along the points by key and by pointer, the plot one tab stop", () => {
  try {
    const { host } = drawAt(wide(), stateAt("start"), 1280);
    const box = pieceBox(host);
    const label = el("p", undefined, "Visits");
    label.id = "chart-label";
    const plot = el("div");
    const pic = picture(300, 100);
    plot.append(pic);
    const series = [
      [{ x: 10, y: 80 }, { x: 150, y: 50 }, null, { x: 290, y: 20 }],
      [{ x: 10, y: 90 }, { x: 150, y: 70 }, { x: 220, y: 60 }, { x: 290, y: 40 }],
    ];
    const r = readout({ plot, picture: pic, labelledBy: "chart-label", series, says: (s, i) => `series ${s} point ${i}` });
    box.append(label, r.element, plot);
    same([plot.tabIndex, plot.getAttribute("aria-labelledby"), r.element.getAttribute("aria-live")], [0, "chart-label", "polite"], "the plot and the readout");
    same(plot.querySelectorAll("[tabindex], button, a, input, select").length, 0, "other stops in the plot");
    same(r.element.dataset.shown, "false", "shown before");
    const key = (k: string) => plot.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true }));
    plot.focus();
    same(r.at, { series: 0, index: 0 }, "on focus");
    same(r.element.textContent, "series 0 point 0", "the readout on focus");
    same(r.element.dataset.shown, "true", "shown on focus");
    const marks = () => [...pic.querySelectorAll("[data-mark]")].map((m) => m.getAttribute("data-mark"));
    same(marks(), ["line", "dot"], "the cursor's marks");
    key("ArrowRight");
    same(r.at, { series: 0, index: 1 }, "Right");
    key("ArrowRight");
    same(r.at, { series: 0, index: 3 }, "Right past a missing point");
    key("ArrowDown");
    same(r.at, { series: 1, index: 3 }, "Down");
    key("Home");
    same(r.at, { series: 1, index: 0 }, "Home");
    key("End");
    same(r.at, { series: 1, index: 3 }, "End");
    key("ArrowLeft");
    same(r.at, { series: 1, index: 2 }, "Left");
    key("ArrowUp");
    same(r.at, { series: 0, index: 1 }, "Up, to the nearest point the series has");
    same(pic.querySelector(".mi-cursor-dot")?.getAttribute("class"), "mi-cursor-dot mi-series1", "the dot's series");
    same(r.element.textContent, "series 0 point 1", "the readout");
    const prevented = !key("ArrowRight");
    ok(prevented, "a key the plot uses still scrolls the page");
    plot.blur();
    same([r.at, r.element.dataset.shown, marks()], [null, "false", []], "after the focus left");
    const at = pic.getBoundingClientRect();
    plot.dispatchEvent(new PointerEvent("pointermove", { clientX: at.left + 221, clientY: at.top + 61, bubbles: true }));
    same(r.at, { series: 1, index: 2 }, "hover");
    plot.dispatchEvent(new PointerEvent("pointerleave"));
    same([r.at, marks()], [null, []], "after the pointer left");
    r.destroy();
  } finally {
    unstage();
  }
});

/** A table of three columns, one numeric, with a long word. */
function sampleTable(): HTMLTableElement {
  return table([{ label: "Site" }, { label: "Visits", numeric: true }, { label: "Change", numeric: true }], [
    ["Storefront", "5,934", "+3%"],
    ["Documentation-and-everything-else-in-one-long-word", "3,096", "−2%"],
    ["Blog", "2,322", "0"],
  ], "Visits by site");
}

test("pieces: a table at 1280 pixels, as blocks at 320, never scrolls sideways or clips", () => {
  try {
    for (const width of [320, 1280]) {
      const { host } = drawAt(wide(), stateAt("start"), width);
      const box = pieceBox(host);
      const t = sampleTable();
      box.append(alone(t));
      ok(host.scrollWidth <= width, `${width}: scrolls sideways, ${host.scrollWidth}`);
      for (const e of t.querySelectorAll<HTMLElement>("th, td, caption")) {
        ok(e.scrollWidth <= e.clientWidth + 1, `${width}: clips ${e.textContent}`);
      }
      same(t.caption?.textContent, "Visits by site", `${width}: the caption`);
      const narrow = width < 480;
      same(getComputedStyle(t.querySelector("tbody tr")!).display, narrow ? "block" : "table-row", `${width}: a row`);
      same(getComputedStyle(t.querySelector(".mi-cell-name")!).display, narrow ? "block" : "none", `${width}: a cell's column name`);
      same(getComputedStyle(t.tHead!).display, narrow ? "none" : "table-header-group", `${width}: the column names' row`);
      same([...t.tBodies[0]!.rows[0]!.cells].map((c) => c.querySelector(".mi-cell-name")?.textContent), ["Site", "Visits", "Change"], `${width}: the names`);
      ok(!t.closest(".mi-plain")?.matches("details"), `${width}: the plain form alone is in a details`);
      box.replaceChildren(list(["One", "Two"]), empty("No visits yet."));
      same(box.querySelector(".mi-empty")?.textContent, "No visits yet.", `${width}: the empty sentence`);
    }
  } finally {
    unstage();
  }
});

test("pieces: the plain form under a picture is closed, its summary a target of 44 pixels, opened by keyboard", () => {
  try {
    for (const width of [320, 1280]) {
      const { host } = drawAt(wide(), stateAt("start"), width);
      const box = pieceBox(host);
      const shown = withPlain(picture(200, 80), sampleTable(), "Show as a table");
      box.append(shown);
      const details = shown.querySelector("details")!;
      const summary = details.querySelector("summary")!;
      same(details.open, false, `${width}: open`);
      same(summary.textContent, "Show as a table", `${width}: the summary`);
      const r = summary.getBoundingClientRect();
      ok(r.height >= 44 && r.width >= 44, `${width}: the summary is ${r.width} by ${r.height}`);
      same(getComputedStyle(summary).textDecorationLine, "underline", `${width}: the summary's underline`);
      same(summary.tabIndex, 0, `${width}: the summary in the tab order`);
      summary.focus();
      same(document.activeElement, summary, `${width}: the focus`);
      // Enter or Space on a summary is its click.
      summary.click();
      same(details.open, true, `${width}: open after Enter`);
      ok(host.scrollWidth <= width, `${width}: scrolls sideways open, ${host.scrollWidth}`);
    }
  } finally {
    unstage();
  }
});

/** Two frames: a ResizeObserver has reported by then. */
const frames = () => new Promise<void>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done())));

test("pieces: fit draws the picture from the kind's least width, and does not flicker within the give", async () => {
  const host = stage(1280);
  try {
    const box = el("div");
    box.style.setProperty("inline-size", "500px");
    const calls: boolean[] = [];
    const f = fit(box, 400, (p) => calls.push(p));
    same(f.picture, null, "before the box has a width");
    host.append(box);
    box.dispatchEvent(new Event(PLACED));
    same(calls, [true], "placed at 500 pixels");
    const width = async (px: number) => {
      box.style.setProperty("inline-size", `${px}px`);
      await frames();
    };
    await width(400 - GIVE + 2);
    same(calls, [true], "within the give");
    await width(400 - GIVE - 2);
    same(calls, [true, false], "past the give");
    await width(398);
    same(calls, [true, false], "under the least width");
    await width(400);
    same(calls, [true, false, true], "at the least width");
    f.destroy();
    await width(100);
    same(calls, [true, false, true], "after destroy");
    const only: boolean[] = [];
    const g = fit(box, 10, (p) => only.push(p), true);
    await width(1000);
    same(only, [false], "the plain way only");
    g.destroy();
    const connected: boolean[] = [];
    fit(box, 50, (p) => connected.push(p)).destroy();
    same(connected, [true], "already in the page");
  } finally {
    unstage();
  }
});

/** A part's computed look, of it and everything in it, without its size or place: one line a property. */
function lookOf(part: Element): string[] {
  const props = ["color", "background-color", "background-image", "border-top-color", "border-top-width", "border-top-style", "border-bottom-color",
    "border-bottom-width", "border-left-width", "border-top-left-radius", "box-shadow", "font-family", "font-size", "font-weight", "letter-spacing",
    "text-decoration-line", "text-underline-offset", "text-transform", "padding-top", "padding-left", "min-height", "outline-style", "opacity",
    "transform", "transition-property"];
  return [part, ...part.querySelectorAll("*")].flatMap((e, i) => {
    const s = getComputedStyle(e);
    const before = getComputedStyle(e, "::before");
    const at = `${i} ${e.tagName.toLowerCase()}${e.className ? "." + e.className : ""}`;
    return [...props.map((p) => `${at} ${p}: ${s.getPropertyValue(p)}`), `${at} ::before: ${before.content} ${before.backgroundColor}`];
  });
}

/** The first line where the two looks differ, or null. */
function firstDifference(a: string[], b: string[]): string | null {
  for (let i = 0; i < Math.max(a.length, b.length); i++) if (a[i] !== b[i]) return `${a[i]} against ${b[i]}`;
  return null;
}

/** A piece-shaped sample of each part a piece may reuse, as the plain way draws it; key keeps its names and ids its own. */
const SAMPLES: Record<string, (key: string) => HTMLElement> = {
  card: () => {
    const ul = el("ul", "mi-items");
    const li = el("li", "mi-item");
    const tags = el("p", "mi-tags");
    tags.append(el("span", "mi-tag", "Live"));
    li.append(el("h3", "mi-item-label", "Storefront"), tags, el("p", "mi-note", "Updated today"));
    ul.append(li);
    return ul;
  },
  action: () => {
    const box = el("div");
    for (const weight of ["secondary", "quiet"]) {
      const b = el("button", "mi-action", weight === "quiet" ? "Show all" : "Next week");
      b.type = "button";
      b.dataset.weight = weight;
      box.append(b);
    }
    return box;
  },
  choice: (key) => {
    const set = el("fieldset", "mi-choice");
    set.append(el("legend", undefined, "Period"));
    const options = el("div", "mi-options");
    for (const [i, label] of ["24 hours", "7 days", "30 days"].entries()) {
      const l = el("label", "mi-option");
      const input = el("input");
      input.type = "radio";
      input.name = `sample-period-${key}`;
      input.value = String(i);
      input.checked = i === 1;
      l.append(input, el("span", undefined, label));
      options.append(l);
    }
    set.append(options);
    return set;
  },
  picker: (key) => {
    const field = el("div", "mi-field");
    const label = el("label", undefined, "Site");
    label.htmlFor = `sample-site-${key}`;
    const select = el("select", "mi-select");
    select.id = `sample-site-${key}`;
    for (const name of ["Storefront", "Docs"]) select.append(el("option", undefined, name));
    field.append(label, select);
    return field;
  },
  tag: () => {
    const p = el("p", "mi-tags");
    p.append(el("span", "mi-tag", "Building"));
    return p;
  },
  facts: () => {
    const dl = el("dl", "mi-facts");
    for (const [k, v] of [["Visits", "12.9K"], ["Sites live", "21 of 24"]]) {
      const row = el("div", "mi-fact");
      row.append(el("dt", undefined, k), el("dd", undefined, v));
      dl.append(row);
    }
    return dl;
  },
};

test("pieces: the plain way's parts a piece reuses are restyled by the skins in a piece as in a step", async () => {
  try {
    for (const look of ["grouped", "square"] as const) {
      const view = viewOf("sign-in", 0, look, "neutral");
      await wearSkin(view.look);
      const href = `/skin/${look}.css`;
      const link = [...document.head.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')].find((l) => l.getAttribute("href") === href);
      ok(link?.sheet, `${look}: the skin did not load`);
      const { host } = drawAt(view, stateAt("start"), 1280);
      const column = own<HTMLElement>(host, ".mi-column")[0]!;
      for (const [name, make] of Object.entries(SAMPLES)) {
        const box = pieceBox(host);
        const inPiece = make("piece");
        box.append(inPiece);
        const inStep = make("step");
        column.append(inStep);
        same(firstDifference(lookOf(inPiece), lookOf(inStep)), null, `${look}: the ${name} in a piece and in the step`);
        const skinned = lookOf(inPiece);
        link.sheet.disabled = true;
        const bare = lookOf(inPiece);
        link.sheet.disabled = false;
        ok(firstDifference(skinned, bare) !== null, `${look}: the skin does not restyle the ${name} in a piece`);
        box.remove();
        inStep.remove();
      }
    }
  } finally {
    unstage();
  }
});

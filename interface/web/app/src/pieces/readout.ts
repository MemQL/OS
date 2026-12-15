// A chart's cursor and readout: the plot is one stop in the tab order while
// it has a point; the arrow keys, Home and End, or a pointer over it, move a
// cursor along the points, and the readout above the plot says what the
// cursor is on.
import { el, svg } from "./dom";

/** A point of a series in the picture's own pixels, or null where it has none. */
export type Point = { x: number; y: number } | null;

export interface ReadoutOptions {
  /** The element that takes the focus: it holds the picture. */
  plot: HTMLElement;
  /** The picture the hairline and the dot are drawn in, last, over the marks. */
  picture: SVGSVGElement;
  /** The id of the chart's label. */
  labelledBy: string;
  /** Each series' points, in order along the plot. */
  series: readonly (readonly Point[])[];
  /**
   * Each series' colour, 1 to 8, by its place in series: the cursor's dot
   * takes it. A series' place + 1 when not given, as when a chart draws
   * every series of the data; a chart that draws some of them gives theirs.
   */
  colours?: readonly number[];
  /** What the readout says for the cursor on the series' point. */
  says(series: number, index: number): string;
  /** The hairline's top and bottom, in the picture's pixels: the whole picture if not given. */
  top?: number;
  bottom?: number;
}

export interface Readout {
  /** The readout: the kind puts it above the plot, where it keeps its place. */
  element: HTMLElement;
  /** The cursor's series and point, or null while hidden. */
  readonly at: { series: number; index: number } | null;
  /**
   * Takes new points, and the picture they are drawn in when the kind drew
   * it anew: the cursor stays on its series and point, or the nearest point
   * that series has, and the readout says it anew when its words changed;
   * with no point left it is hidden, and the plot is no stop until a point
   * comes.
   */
  update(series: readonly (readonly Point[])[], picture?: SVGSVGElement): void;
  destroy(): void;
}

/** The index of the series' point nearest to index that it has, or -1. */
function nearest(points: readonly Point[], index: number): number {
  const from = Math.min(Math.max(index, 0), points.length - 1);
  for (let d = 0; d < points.length; d++) {
    if (points[from - d]) return from - d;
    if (points[from + d]) return from + d;
  }
  return -1;
}

/** Makes the plot one tab stop with a cursor, and the readout that says where it is. */
export function readout(o: ReadoutOptions): Readout {
  let series = o.series;
  let picture = o.picture;
  // The live region is in the page, empty, before it first says anything.
  const element = el("p", "mi-readout");
  element.setAttribute("aria-live", "polite");
  element.dataset.shown = "false";
  o.plot.classList.add("mi-plot");
  o.plot.setAttribute("role", "group");
  o.plot.setAttribute("aria-labelledby", o.labelledBy);
  const line = svg("line", { "data-mark": "line", class: "mi-cursor-line" });
  const dot = svg("circle", { r: 4, "data-mark": "dot" });
  let at: { series: number; index: number } | null = null;
  const height = () => Number(picture.getAttribute("height")) || picture.getBoundingClientRect().height;

  /**
   * The plot is a stop while it has a point to move to, and none while it
   * has none; a plot that holds the focus when its points go keeps it, out of
   * the tab order, until the focus leaves.
   */
  const stop = () => {
    if (series.some((points) => points.some(Boolean))) o.plot.tabIndex = 0;
    else if (document.activeElement === o.plot) o.plot.tabIndex = -1;
    else o.plot.removeAttribute("tabindex");
  };
  stop();

  const show = (s: number, i: number) => {
    const p = series[s]?.[i];
    if (!p) return;
    at = { series: s, index: i };
    line.setAttribute("x1", String(p.x));
    line.setAttribute("x2", String(p.x));
    line.setAttribute("y1", String(o.top ?? 0));
    line.setAttribute("y2", String(o.bottom ?? height()));
    dot.setAttribute("cx", String(p.x));
    dot.setAttribute("cy", String(p.y));
    dot.setAttribute("class", `mi-cursor-dot mi-series${o.colours?.[s] ?? s + 1}`);
    picture.append(line, dot);
    // Words that did not change are not said again.
    const words = o.says(s, i);
    if (element.textContent !== words) element.textContent = words;
    element.dataset.shown = "true";
  };

  const hide = () => {
    at = null;
    line.remove();
    dot.remove();
    element.textContent = "";
    element.dataset.shown = "false";
  };

  /** The first point of the first series that has one: where the cursor starts. */
  const start = (): [number, number] | null => {
    for (let s = 0; s < series.length; s++) {
      const i = nearest(series[s]!, 0);
      if (i >= 0) return [s, i];
    }
    return null;
  };

  const onKey = (e: KeyboardEvent) => {
    const here = at ? [at.series, at.index] : start();
    if (!here) return;
    let [s, i] = here as [number, number];
    const points = series[s]!;
    const along = (from: number, by: number) => {
      for (let j = from + by; j >= 0 && j < points.length; j += by) if (points[j]) return j;
      return from;
    };
    switch (e.key) {
      case "ArrowLeft": i = along(i, -1); break;
      case "ArrowRight": i = along(i, 1); break;
      case "Home": i = along(-1, 1); break;
      case "End": i = along(points.length, -1); break;
      case "ArrowUp":
      case "ArrowDown": {
        const by = e.key === "ArrowUp" ? -1 : 1;
        for (let t = s + by; t >= 0 && t < series.length; t += by) {
          const j = nearest(series[t]!, i);
          if (j >= 0) {
            s = t;
            i = j;
            break;
          }
        }
        break;
      }
      default:
        return;
    }
    e.preventDefault();
    show(s, i);
  };

  const onFocus = () => {
    if (at) return;
    const here = start();
    if (here) show(here[0], here[1]);
  };

  const onBlur = () => {
    stop();
    if (!o.plot.matches(":hover")) hide();
  };

  const onMove = (e: PointerEvent) => {
    const box = picture.getBoundingClientRect();
    const x = e.clientX - box.left;
    const y = e.clientY - box.top;
    let best = { series: -1, index: -1, far: Infinity };
    for (const [s, points] of series.entries()) {
      for (const [i, p] of points.entries()) {
        if (!p) continue;
        // Along the plot first, then up and down.
        const far = Math.abs(p.x - x) * 1000 + Math.abs(p.y - y);
        if (far < best.far) best = { series: s, index: i, far };
      }
    }
    // The same point again is not said again.
    if (best.series >= 0 && (best.series !== at?.series || best.index !== at.index)) show(best.series, best.index);
  };

  const onLeave = () => {
    if (document.activeElement !== o.plot) hide();
  };

  o.plot.addEventListener("keydown", onKey);
  o.plot.addEventListener("focus", onFocus);
  o.plot.addEventListener("blur", onBlur);
  o.plot.addEventListener("pointermove", onMove);
  o.plot.addEventListener("pointerleave", onLeave);

  return {
    element,
    get at() {
      return at;
    },
    update(next, drawnIn) {
      series = next;
      if (drawnIn) picture = drawnIn;
      stop();
      if (!at) return;
      const i = series[at.series] ? nearest(series[at.series]!, at.index) : -1;
      const here: [number, number] | null = i >= 0 ? [at.series, i] : start();
      if (here) show(here[0], here[1]);
      else hide();
    },
    destroy() {
      hide();
      o.plot.removeEventListener("keydown", onKey);
      o.plot.removeEventListener("focus", onFocus);
      o.plot.removeEventListener("blur", onBlur);
      o.plot.removeEventListener("pointermove", onMove);
      o.plot.removeEventListener("pointerleave", onLeave);
    },
  };
}

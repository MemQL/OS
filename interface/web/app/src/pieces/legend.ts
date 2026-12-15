// A chart's legend: a swatch and a label for each series.
import { el, picture, svg } from "./dom";

/** One entry: its label, its series (1 to 8) or the period before, and a line or a box for a swatch. */
export interface LegendEntry {
  label: string;
  /** 1 to 8: the series colour. Absent for the period before. */
  series?: number;
  /** The period before: a dashed line in lineStrong. */
  before?: boolean;
  /** A line for a line chart; a box otherwise. */
  line?: boolean;
}

const SWATCH = 16;

/** The swatch of an entry: an svg mark in its series colour, or the dashed line of the period before. */
function swatch(entry: LegendEntry): SVGSVGElement {
  const p = picture(SWATCH, SWATCH, "mi-swatch");
  if (entry.before || entry.line) {
    p.append(svg("line", {
      x1: 1, y1: SWATCH / 2, x2: SWATCH - 1, y2: SWATCH / 2,
      "data-mark": entry.before ? "ref" : "line",
      class: entry.before ? "mi-before" : `mi-series${entry.series ?? 1}`,
    }));
  } else {
    p.append(svg("rect", { x: 2, y: 2, width: SWATCH - 4, height: SWATCH - 4, rx: 2, "data-mark": "bar", class: `mi-series${entry.series ?? 1}` }));
  }
  return p;
}

/** The legend: a list of swatch and label for each entry, the labels text on the surface. */
export function legend(entries: readonly LegendEntry[]): HTMLUListElement {
  const list = el("ul", "mi-legend");
  for (const entry of entries) {
    const li = el("li", "mi-legend-entry");
    li.append(swatch(entry), el("span", "mi-legend-label", entry.label));
    list.append(li);
  }
  return list;
}

// A chart's legend: a swatch and a label for each series.
import { el, picture, svg } from "./dom";

/** One entry: its label, its series (1 to 8), the period before or other, and a line or a box for a swatch. */
export interface LegendEntry {
  label: string;
  /** 1 to 8: the series colour. Absent for the period before, its marker and other. */
  series?: number;
  /** The period before: a dashed line in lineStrong. */
  before?: boolean;
  /** The period before marked across a bar: a thin upright line in lineStrong. */
  marker?: boolean;
  /** Other, the rest of a whole: a box in lineStrong. */
  other?: boolean;
  /** A line for a line chart; a box otherwise. */
  line?: boolean;
}

const SWATCH = 16;

/** The swatch of an entry: an svg mark in its series colour, the dashed line or the marker of the period before, or other's box. */
export function swatch(entry: LegendEntry): SVGSVGElement {
  const p = picture(SWATCH, SWATCH, "mi-swatch");
  if (entry.marker) {
    p.append(svg("line", { x1: SWATCH / 2, y1: 1, x2: SWATCH / 2, y2: SWATCH - 1, "data-mark": "ref", class: "mi-marker" }));
  } else if (entry.before || entry.line) {
    p.append(svg("line", {
      x1: 1, y1: SWATCH / 2, x2: SWATCH - 1, y2: SWATCH / 2,
      "data-mark": entry.before ? "ref" : "line",
      class: entry.before ? "mi-before" : `mi-series${entry.series ?? 1}`,
    }));
  } else {
    p.append(svg("rect", { x: 2, y: 2, width: SWATCH - 4, height: SWATCH - 4, rx: 2, "data-mark": "bar", class: entry.other ? "mi-other" : `mi-series${entry.series ?? 1}` }));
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

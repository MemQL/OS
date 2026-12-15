// Labels over a picture: a layer of HTML over the svg, so no text is in the
// picture, each label placed in the picture's own pixels. The layer is hidden
// from assistive tech: the plain form under the picture says the same. Its
// rules are in pieces.css (.mi-labels); the box holding the picture and the
// layer is positioned, as a plot (.mi-plot) is.
import { el } from "./dom";

/**
 * A pixel to spare: a label's width read in whole pixels may be a fraction
 * short, and a label given only that width would break.
 */
export const SPARE = 1;

/** An empty layer of labels, to put after the picture in its positioned box. */
export function labelLayer(className?: string): HTMLElement {
  const layer = el("div", className ? `mi-labels ${className}` : "mi-labels");
  layer.setAttribute("aria-hidden", "true");
  return layer;
}

/** Writes the layer's labels anew, one a text, and returns them, to be placed. */
export function writeLabels(layer: HTMLElement, texts: readonly string[]): HTMLElement[] {
  const labels = texts.map((t) => el("span", undefined, t));
  layer.replaceChildren(...labels);
  return labels;
}

/**
 * Places a label in the picture's pixels: its start at x (or its end, with
 * "end"), and its middle at y.
 */
export function place(label: HTMLElement, x: number, y: number, align: "start" | "end" = "start"): void {
  label.style.setProperty("--mi-x", String(Math.round(x)));
  label.style.setProperty("--mi-y", String(Math.round(y)));
  if (align === "end") label.dataset.align = "end";
  else delete label.dataset.align;
}

/**
 * Middles moved apart so no two labels of the heights overlap, each kept
 * between lo and hi where they fit, in the order of the middles given (a tie
 * in the order given).
 */
export function apart(ys: readonly number[], heights: readonly number[], lo: number, hi: number): number[] {
  const order = ys.map((_, i) => i).sort((a, b) => ys[a]! - ys[b]! || a - b);
  const out = ys.slice();
  let edge = -Infinity;
  for (const i of order) {
    const top = Math.max(out[i]! - heights[i]! / 2, edge, lo);
    out[i] = top + heights[i]! / 2;
    edge = top + heights[i]!;
  }
  edge = Infinity;
  for (const i of order.reverse()) {
    const bottom = Math.min(out[i]! + heights[i]! / 2, edge, hi);
    out[i] = bottom - heights[i]! / 2;
    edge = bottom - heights[i]!;
  }
  return out;
}

/** A pixel, to read any colour the page computes as sRGB. */
let pen: CanvasRenderingContext2D | null = null;

/**
 * Rings the plot's labels and its cursor's dot in the colour that paints
 * behind them: the background colours of the plot and its ancestors, each
 * over those beyond it, down to the first that is opaque. It sets
 * --mi-behind on the plot (pieces.css reads it). A kind calls it each time
 * it draws the plot; fit draws again when the colour scheme changes.
 */
export function ring(plot: HTMLElement): void {
  pen ??= document.createElement("canvas").getContext("2d", { willReadFrequently: true });
  if (!pen) return;
  const layers: string[] = [];
  for (let e: Element | null = plot; e; e = e.parentElement) {
    const colour = getComputedStyle(e).backgroundColor;
    pen.clearRect(0, 0, 1, 1);
    pen.fillStyle = colour;
    pen.fillRect(0, 0, 1, 1);
    const alpha = pen.getImageData(0, 0, 1, 1).data[3];
    if (alpha) layers.unshift(colour);
    if (alpha === 255) break;
  }
  // Under a page that paints nothing, the canvas is white.
  for (const colour of ["#fff", ...layers]) {
    pen.fillStyle = colour;
    pen.fillRect(0, 0, 1, 1);
  }
  const [r, g, b] = pen.getImageData(0, 0, 1, 1).data;
  plot.style.setProperty("--mi-behind", `rgb(${r}, ${g}, ${b})`);
}

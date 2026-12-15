// The elements a piece is made of: HTML for words, and an svg's shapes for a
// picture. A picture holds no text and is hidden from a screen reader: the
// plain form under it says what it shows.

/** An HTML element of the tag, with the class and the words given. */
export function el<K extends keyof HTMLElementTagNameMap>(tag: K, className?: string, text?: string): HTMLElementTagNameMap[K] {
  const e = document.createElement(tag);
  if (className) e.className = className;
  if (text !== undefined) e.textContent = text;
  return e;
}

/**
 * The shapes a picture may paint with. Each carries data-mark when it shows
 * data (line, bar, slice, dot, edge, or ref for the period before) and
 * data-guide otherwise (a gridline, an axis, a band, a lane, a day cell).
 */
export type Shape = "path" | "line" | "polyline" | "polygon" | "rect" | "circle" | "ellipse";

const SVG = "http://www.w3.org/2000/svg";

/**
 * An svg element: a picture ("svg"), a group ("g") or one of the shapes, with
 * the attributes given. A picture is aria-hidden and never takes the focus.
 * No other tag can be made: no text, no reuse, no marker.
 */
export function svg<K extends "svg" | "g" | Shape>(tag: K, attributes: Record<string, string | number> = {}): SVGElementTagNameMap[K] {
  const e = document.createElementNS(SVG, tag) as SVGElementTagNameMap[K];
  for (const [name, value] of Object.entries(attributes)) e.setAttribute(name, String(value));
  if (tag === "svg") {
    e.setAttribute("aria-hidden", "true");
    e.setAttribute("focusable", "false");
  }
  return e;
}

/**
 * A picture width by height pixels, drawn at its own scale: its viewBox is
 * its box, so a stroke of 2 is 2 pixels on the screen.
 */
export function picture(width: number, height: number, className?: string): SVGSVGElement {
  const w = Math.max(1, Math.round(width));
  const h = Math.max(1, Math.round(height));
  return svg("svg", { viewBox: `0 0 ${w} ${h}`, width: w, height: h, ...(className ? { class: className } : {}) });
}

/** A number for an attribute: two decimals at most. */
export function attr(x: number): string {
  return String(Math.round(x * 100) / 100);
}

/**
 * An arrowhead whose tip is at x, y, pointing along angle (radians, 0 to the
 * right, clockwise on the screen), size long: a marked shape of its own, the
 * end of an edge, painted as the edge is when given its class.
 */
export function arrowhead(x: number, y: number, angle: number, size: number, className?: string): SVGPolygonElement {
  const back = (turn: number) => `${attr(x - size * Math.cos(angle + turn))},${attr(y - size * Math.sin(angle + turn))}`;
  return svg("polygon", {
    points: `${attr(x)},${attr(y)} ${back(Math.PI / 6)} ${back(-Math.PI / 6)}`,
    "data-mark": "edge",
    ...(className ? { class: className } : {}),
  });
}

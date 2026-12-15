// Making the welcome's own elements: no markup is written as text, and no
// element is given a style written as text.

type Child = Node | string | null | false | undefined;

/** An element with the class, holding the children; a child that is text becomes a text node, and one that is null or false is left out. */
export function el<K extends keyof HTMLElementTagNameMap>(tag: K, className = "", ...children: Child[]): HTMLElementTagNameMap[K] {
  const made = document.createElement(tag);
  if (className) made.className = className;
  for (const child of children) if (child !== null && child !== false && child !== undefined) made.append(child);
  return made;
}

/** How much an action weighs, as the plain way names it: one primary action a step, secondary ones, and quiet ones found by their words. */
export type Weight = "primary" | "secondary" | "quiet";

/** A button that does what `does` names when pressed, holding the words or parts given. A quiet one is drawn as a link. */
export function action(does: string, weight: Weight, ...children: Child[]): HTMLButtonElement {
  const made = el("button", weight === "quiet" ? "mw-link" : "", ...children);
  made.type = "button";
  made.dataset.act = does;
  made.dataset.weight = weight;
  return made;
}

/** Words for assistive technology only: in the page, and not on the screen. */
export function unseen(words: string): HTMLSpanElement {
  return el("span", "mw-spoken", words);
}

/**
 * A small drawing of lines in a box of 24 by 24, in the colour of the words
 * around it: a decoration, never read out. Its lines are marks, which the
 * measurement judges against what lies behind them as it judges a chart's;
 * a drawing that is only a background, faint on purpose, says it is a guide.
 */
export function drawing(className: string, path: string, box = "0 0 24 24", is: "mark" | "guide" = "mark"): SVGSVGElement {
  const NS = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(NS, "svg");
  svg.setAttribute("class", className);
  svg.setAttribute("viewBox", box);
  svg.setAttribute("aria-hidden", "true");
  svg.setAttribute("focusable", "false");
  for (const d of path.split("|")) {
    const line = document.createElementNS(NS, "path");
    line.setAttribute("d", d);
    if (is === "mark") line.setAttribute("data-mark", "line");
    else line.setAttribute("data-guide", "");
    svg.append(line);
  }
  return svg;
}

/** A tick. */
export const TICK = "M5 12.5l4.5 4.5L19 7.5";
/** Two arrows that part: larger. */
export const LARGER = "M14 5h5v5M19 5l-6 6M10 19H5v-5M5 19l6-6";

let ids = 0;

/** An id no other element of the page has. */
export function freshId(): string {
  return `mw-${++ids}`;
}

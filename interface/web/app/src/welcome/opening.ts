// The opening: why the person sees this, what they are asked to do, how much
// there is to choose from, counted from the document, and the deck.
import type { WelcomeDoc } from "./types";
import { action, drawing, el } from "./dom";
import { words } from "./words";

/** The mark's idea, large and faint behind the opening: points joined by lines. Its own drawing, in a box of 100 by 100, and a background: a guide, not a mark. */
const POINTS = [[14, 22], [38, 8], [70, 14], [92, 34], [58, 40], [30, 52], [84, 66], [50, 78], [16, 84], [72, 94]] as const;
const LINES = [[0, 1], [1, 2], [2, 3], [1, 4], [2, 4], [3, 4], [0, 5], [4, 5], [4, 6], [3, 6], [5, 7], [6, 7], [5, 8], [7, 8], [7, 9], [6, 9]] as const;

function constellation(): HTMLElement {
  const at = (i: number) => `${POINTS[i]![0]} ${POINTS[i]![1]}`;
  const lines = LINES.map(([a, b]) => `M${at(a)}L${at(b)}`).join("");
  const points = POINTS.map((_, i) => `M${at(i)}h0`).join("");
  const box = el("div", "mw-constellation", drawing("", `${lines}|${points}`, "0 0 100 100", "guide"));
  box.setAttribute("aria-hidden", "true");
  return box;
}

/** The opening's view, with the deck's node in it. */
export function opening(doc: WelcomeDoc, deck: HTMLElement): HTMLElement {
  const w = words.opening;
  const title = el("h1", "", w.title[0], el("em", "", w.title[1]), w.title[2]);
  title.tabIndex = -1;
  const ways = doc.kinds.reduce((n, k) => n + k.ways.length, 0);
  const counted: [number, string][] = [
    [doc.kits.length, w.colours(doc.kits.length)],
    [doc.looks.length, w.styles(doc.looks.length)],
    [ways, w.layouts(ways)],
  ];
  // With one kit there is no colour to choose, so no colours are counted.
  if (doc.kits.length < 2) counted.shift();
  const tally = el("ul", "mw-tally", ...counted.map(([n, what]) => el("li", "", el("b", "", String(n)), ` ${what}`)));
  const start = action("start", "primary", w.start);
  start.classList.add("mw-start");
  return el(
    "main",
    "mw-main mw-opening",
    constellation(),
    el(
      "div",
      "mw-pitch",
      el("p", "mw-greeting", w.greeting),
      title,
      el("p", "mw-lead", w.lead(doc.brand)),
      tally,
      el("div", "mw-go", start, el("p", "mw-note", w.note)),
    ),
    deck,
  );
}

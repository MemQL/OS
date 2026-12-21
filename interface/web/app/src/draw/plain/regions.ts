// The frame and its regions: one element for each region, in the frame's
// reading order, inside one element that plain.css lays out.
import type { Arrangement, Region } from "../../view";

/** The frames the plain way lays out, and the region each puts before main. */
export const FRAME_REGIONS = {
  center: [],
  split: ["aside"],
  top: ["bar"],
  full: ["backdrop"],
} as const satisfies Record<string, readonly Region[]>;

export type PlainFrame = keyof typeof FRAME_REGIONS;

/** The regions of a frame, drawn: each one's element, and where its roles go. */
export interface Regions {
  /** The element plain.css lays out the frame in. */
  frame: HTMLElement;
  /** Each region's element, in reading order. */
  elements: { region: Region; element: HTMLElement; holder: HTMLElement }[];
}

/**
 * Makes the frame's regions, in reading order: the region before main, then
 * main. Main is a <main>, with a column in it that holds its roles; a bar is
 * a <header>. A region the arrangement leaves empty is still drawn, unless
 * filled says to draw only those that hold a role, as inside the shell.
 */
export function makeRegions(a: Arrangement, filled = false): Regions {
  if (!(a.frame in FRAME_REGIONS)) {
    throw new Error(`the plain way cannot lay out the frame ${a.frame}`);
  }
  const frame = document.createElement("div");
  frame.className = "mi-frame";
  const elements: Regions["elements"] = [];
  for (const region of FRAME_REGIONS[a.frame as PlainFrame]) {
    if (filled && !a.regions[region]?.length) continue;
    const element = document.createElement(region === "bar" ? "header" : "div");
    element.dataset.region = region;
    elements.push({ region, element, holder: element });
  }
  const main = document.createElement("main");
  main.dataset.region = "main";
  const column = document.createElement("div");
  column.className = "mi-column";
  main.append(column);
  elements.push({ region: "main", element: main, holder: column });
  frame.append(...elements.map((e) => e.element));
  return { frame, elements };
}

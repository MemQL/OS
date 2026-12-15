// Views for the drawing tests, put together from the parts Go writes
// (test/data/parts.json), and a stage to draw them on.
import { parseView, type Arrangement, type Contents, type View } from "../src/view";
import type { FlowState } from "../src/state";
import type { Drawing, Mode } from "../src/draw/way";
import { plain } from "../src/draw/plain/plain";
import partsJSON from "./data/parts.json";

export type LookId = "quiet" | "paper";
export type KitId = "neutral" | "marked" | "hard";

interface Made {
  id: string;
  arrangement: Arrangement;
  origin: { choices: Record<string, string> };
}

interface Parts {
  screens: Contents[];
  versions: Record<string, Made[]>;
  looks: View["look"][];
  kits: Record<KitId, { brand: View["brand"]; colours: Record<LookId, View["colours"]> }>;
}

export const parts = partsJSON as unknown as Parts;

/** The roles the screen uses: those its first starter places. */
function rolesOfScreen(name: string): string[] {
  const made = parts.versions[name]?.[0];
  if (!made) {
    throw new Error(`no starter for ${name} in parts.json`);
  }
  return Object.values(made.arrangement.regions).flatMap((roles) => roles ?? []);
}

/**
 * The screens of parts.json that plain can draw, every role of theirs being
 * one plain lists, by full name, in the order of parts.json. The drawing
 * tests walk these.
 */
export const SCREENS: readonly string[] = parts.screens
  .map((c) => c.screen)
  .filter((name) => rolesOfScreen(name).every((r) => plain.roles.includes(r)));

/** The full name of a screen: "sign-in" is "identity/sign-in". */
export function screenName(screen: string): string {
  return screen.includes("/") ? screen : `identity/${screen}`;
}

/** The contents of a screen. */
export function contentsOf(screen: string): Contents {
  const name = screenName(screen);
  const c = parts.screens.find((s) => s.screen === name);
  if (!c) {
    throw new Error(`no screen ${name} in parts.json`);
  }
  return c;
}

/** The look's values. */
export function lookOf(look: LookId): View["look"] {
  const l = parts.looks.find((x) => x.id === look);
  if (!l) {
    throw new Error(`no look ${look} in parts.json`);
  }
  return l;
}

/** The name a starter's recipe gives it. */
export function starterName(screen: string, starter: number): string {
  return parts.versions[screenName(screen)]?.[starter]?.origin.choices.name ?? `starter ${starter}`;
}

/**
 * Puts a view together from an arrangement and passes it through parseView.
 * It throws, naming the version, when the page would draw the built-in
 * arrangement instead of this one.
 */
export function viewWith(arrangement: Arrangement, id: string, look: LookId, kit: KitId, name: string): View {
  const k = parts.kits[kit];
  const raw = {
    format: 1,
    screen: arrangement.screen,
    version: id,
    contents: contentsOf(arrangement.screen),
    arrangement,
    look: lookOf(look),
    brand: k.brand,
    colours: k.colours[look],
    draw: "plain",
  };
  const { view, fellBack } = parseView(JSON.parse(JSON.stringify(raw)));
  if (fellBack) {
    throw new Error(`${name} fell back to the built-in arrangement`);
  }
  return view;
}

/** The screen's starter version, in the look, with the kit's brand and colours. */
export function viewOf(screen: string, starter: number, look: LookId, kit: KitId): View {
  const made = parts.versions[screenName(screen)]?.[starter];
  if (!made) {
    throw new Error(`no starter ${starter} for ${screenName(screen)}`);
  }
  return viewWith(made.arrangement, made.id, look, kit, `${screenName(screen)}, starter ${made.origin.choices.name}`);
}

/**
 * Every starter of the screens plain can draw, in both looks with the neutral
 * kit, then sign-in's starters in quiet with the hard kit.
 */
export function everyView(): { name: string; view: View }[] {
  const out: { name: string; view: View }[] = [];
  const add = (screen: string, starter: number, look: LookId, kit: KitId) => {
    out.push({
      name: `${screen} ${starterName(screen, starter)} ${look} ${kit}`,
      view: viewOf(screen, starter, look, kit),
    });
  };
  for (const screen of SCREENS) {
    for (let i = 0; i < 8; i++) {
      for (const look of ["quiet", "paper"] as const) {
        add(screen, i, look, "neutral");
      }
    }
  }
  for (let i = 0; i < 8; i++) {
    add("sign-in", i, "quiet", "hard");
  }
  return out;
}

let staged: HTMLElement | undefined;

/**
 * An empty element of the width in #stage. The element the call before made
 * is removed first, so one stage at most is in the page, and none is left
 * from an earlier test.
 */
export function stage(width: number): HTMLElement {
  unstage();
  const root = document.getElementById("stage");
  if (!root) {
    throw new Error("the page has no #stage");
  }
  const el = document.createElement("div");
  el.style.setProperty("inline-size", `${width}px`);
  root.append(el);
  staged = el;
  return el;
}

/** Removes the last stage, if any. */
export function unstage(): void {
  staged?.remove();
  staged = undefined;
}

/** The state at the step, showing the notice when one is named. */
export function stateAt(step: string, notice?: string): FlowState {
  return { step, busy: false, held: false, values: {}, ...(notice ? { notice: { id: notice } } : {}) };
}

/** Each step of the view, with its first notice when it has any. */
export function stepsOf(view: View): FlowState[] {
  return view.contents.steps.map((s) => stateAt(s.id, s.notices?.[0]?.id));
}

/** A view drawn the plain way on a stage of the width. */
export interface Drawn {
  host: HTMLElement;
  drawing: Drawing;
  /** Each call of act, in order. */
  acts: { does: string; values: Record<string, string> }[];
}

/** Draws the view at the state on a new stage of the width. */
export function drawAt(view: View, state: FlowState, width: number, options?: { mode?: Mode; inert?: boolean }): Drawn {
  const host = stage(width);
  const acts: Drawn["acts"] = [];
  const drawing = plain.mount(host, view, state, (does, values) => acts.push({ does, values }), options);
  return { host, drawing, acts };
}

/** The element of the role in the host, or null. */
export function role(host: HTMLElement, name: string): HTMLElement | null {
  return host.querySelector<HTMLElement>(`[data-role="${name}"]`);
}

/** The action buttons of weight primary in the host. */
export function primaries(host: HTMLElement): HTMLButtonElement[] {
  return [...host.querySelectorAll<HTMLButtonElement>('button[data-weight="primary"]')];
}

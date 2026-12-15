// Views for the drawing tests, put together from the parts Go writes
// (test/data/parts.json), and a stage to draw them on.
import { parseView, type Arrangement, type Collection, type Contents, type Density, type Options, type View } from "../src/view";
import type { FlowState, Item } from "../src/state";
import type { Drawing, Mode } from "../src/draw/way";
import { plain } from "../src/draw/plain/plain";
import { loadPieces } from "../src/draw/plain/pieces";
import { ok } from "./harness";
import partsJSON from "./data/parts.json";

/**
 * Why the pieces' bundle did not come, if it did not. It is asked for before
 * any test runs, so a drawing in a test draws its pieces at once, as the
 * page does once the bundle has come.
 */
export const piecesFailure: unknown = await loadPieces().then(() => undefined, (e: unknown) => e ?? new Error("the pieces did not load"));

/** How long a test, or the measurement, waits for a host's pieces. */
export const PIECES_SETTLE_MS = 5000;

/** Whether a piece of the host, or of a drawing in it, waits for the pieces' bundle. */
function piecesWait(host: HTMLElement): boolean {
  return host.matches("[data-pieces]") || host.querySelector("[data-pieces]") !== null;
}

/**
 * Resolves once no piece of the host, or of a drawing in it, waits for the
 * pieces' bundle, and two frames have passed, so the kinds have seen their
 * width; at once for a host with no piece. It rejects when the host still
 * waits after PIECES_SETTLE_MS.
 */
export async function piecesSettled(host: HTMLElement, limit = PIECES_SETTLE_MS): Promise<void> {
  if (!host.querySelector(".mi-piece") && !piecesWait(host)) return;
  await new Promise<void>((resolve, reject) => {
    let timer = 0;
    const watch = new MutationObserver(() => check());
    const end = (e?: Error) => {
      clearTimeout(timer);
      watch.disconnect();
      if (e) reject(e);
      else requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
    };
    const check = () => {
      if (!piecesWait(host)) end();
    };
    timer = window.setTimeout(() => end(new Error(`pieces still loading after ${limit / 1000} seconds`)), limit);
    watch.observe(host, { attributes: true, attributeFilter: ["data-pieces"], subtree: true });
    check();
  });
}

export type LookId = "quiet" | "tidy" | "square" | "grouped" | "paper" | "tonal" | "soft" | "glass" | "bold" | "playful" | "raised" | "swiss" | "terminal" | "editorial" | "blueprint" | "sketch";
export type KitId = "neutral" | "marked" | "hard" | "duo";

interface Made {
  id: string;
  arrangement: Arrangement;
  origin: { choices: Record<string, string> };
}

/**
 * One kind of example screen (interface/examples): its contents, the part of
 * a flow's state it is drawn with, and its ways.
 */
export interface ExampleKind {
  id: string;
  name: string;
  group: string;
  contents: Contents;
  state: Pick<FlowState, "step"> & Partial<Pick<FlowState, "values" | "facts" | "options" | "items">>;
  ways: { id: string; label: string; arrangement: Arrangement }[];
  room?: string;
}

interface Parts {
  screens: Contents[];
  versions: Record<string, Made[]>;
  looks: View["look"][];
  kits: Record<KitId, { brand: View["brand"]; colours: Record<LookId, View["colours"]> }>;
  examples: ExampleKind[];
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

/** The rooms a view may be drawn in, and the ways a list may be drawn, in order. */
export const DENSITIES: readonly Density[] = ["compact", "normal", "roomy"];
export const COLLECTIONS: readonly Options["collection"][] = ["cards", "tiles", "rows"];

/**
 * Puts a view together from an arrangement, in the room, normal unless
 * named, and passes it through parseView. It throws, naming the version,
 * when the page would draw the built-in arrangement instead of this one.
 */
export function viewWith(
  arrangement: Arrangement, id: string, look: LookId, kit: KitId, name: string, density: Density = "normal",
  contents: Contents = contentsOf(arrangement.screen),
): View {
  const k = parts.kits[kit];
  const raw = {
    format: 1,
    screen: arrangement.screen,
    version: id,
    contents,
    arrangement,
    look: lookOf(look),
    density,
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

/** The screen's starter version, in the look and the room, with the kit's brand and colours. */
export function viewOf(screen: string, starter: number, look: LookId, kit: KitId, density: Density = "normal"): View {
  const made = parts.versions[screenName(screen)]?.[starter];
  if (!made) {
    throw new Error(`no starter ${starter} for ${screenName(screen)}`);
  }
  return viewWith(made.arrangement, made.id, look, kit, `${screenName(screen)}, starter ${made.origin.choices.name}`, density);
}

/** The view with its list drawn the way given. A starter draws a list as cards. */
export function drawnAs(view: View, collection: Options["collection"]): View {
  return { ...view, arrangement: { ...view.arrangement, options: { ...view.arrangement.options, collection } } };
}

/** The looks the drawing tests walk: every look that ships. */
export const LOOKS: readonly LookId[] = ["quiet", "tidy", "square", "grouped", "paper", "tonal", "soft", "glass", "bold", "playful", "raised", "swiss", "terminal", "editorial", "blueprint", "sketch"];

/**
 * Every starter of the screens plain can draw, in every look with the
 * neutral kit, then sign-in's starters in quiet and in tidy with the hard
 * kit. A look with a skin is drawn in it once the skin is worn
 * (test/skin.test.ts wears it first).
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
      for (const look of LOOKS) {
        add(screen, i, look, "neutral");
      }
    }
  }
  for (let i = 0; i < 8; i++) {
    add("sign-in", i, "quiet", "hard");
    add("sign-in", i, "tidy", "hard");
  }
  return out;
}

/**
 * Every starter of the screens plain can draw in the rooms compact and
 * roomy, and every starter of a screen with a list with the list drawn as
 * tiles and as rows, in quiet with the neutral kit. With everyView, the
 * house rules are held in every room and every way to draw a list.
 */
export function everyRoomAndWay(): { name: string; view: View }[] {
  const out: { name: string; view: View }[] = [];
  for (const screen of SCREENS) {
    const hasList = contentsOf(screen).steps.some((s) => s.collection);
    for (let i = 0; i < 8; i++) {
      const name = `${screen} ${starterName(screen, i)} quiet neutral`;
      for (const density of ["compact", "roomy"] as const) {
        out.push({ name: `${name} ${density}`, view: viewOf(screen, i, "quiet", "neutral", density) });
      }
      if (!hasList) continue;
      for (const way of ["tiles", "rows"] as const) {
        out.push({ name: `${name} as ${way}`, view: drawnAs(viewOf(screen, i, "quiet", "neutral"), way) });
      }
    }
  }
  return out;
}

/** A view drawn at one state. */
export interface ViewAt {
  name: string;
  view: View;
  state: FlowState;
}

/** The example's own state, as a flow hands it to the drawing. */
export function exampleState(kind: ExampleKind): FlowState {
  return { busy: false, held: false, values: {}, ...JSON.parse(JSON.stringify(kind.state)) };
}

/**
 * Every example in every way, at its own state, in both looks with the
 * neutral kit and in quiet in the rooms compact and roomy.
 */
export function everyExample(): ViewAt[] {
  const out: ViewAt[] = [];
  for (const kind of parts.examples) {
    for (const way of kind.ways) {
      const name = `example ${kind.id} ${way.id}`;
      const add = (look: LookId, density: Density) => {
        const n = `${name} ${look} ${density}`;
        out.push({ name: n, view: viewWith(way.arrangement, way.id, look, "neutral", n, density, kind.contents), state: exampleState(kind) });
      };
      add("quiet", "normal");
      add("paper", "normal");
      add("quiet", "compact");
      add("quiet", "roomy");
    }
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

/** Sixteen options of a choice, each as long as a look's name and label: more than radio buttons hold. */
export const SIXTEEN: readonly { id: string; label: string }[] = Array.from({ length: 16 }, (_, i) => ({
  id: `look-${i + 1}`,
  label: `Look ${i + 1} · Rounded and tinted, with a long label`,
}));

/** The kits an account offers by default, as Your look names them: the seven built-in ones by their labels, then "As the account". */
export const EIGHT_KITS: readonly { id: string; label: string }[] = [
  { id: "", label: "As the account" },
  ...["evergreen", "chartreuse", "lagoon", "ultramarine", "amethyst", "orchid", "onyx"].map((id) => ({ id, label: id[0]!.toUpperCase() + id.slice(1) })),
];

/** The options a choice really has when the account has all it can, or null for a choice with no fixed count. */
function real(screen: string, field: string): { id: string; label: string }[] | null {
  if (field === "look" && (screen === "os/look" || screen === "os/screens")) return [...SIXTEEN];
  if (field === "kit" && screen === "os/look") return [...EIGHT_KITS];
  return null;
}

/**
 * What a flow hands the drawing at the step: a value for each fact, three
 * options for each choice that has none of its own, except the choices with
 * as many as a person meets (sixteen, as many as the looks, for Your look's
 * style and for the Screens' look; eight for Your look's kit), and three
 * items for a collection.
 */
export function supplied(view: View, step: string): Pick<FlowState, "facts" | "options" | "items"> {
  const s = view.contents.steps.find((x) => x.id === step);
  if (!s) {
    throw new Error(`the screen has no step ${step}`);
  }
  const out: Pick<FlowState, "facts" | "options" | "items"> = {};
  if (s.facts?.length) {
    out.facts = Object.fromEntries(s.facts.map((f) => [f.id, `The ${f.label.toLowerCase()}`]));
  }
  for (const f of s.fields ?? []) {
    if (f.kind === "choice" && !f.options?.length) {
      const options = real(view.screen, f.id) ?? [{ id: "first", label: "First" }, { id: "second", label: "Second" }, { id: "third", label: "Third" }];
      out.options = { ...out.options, [f.id]: options };
    }
  }
  if (s.collection) {
    out.items = itemsOf(s.collection, 3);
  }
  return out;
}

/**
 * n items for the collection, v1 to vn: the first marked "Default" with a
 * note, the second with its first toggle on, the third without its last
 * action. label gives each item's label.
 */
export function itemsOf(c: Collection, n: number, label: (i: number) => string = (i) => `Version ${i + 1}`): Item[] {
  const toggle = c.actions?.find((a) => a.toggle);
  const last = c.actions?.[c.actions.length - 1];
  return Array.from({ length: n }, (_, i) => ({
    id: `v${i + 1}`,
    label: label(i),
    ...(i % 3 === 0 ? { marks: ["Default"], note: "Starter" } : {}),
    ...(i % 3 === 1 && toggle ? { on: [toggle.id] } : {}),
    ...(i % 3 === 2 && last ? { off: [last.id] } : {}),
  }));
}

/** Each step of the view, with its first notice when it has any, and what a flow supplies for it. */
export function stepsOf(view: View): FlowState[] {
  return view.contents.steps.map((s) => ({ ...stateAt(s.id, s.notices?.[0]?.id), ...supplied(view, s.id) }));
}

/** A view drawn the plain way on a stage of the width. */
export interface Drawn {
  host: HTMLElement;
  drawing: Drawing;
  /** Each call of act, in order, with the item when there is one. */
  acts: { does: string; values: Record<string, string>; item?: string }[];
}

/** Draws the view at the state on a new stage of the width. */
export function drawAt(view: View, state: FlowState, width: number, options?: { mode?: Mode; inert?: boolean }): Drawn {
  const host = stage(width);
  const acts: Drawn["acts"] = [];
  const drawing = plain.mount(host, view, state, (does, values, item) => {
    acts.push(item === undefined ? { does, values } : { does, values, item });
  }, options);
  return { host, drawing, acts };
}

/**
 * The elements of the selector that belong to the drawing in the host, and
 * not to a preview drawn inside it.
 */
export function own<E extends Element = HTMLElement>(host: HTMLElement, selector: string): E[] {
  return [...host.querySelectorAll<E>(selector)].filter((e) => e.closest(".mi") === host);
}

/** The element of the role in the host, not in a preview inside it, or null. */
export function role(host: HTMLElement, name: string): HTMLElement | null {
  return own(host, `[data-role="${name}"]`)[0] ?? null;
}

/** The action buttons of weight primary in the host, not in a preview inside it. */
export function primaries(host: HTMLElement): HTMLButtonElement[] {
  return own<HTMLButtonElement>(host, 'button[data-weight="primary"]');
}

/**
 * Fails unless every button, input and select of the drawing in the host is
 * at least 44 by 44 pixels. A radio button's target is the label around it: a press
 * anywhere on the label picks the option. A preview's controls are inert and
 * are not targets.
 */
export function targets(name: string, host: HTMLElement): void {
  for (const el of own(host, "button, input, select")) {
    const radio = el instanceof HTMLInputElement && el.type === "radio";
    const target = radio ? el.closest("label") : el;
    ok(target, `${name}: the radio button ${el.getAttribute("value")} has no label around it`);
    const r = target.getBoundingClientRect();
    const what = el.dataset.action ?? el.dataset.itemAction ?? (el.id || el.getAttribute("value"));
    ok(r.width >= 44 && r.height >= 44, `${name}: ${el.tagName} ${what} is ${r.width} by ${r.height}`);
  }
}

/** Fails unless the host scrolls sideways no further than its width. */
export function noSideways(name: string, host: HTMLElement, width: number): void {
  ok(host.scrollWidth <= width, `${name}: scrollWidth ${host.scrollWidth}`);
}

/**
 * Resolves, once a stylesheet link to href has loaded or failed, with what
 * drawn says at that moment: before any code waiting for the skin goes on.
 * It listens as the event comes down to the link, before the link's own
 * listeners hear it.
 */
export function drawnWhenSkinSettles(href: string, drawn: () => boolean): Promise<boolean> {
  return new Promise((resolve) => {
    const settle = (e: Event) => {
      if (!(e.target instanceof HTMLLinkElement) || e.target.getAttribute("href") !== href) return;
      document.removeEventListener("load", settle, true);
      document.removeEventListener("error", settle, true);
      resolve(drawn());
    };
    document.addEventListener("load", settle, true);
    document.addEventListener("error", settle, true);
  });
}

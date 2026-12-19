import { suggestionProblem } from "../src/flow/forms";
// What the welcome's tests share: the document the test server serves and
// copies of it of other sizes, a welcome started on the stage with stand-ins
// for the skins, the clock and the end, and how a test finds and presses what
// a person would.
import { ok } from "./harness";
import { fakePorts, settled, type FakeClock } from "./fakes";
import { stage, unstage } from "./fixtures";
import { plain } from "../src/draw/plain/plain";
import { dress } from "../src/draw/plain/tokens";
import type { WayToDraw } from "../src/draw/way";
import type { View } from "../src/view";
import { parseWelcome, start, type Outcome, type WelcomeDeps } from "../src/welcome/main";
import type { WelcomeDoc } from "../src/welcome/types";
import type { Known } from "../src/welcome/rules";

let json: unknown;

/** What the test server serves at /_interface/welcome, a copy of its own each time. */
export async function servedJSON(): Promise<unknown> {
  json ??= await (await fetch("/_interface/welcome")).json();
  return structuredClone(json);
}

/** The served document, read: eight kits, every look, the five kinds. */
export async function served(): Promise<WelcomeDoc> {
  return parseWelcome(await servedJSON());
}

/** The document with these kits only, in this order: the first is the default. */
export function withKits(doc: WelcomeDoc, ids: readonly string[]): WelcomeDoc {
  const kits = ids.map((id) => doc.kits.find((k) => k.id === id)!);
  const colours = Object.fromEntries(
    Object.entries(doc.colours).map(([look, by]) => [look, Object.fromEntries(ids.map((id) => [id, by[id]!]))]),
  );
  return { ...doc, brand: kits[0]!.name, kits, colours };
}

/** The document with its looks repeated, under new ids and names in the same families, until there are n. */
export function withLooks(doc: WelcomeDoc, n: number): WelcomeDoc {
  const looks = doc.looks.slice(0, n);
  const colours = { ...doc.colours };
  for (let i = 0; looks.length < n; i++) {
    const from = doc.looks[i % doc.looks.length]!;
    const round = Math.floor(i / doc.looks.length) + 2;
    const id = `${from.id}-${round}`;
    const name = `${from.name} ${round}`;
    looks.push({ ...from, id, name, label: `${from.label} ${round}`, values: { ...from.values, id, name, skin: false } });
    colours[id] = doc.colours[from.id]!;
  }
  return { ...doc, looks, colours };
}

/** What a later visit starts from: the document's second kit and look, and nothing picked yet. */
export function knownIn(doc: WelcomeDoc): Known {
  return {
    kit: (doc.kits[1] ?? doc.kits[0]!).id,
    look: (doc.looks[1] ?? doc.looks[0]!).id,
    density: "normal",
    taste: { v: 1, looks: {}, traits: {}, ways: {} },
    asked: [],
  };
}

/** One screen the way to draw was asked to mount. */
export interface Mounted {
  host: HTMLElement;
  view: View;
  step: string;
  mode: string | undefined;
  inert: boolean | undefined;
}

/** The plain way, listing in mounts every screen it is asked to mount. */
export function listening(mounts: Mounted[]): WayToDraw {
  return {
    ...plain,
    mount(host, view, state, act, options) {
      mounts.push({ host, view, step: state.step, mode: options?.mode, inert: options?.inert });
      return plain.mount(host, view, state, act, options);
    },
  };
}

/** A way that draws nothing: for a test of the welcome's own frame alone. */
export const blank: WayToDraw = {
  ...plain,
  mount: () => ({ update() {}, destroy() {} }),
};

/** A welcome running on the stage. */
export interface Running {
  host: HTMLElement;
  /** Each end the welcome called, in order. */
  outcomes: Outcome[];
  /** The look of every skin asked for, in order. */
  skins: string[];
  /** Each page title the welcome gave, in order. */
  titles: string[];
  /** The welcome's clock: time moves only when the test advances it. */
  clock: FakeClock;
  stop(): void;
}

/**
 * Starts the welcome on a new stage of the width, 1280 unless given, with the
 * plain way, skins and a pieces' bundle that come at once, seed 7, light
 * mode, no motion and a clock of the test's; anything in options takes the
 * place of these.
 */
export function run(doc: WelcomeDoc, options: Partial<WelcomeDeps> & { width?: number } = {}): Running {
  const { width = 1280, ...deps } = options;
  const host = stage(width);
  const outcomes: Outcome[] = [];
  const skins: string[] = [];
  const titles: string[] = [];
  const clock = fakePorts().clock;
  const running = start(host, {
    doc,
    way: plain,
    wearSkin(look) {
      skins.push(look);
      return Promise.resolve();
    },
    dress,
    pieces: () => Promise.resolve(),
    seed: 7,
    mode: "light",
    reducedMotion: () => true,
    after: (ms, run) => clock.after(ms, run),
    title: (text) => titles.push(text),
    done: (outcome) => outcomes.push(outcome),
    validateRequest: suggestionProblem,
    ...deps,
  });
  return {
    host,
    outcomes,
    skins,
    titles,
    clock,
    stop() {
      running.stop();
      unstage();
    },
  };
}

/** Waits until the condition holds, failing with what when it never does. */
export async function until(what: string, holds: () => boolean, rounds = 300): Promise<void> {
  for (let i = 0; i < rounds; i++) {
    if (holds()) return;
    await settled();
  }
  throw new Error(`never: ${what}`);
}

/** An element's words, its spaces folded. */
export function words(el: Element | null | undefined): string {
  return (el?.textContent ?? "").replace(/\s+/g, " ").trim();
}

/** The words of the first element the selector finds in the host, or "" when there is none a person can see. */
export function said(host: HTMLElement, selector: string): string {
  const el = [...host.querySelectorAll(selector)].find((e) => e.checkVisibility());
  return words(el);
}

/** The button with these words that a person can see, if there is one. */
export function button(host: HTMLElement, text: string): HTMLButtonElement | undefined {
  return [...host.querySelectorAll("button")].find((b) => b.checkVisibility() && words(b) === text);
}

/** Presses the button with these words; it fails when there is none or it is disabled. */
export function press(host: HTMLElement, text: string): void {
  const b = button(host, text);
  ok(b, `no button "${text}"`);
  ok(!b.disabled, `the button "${text}" is disabled`);
  b.click();
}

/**
 * The welcome's own primary actions. An example screen has a primary action
 * of its own; it is a picture of a screen, inert, and not one of the frame's.
 */
export function primaries(host: HTMLElement): HTMLElement[] {
  return [...host.querySelectorAll<HTMLElement>('[data-weight="primary"]')].filter((b) => !b.closest(".mw-shot"));
}

/** The view's heading. */
export function heading(host: HTMLElement): HTMLElement | null {
  return host.querySelector("h1");
}

/** The step's options, in order. */
export function choices(host: HTMLElement): HTMLElement[] {
  return [...host.querySelectorAll<HTMLElement>('[role="radio"]')];
}

/** The id of the option chosen, or null. */
export function chosen(host: HTMLElement): string | null {
  return choices(host).find((c) => c.getAttribute("aria-checked") === "true")?.dataset.id ?? null;
}

/** Presses a key on the element, as a keyboard would; true when nothing took the key. */
export function key(el: Element, name: string): boolean {
  return el.dispatchEvent(new KeyboardEvent("keydown", { key: name, bubbles: true, cancelable: true }));
}

/** Chooses the option at the index and presses Next. */
export function pick(host: HTMLElement, index: number): void {
  const option = choices(host)[index];
  ok(option, `no option ${index + 1}`);
  option.click();
  press(host, "Next →");
}

/** The numbers under ten as the welcome writes them in a sentence. */
export const NUMBER_WORDS = ["zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"];

/** The document with its kits repeated, under new ids and labels, until there are n. */
export function withMoreKits(doc: WelcomeDoc, n: number): WelcomeDoc {
  const kits = [...doc.kits];
  const colours = Object.fromEntries(Object.entries(doc.colours).map(([look, by]) => [look, { ...by }]));
  for (let i = 0; kits.length < n; i++) {
    const from = doc.kits[i % doc.kits.length]!;
    const round = Math.floor(i / doc.kits.length) + 2;
    const id = `${from.id}-${round}`;
    kits.push({ ...from, id, label: `${from.label} ${round}` });
    for (const look of Object.keys(colours)) colours[look]![id] = doc.colours[look]![from.id]!;
  }
  return { ...doc, kits, colours };
}

/** The welcome's own frame in the stage: what it drew, around the example screens. */
export function frameOf(host: HTMLElement): HTMLElement {
  const frame = host.firstElementChild;
  ok(frame instanceof HTMLElement, "the welcome drew nothing");
  return frame;
}

/** Takes the example screens out of the frame and leaves their boxes: what is left is the welcome's own. */
export function bare(frame: HTMLElement): void {
  for (const shot of frame.querySelectorAll(".mw-shot")) shot.replaceChildren();
}

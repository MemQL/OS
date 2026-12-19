// The page's side of the welcome a first visit opens with: the one entry the
// browser keeps of it, the three loads the welcome is made of, and the port
// the shell reaches them through, so a test can stand in for the storage and
// the loads. The welcome is a bundle of its own: this file imports only its
// types, and the browser loads its module when a first visit needs it.
import type * as Welcome from "./welcome/main";
import type { Result as Picked } from "./welcome/rules";
import type { WelcomeDoc } from "./welcome/types";
import type { Mode } from "./draw/way";
import type { Clock } from "./ports";
import { DENSITIES, type Density } from "./view";

/** The one entry the browser keeps, in localStorage: what the welcome ended with. */
export const ENTRY_KEY = "memql.interface.welcome";

/** The mark of the tab a welcome was finished in, in sessionStorage: "1". */
export const TAB_KEY = "memql.interface.welcome.tab";

/** How long the welcome's three loads may take together before the page shows sign-in instead, in milliseconds. */
export const WELCOME_WAIT_MS = 3_000;

/** What the browser keeps of the welcome. */
export interface WelcomeKeep {
  /** The entry's text, or null when there is none. It may throw when the browser lets nothing be read. */
  read(): string | null;
  /** Keeps the text as the entry. It may throw when the browser lets nothing be kept. */
  write(text: string): void;
  /** Marks this tab as the one the welcome was finished in. */
  mark(): void;
}

/** What the page asks of the browser for the welcome. */
export interface WelcomePort {
  keep: WelcomeKeep;
  /** The welcome's module, /welcome.js. */
  module(): Promise<typeof Welcome>;
  /** The welcome's stylesheet, /welcome.css, linked in the document; resolved once it applies. */
  styles(): Promise<void>;
  /** The welcome's document, GET /_interface/welcome, as JSON not yet checked. */
  document(): Promise<unknown>;
  /** A seed for this visit: 32 bits of chance. */
  seed(): number;
  /** Whether the person asks for less motion. */
  reducedMotion(): boolean;
}

/**
 * What the entry says. none: the browser keeps no entry, and a first visit
 * opens with the welcome. done: a welcome was finished, and the screens
 * before sign-in wear what it ended with. skipped: no welcome and the
 * instance's own look; an entry that cannot be read counts as this.
 */
export type Kept =
  | { state: "none" }
  | { state: "skipped" }
  | { state: "done"; look: string; kit: string; density: Density; way?: string; mode: Mode };

const MODES: readonly unknown[] = ["auto", "light", "dark"];

/**
 * An id as an entry may hold one: a line of text, not empty and not long.
 * Whether it names anything is the instance's to say: it ignores an id that
 * is not on its list.
 */
function isId(value: unknown): value is string {
  return typeof value === "string" && /^[^\u0000-\u001f\u007f]{1,128}$/.test(value);
}

/**
 * Reads the entry's text. Text that is not JSON, not an object of v 1, in a
 * state other than done, or done with a look, kit, room, mode or way that
 * cannot be one, reads as skipped: the page never shows the welcome over an
 * entry, and never changes one it cannot read.
 */
export function readEntry(text: string | null): Kept {
  if (text === null) return { state: "none" };
  let entry: unknown;
  try {
    entry = JSON.parse(text);
  } catch {
    return { state: "skipped" };
  }
  if (typeof entry !== "object" || entry === null || Array.isArray(entry)) return { state: "skipped" };
  const e = entry as Record<string, unknown>;
  const density = (DENSITIES as readonly unknown[]).includes(e.density);
  if (e.v !== 1 || e.state !== "done" || !isId(e.look) || !isId(e.kit) || !density || !MODES.includes(e.mode)) return { state: "skipped" };
  if (e.way !== undefined && !isId(e.way)) return { state: "skipped" };
  return {
    state: "done",
    look: e.look,
    kit: e.kit,
    density: e.density as Density,
    mode: e.mode as Mode,
    ...(e.way === undefined ? {} : { way: e.way }),
  };
}

/** The time as an entry holds it: UTC to the second, such as 2026-12-15T10:00:00Z. */
function stamp(ms: number): string {
  return new Date(ms).toISOString().replace(/\.\d{3}Z$/, "Z");
}

/**
 * The entry of a finished welcome, as text: the kit, look and room picked,
 * the way of the sign-in example, the taste and the picks, drawn as the
 * system says until the person chooses a mode, and not yet saved to a person.
 * It names nobody: no name, address, token, code or identifier.
 */
export function doneEntry(result: Picked, at: number, localMode?: Mode): string {
  const way = result.ways["signin"];
  return JSON.stringify({
    v: 1,
    state: "done",
    look: result.look,
    kit: result.kit,
    density: result.density,
    mode: localMode ?? "auto",
    ...(way === undefined ? {} : { way }),
    taste: result.taste,
    picks: result.picks,
    at: stamp(at),
    // An edit from sign-in belongs to this browser. Never queue it for
    // an account write when someone signs in on a shared device.
    saved: localMode !== undefined,
  });
}

/** The entry of a person who said they already have an account, as text. */
export function skippedEntry(at: number): string {
  return JSON.stringify({ v: 1, state: "skipped", at: stamp(at) });
}

/** The welcome as loaded: its module, and its document, read. */
export interface Loaded {
  welcome: typeof Welcome;
  doc: WelcomeDoc;
}

/**
 * Starts the welcome's three loads together and gives them when all have
 * come within WELCOME_WAIT_MS by the clock; null when one fails, when they
 * are late, or when the document cannot be read, which is reported.
 */
export async function loadWelcome(port: WelcomePort, clock: Clock): Promise<Loaded | null> {
  const loads = (async () => Promise.all([port.module(), port.styles(), port.document()]))();
  loads.catch(() => {}); // a load that fails after the wait has nobody left to tell
  let cancel = () => {};
  const late = new Promise<null>((resolve) => {
    cancel = clock.after(WELCOME_WAIT_MS, () => resolve(null));
  });
  let loaded: [typeof Welcome, void, unknown] | null;
  try {
    loaded = await Promise.race([loads, late]);
  } catch {
    return null;
  } finally {
    cancel();
  }
  if (!loaded) return null;
  try {
    return { welcome: loaded[0], doc: loaded[0].parseWelcome(loaded[2]) };
  } catch (e) {
    reportError(e);
    return null;
  }
}

/** Loads a module by an address given at run time: no import names it, so no bundle carries it. */
function load(address: string): Promise<unknown> {
  return import(address);
}

/**
 * Links the stylesheet in the document's head, once, and resolves when it
 * applies. A link that fails is taken out again, so a later visit tries anew,
 * and the promise rejects.
 */
function linked(href: string): Promise<void> {
  const head = document.head;
  const found = [...head.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')].find((l) => l.getAttribute("href") === href);
  if (found?.sheet) return Promise.resolve();
  const link = found ?? document.createElement("link");
  return new Promise<void>((resolve, reject) => {
    link.addEventListener("load", () => resolve(), { once: true });
    link.addEventListener(
      "error",
      () => {
        link.remove();
        reject(new Error(`the stylesheet ${href} did not load`));
      },
      { once: true },
    );
    if (!found) {
      link.rel = "stylesheet";
      link.href = href;
      head.append(link);
    }
  });
}

/**
 * The port over the browser: the entry in localStorage and the tab mark in
 * sessionStorage, under their two names and nothing else; the module, the
 * stylesheet and the document from the address that serves the page; a seed
 * from the browser's own chance.
 */
export function browserWelcome(): WelcomePort {
  return {
    keep: {
      read: () => window.localStorage.getItem(ENTRY_KEY),
      write: (text) => window.localStorage.setItem(ENTRY_KEY, text),
      mark: () => window.sessionStorage.setItem(TAB_KEY, "1"),
    },
    module: () => load("/welcome.js") as Promise<typeof Welcome>,
    styles: () => linked("/welcome.css"),
    async document() {
      const response = await fetch("/_interface/welcome");
      if (!response.ok) throw new Error(`the welcome's document: status ${response.status}`);
      return (await response.json()) as unknown;
    },
    seed: () => crypto.getRandomValues(new Uint32Array(1))[0]!,
    reducedMotion: () => window.matchMedia("(prefers-reduced-motion: reduce)").matches,
  };
}

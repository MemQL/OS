// The developer gallery's page for the welcome: the welcome as an instance
// serves it (its module, its stylesheet and its document, loaded as the page
// people use loads them), begun where the address says, so each of its views
// can be seen and photographed without clicking. When the welcome ends, the
// page says how, and shows the entry the page people use would keep; it keeps
// nothing itself. The page people use takes no such address.
import type { From } from "../welcome/main";
import type { Known } from "../welcome/rules";
import type { WelcomeDoc } from "../welcome/types";
import type { Mode } from "../draw/way";
import { browserWelcome, doneEntry, loadWelcome, skippedEntry } from "../firstvisit";
import { plain } from "../draw/plain/plain";
import { dress } from "../draw/plain/tokens";
import { wearSkin } from "../draw/plain/skin";
import { loadPieces } from "../draw/plain/pieces";
import { systemClock } from "../http/clock";

/** What the address asks for. */
export interface Asked {
  /** The seed the steps are dealt from; 1 unless a whole number is given. */
  seed: number;
  mode: Mode;
  /** Where the welcome begins: the answers so far, the view, the option looked at closer and the one chosen. */
  from: From;
  /** The kit to wear first, the brand's own; "" for the document's order. */
  kit: string;
  /** How many kits to offer, the first ones; 0 for all. */
  kits: number;
  /** A later visit: a check-in. */
  later: boolean;
}

const VIEWS: readonly string[] = ["opening", "pick", "closer", "result"];
const MODES: readonly string[] = ["auto", "light", "dark"];

/** A whole number of at least least, or undefined. */
function whole(text: string | null, least: number): number | undefined {
  if (text === null || !/^\d+$/.test(text)) return undefined;
  const n = Number(text);
  return Number.isSafeInteger(n) && n >= least ? n : undefined;
}

/**
 * Reads the address's query: seed, answers (option numbers from 1, "-" or
 * anything else for none, such as 2,1,-,3), view (opening, pick, closer or
 * result), option and select (numbers from 1), mode (auto, light or dark),
 * kit (a kit's id), kits (how many) and later (1). A value that is not on its
 * list is as if it were not asked.
 */
export function asked(search: string): Asked {
  const q = new URLSearchParams(search);
  const from: From = {};
  const answers = q.get("answers");
  if (answers !== null && answers !== "") from.answers = answers.split(",").map((a) => whole(a, 1) ?? null);
  const view = q.get("view") ?? "";
  if (VIEWS.includes(view)) from.view = view as NonNullable<From["view"]>;
  const option = whole(q.get("option"), 1);
  if (option !== undefined) from.option = option;
  const select = whole(q.get("select"), 1);
  if (select !== undefined) from.select = select;
  const mode = q.get("mode") ?? "";
  return {
    seed: whole(q.get("seed"), 0) ?? 1,
    mode: (MODES.includes(mode) ? mode : "auto") as Mode,
    from,
    kit: q.get("kit") ?? "",
    kits: whole(q.get("kits"), 0) ?? 0,
    later: q.get("later") === "1",
  };
}

/**
 * The document with the kit named first, as a brand whose own kit it is, and
 * with as many kits as asked (0 for all); the brand is named by its first
 * kit. A kit that is not offered is as if none was named. The gallery's own
 * sample kits carry no label; one without is called by its name in the
 * gallery, so that no version on the colour step goes unnamed.
 */
export function wearing(doc: WelcomeDoc, kit: string, kits: number): WelcomeDoc {
  const first = doc.kits.find((k) => k.id === kit);
  const ordered = first ? [first, ...doc.kits.filter((k) => k !== first)] : doc.kits;
  const kept = kits > 0 ? ordered.slice(0, kits) : ordered;
  const unnamed = kept.some((k) => k.label === "");
  if (!first && kept.length === doc.kits.length && !unnamed) return doc;
  const ids = new Set(kept.map((k) => k.id));
  const colours = Object.fromEntries(
    Object.entries(doc.colours).map(([look, by]) => [look, Object.fromEntries(Object.entries(by).filter(([id]) => ids.has(id)))]),
  );
  const named = kept.map((k) => (k.label === "" ? { ...k, label: k.id } : k));
  return { ...doc, brand: kept[0]!.name, kits: named, colours };
}

/** A check-in for the gallery: the document's first kit and look, balanced room, nothing picked yet. */
function knownOf(doc: WelcomeDoc): Known {
  return {
    kit: doc.kits[0]!.id,
    look: doc.looks[0]!.id,
    density: "normal",
    taste: { v: 1, looks: {}, traits: {}, ways: {} },
    asked: [],
  };
}

/** An element with the class and the text. */
function made<K extends keyof HTMLElementTagNameMap>(tag: K, className: string, text: string): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag);
  el.className = className;
  el.textContent = text;
  return el;
}

/**
 * Loads the welcome and starts it in the host, as the address asks. It gives
 * what takes it down, or null when the welcome did not load in time. When the
 * welcome ends, the host says how and shows the entry the page people use
 * would keep, with a link to begin again.
 */
export async function show(host: HTMLElement, search: string): Promise<{ stop(): void } | null> {
  const a = asked(search);
  const port = browserWelcome();
  const loaded = await loadWelcome(port, systemClock);
  if (!loaded) return null;
  const doc = wearing(loaded.doc, a.kit, a.kits);
  let running: { stop(): void } | undefined;
  const ended = (said: string, entry?: string) => {
    running?.stop();
    running = undefined;
    const box = made("section", "pw-ended", "");
    box.append(made("h1", "", said));
    if (entry !== undefined) {
      box.append(made("p", "", "The page people use would keep this entry:"));
      box.append(made("pre", "", JSON.stringify(JSON.parse(entry), null, 2)));
    }
    const again = made("a", "", "Begin again");
    again.href = `${window.location.pathname}${search}`;
    box.append(again);
    host.replaceChildren(box);
  };
  running = loaded.welcome.start(host, {
    doc,
    way: plain,
    wearSkin(id) {
      const look = doc.looks.find((l) => l.id === id);
      return look ? wearSkin(look.values) : Promise.resolve();
    },
    dress,
    pieces: () => loadPieces().then(() => {}, () => {}),
    seed: a.seed,
    mode: a.mode,
    reducedMotion: () => port.reducedMotion(),
    after: (ms, run) => systemClock.after(ms, run),
    title: (text) => (document.title = text),
    from: a.from,
    ...(a.later ? { later: knownOf(doc) } : {}),
    done(outcome) {
      // The welcome is taken down after it has told its end, never while it tells it.
      queueMicrotask(() => {
        if (outcome.kind === "finished") ended("The welcome finished.", doneEntry(outcome.result, systemClock.now()));
        else if (outcome.kind === "known") ended("The person already has an account.", skippedEntry(systemClock.now()));
        else ended("The check-in was put off. The page people use keeps nothing for it.");
      });
    },
  });
  return {
    stop() {
      running?.stop();
      running = undefined;
    },
  };
}

// Reading the welcome's document, GET /_interface/welcome. The welcome is a
// bundle of its own, so this reads the document by itself, importing nothing
// but types from the rest of the page.
import type { Palette } from "../view";
import type { WelcomeDoc } from "./types";

/** The colours of a palette, as the page's view names them. */
const PALETTE = [
  "background", "surface", "text", "textQuiet", "line", "lineStrong", "accent", "accentEdge",
  "onAccent", "focus", "problem", "success", "sunken", "wash", "accentText", "shade",
  "brand", "onBrand", "series1", "series2", "series3", "series4", "series5", "series6",
  "series7", "series8",
] as const;

// The list names every colour of Palette and nothing else: a colour added to
// the view and not here fails the type check.
type Same<A, B> = [A] extends [B] ? ([B] extends [A] ? true : false) : false;
const everyColour: Same<(typeof PALETTE)[number], keyof Palette> = true;
void everyColour;

type Loose = Record<string, unknown>;

function isObject(value: unknown): value is Loose {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function texts(o: Loose, keys: readonly string[]): boolean {
  return keys.every((k) => typeof o[k] === "string");
}

function list(value: unknown): Loose[] | null {
  return Array.isArray(value) && value.length > 0 && value.every(isObject) ? (value as Loose[]) : null;
}

function wholePalette(p: unknown): boolean {
  return isObject(p) && texts(p, PALETTE);
}

/**
 * Reads the welcome's document. It throws when the document is not format 1;
 * lacks its brand or its way to draw; has no kit, look or kind; a kit lacks
 * its id, name or label, or has a mark that is not a text; a look lacks its
 * id, name, label, family or values; a look has no light and dark palette,
 * each of its colours, for some kit; a kind lacks its id, name, group,
 * contents, a state with a step, or a way; a way lacks its id, label,
 * arrangement or a list of traits; or a kind's room is not one of its ways.
 * A field it does not know is let through.
 */
export function parseWelcome(json: unknown): WelcomeDoc {
  if (!isObject(json) || json.format !== 1) {
    throw new Error("the welcome is not format 1");
  }
  if (!texts(json, ["brand", "draw"])) {
    throw new Error("the welcome has no brand or way to draw");
  }
  const kits = list(json.kits);
  if (!kits || !kits.every((k) => texts(k, ["id", "name", "label"]) && ["mark", "markDark"].every((m) => k[m] === undefined || typeof k[m] === "string"))) {
    throw new Error("the welcome's kits lack a kit or a kit's id, name or label");
  }
  const looks = list(json.looks);
  if (!looks || !looks.every((l) => texts(l, ["id", "name", "label", "family"]) && isObject(l.values))) {
    throw new Error("the welcome's looks lack a look or a look's id, name, label, family or values");
  }
  const colours = json.colours;
  for (const l of looks) {
    const byKit = isObject(colours) ? colours[l.id as string] : undefined;
    for (const k of kits) {
      const c = isObject(byKit) ? byKit[k.id as string] : undefined;
      if (!isObject(c) || !wholePalette(c.light) || !wholePalette(c.dark)) {
        throw new Error(`the welcome has no colours for the look ${String(l.id)} in the kit ${String(k.id)}`);
      }
    }
  }
  const kinds = list(json.kinds);
  if (!kinds) {
    throw new Error("the welcome has no kind of screen");
  }
  for (const k of kinds) {
    const ways = list(k.ways);
    const state = k.state;
    if (!texts(k, ["id", "name", "group"]) || !isObject(k.contents) || !isObject(state) || typeof state.step !== "string" || !ways) {
      throw new Error(`the welcome's kind ${String(k.id)} lacks its id, name, group, contents, state or a way`);
    }
    for (const w of ways) {
      const traits = w.traits;
      if (!texts(w, ["id", "label"]) || !isObject(w.arrangement) || !Array.isArray(traits) || !traits.every((t) => typeof t === "string")) {
        throw new Error(`a way of the kind ${String(k.id)} lacks its id, label, arrangement or traits`);
      }
    }
    if (k.room !== undefined && !ways.some((w) => w.id === k.room)) {
      throw new Error(`the room of the kind ${String(k.id)} is not one of its ways`);
    }
  }
  return json as unknown as WelcomeDoc;
}

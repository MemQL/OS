// A signed-in person's own look, as the page keeps it in step with the
// browser. Right after sign-in, the look is read, and a welcome finished in
// this browser is saved to the person when they have no look yet or finished
// it in this tab; the browser's one entry is then set to the person's look,
// so the screens before sign-in match it next time, and the tab's mark goes.
// A later visit of the welcome, from Your look or home's card, is saved here
// too, with every pick the person has made, the oldest dropped first.
// The browser keeps nothing else: the entry holds the fields it always held,
// and no name, address, token, code or identifier of the person.
import type { ApiOutcome, ApiPort } from "./ports";
import type { Mode } from "./draw/way";
import type { Pick, Taste } from "./welcome/types";
import type { Known } from "./welcome/rules";
import type { Loaded } from "./firstvisit";
import { ENTRY_KEY, TAB_KEY, readEntry, type Kept } from "./firstvisit";
import { DENSITIES, type Density } from "./view";
import { lostTheRace } from "./flow/look";
import { MOST_JSON } from "./http/api";

/** The browser's entry of the welcome and the tab's mark, as a signed-in page reads and sets them. */
export interface EntryKeep {
  /** The entry's text, or null when there is none. It may throw when the browser lets nothing be read. */
  read(): string | null;
  /** Keeps the text as the entry. It may throw when the browser lets nothing be kept. */
  write(text: string): void;
  /** Whether a welcome was finished in this tab. */
  marked(): boolean;
  /** Takes the tab's mark off. */
  unmark(): void;
}

/** The entry and the mark in the browser's storage, under their two names and nothing else. */
export function browserEntry(): EntryKeep {
  return {
    read: () => window.localStorage.getItem(ENTRY_KEY),
    write: (text) => window.localStorage.setItem(ENTRY_KEY, text),
    marked: () => window.sessionStorage.getItem(TAB_KEY) !== null,
    unmark: () => window.sessionStorage.removeItem(TAB_KEY),
  };
}

/** A person's look as the instance answers it (interfaceLookRead and the operations that save it). */
export interface PersonLook {
  /** Whether the person has a look of their own. */
  has: boolean;
  /** The person's own values: "" is "as the account". */
  own: { look: string; kit: string; density: string; mode: string };
  /** What their screens are drawn with. */
  effective: { look: string; kit: string; density: Density; mode: Mode; signInWay: string };
  taste: Taste;
  picks: Pick[];
  /** The card home offers: first, checkin or none. */
  card: string;
  /** The ids of the kits the account offers, in order. */
  kits: string[];
}

type Loose = Record<string, unknown>;

const MODES: readonly unknown[] = ["auto", "light", "dark"];
const STEPS: readonly unknown[] = ["colour", "style", "layout", "room"];

function isObject(value: unknown): value is Loose {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function text(value: unknown): string {
  return typeof value === "string" ? value : "";
}

/** The numbers of a taste's part, or none when it holds anything else. */
function scores(value: unknown): Record<string, number> | undefined {
  if (!isObject(value)) return undefined;
  return Object.values(value).every((n) => typeof n === "number" && Number.isFinite(n)) ? (value as Record<string, number>) : undefined;
}

/** The taste in the answer, or an empty one when it is not one. */
function tasteOf(value: unknown): Taste {
  const t = isObject(value) ? value : {};
  const looks = scores(t["looks"]);
  const traits = scores(t["traits"]);
  const ways = isObject(t["ways"]) && Object.values(t["ways"]).every((w) => typeof w === "string") ? (t["ways"] as Record<string, string>) : undefined;
  return t["v"] === 1 && looks && traits && ways ? { v: 1, looks, traits, ways } : { v: 1, looks: {}, traits: {}, ways: {} };
}

/** The picks in the answer that have a pick's form, in order. */
function picksOf(value: unknown): Pick[] {
  if (!Array.isArray(value)) return [];
  return value.flatMap((p: unknown): Pick[] => {
    if (!isObject(p) || typeof p["kind"] !== "string" || !STEPS.includes(p["step"]) || !Array.isArray(p["shown"])) return [];
    const shown = p["shown"];
    if (!shown.every((s) => typeof s === "string") || !(p["chosen"] === null || typeof p["chosen"] === "string")) return [];
    return [{ kind: p["kind"], step: p["step"] as Pick["step"], shown: shown as string[], chosen: p["chosen"] as string | null }];
  });
}

/** The person's look in an answer of one row; undefined for any other answer, or a row whose effective look is not one. */
export function personLookOf(o: ApiOutcome): PersonLook | undefined {
  const r = o.kind === "rows" && o.rows.length === 1 ? o.rows[0]! : undefined;
  const e = isObject(r?.["effective"]) ? r["effective"] : undefined;
  if (!r || !e) return undefined;
  const [look, kit, density, mode] = [text(e["look"]), text(e["kit"]), e["density"], e["mode"]];
  if (!look || !kit || !(DENSITIES as readonly unknown[]).includes(density) || !MODES.includes(mode)) return undefined;
  const kits = Array.isArray(r["kits"]) ? r["kits"].map((k: unknown) => (isObject(k) ? text(k["id"]) : "")).filter((id) => id !== "") : [];
  return {
    has: r["has"] === true,
    own: { look: text(r["look"]), kit: text(r["kit"]), density: text(r["density"]), mode: text(r["mode"]) },
    effective: { look, kit, density: density as Density, mode: mode as Mode, signInWay: text(e["signInWay"]) },
    taste: tasteOf(r["taste"]),
    picks: picksOf(r["picks"]),
    card: text(r["card"]),
    kits,
  };
}

/** The time as the entry holds it: UTC to the second. */
function stamp(ms: number): string {
  return new Date(ms).toISOString().replace(/\.\d{3}Z$/, "Z");
}

/**
 * The entry of the person's look, as text: what their screens are drawn
 * with, the sign-in way their taste points to, their taste and picks as the
 * instance holds them, saved. The same fields a finished welcome writes.
 */
export function personEntry(p: PersonLook, at: number): string {
  const e = p.effective;
  return JSON.stringify({
    v: 1,
    state: "done",
    look: e.look,
    kit: e.kit,
    density: e.density,
    mode: e.mode,
    ...(e.signInWay ? { way: e.signInWay } : {}),
    taste: p.taste,
    picks: p.picks,
    at: stamp(at),
    saved: true,
  });
}

/** What a later visit of the welcome starts from: the person's look, taste and the kinds whose layout they were asked. */
export function knownOf(p: PersonLook): Known {
  const asked = [...new Set(p.picks.filter((x) => x.step === "layout").map((x) => x.kind))];
  return { kit: p.effective.kit, look: p.effective.look, density: p.effective.density, taste: p.taste, asked };
}

/**
 * The person's combination among those the welcome counts, as "1,204 of
 * 64,512", counted by the welcome's own rules from what is known.
 */
export function combinationOf(loaded: Loaded, known: Known): string {
  const { welcome, doc } = loaded;
  const grouped = (n: number) => n.toLocaleString("en-US");
  return `${grouped(welcome.result(welcome.beginLater(doc, 0, known)).number)} of ${grouped(welcome.count(doc))}`;
}

/** The most picks a person's look keeps: as many as the instance takes. */
export const MOST_PICKS = 22;

/**
 * The picks saved, then this visit's, in order: the oldest are dropped while
 * there are more than MOST_PICKS or their JSON text is longer than the
 * instance takes.
 */
export function allPicks(saved: readonly Pick[], fresh: readonly Pick[]): Pick[] {
  const all = [...saved, ...fresh];
  while (all.length > MOST_PICKS || (all.length > 0 && JSON.stringify(all).length > MOST_JSON)) all.shift();
  return all;
}

/** A save's arguments: the four values, the taste and the picks, as JSON texts. */
interface Values {
  look: string;
  kit: string;
  density: string;
  mode: string;
  taste: unknown;
  picks: unknown;
}

/** How a save ended. */
type Saved =
  | { kind: "saved"; person: PersonLook }
  | { kind: "lost" }
  /** The instance refused it: the picks go. */
  | { kind: "refused"; reason: string }
  /** No answer, or one that could not be read: nothing is decided. */
  | { kind: "failed"; reason: string }
  | { kind: "signedOut" };

/** Saves the values as a welcome's result, once. A port that will not send them counts as refused. */
async function saveOnce(api: ApiPort, accountId: string, v: Values): Promise<Saved> {
  let o: ApiOutcome;
  try {
    o = await api.call("interfaceLookSaveWelcome", {
      accountId,
      look: v.look,
      kit: v.kit,
      density: v.density,
      mode: v.mode,
      taste: JSON.stringify(v.taste),
      picks: JSON.stringify(v.picks),
    });
  } catch {
    return { kind: "refused", reason: "the picks cannot be sent" };
  }
  if (o.kind === "signedOut") return o;
  const person = personLookOf(o);
  if (person) return { kind: "saved", person };
  if (o.kind === "refused") {
    const reason = o.code;
    return lostTheRace(o) ? { kind: "lost" } : { kind: "refused", reason };
  }
  return { kind: "failed", reason: o.kind === "rows" ? "an answer with no look" : o.kind };
}

/**
 * Saves the values, and once more when the instance refuses them with
 * InvalidArgument: a value it does not take is taken as the account's (the
 * empty text), the kit when the account does not offer it, else the look.
 */
async function saveWithRetry(api: ApiPort, accountId: string, v: Values, person: PersonLook): Promise<Saved> {
  const first = await saveOnce(api, accountId, v);
  if (first.kind !== "refused" || first.reason !== "InvalidArgument") return first;
  const again = person.kits.includes(v.kit) ? { ...v, look: "" } : { ...v, kit: "" };
  return saveOnce(api, accountId, again);
}

/** The browser's entry: what it says, and a finished welcome's taste, picks and whether they were saved. */
function entryIn(keep: EntryKeep): { kept: Kept; taste: unknown; picks: unknown; saved: boolean } {
  const raw = keep.read();
  const kept = readEntry(raw);
  if (kept.state !== "done" || raw === null) return { kept, taste: undefined, picks: undefined, saved: false };
  const e = JSON.parse(raw) as Loose;
  return { kept, taste: isObject(e["taste"]) ? e["taste"] : { v: 1, looks: {}, traits: {}, ways: {} }, picks: Array.isArray(e["picks"]) ? e["picks"] : [], saved: e["saved"] === true };
}

/**
 * Right after sign-in, once, before the first signed-in screen is drawn:
 *
 * 1. The person's look is read.
 * 2. A welcome finished in this browser and not yet saved is saved to the
 *    person when they have no look yet, or when it was finished in this tab
 *    (the newer picks win); otherwise its picks are dropped and the saved
 *    look wins. A refused save is tried once more with the value the
 *    instance does not take as the account's; a save that lost a race with
 *    another tab reads the look again and decides once more. A second
 *    refusal or loss drops the picks.
 * 3. The entry is set to the person's look, when they have one or the
 *    browser held picks: so the screens before sign-in match it next time.
 * 4. The tab's mark is taken off.
 *
 * Without keep, only the look is read. Nothing here throws: a failure is
 * reported once, and a read or a save that got no answer leaves the browser
 * as it was, so the next sign-in tries again. It gives the person's look as
 * last answered, or undefined when it could not be read.
 */
export async function settleLook(api: ApiPort, accountId: string, keep: EntryKeep | undefined, now: () => number): Promise<PersonLook | undefined> {
  let problem: string | undefined;
  let person: PersonLook | undefined;
  try {
    const read = await api.call("interfaceLookRead", { accountId });
    if (read.kind === "signedOut") return undefined;
    person = personLookOf(read);
    if (!person) {
      problem = `the person's look could not be read (${read.kind})`;
      return undefined;
    }
    if (!keep) return person;
    const entry = entryIn(keep);
    const marked = keep.marked();
    const values = entry.kept.state === "done" && !entry.saved ? { ...entry.kept, taste: entry.taste, picks: entry.picks } : undefined;
    if (values) {
      for (let race = 0; ; race++) {
        // The person's saved look wins over picks made on another tab.
        if (person.has && !marked) break;
        const saved = await saveWithRetry(api, accountId, values, person);
        if (saved.kind === "signedOut") return undefined;
        if (saved.kind === "saved") {
          person = saved.person;
          break;
        }
        if (saved.kind === "failed") {
          problem = `the welcome's picks could not be saved (${saved.reason})`;
          return person;
        }
        if (saved.kind === "lost" && race === 0) {
          const again = await api.call("interfaceLookRead", { accountId });
          if (again.kind === "signedOut") return undefined;
          const fresh = personLookOf(again);
          if (!fresh) {
            problem = `the person's look could not be read again (${again.kind})`;
            return person;
          }
          person = fresh;
          continue;
        }
        problem = saved.kind === "lost" ? "the welcome's picks lost to another tab twice, and are dropped" : `the welcome's picks were refused (${saved.reason}), and are dropped`;
        break;
      }
    }
    if (person.has || entry.kept.state === "done") keep.write(personEntry(person, now()));
    keep.unmark();
    return person;
  } catch (e) {
    problem ??= e instanceof Error ? e.message : String(e);
    return person;
  } finally {
    if (problem && keep) reportError(new Error(`after sign-in: ${problem}`));
  }
}

/** How a later visit's save ended: the person's look, or the notice Your look shows. */
export type LaterSaved = { kind: "saved"; person: PersonLook } | { kind: "notice"; id: "changed" | "refused" | "unreachable" | "server" } | { kind: "signedOut" };

/** What a later visit of the welcome ended with: its look, kit and room, its taste, and this visit's picks. */
export interface LaterResult {
  look: string;
  kit: string;
  density: string;
  taste: Taste;
  picks: Pick[];
}

/**
 * Saves what a later visit ended with: its look, kit (the account's, when
 * the account does not offer it) and room, the person's own mode, its taste,
 * and every pick the person has made, the saved ones first. A save that lost
 * a race reads the look again and is made once more, with the picks then
 * saved; a second loss gives the notice changed, any other refusal refused.
 */
export async function saveLater(api: ApiPort, accountId: string, person: PersonLook, r: LaterResult): Promise<LaterSaved> {
  let base = person;
  for (let race = 0; ; race++) {
    const values: Values = {
      look: r.look,
      kit: base.kits.includes(r.kit) ? r.kit : "",
      density: r.density,
      mode: base.own.mode,
      taste: r.taste,
      picks: allPicks(base.picks, r.picks),
    };
    const saved = await saveOnce(api, accountId, values);
    if (saved.kind === "saved" || saved.kind === "signedOut") return saved;
    if (saved.kind === "refused") return { kind: "notice", id: "refused" };
    if (saved.kind === "failed") return { kind: "notice", id: saved.reason === "unreachable" ? "unreachable" : "server" };
    if (race > 0) return { kind: "notice", id: "changed" };
    const again = await api.call("interfaceLookRead", { accountId });
    if (again.kind === "signedOut") return again;
    const fresh = personLookOf(again);
    if (!fresh) return { kind: "notice", id: "changed" };
    base = fresh;
  }
}

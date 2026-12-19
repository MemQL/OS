// A signed-in person's own look, as the page keeps it in step with the
// browser. Right after sign-in, the look is read, and a welcome finished in
// this browser is saved to the person when they have no look yet or finished
// it in this tab; the browser's one entry is then set to the person's look,
// so the screens before sign-in match it next time, and the tab's mark goes.
// A visit of the welcome from Your look or home's card is saved here too,
// with every pick the person has made, the oldest dropped first. A save
// changes only what the visit asked: the style, the colour or the room it
// picked; everything else stays the person's own.
// The browser keeps nothing else: the entry holds the fields it always held,
// with a kit the welcome's document lists, and no name, address, token, code
// or identifier of the person.
import type { ApiOutcome, ApiPort } from "./ports";
import type { Mode } from "./draw/way";
import type { Pick, Taste } from "./welcome/types";
import type { Known } from "./welcome/rules";
import type { Loaded } from "./firstvisit";
import { ENTRY_KEY, TAB_KEY, readEntry, skippedEntry, type Kept } from "./firstvisit";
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
  previewRevision?: string;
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
    ...(typeof r["previewRevision"] === "string" && /^[a-f0-9]{64}$/.test(r["previewRevision"]) ? { previewRevision: r["previewRevision"] } : {}),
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
 * The kit of the person's look among the kits the welcome's document lists:
 * theirs when it lists it, else the first it lists. The screens before
 * sign-in are drawn with the primary account's kits, which the document
 * lists, so a kit of another account is never kept in the browser.
 */
export function listedKit(p: PersonLook, kits: readonly string[]): string | undefined {
  return kits.includes(p.effective.kit) ? p.effective.kit : kits[0];
}

/**
 * The entry of the person's look, as text: what their screens are drawn
 * with, the kit given in place of theirs (one the welcome's document lists),
 * the sign-in way their taste points to, their taste and picks as the
 * instance holds them, saved. The same fields a finished welcome writes.
 */
export function personEntry(p: PersonLook, at: number, kit: string): string {
  const e = p.effective;
  return JSON.stringify({
    v: 1,
    state: "done",
    look: e.look,
    kit,
    density: e.density,
    mode: e.mode,
    ...(e.signInWay ? { way: e.signInWay } : {}),
    taste: p.taste,
    picks: p.picks,
    at: stamp(at),
    saved: true,
  });
}

/**
 * What a check-in starts from: the person's look, with a kit the welcome's
 * document lists (kits), their taste, and the kinds whose layout they were
 * asked.
 */
export function knownOf(p: PersonLook, kits: readonly string[]): Known {
  const asked = [...new Set(p.picks.filter((x) => x.step === "layout").map((x) => x.kind))];
  return { kit: listedKit(p, kits) ?? p.effective.kit, look: p.effective.look, density: p.effective.density, taste: p.taste, asked };
}

/** The four values a save sends: "" is "as the account". */
export interface Changes {
  look: string;
  kit: string;
  density: string;
  mode: string;
}

/**
 * What a save of a visit's result sends: its style when the visit asked for
 * one, its kit when it asked for a colour (the account's, when the account
 * does not offer it), its room when it asked the room step; otherwise, and
 * always for the mode, which the welcome never asks, the person's own value,
 * "" for "as the account" included. A step was asked when one of the picks
 * names it with a choice; a step passed leaves the value as it was. An own
 * value the instance no longer draws (a look gone, a kit no longer offered)
 * is sent as the account's, which is what the person's screens show.
 */
export function changes(p: PersonLook, r: { look: string; kit: string; density: string }, picks: readonly Pick[]): Changes {
  const asked = (step: Pick["step"]) => picks.some((x) => x.step === step && x.chosen !== null);
  const own = (key: keyof Changes) => (p.own[key] !== "" && p.own[key] === p.effective[key] ? p.own[key] : "");
  const kit = asked("colour") ? r.kit : own("kit");
  return {
    look: asked("style") ? r.look : own("look"),
    kit: kit !== "" && p.kits.includes(kit) ? kit : "",
    density: asked("room") ? r.density : own("density"),
    mode: own("mode"),
  };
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
  previewRevision?: string;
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
  | { kind: "refused"; reason: string; reference?: string }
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
      ...(v.previewRevision ? { previewRevision: v.previewRevision } : {}),
    });
  } catch {
    return { kind: "refused", reason: "the picks cannot be sent" };
  }
  if (o.kind === "signedOut") return o;
  const person = personLookOf(o);
  if (person) return { kind: "saved", person };
  if (o.kind === "refused") {
    const { code, reference } = o;
    return lostTheRace(o) ? { kind: "lost" } : { kind: "refused", reason: code, reference };
  }
  return { kind: "failed", reason: o.kind === "rows" ? "an answer with no look" : o.kind };
}

/**
 * Saves the values, and once more when the instance refuses them with
 * InvalidArgument and a style is sent: the style is then taken as the
 * account's (the empty text). The kit sent is always one the account offers.
 */
async function saveWithRetry(api: ApiPort, accountId: string, v: Values): Promise<Saved> {
  const first = await saveOnce(api, accountId, v);
  if (first.kind !== "refused" || first.reason !== "InvalidArgument" || v.look === "") return first;
  return saveOnce(api, accountId, { ...v, look: "" });
}

/** The browser's entry: what it says, and a finished welcome's taste, picks and whether they were saved. */
function entryIn(keep: EntryKeep): { kept: Kept; taste: unknown; picks: unknown[]; saved: boolean } {
  const raw = keep.read();
  const kept = readEntry(raw);
  if (kept.state !== "done" || raw === null) return { kept, taste: undefined, picks: [], saved: false };
  const e = JSON.parse(raw) as Loose;
  return { kept, taste: isObject(e["taste"]) ? e["taste"] : { v: 1, looks: {}, traits: {}, ways: {} }, picks: Array.isArray(e["picks"]) ? e["picks"] : [], saved: e["saved"] === true };
}

/**
 * The entry a sign-in whose reads succeeded leaves, as text, or undefined to
 * leave the browser's as it is. A person with a look, or a browser that held
 * a finished welcome, gets the person's look, with a kit the welcome's
 * document lists; when that list could not be read, with the kit the entry
 * holds. A browser with no entry gets one of I already have an account, so
 * it is not greeted as new again: the person has no look of their own, or
 * no kit is known that may be kept.
 */
function settledEntry(p: PersonLook, kept: Kept, kits: readonly string[] | undefined, at: number): string | undefined {
  const kit = kits?.length ? listedKit(p, kits) : kept.state === "done" ? kept.kit : undefined;
  if ((p.has || kept.state === "done") && kit !== undefined) return personEntry(p, at, kit);
  return kept.state === "none" ? skippedEntry(at) : undefined;
}

/** How the look settled after sign-in: the person's look as last answered, if read, and whether picks were saved to it. */
export interface Settled {
  person: PersonLook | undefined;
  saved: boolean;
}

/**
 * Right after sign-in, once, while the first signed-in screen waits for it
 * (for VIEW_TIMEOUT_MS at most; it may end after that screen is drawn):
 *
 * 1. The person's look is read, and beside it the kits the welcome's
 *    document lists (kits).
 * 2. A welcome finished in this browser and not yet saved is saved to the
 *    person when they have no look yet, or when it was finished in this tab
 *    (the newer picks win); otherwise its picks are dropped and the saved
 *    look wins. It changes only what the welcome asked (changes). A refused
 *    save is tried once more with the style as the account's; a save that
 *    lost a race with another tab reads the look again and decides once
 *    more. A second refusal or loss drops the picks.
 * 3. The entry is set as settledEntry says: to the person's look, when they
 *    have one or the browser held picks, so the screens before sign-in match
 *    it next time; to I already have an account when it held none.
 *
 * The tab's mark is taken off first, before anything waits, so a sign-in
 * that comes after on this tab never finds it. A sign-in that has ended
 * meanwhile (live says no longer: signed out, or another took its place)
 * saves nothing more and writes no entry when its late answers come.
 *
 * Without keep, only the look is read. Nothing here throws: a failure is
 * reported once, and a read or a save that got no answer leaves the entry as
 * it was, so the next sign-in tries again.
 */
export async function settleLook(
  api: ApiPort,
  accountId: string,
  keep: EntryKeep | undefined,
  now: () => number,
  kits: () => Promise<readonly string[] | undefined> = () => Promise.resolve(undefined),
  live: () => boolean = () => true,
): Promise<Settled> {
  let problem: string | undefined;
  let person: PersonLook | undefined;
  let saved = false;
  const marked = takeMark(keep);
  const listed = keep ? kits().catch(() => undefined) : Promise.resolve(undefined);
  try {
    const read = await api.call("interfaceLookRead", { accountId });
    if (read.kind === "signedOut") return { person: undefined, saved };
    person = personLookOf(read);
    if (!person) {
      problem = `the person's look could not be read (${read.kind})`;
      return { person, saved };
    }
    if (!keep || !live()) return { person, saved };
    const entry = entryIn(keep);
    const welcomed = entry.kept.state === "done" && !entry.saved ? entry.kept : undefined;
    if (welcomed) {
      for (let race = 0; ; race++) {
        // The person's saved look wins over picks made on another tab.
        if (person.has && !marked) break;
        const values: Values = { ...changes(person, welcomed, picksOf(entry.picks)), taste: entry.taste, picks: entry.picks };
        const answer = await saveWithRetry(api, accountId, values);
        if (answer.kind === "signedOut") return { person: undefined, saved };
        if (answer.kind === "saved") {
          person = answer.person;
          saved = true;
          break;
        }
        if (answer.kind === "failed") {
          problem = `the welcome's picks could not be saved (${answer.reason})`;
          return { person, saved };
        }
        if (answer.kind === "lost" && race === 0) {
          const again = await api.call("interfaceLookRead", { accountId });
          if (again.kind === "signedOut") return { person: undefined, saved };
          const fresh = personLookOf(again);
          if (!fresh) {
            problem = `the person's look could not be read again (${again.kind})`;
            return { person, saved };
          }
          person = fresh;
          if (!live()) return { person, saved };
          continue;
        }
        problem = answer.kind === "lost" ? "the welcome's picks lost to another tab twice, and are dropped" : `the welcome's picks were refused (${answer.reason}), and are dropped`;
        break;
      }
    }
    const text = settledEntry(person, entry.kept, await listed, now());
    if (text !== undefined && live()) keep.write(text);
    return { person, saved };
  } catch (e) {
    problem ??= e instanceof Error ? e.message : String(e);
    return { person, saved };
  } finally {
    if (problem && keep) reportError(new Error(`after sign-in: ${problem}`));
  }
}

/**
 * Takes the tab's mark off and says whether it was there; false without
 * keep. A browser that keeps nothing is reported, and counts as unmarked.
 */
export function takeMark(keep: EntryKeep | undefined): boolean {
  if (!keep) return false;
  try {
    const marked = keep.marked();
    keep.unmark();
    return marked;
  } catch (e) {
    reportError(e);
    return false;
  }
}

/**
 * How a save of a visit's result ended: the person's look; or not saved, with
 * the notice of why (unsaved: refused; changed: lost to another tab twice;
 * unreachable; server) and the reason in words; or signed out.
 */
export type VisitSaved =
  | { kind: "saved"; person: PersonLook }
  | { kind: "unsaved"; notice: "unsaved" | "changed" | "unreachable" | "server"; reason: string }
  | { kind: "signedOut" };

/** What a visit of the welcome ended with: its look, kit and room, its taste, and this visit's picks. */
export interface VisitResult {
  assisted?: boolean;
  look: string;
  kit: string;
  density: string;
  taste: Taste;
  picks: Pick[];
}

/**
 * Saves what a visit of the welcome ended with, from the person's look when
 * it started: what the visit asked (changes), its taste, and every pick the
 * person has made, the saved ones first. A save that lost a race reads the
 * look again and is made once more from it, without the picks of this visit
 * it may already hold; a second loss gives the notice changed, a refusal
 * unsaved.
 */
export async function saveVisit(api: ApiPort, accountId: string, person: PersonLook, r: VisitResult): Promise<VisitSaved> {
  let base = person;
  const mine = new Set(r.picks.map((p) => JSON.stringify(p)));
  for (let race = 0; ; race++) {
    // The look when the visit started holds none of its picks; one read again may.
    const before = race === 0 ? base.picks : base.picks.filter((p) => !mine.has(JSON.stringify(p)));
    const values: Values = { ...(r.assisted && person.previewRevision ? { previewRevision: person.previewRevision } : {}), ...changes(base, r, r.picks), taste: r.taste, picks: allPicks(before, r.picks) };
    const saved = await saveOnce(api, accountId, values);
    if (saved.kind === "saved" || saved.kind === "signedOut") return saved;
    if (saved.kind === "refused") return { kind: "unsaved", notice: "unsaved", reason: `the picks were refused (${saved.reason}${saved.reference ? `, reference ${saved.reference}` : ""})` };
    if (saved.kind === "failed") return { kind: "unsaved", notice: saved.reason === "unreachable" ? "unreachable" : "server", reason: saved.reason };
    if (r.assisted) return { kind: "unsaved", notice: "changed", reason: "the saved look changed during the preview" };
    if (race > 0) return { kind: "unsaved", notice: "changed", reason: "the picks lost to another tab twice" };
    const again = await api.call("interfaceLookRead", { accountId });
    if (again.kind === "signedOut") return again;
    const fresh = personLookOf(again);
    if (!fresh) return { kind: "unsaved", notice: "changed", reason: `the look could not be read again (${again.kind})` };
    base = fresh;
  }
}

// The rules that choose the welcome's next step, with no model: a pure
// function of the document, a seed and the answers so far. A visit is plain
// data; answering returns a new one with the next step dealt, so the same seed
// and the same answers always give the same steps.
import type { Applied, Density, Pick, Taste, WelcomeDoc, WelcomeKind, WelcomeWay } from "./types";

/** What a step asks about; as a saved pick says it. */
export type What = Pick["step"];
/** How a step came to be: a style step says why these looks are in it. */
export type Mode = "colour" | "explore" | "confirm" | "tiebreak" | "near" | "wild" | "redeal" | "layout" | "room";
/** Why the welcome offers to stop. */
export type Reason = "enough" | "sure" | "few" | "end";

/** One version on a step: its id, the words under it, and exactly what to draw. */
export interface Option {
  id: string;
  label: string;
  kit: string;
  look: string;
  density: Density;
  way: string;
}

export interface Step {
  /** From 1. */
  number: number;
  kind: string;
  what: What;
  mode: Mode;
  /** In the order to show them. */
  options: Option[];
  /** On a layout step, the way the earlier picks score above the kind's others, or null when they leave no way ahead. */
  expected: string | null;
  /** True when the step had to show a kind again within the window, because owed work was left and nothing else could be dealt. */
  forced?: boolean;
}

/** What a later visit starts from. */
export interface Known {
  kit: string;
  look: string;
  density: Density;
  taste: Taste;
  /** The kinds whose layout was asked before: every pick with step "layout", whether a way was chosen or passed. */
  asked: string[];
}

export interface Visit {
  readonly doc: WelcomeDoc;
  readonly known: Known | null;
  /** A first visit's: the look, kit and room that apply to a part it does not pick (see result). */
  readonly applied?: Applied;
  /** Every step dealt: answered, then at most one waiting. */
  readonly steps: readonly Step[];
  /** One for each answered step: the option's id, or null for no preference. */
  readonly answers: readonly (string | null)[];
  /** One for each answered step: what was offered after it. */
  readonly offers: readonly (Reason | null)[];
  /** The generator's state after the last step dealt. */
  readonly rng: number;
}

/** Something clear enough to name on the result. */
export interface Chip {
  what: What;
  id: string;
  label: string;
  /** For a layout chip, its kind. */
  kind?: string;
}

/** One whole result: a kit, a look, an amount of room and a way for every kind. */
export interface Combination {
  kit: string;
  look: string;
  density: Density;
  ways: Record<string, string>;
}

export interface Result extends Combination {
  /** Only a preview accepted in this editor needs the save revision. */
  assisted?: boolean;
  taste: Taste;
  /** This visit's picks, one per answered step. */
  picks: Pick[];
  chips: Chip[];
  /** Its number among count(doc), from 1. */
  number: number;
}

/** A card of the opening's deck: a combination, shown as one kind in one way. */
export interface Card extends Combination {
  kind: string;
  way: string;
  number: number;
}

export const NEED = 3;
export const MOST_PICKS = 15;
export const MOST_STEPS = 22;
export const LATER_PICKS = 3;
export const LATER_STEPS = 5;

/** The amounts of room, in the order the count takes them; the first is the default. */
const DENSITIES: readonly Density[] = ["normal", "compact", "roomy"];
/** The room step's versions, in the order shown. */
const ROOM: readonly [Density, string][] = [
  ["compact", "Tight"],
  ["normal", "Balanced"],
  ["roomy", "Airy"],
];

// ---------- chance ----------

interface Rng {
  s: number;
}

function rnd(r: Rng): number {
  r.s = (r.s + 0x6d2b79f5) >>> 0;
  let t = r.s;
  t = Math.imul(t ^ (t >>> 15), t | 1);
  t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
  return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
}

function shuffle<T>(r: Rng, a: readonly T[]): T[] {
  const out = [...a];
  for (let i = out.length - 1; i > 0; i--) {
    const j = Math.floor(rnd(r) * (i + 1));
    [out[i], out[j]] = [out[j]!, out[i]!];
  }
  return out;
}

function one<T>(r: Rng, a: readonly T[]): T {
  return a[Math.floor(rnd(r) * a.length)]!;
}

// ---------- the document ----------

const kindOf = (doc: WelcomeDoc, id: string): WelcomeKind => {
  const k = doc.kinds.find((x) => x.id === id);
  if (!k) throw new Error(`welcome: no kind ${id}`);
  return k;
};

const wayOf = (k: WelcomeKind, id: string | undefined): WelcomeWay => k.ways.find((w) => w.id === id) ?? k.ways[0]!;

/** The looks by family, the families in the order they first appear. */
function families(doc: WelcomeDoc): string[][] {
  const by = new Map<string, string[]>();
  for (const l of doc.looks) {
    const f = by.get(l.family);
    if (f) f.push(l.id);
    else by.set(l.family, [l.id]);
  }
  return [...by.values()];
}

/** How many steps back a kind may not be shown again. */
const windowOf = (doc: WelcomeDoc): number => Math.max(1, Math.min(3, doc.kinds.length - 2));

// ---------- what the answers say ----------

interface Read {
  looks: Record<string, number>;
  traits: Record<string, number>;
  /** How often each look was shown. */
  shown: Record<string, number>;
  /** How often each look was picked. */
  pk: Record<string, number>;
  /** The way picked for each kind. */
  way: Record<string, string>;
  /** The kinds a layout step asked about. */
  asked: Set<string>;
  /** The kind of every answered step, in order. */
  kinds: string[];
  styleSteps: number;
  near: number;
  wild: number;
  layouts: number;
  picks: number;
  sinceStyle: number;
  last: string | null;
  lastNone: boolean;
  roomAsked: boolean;
  colourAsked: boolean;
  kit: string;
  density: Density;
  streak: number;
  top: string;
  margin: number;
  /** The looks picked, best first. */
  picked: string[];
  unseen: string[];
  noStyle: boolean;
  settled: boolean;
}

const add = (to: Record<string, number>, key: string, n: number): void => {
  to[key] = (to[key] ?? 0) + n;
};

function read(v: Visit): Read {
  const { doc, known } = v;
  const st: Read = {
    looks: { ...(known?.taste.looks ?? {}) },
    traits: { ...(known?.taste.traits ?? {}) },
    shown: {},
    pk: {},
    way: { ...(known?.taste.ways ?? {}) },
    asked: new Set(known?.asked ?? []),
    kinds: [],
    styleSteps: 0,
    near: 0,
    wild: 0,
    layouts: 0,
    picks: 0,
    sinceStyle: 9,
    last: null,
    lastNone: false,
    roomAsked: false,
    colourAsked: false,
    kit: known?.kit ?? doc.kits[0]!.id,
    density: known?.density ?? DENSITIES[0]!,
    streak: 0,
    top: "",
    margin: 0,
    picked: [],
    unseen: [],
    noStyle: false,
    settled: false,
  };
  v.answers.forEach((chosen, i) => {
    const s = v.steps[i]!;
    st.kinds.push(s.kind);
    const pick = chosen === null ? null : s.options.find((o) => o.id === chosen)!;
    switch (s.what) {
      case "colour":
        st.colourAsked = true;
        if (pick) {
          st.picks++;
          st.kit = pick.kit;
        }
        return;
      case "room":
        st.sinceStyle++;
        st.roomAsked = true;
        if (pick) {
          st.picks++;
          st.density = pick.density;
        }
        return;
      case "style":
        for (const o of s.options) add(st.shown, o.look, 1);
        st.lastNone = pick === null;
        st.sinceStyle = 0;
        if (s.mode === "near") st.near++;
        if (s.mode === "wild") st.wild++;
        if (!pick) {
          for (const o of s.options) add(st.looks, o.look, -0.5);
          return;
        }
        st.picks++;
        st.styleSteps++;
        add(st.pk, pick.look, 1);
        st.last = pick.look;
        add(st.looks, pick.look, 1);
        for (const o of s.options) if (o.look !== pick.look) add(st.looks, o.look, -1 / 3);
        return;
      case "layout": {
        st.sinceStyle++;
        st.asked.add(s.kind);
        st.layouts++;
        if (!pick) return;
        st.picks++;
        const k = kindOf(doc, s.kind);
        const mine = new Set(wayOf(k, pick.way).traits);
        const others = s.options.filter((o) => o !== pick).map((o) => new Set(wayOf(k, o.way).traits));
        for (const t of mine) if (others.some((o) => !o.has(t))) add(st.traits, t, 1);
        for (const o of others) for (const t of o) if (!mine.has(t)) add(st.traits, t, -1 / 3);
        st.way[s.kind] = pick.way;
        if (s.expected !== null) st.streak = s.expected === pick.way ? st.streak + 1 : 0;
        return;
      }
    }
  });
  const ids = doc.looks.map((l) => l.id);
  let best = ids[0]!;
  let bs = -Infinity;
  ids.forEach((id, i) => {
    const s = (st.looks[id] ?? 0) + (i === 0 ? 0.01 : 0);
    if (s > bs) {
      bs = s;
      best = id;
    }
  });
  st.top = known?.look ?? best;
  const rank = ids.map((id): [string, number] => [id, st.looks[id] ?? 0]).sort((a, b) => b[1] - a[1]);
  st.margin = (st.looks[st.top] ?? 0) - (rank.find(([id]) => id !== st.top)?.[1] ?? 0);
  st.picked = rank.filter(([id]) => st.pk[id]).map(([id]) => id);
  st.unseen = ids.filter((id) => !st.shown[id]);
  st.noStyle = st.lastNone && st.unseen.length === 0;
  st.settled =
    ((st.pk[st.top] ?? 0) >= 2 && st.margin >= 0.99 && st.last === st.top) || st.styleSteps >= 4 || st.noStyle;
  return st;
}

/**
 * The way of the kind with the highest sum of trait scores, the first on a
 * tie. Sure only when that way scores above every other: a trait every way
 * shares, or picks that leave two ways level, tell the picks nothing.
 */
function guess(k: WelcomeKind, st: Read): { way: string; sure: boolean } {
  let best = k.ways[0]!.id;
  let bs = -Infinity;
  let second = -Infinity;
  for (const w of k.ways) {
    const s = w.traits.reduce((n, t) => n + (st.traits[t] ?? 0), 0);
    if (s > bs + 1e-9) {
      second = bs;
      bs = s;
      best = w.id;
    } else if (s > second) {
      second = s;
    }
  }
  return { way: best, sure: k.ways.length > 1 && bs > second + 1e-9 };
}

/** The person's way for a kind: their own choice when they made one that still exists, otherwise the rules' guess. */
function wayFor(k: WelcomeKind, st: Read): string {
  const picked = st.way[k.id];
  return picked && k.ways.some((w) => w.id === picked) ? picked : guess(k, st).way;
}

// ---------- dealing ----------

/**
 * Up to n looks for a deal, never one in `avoid`. Each round takes at most one
 * look per family, so a deal spreads across families. Unseen looks come first,
 * and `notFamily` sits out the first pass; then seen looks; then any look left.
 */
function fresh(doc: WelcomeDoc, r: Rng, st: Read, n: number, avoid: readonly string[], notFamily = -1): string[] {
  const fams = families(doc);
  const used = new Set(avoid);
  const out: string[] = [];
  if (n <= 0) return out;
  const passes: [string[][], boolean][] = [
    [fams.filter((_, i) => i !== notFamily), false],
    [fams, false],
    [fams, true],
  ];
  for (const [pool, seenOk] of passes) {
    let go = true;
    while (out.length < n && go) {
      go = false;
      for (const f of shuffle(r, pool)) {
        if (out.length >= n) break;
        const c = f.filter((k) => !used.has(k) && (seenOk || !st.shown[k]));
        if (c.length) {
          const k = one(r, c);
          out.push(k);
          used.add(k);
          go = true;
        }
      }
    }
  }
  for (const k of shuffle(r, doc.looks.map((l) => l.id))) if (out.length < n && !used.has(k)) out.push(k);
  return out;
}

const familyIndex = (doc: WelcomeDoc, look: string): number => families(doc).findIndex((f) => f.includes(look));

/**
 * Picks a look from the family of `look`, to stay close to it, leaving out
 * the ones in `avoid`. A look this visit has not shown yet comes first; when
 * all of the family were shown, any of them is picked again. When the family
 * has none left to pick, a look is drawn from the whole set instead.
 */
function near(doc: WelcomeDoc, r: Rng, st: Read, look: string, avoid: readonly string[]): string | undefined {
  const c = (families(doc)[familyIndex(doc, look)] ?? []).filter((x) => !avoid.includes(x));
  const u = c.filter((x) => !st.shown[x]);
  return u.length ? one(r, u) : c.length ? one(r, c) : fresh(doc, r, st, 1, avoid)[0];
}

/**
 * Picks a kind from the pool, or null when every kind in it was shown within
 * the window. Kinds in `keep` are passed over while another will do. Then it
 * prefers, in turn: a kind this visit has not shown, and a group other than the
 * last step's.
 */
function nextKind(doc: WelcomeDoc, r: Rng, st: Read, pool: readonly string[], keep: ReadonlySet<string> = new Set()): string | null {
  const recent = st.kinds.slice(-windowOf(doc));
  const last = st.kinds[st.kinds.length - 1];
  const group = last === undefined ? null : kindOf(doc, last).group;
  const open = pool.filter((k) => !recent.includes(k));
  const spare = open.filter((k) => !keep.has(k));
  const okay = spare.length ? spare : open;
  const isNew = (k: string) => !st.kinds.includes(k);
  const far = (k: string) => kindOf(doc, k).group !== group;
  const c = [okay.filter((k) => isNew(k) && far(k)), okay.filter(isNew), okay.filter(far), okay].find((a) => a.length);
  return c ? one(r, c) : null;
}

function deal(v: Visit, r: Rng): Step | null {
  const { doc, known } = v;
  const st = read(v);
  const number = v.steps.length + 1;
  const layoutKinds = doc.kinds.filter((k) => k.ways.length > 1).map((k) => k.id);
  const roomKinds = doc.kinds.filter((k) => k.room !== undefined).map((k) => k.id);
  const allKinds = doc.kinds.map((k) => k.id);
  const left = layoutKinds.filter((k) => !st.asked.has(k));
  const roomLeft = !st.roomAsked && roomKinds.length > 0;
  // Planning so that owed work stays dealable: a style step uses a kind that
  // owes nothing when one is open, and while the room is owed a layout step
  // takes a kind with room first, as that kind must be shown twice more.
  const keep = new Set([...left, ...(roomLeft ? roomKinds : [])]);
  const roomFirst = roomLeft ? new Set(left.filter((k) => !roomKinds.includes(k))) : undefined;
  const opt = (id: string, label: string, o: Partial<Option>): Option => ({
    id,
    label,
    kit: st.kit,
    look: st.top,
    density: st.density,
    way: "",
    ...o,
  });

  const layoutStep = (kind: string | null): Step | null => {
    if (!kind) return null;
    const k = kindOf(doc, kind);
    const g = guess(k, st);
    return {
      number,
      kind,
      what: "layout",
      mode: "layout",
      options: shuffle(r, k.ways).map((w) => opt(w.id, w.label, { way: w.id })),
      expected: g.sure ? g.way : null,
    };
  };

  if (known) {
    if (st.picks >= LATER_PICKS || v.steps.length >= LATER_STEPS) return null;
    return layoutStep(nextKind(doc, r, st, left.length ? left : layoutKinds));
  }
  if (st.picks >= MOST_PICKS || v.steps.length >= MOST_STEPS) return null;

  if (!st.colourAsked && doc.kits.length > 1) {
    const k = doc.kinds.find((x) => x.id === "signin") ?? doc.kinds[0]!;
    const way = k.ways[0]!.id;
    return {
      number,
      kind: k.id,
      what: "colour",
      mode: "colour",
      options: doc.kits.map((kit) => opt(kit.id, kit.label, { kit: kit.id, way })),
      expected: null,
    };
  }

  const lookLabel = (id: string) => doc.looks.find((l) => l.id === id)?.label ?? id;
  const styles = (mode: Mode, kind: string | null, looks: (string | undefined)[]): Step | null => {
    if (!kind) return null;
    const way = wayFor(kindOf(doc, kind), st);
    const ids = [...new Set(looks.filter((l): l is string => l !== undefined))];
    return {
      number,
      kind,
      what: "style",
      mode,
      options: shuffle(r, ids).map((l) => opt(l, lookLabel(l), { look: l, way })),
      expected: null,
    };
  };

  const prev = v.steps[v.steps.length - 1];
  const prevAnswer = v.answers[v.answers.length - 1];
  if (prev && prev.what === "style" && prevAnswer === null && st.unseen.length) {
    const kind = nextKind(doc, r, st, allKinds, keep);
    if (kind) return styles("redeal", kind, fresh(doc, r, st, 4, prev.options.map((o) => o.look)));
  }

  const a = st.top;
  const fam = familyIndex(doc, a);
  const rel = (families(doc)[fam] ?? []).filter((k) => k !== a && !st.shown[k]);
  const styleStep = (): Step | null => {
    const kind = nextKind(doc, r, st, allKinds, keep);
    if (!kind) return null;
    if (!st.styleSteps) return styles("explore", kind, fresh(doc, r, st, 4, []));
    if (!st.settled) {
      if (st.picked.length > 1) {
        const [p, q] = st.picked as [string, string];
        const sp = near(doc, r, st, p, [p, q]);
        const sq = near(doc, r, st, q, [p, q, ...(sp ? [sp] : [])]);
        return styles("tiebreak", kind, [p, q, sp, sq]);
      }
      const s1 = near(doc, r, st, a, [a]);
      const s2 = near(doc, r, st, a, [a, ...(s1 ? [s1] : [])]);
      const used = [a, s1, s2].filter((x): x is string => x !== undefined);
      return styles("confirm", kind, [...used, ...fresh(doc, r, st, 4 - used.length, used, fam)]);
    }
    if (!st.near && rel.length) {
      return styles("near", kind, [a, ...rel, ...fresh(doc, r, st, 3 - rel.length, [a, ...rel])].slice(0, 4));
    }
    if (!st.wild && st.unseen.length) return styles("wild", kind, [a, ...fresh(doc, r, st, 3, [a])]);
    return null;
  };

  const roomStep = (kind: string | null): Step | null => {
    if (!kind) return null;
    const way = wayOf(kindOf(doc, kind), kindOf(doc, kind).room).id;
    return {
      number,
      kind,
      what: "room",
      mode: "room",
      options: ROOM.map(([d, label]) => opt(d, label, { density: d, way })),
      expected: null,
    };
  };

  const canStyle =
    !st.noStyle && (!st.settled || (!st.near && rel.length > 0) || (!st.wild && st.unseen.length > 0));
  let want: What | null =
    !st.styleSteps && !st.noStyle
      ? "style"
      : !st.layouts
        ? "layout"
        : canStyle && st.sinceStyle >= (st.settled ? 2 : 1)
          ? "style"
          : roomLeft && st.settled && st.layouts >= 3
            ? "room"
            : "layout";
  if (want === "layout" && !left.length) want = roomLeft ? "room" : canStyle ? "style" : null;
  const order: What[] =
    want === "style" ? ["style", "layout", "room"] : want === "room" ? ["room", "layout", "style"] : want === "layout" ? ["layout", "room", "style"] : [];
  for (const w of order) {
    const s =
      w === "style"
        ? canStyle
          ? styleStep()
          : null
        : w === "layout"
          ? left.length
            ? layoutStep(nextKind(doc, r, st, left, roomFirst))
            : null
          : roomLeft
            ? roomStep(nextKind(doc, r, st, roomKinds))
            : null;
    if (s) return s;
  }

  // Nothing fits the window, yet a layout or the room is still owed: the
  // window gives way for one step. The owed step goes to the kind shown
  // longest ago, never the kind of the step before while there is another.
  const owed: [What, string][] = [...left.map((k): [What, string] => ["layout", k]), ...(roomLeft ? roomKinds.map((k): [What, string] => ["room", k]) : [])];
  if (!owed.length) return null;
  const last = st.kinds[st.kinds.length - 1];
  const single = doc.kinds.length === 1;
  const shownAt = (k: string) => st.kinds.lastIndexOf(k);
  const byAge = <T>(a: T[], kind: (x: T) => string) => a.map((x, i) => [x, i] as const).sort((p, q) => shownAt(kind(p[0])) - shownAt(kind(q[0])) || p[1] - q[1]).map(([x]) => x);
  const [due] = byAge(owed.filter(([, k]) => single || k !== last), ([, k]) => k);
  if (due) {
    const s = due[0] === "layout" ? layoutStep(due[1]) : roomStep(due[1]);
    return s && { ...s, forced: true };
  }
  // The owed kind was the step before's: a style step on another kind comes
  // between, the favourite against looks it has not been set against.
  const [other] = byAge(allKinds.filter((k) => k !== last), (k) => k);
  const s = styles("wild", other ?? null, [a, ...fresh(doc, r, st, 3, [a])]);
  return s && { ...s, forced: true };
}

/** Whether to offer to stop after the answer just given, and why; each reason once. */
function stopAfter(v: Visit, more: boolean): Reason | null {
  if (!more) return "end";
  if (v.known) return null;
  const st = read(v);
  const was = (r: Reason) => v.offers.includes(r);
  if (st.noStyle && st.picks < NEED && !was("few")) return "few";
  if (st.picks >= NEED && !was("enough")) return "enough";
  if (st.settled && st.streak >= 2 && st.picks >= 5 && !was("sure")) return "sure";
  return null;
}

function start(doc: WelcomeDoc, seed: number, known: Known | null, applied?: Applied): Visit {
  if (!doc.kits.length || !doc.looks.length || !doc.kinds.length) throw new Error("welcome: a document with nothing to show");
  const empty = doc.kinds.find((k) => !k.ways.length);
  if (empty) throw new Error(`welcome: the kind ${empty.id} has no ways`);
  const v: Visit = { doc, known, ...(applied ? { applied } : {}), steps: [], answers: [], offers: [], rng: seed >>> 0 };
  const r = { s: v.rng };
  const s = deal(v, r);
  return { ...v, steps: s ? [s] : [], rng: r.s };
}

// ---------- the API ----------

/**
 * A first visit. applied is the look, kit and room the person has, when they
 * are signed in; without it, the account's, as the document names them.
 */
export function begin(doc: WelcomeDoc, seed: number, applied?: Applied): Visit {
  return start(doc, seed, null, applied ?? doc.account);
}

/** A later visit, a check-in: a few layouts, in the look already known. */
export function beginLater(doc: WelcomeDoc, seed: number, known: Known): Visit {
  return start(doc, seed, known);
}

/** The step waiting for an answer, or null when there is nothing left to ask. */
export function next(v: Visit): Step | null {
  return v.steps[v.answers.length] ?? null;
}

/** Answers the waiting step with one of its options' ids, or null for no preference or none of these. */
export function answer(v: Visit, chosen: string | null): Visit {
  const s = next(v);
  if (!s) throw new Error("welcome: there is no step to answer");
  if (chosen !== null && !s.options.some((o) => o.id === chosen)) throw new Error(`welcome: ${chosen} is not on step ${s.number}`);
  const answered: Visit = { ...v, answers: [...v.answers, chosen] };
  const r = { s: v.rng };
  const more = deal(answered, r);
  const reason = stopAfter(answered, more !== null);
  return { ...answered, steps: more ? [...v.steps, more] : v.steps, offers: [...v.offers, reason], rng: r.s };
}

/** What was offered after the last answer: a reason to stop, or null. */
export function offer(v: Visit): Reason | null {
  return v.offers[v.offers.length - 1] ?? null;
}

/** Scores the visit's picks against a kind's ways: the best-scoring way, and whether the picks put it ahead of every other. */
export function expectedWay(v: Visit, kind: string): { way: string; sure: boolean } {
  return guess(kindOf(v.doc, kind), read(v));
}

const round = (o: Record<string, number>): Record<string, number> =>
  Object.fromEntries(Object.entries(o).map(([k, n]) => [k, Math.round(n * 100) / 100]));

const MOST_SHOWN = 8;

/** What the visit adds up to so far. */
export function result(v: Visit): Result {
  const { doc } = v;
  const st = read(v);
  const ways = Object.fromEntries(doc.kinds.map((k) => [k.id, wayFor(k, st)]));
  const picked: Record<string, string> = {};
  for (const [kind, way] of Object.entries(st.way)) if (doc.kinds.some((k) => k.id === kind)) picked[kind] = way;
  const taste: Taste = { v: 1, looks: round(st.looks), traits: round(st.traits), ways: picked };
  const picks: Pick[] = v.answers.map((chosen, i) => {
    const s = v.steps[i]!;
    let shown = s.options.map((o) => o.id);
    if (shown.length > MOST_SHOWN) {
      shown = shown.slice(0, MOST_SHOWN);
      if (chosen !== null && !shown.includes(chosen)) shown[MOST_SHOWN - 1] = chosen;
    }
    return { kind: s.kind, step: s.what, shown, chosen };
  });
  const chosen = (what: What, kind?: string): Option | undefined => {
    for (let i = v.answers.length - 1; i >= 0; i--) {
      const s = v.steps[i]!;
      const a = v.answers[i];
      if (s.what === what && a !== null && (!kind || s.kind === kind)) return s.options.find((o) => o.id === a);
    }
    return undefined;
  };
  const chips: Chip[] = [];
  if (v.known || st.picks >= NEED) {
    const colour = chosen("colour");
    if (colour) chips.push({ what: "colour", id: colour.kit, label: colour.label });
    if (!v.known && st.pk[st.top]) {
      chips.push({ what: "style", id: st.top, label: doc.looks.find((l) => l.id === st.top)?.label ?? st.top });
    }
    const room = chosen("room");
    if (room) chips.push({ what: "room", id: room.density, label: room.label });
    const list = chosen("layout", "list");
    if (list) chips.push({ what: "layout", id: list.way, label: list.label, kind: "list" });
  }
  const combo: Combination = { ...applying(v, st), ways };
  return { ...combo, taste, picks, chips, number: numberOf(doc, combo) };
}

/**
 * The kit, look and room a result is drawn and counted in: what the visit
 * picked, and for a part it picked nothing for (not asked, or passed with
 * No preference or None of these) the one that applies after the picks are
 * saved, the visit's applied, when the document lists it. Without one, as
 * before: the default kit, the look the picks lean to, the room normal. A
 * check-in keeps what it knows.
 */
function applying(v: Visit, st: Read): { kit: string; look: string; density: Density } {
  const { doc } = v;
  const a = v.known ? undefined : v.applied;
  const picked = (what: What) => v.answers.some((chosen, i) => chosen !== null && v.steps[i]!.what === what);
  const density = DENSITIES.find((d) => d === a?.density);
  return {
    kit: a && !picked("colour") && doc.kits.some((k) => k.id === a.kit) ? a.kit : st.kit,
    look: a && !picked("style") && doc.looks.some((l) => l.id === a.look) ? a.look : st.top,
    density: density && !picked("room") ? density : st.density,
  };
}

/** How many combinations there are: kits × looks × 3 amounts of room × the ways of each kind. */
export function count(doc: WelcomeDoc): number {
  return doc.kits.length * doc.looks.length * DENSITIES.length * doc.kinds.reduce((n, k) => n * k.ways.length, 1);
}

/** The number of one combination, from 1 to count(doc); an unknown value counts as the first. */
export function numberOf(doc: WelcomeDoc, c: Combination): number {
  const at = (i: number) => Math.max(0, i);
  let n = at(doc.kits.findIndex((k) => k.id === c.kit));
  n = n * doc.looks.length + at(doc.looks.findIndex((l) => l.id === c.look));
  n = n * DENSITIES.length + at(DENSITIES.indexOf(c.density));
  for (const k of doc.kinds) n = n * k.ways.length + at(k.ways.findIndex((w) => w.id === c.ways[k.id]));
  return n + 1;
}

/** How many values a part of a document holds, however deep. */
function values(x: unknown): number {
  if (x === null || x === undefined) return 0;
  if (typeof x !== "object") return 1;
  return Object.values(x).reduce((n: number, v) => n + values(v), 0);
}

/** How much a kind's example shows: the values of its sample and of the step of its contents the sample is at. */
function fullness(k: WelcomeKind): number {
  return values(k.state) + values(k.contents.steps.find((s) => s.id === k.state.step));
}

/**
 * The deck's card at an index, from 0: the kits in turn, the looks across
 * families, every kind and way in turn, the kind whose example shows most
 * first, so the front card is never a screen with little on it.
 */
export function card(doc: WelcomeDoc, seed: number, index: number): Card {
  const shows: [WelcomeKind, WelcomeWay][] = [];
  const kinds = [...doc.kinds].sort((a, b) => fullness(b) - fullness(a));
  const most = Math.max(...kinds.map((k) => k.ways.length));
  for (let w = 0; w < most; w++) for (const k of kinds) if (k.ways[w]) shows.push([k, k.ways[w]!]);
  const fams = families(doc);
  const looks: string[] = [];
  const deepest = Math.max(...fams.map((f) => f.length));
  for (let m = 0; m < deepest; m++) for (const f of fams) if (f[m]) looks.push(f[m]!);
  const [kind, way] = shows[index % shows.length]!;
  const r = { s: (seed + Math.imul(index + 1, 0x9e3779b9)) >>> 0 };
  const ways = Object.fromEntries(doc.kinds.map((k) => [k.id, k === kind ? way.id : one(r, k.ways).id]));
  const combo: Combination = {
    kit: doc.kits[index % doc.kits.length]!.id,
    look: looks[index % looks.length]!,
    density: DENSITIES[0]!,
    ways,
  };
  return { ...combo, kind: kind.id, way: way.id, number: numberOf(doc, combo) };
}

/** The deck's first n cards. */
export function deck(doc: WelcomeDoc, seed: number, n: number): Card[] {
  return Array.from({ length: n }, (_, i) => card(doc, seed, i));
}
